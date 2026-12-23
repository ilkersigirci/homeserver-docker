<script lang="ts">
  import { getContext, onMount } from 'svelte';
  import { toast } from 'svelte-sonner';
  import { WEBUI_NAME, user } from '$lib/stores';
  import { getPageContext } from '$lib/utils/page';
  import type { WorkspaceContext } from '$lib/types';
  import {
    catalog,
    CatalogError,
    allItems,
    type Store,
    type Hit,
    type Options,
    type Attachment
  } from '$lib/apis/vector_stores';
  import PageTitle from '$lib/components/common/PageTitle.svelte';
  import Modal from '$lib/components/common/Modal.svelte';
  import Spinner from '$lib/components/common/Spinner.svelte';
  import ArrowLeft from '$lib/components/icons/ArrowLeft.svelte';
  import ArrowUpTray from '$lib/components/icons/ArrowUpTray.svelte';
  import Plus from '$lib/components/icons/Plus.svelte';
  import LockClosed from '$lib/components/icons/LockClosed.svelte';
  import UserGroup from '$lib/components/icons/UserGroup.svelte';
  import DocumentPage from '$lib/components/icons/DocumentPage.svelte';
  import Database from '$lib/components/icons/Database.svelte';
  import Trash from '$lib/components/icons/Trash.svelte';
  import Pencil from '$lib/components/icons/Pencil.svelte';
  import Search from '$lib/components/icons/Search.svelte';

  export let id: string;

  const { workspaceCounts } = getContext<WorkspaceContext>('workspace');
  const { goto } = getPageContext();
  const base = '/workspace/knowledge';
  const labels = {
    in_progress: 'Indexing',
    completed: 'Ready',
    failed: 'Failed',
    cancelled: 'Cancelled'
  };
  const message = (e: unknown) =>
    e instanceof Error ? e.message : 'Knowledge service unavailable.';
  let mounted = false;
  let loading = true;
  let busy = false;
  let error = '';
  let stores: Store[] = [];
  let store: Store | null = null;
  let files: Attachment[] = [];
  let input: HTMLInputElement;
  let filter = '';
  let question = '';
  let results: Hit[] | null = null;
  let preview: { name: string; text: string } | null = null;
  let modal = false;
  let editing = false;
  let confirm = false;
  let target: Attachment | null = null;
  let name = '';
  let description = '';
  let group = '';
  let originalShare = '';
  let sharedGroup = '';
  let profile = '';
  let options: Options | undefined;
  let poll: ReturnType<typeof setTimeout>;
  let controller: AbortController | undefined;

  $: shown = stores.filter((item) =>
    [item.name, item.id, item.description]
      .join(' ')
      .toLocaleLowerCase()
      .includes(filter.toLocaleLowerCase())
  );

  onMount(() => {
    mounted = true;
    void load();
    return () => {
      mounted = false;
      clearTimeout(poll);
      controller?.abort();
    };
  });

  function visit(key = '') {
    if (mounted) return goto(key ? base + '?store=' + encodeURIComponent(key) : base);
  }

  function pollLater(delay = 2500) {
    poll = setTimeout(() => load('poll'), delay);
  }

  async function load(mode: 'initial' | 'refresh' | 'poll' = 'initial') {
    if (!mounted) return;
    clearTimeout(poll);
    controller?.abort();
    controller = new AbortController();
    const signal = controller.signal;
    error = '';
    if (mode === 'initial') loading = true;
    try {
      if (!id) {
        const items = await allItems<Store>('', signal);
        if (signal.aborted) return;
        stores = items;
        workspaceCounts.update((counts) => ({ ...counts, knowledge: stores.length }));
      } else {
        if (!/^vs_[a-zA-Z0-9_-]+$/.test(id)) throw new Error('Unknown knowledge base.');
        const detail = await catalog<Store>('/' + id, 'GET', undefined, signal);
        // The store summary is one request even for a 10,000-file import.
        const unchanged = mode === 'poll' && detail.status === 'in_progress' &&
          JSON.stringify(detail.file_counts) === JSON.stringify(store?.file_counts);
        const attachments = detail.status === 'expired' ? [] : unchanged
          ? files
          : await allItems<Attachment>('/' + id + '/files', signal);
        if (signal.aborted) return;
        store = detail;
        files = attachments;
      }
      if (id ? store?.status === 'in_progress' : stores.some((s) => s.status === 'in_progress')) {
        pollLater();
      }
    } catch (e) {
      if (!signal.aborted) {
        if (mode === 'poll' && (e instanceof TypeError ||
          (e instanceof CatalogError && (e.status >= 500 || e.status === 429)))) {
          toast.warning('Could not refresh knowledge. Retrying…', { id: 'knowledge-refresh' });
          pollLater(5000);
          return;
        }
        error = message(e);
        files = [];
        store = null;
        results = null;
        preview = null;
      }
    } finally {
      if (!signal.aborted) loading = false;
    }
  }

  async function action(operation: () => Promise<void>) {
    if (busy) return;
    busy = true;
    try {
      await operation();
    } catch (e) {
      toast.error(message(e));
    } finally {
      busy = false;
    }
  }

  const edit = () =>
    action(async () => {
      editing = Boolean(store);
      name = store?.name || '';
      description = store?.description || '';
      group = store?.group_id || '';
      originalShare = store?.shared_group_id || '';
      sharedGroup = originalShare;
      try {
        options = !store || store.owner_kind === 'user' ? await catalog<Options>('/options') : undefined;
      } catch (e) {
        if (!editing) throw e;
        // Revoking a share needs no profile or team discovery.
        options = { profiles: [], default: '', group_ids: [], share_group_ids: [] };
        toast.warning('Could not load teams. You can still keep the current access or choose Private.');
      }
      profile = options?.default || '';
      modal = true;
    });

  const save = () =>
    action(async () => {
      const fields = {
        name: name.trim(),
        description: description.trim(),
        // A rename must not overwrite another editor's change to sharing.
        ...(options && !group && sharedGroup !== originalShare && { shared_group_id: sharedGroup || null })
      };
      const data = editing
        ? fields
        : { ...fields, indexing_profile: profile, group_id: group || null };
      const saved = await catalog<Store>(editing ? '/' + id : '', 'POST', data);
      modal = false;
      if (editing) await load('refresh');
      else await visit(saved.id);
    });

  const upload = (selection: FileList | null) =>
    action(async () => {
      const items = Array.from(selection || []);
      input.value = '';
      results = null;
      const rejected: string[] = [];
      for (const [index, file] of items.entries()) {
        if (!mounted) return;
        const body = new FormData();
        body.set('file', file);
        try {
          await catalog('/' + id + '/files', 'POST', body);
        } catch (e) {
          if (e instanceof CatalogError && [400, 413, 415, 422].includes(e.status)) {
            rejected.push(file.name);
            continue;
          }
          // An interrupted POST may have committed. Avoid more orphan uploads.
          const remaining = items.length - index - 1;
          toast.error('Could not confirm upload of ' + file.name + '. ' + message(e), {
            description: remaining ? remaining + ' files were not sent.' : 'Check the list before retrying.'
          });
          break;
        }
      }
      if (rejected.length) toast.error('Files rejected', { description: rejected.join(', ') });
      await load('refresh');
    });

  const remove = () =>
    action(async () => {
      await catalog('/' + id + (target ? '/files/' + encodeURIComponent(target.id) : ''), 'DELETE');
      confirm = false;
      results = null;
      if (target) await load('refresh');
      else await visit();
    });

  const see = (file: Attachment) =>
    action(async () => {
      const response = await catalog<{ data: { text: string }[] }>(
        '/' + id + '/files/' + encodeURIComponent(file.id) + '/content'
      );
      preview = { name: file.filename, text: response.data.map((p) => p.text).join('\n') };
    });

  const search = () =>
    action(async () => {
      results = null;
      const response = await catalog<{ data: Hit[] }>('/' + id + '/search', 'POST', {
        query: question.trim(),
        max_num_results: 5
      });
      results = response.data;
    });
</script>

<PageTitle title={'Knowledge / ' + $WEBUI_NAME} />

<section class="catalog mx-auto max-w-5xl px-1 pt-2 pb-16 sm:px-3">
  {#if loading}
    <div class="flex justify-center py-16"><Spinner /></div>
  {:else if error}
    <div role="alert" class="py-10 text-center">
      <p>{error}</p>
      <div class="mt-4 flex justify-center gap-2">
        {#if id}<button class="plain" on:click={() => visit()}>All knowledge bases</button>{/if}
        <button class="primary" on:click={() => load()}>Retry</button>
      </div>
    </div>
  {:else if !store}
    <div class="flex flex-wrap justify-between items-center gap-3 mb-5">
      <label class="field flex flex-1 items-center gap-2 min-w-40">
        <Search /><input
          class="flex-1 min-w-0 bg-transparent outline-none"
          bind:value={filter}
          placeholder="Search knowledge bases"
          aria-label="Search knowledge bases"
        />
      </label>
      <button class="primary" disabled={busy} on:click={edit}><Plus />New knowledge base</button>
    </div>
    {#if shown.length}
      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {#each shown as item (item.id)}
          <button
            on:click={() => visit(item.id)}
            class="panel flex flex-col gap-3 p-4 text-left min-w-0 transition hover:bg-base-50 dark:hover:bg-base-850"
          >
            <div class="flex w-full items-center gap-2">
              <div class="flex rounded-xl bg-base-100 dark:bg-base-800 p-2">
                <Database className="size-5" />
              </div>
              <span class="truncate font-medium">{item.name || item.id}</span>
            </div>
            <p class="muted text-sm line-clamp-2 break-words">
              {item.description || item.indexing_profile}
            </p>
            <div class="flex items-center flex-wrap gap-1.5 mt-auto text-xs muted">
              {#if item.owner_kind === 'service_account'}<LockClosed />Service account
              {:else if item.owner_kind === 'group'}<UserGroup />Department
              {:else if item.shared_group_id}<UserGroup />Shared
              {:else}<LockClosed />Private{/if}
              <span aria-hidden="true">·</span>
              {item.file_counts.total}
              {item.file_counts.total === 1 ? 'file' : 'files'}
              {#if item.status === 'expired'}<span class="warn">Expired</span>
              {:else if item.file_counts.in_progress}<span class="working">Indexing</span>
              {:else if item.file_counts.failed}<span class="warn"
                  >{item.file_counts.failed} failed</span
                >{/if}
            </div>
          </button>
        {/each}
      </div>
    {:else}
      <div class="panel flex flex-col gap-2 items-center py-16 px-4 text-center">
        <Database className="size-7 mb-2" />
        <h2 class="text-base font-medium">
          {filter ? 'No matching knowledge bases' : 'Create your first knowledge base'}
        </h2>
        <p class="muted text-sm">
          {filter
            ? 'Try a different name.'
            : 'Add documents here, then choose + → Attachments → Attach Knowledge in chat.'}
        </p>
      </div>
    {/if}
    {#if $user?.role === 'admin' || $user?.permissions?.workspace?.knowledge}
      <a class="inline-block mt-5 text-xs muted hover:underline" href={base + '?local=1'}
        >Local knowledge</a
      >
    {/if}
  {:else}
    <button
      class="text-sm muted inline-flex items-center gap-1.5 hover:underline"
      on:click={() => visit()}><ArrowLeft />All knowledge bases</button
    >
    <header class="flex items-start justify-between gap-3 mt-4">
      <div class="min-w-0">
        <h1 class="text-2xl font-semibold tracking-tight break-words">{store.name || store.id}</h1>
        {#if store.description}<p class="muted text-sm mt-1 break-words">
            {store.description}
          </p>{/if}
        <div class="flex flex-wrap gap-2 items-center text-xs muted pt-2 break-all">
          {#if store.owner_kind === 'service_account'}<LockClosed />Service account
          {:else if store.owner_kind === 'group'}<UserGroup />Department · {store.group_id}
          {:else if store.shared_group_id}<UserGroup />Shared with {store.shared_group_id}
          {:else}<LockClosed />Private{/if}
          <span>·</span>{store.indexing_profile}
          {#if !store.permissions?.write_stores}<span>· Read only</span>{/if}
        </div>
        <code class="block select-all text-xs muted mt-2 break-all" title="Vector Store ID">{store.id}</code>
      </div>
      {#if store.permissions?.manage_stores}
        <div class="flex gap-1">
          {#if store.status !== 'expired'}<button
              class="plain"
              aria-label="Edit knowledge base"
              disabled={busy}
              on:click={edit}><Pencil /></button
            >{/if}
          <button
            class="plain"
            aria-label="Delete knowledge base"
            disabled={busy}
            on:click={() => {
              target = null;
              confirm = true;
            }}><Trash /></button
          >
        </div>
      {/if}
    </header>

    {#if store.status === 'expired'}
      <div class="panel p-4 my-6">This knowledge base has expired.</div>
    {:else}
      <section class="mt-7 mb-7">
        <div class="flex justify-between items-center mb-3 gap-2">
          <h2 class="font-medium">Files <span class="muted text-sm ml-1">{files.length}</span></h2>
          {#if store.permissions?.write_stores}
            <input
              class="hidden"
              bind:this={input}
              type="file"
              multiple
              on:change={() => upload(input.files)}
            />
            <button class="primary" disabled={busy} on:click={() => input.click()}
              ><ArrowUpTray />Upload files</button
            >
          {/if}
        </div>
        {#if (store.group_id || store.shared_group_id) && store.permissions?.write_stores}
          <p class="text-sm muted mb-3">
            Members of this team and its subteams can read the extracted text.
          </p>
        {/if}
        <div class="panel divide-y divide-base-100 dark:divide-base-800">
          {#each files as file (file.id)}
            <div class="flex items-center gap-2 p-3">
              <DocumentPage className="size-5 shrink-0" />
              <div class="flex-1 min-w-0">
                <button
                  class="block truncate max-w-full text-sm enabled:hover:underline"
                  disabled={busy || file.status !== 'completed'}
                  on:click={() => see(file)}>{file.filename}</button
                >
                {#if file.last_error}<p class="text-xs warn mt-1">{file.last_error.message}</p>{/if}
              </div>
              <span
                class="text-xs"
                class:ready={file.status === 'completed'}
                class:working={file.status === 'in_progress'}
                class:warn={file.status === 'failed'}>{labels[file.status]}</span
              >
              {#if store.permissions?.write_stores}
                <button
                  class="plain"
                  aria-label={'Remove ' + file.filename}
                  disabled={busy}
                  on:click={() => {
                    target = file;
                    confirm = true;
                  }}><Trash /></button
                >
              {/if}
            </div>
          {:else}
            <div class="flex flex-col items-center gap-2 p-8 muted text-sm">
              <DocumentPage className="size-6" />No files yet
            </div>
          {/each}
        </div>
        <p aria-live="polite" class="text-xs mt-2 muted">
          {#if files.some((f) => f.status === 'in_progress')}Indexing documents. This list updates
            automatically.
          {:else if store.file_counts.completed}In chat, use + → Attachments → Attach Knowledge to ask about
            these files.{/if}
        </p>
      </section>
      <section>
        <h2 class="font-medium mb-3">Test retrieval</h2>
        <form class="flex gap-2" on:submit|preventDefault={search}>
          <input
            class="field flex-1 min-w-0"
            aria-label="Search documents"
            bind:value={question}
            maxlength="8192"
            placeholder="Ask a question to see the matching passages"
          />
          <button
            class="primary"
            disabled={busy || !question.trim() || !store.file_counts.completed}
            ><Search />Search</button
          >
        </form>
        {#if results}
          <div class="mt-3 space-y-3" aria-live="polite">
            {#each results as hit}
              <article class="panel p-4">
                <div class="flex items-center gap-2 text-sm font-medium">
                  <DocumentPage /><span class="truncate flex-1">{hit.filename}</span>
                  <span class="text-xs muted">Score {hit.score.toFixed(3)}</span>
                </div>
                {#each hit.content as part}
                  <p class="text-sm mt-3 whitespace-pre-wrap break-words max-h-64 overflow-auto">
                    {part.text}
                  </p>
                {/each}
              </article>
            {:else}
              <p class="text-sm muted">No matching passages.</p>
            {/each}
          </div>
        {/if}
      </section>
    {/if}
  {/if}
</section>

<Modal
  bind:show={modal}
  size="sm"
  ariaLabel={editing ? 'Edit knowledge base' : 'New knowledge base'}
>
  <form class="catalog p-5 space-y-4" on:submit|preventDefault={save}>
    <h2 class="font-semibold text-lg">{editing ? 'Edit knowledge base' : 'New knowledge base'}</h2>
    <label class="block"
      >Name
      <input
        class="field mt-1 w-full"
        required
        maxlength="512"
        bind:value={name}
        placeholder="Engineering handbook"
      />
    </label>
    <label class="block"
      >Description
      <textarea
        class="field mt-1 w-full"
        maxlength="4096"
        rows="2"
        bind:value={description}
        placeholder="What belongs here?"
      ></textarea>
    </label>
    {#if !editing && options?.group_ids.length}
      <label class="block"
        >Owner
        <select class="field mt-1 w-full" bind:value={group}>
          <option value="">Personal</option>
          {#each options.group_ids as value}<option {value}>Department · {value}</option>{/each}
        </select>
      </label>
    {/if}
    {#if !group && options}
      <label class="block"
        >Access
        <select class="field mt-1 w-full" bind:value={sharedGroup}>
          <option value="">Private</option>
          {#if originalShare && !options.share_group_ids.includes(originalShare)}
            <option value={originalShare} disabled>Current team · {originalShare}</option>
          {/if}
          {#each options.share_group_ids as value}
            <option {value}>Team · {value} (read only)</option>
          {/each}
        </select>
      </label>
      <p class="text-xs muted">
        {#if sharedGroup}
          The team and its subteams can search and read extracted text. Verify the Keycloak group ID.
        {:else}
          The owner, system administrators and designated admin services can access this knowledge base.
          Managers can still read their employees’ original uploads in Files.
        {/if}
      </p>
    {:else if group && !editing}
      <p class="text-xs muted">
        The department owns this knowledge base. Members and subteams can read extracted text.
        Verify the Keycloak group ID.
      </p>
    {/if}
    {#if !editing && options}
      <label class="block"
        >Indexing profile
        <select class="field mt-1 w-full" bind:value={profile}>
          {#each options.profiles as choice}<option value={choice}>{choice}</option>{/each}
        </select>
      </label>
      <p class="text-xs muted">Owner and indexing profile are fixed at creation.</p>
    {/if}
    <div class="flex justify-end gap-2 pt-2">
      <button class="plain" type="button" disabled={busy} on:click={() => (modal = false)}
        >Cancel</button
      >
      <button class="primary" type="submit" disabled={busy || !name.trim()}
        >{editing ? 'Save' : 'Create'}</button
      >
    </div>
  </form>
</Modal>

<Modal bind:show={confirm} size="sm" ariaLabel="Confirm removal">
  <div class="catalog p-5 space-y-4">
    <h2 class="font-semibold text-lg break-words">
      {target
        ? 'Remove ' + target.filename + '?'
        : 'Delete ' + (store?.name || 'knowledge base') + '?'}
    </h2>
    <p>
      {target
        ? 'This removes the file from this knowledge base.'
        : 'This deletes the knowledge base and removes all indexed passages.'} Original uploads stay in
      Files.
    </p>
    <div class="flex justify-end gap-2">
      <button class="plain" disabled={busy} on:click={() => (confirm = false)}>Cancel</button>
      <button class="primary destructive" disabled={busy} on:click={remove}
        >{target ? 'Remove' : 'Delete'}</button
      >
    </div>
  </div>
</Modal>

{#if preview}
  <Modal size="lg" ariaLabel="Extracted text" onRequestClose={() => (preview = null)}>
    <div class="catalog p-5">
      <div class="flex items-center gap-2 justify-between pb-4">
        <h2 class="font-semibold text-lg truncate">{preview.name}</h2>
        <button class="plain" on:click={() => (preview = null)}>Close</button>
      </div>
      <p class="whitespace-pre-wrap break-words max-h-[65vh] overflow-y-auto text-sm">
        {preview.text}
      </p>
    </div>
  </Modal>
{/if}

<style>
  .catalog {
    font-size: 0.875rem;
  }
  .field,
  .panel,
  .plain {
    border: 1px solid color-mix(in srgb, currentColor 13%, transparent);
    border-radius: 0.8rem;
  }
  .field {
    padding: 0.57rem 0.8rem;
    background: transparent;
  }
  .field:focus-within {
    outline: 2px solid color-mix(in srgb, currentColor 34%, transparent);
    outline-offset: 1px;
  }
  .muted {
    color: color-mix(in srgb, currentColor 68%, transparent);
  }
  .plain,
  .primary {
    padding: 0.55rem 0.82rem;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.45rem;
    border-radius: 0.8rem;
    font-weight: 500;
    font-size: 0.875rem;
  }
  .primary {
    color: white;
    background: #161719;
  }
  :global(.dark) .primary {
    color: #161719;
    background: white;
  }
  .plain:hover {
    background-color: color-mix(in srgb, currentColor 6%, transparent);
  }
  .primary:hover {
    opacity: 0.86;
  }
  :global(.dark) .destructive,
  .destructive {
    background: #b9332b;
    color: white;
  }
  .ready {
    color: #137459;
  }
  .working {
    color: #946207;
  }
  .warn {
    color: #b9332b;
  }
  :global(.dark) .ready {
    color: #71d9ad;
  }
  :global(.dark) .working {
    color: #ffcf7b;
  }
  :global(.dark) .warn {
    color: #ff9d92;
  }
  .primary:disabled,
  .plain:disabled {
    opacity: 0.52;
    cursor: default;
  }
</style>
