<script lang="ts">
  import type { i18n as i18nType } from 'i18next';
  import type { Writable } from 'svelte/store';
  import { getContext, onMount, tick } from 'svelte';
  import { beforeNavigate } from '$app/navigation';
  import { toast } from 'svelte-sonner';
  import { WEBUI_NAME } from '$lib/stores';
  import { readDroppedFiles } from '$lib/utils/drop';
  import { getPageContext, onTabLeave } from '$lib/utils/page';
  import type { WorkspaceContext } from '$lib/types';
  import {
    catalog,
    CatalogError,
    allItems,
    pollFiles,
    sameProgress,
    canRetry,
    retryFiles,
    storeMatcher,
    uploadable,
    uploadAll,
    type Store,
    type Hit,
    type Options,
    type Attachment,
    type UploadProgress,
    type UploadReport
  } from '$lib/apis/vector_stores';
  import FilesOverlay from '$lib/components/chat/MessageInput/FilesOverlay.svelte';
  import Dropdown from '$lib/components/common/Dropdown.svelte';
  import DropdownMenu from '$lib/components/common/DropdownMenu.svelte';
  import PageTitle from '$lib/components/common/PageTitle.svelte';
  import Modal from '$lib/components/common/Modal.svelte';
  import Spinner from '$lib/components/common/Spinner.svelte';
  import ArrowLeft from '$lib/components/icons/ArrowLeft.svelte';
  import ArrowUpCircle from '$lib/components/icons/ArrowUpCircle.svelte';
  import ArrowUpTray from '$lib/components/icons/ArrowUpTray.svelte';
  import FolderOpen from '$lib/components/icons/FolderOpen.svelte';
  import Plus from '$lib/components/icons/Plus.svelte';
  import LockClosed from '$lib/components/icons/LockClosed.svelte';
  import UserGroup from '$lib/components/icons/UserGroup.svelte';
  import DocumentPage from '$lib/components/icons/DocumentPage.svelte';
  import Database from '$lib/components/icons/Database.svelte';
  import Trash from '$lib/components/icons/Trash.svelte';
  import Pencil from '$lib/components/icons/Pencil.svelte';
  import Search from '$lib/components/icons/Search.svelte';
  import XMark from '$lib/components/icons/XMark.svelte';
  import StoreFiles from './VectorStores/StoreFiles.svelte';

  const i18n = getContext<Writable<i18nType>>('i18n');

  export let id: string;
  export let local: boolean;

  const { workspaceCounts } = getContext<WorkspaceContext>('workspace');
  const { goto } = getPageContext();
  const base = '/workspace/knowledge';
  const message = (e: unknown) =>
    e instanceof Error ? e.message : $i18n.t('Knowledge service unavailable.');
  let mounted = false;
  let loading = true;
  let busy = false;
  let error = '';
  let stores: Store[] = [];
  let store: Store | null = null;
  let files: Attachment[] = [];
  let input: HTMLInputElement;
  let pane: StoreFiles;
  let opened = '';
  let dragged = false;
  let progress: UploadProgress | null = null;
  let report: UploadReport | null = null;
  let filter = '';
  let question = '';
  let results: Hit[] | null = null;
  let modal = false;
  type Original = { id: string; filename: string; bytes: number; created_at: number };
  let picker = false;
  let query = '';
  let originals: Original[] = [];
  let next = '';
  let selected: string[] = [];
  $: attached = new Set(files.map((file) => file.id));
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
  const pollInterval = 2500;
  let delay = pollInterval;
  let controller: AbortController | undefined;

  $: chatMenu = { attachments: $i18n.t('Attachments'), knowledge: $i18n.t('Attach Knowledge') };
  $: shown = stores.filter(storeMatcher(filter, $i18n.language));
  $: indexing = files.filter((file) => file.status === 'in_progress').length;
  $: failed = files.filter((file) => file.status === 'failed').length;

  // The queue lives in this page, so leaving ends it.
  const canLeave = () =>
    !progress?.left.length || window.confirm($i18n.t('Stop the upload? The files not sent yet are left out.'));
  onTabLeave(canLeave);
  beforeNavigate(({ cancel }) => {
    if (!canLeave()) cancel();
  });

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

  function pollLater(ms = pollInterval) {
    clearTimeout(poll);
    poll = setTimeout(() => load('poll'), ms);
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
      let unchanged = false;
      if (!id) {
        const items = await allItems<Store>('', signal);
        if (signal.aborted) return;
        unchanged = items.length === stores.length && items.every((item, i) => sameProgress(item, stores[i]));
        stores = items;
        workspaceCounts.update((counts) => ({ ...counts, knowledge: stores.length }));
      } else {
        if (!/^vs_[a-zA-Z0-9_-]+$/.test(id)) throw new Error($i18n.t('Unknown knowledge base.'));
        const detail = await catalog<Store>('/' + id, 'GET', undefined, signal);
        // The store summary is one request even for a 10,000-file import.
        const polling = mode === 'poll' && (detail.status === 'in_progress' || progress?.left.length);
        unchanged = sameProgress(detail, store);
        let attachments: Attachment[] | undefined;
        if (detail.status === 'expired') attachments = [];
        else if (!polling) attachments = await allItems<Attachment>('/' + id + '/files', signal);
        else if (!unchanged) attachments = await pollFiles(detail, files, signal);
        if (signal.aborted) return;
        store = detail;
        if (attachments) files = attachments;
      }
      // A file attached after the summary was read is still indexing in the list.
      if (id
        ? store?.status === 'in_progress' || progress?.left.length || files.some((file) => file.status === 'in_progress')
        : stores.some((s) => s.status === 'in_progress')) {
        // Keep transfers responsive. Long-running parsers need fewer status checks.
        delay = mode === 'poll' && unchanged && !progress?.left.length
          ? Math.min(delay * 2, 15000) : pollInterval;
        pollLater(delay);
      }
    } catch (e) {
      if (!signal.aborted) {
        if (mode === 'poll' && (e instanceof TypeError ||
          (e instanceof CatalogError && (e.status >= 500 || e.status === 429)))) {
          toast.warning($i18n.t('Could not refresh knowledge. Retrying…'), { id: 'knowledge-refresh' });
          pollLater(5000);
          return;
        }
        error = message(e);
        files = [];
        store = null;
        results = null;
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
        toast.warning($i18n.t('Could not load teams. You can still keep the current access or choose Private.'));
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

  const choose = (directory = false) => {
    input.webkitdirectory = directory;
    input.click();
  };

  const canUpload = () => mounted && store?.status !== 'expired' && !!store?.permissions?.write_stores;

  const upload = (drop?: DataTransfer) =>
    action(async () => {
      const picked = drop
        ? await readDroppedFiles(drop)
        : Array.from(input.files || [], (file) => ({ path: file.webkitRelativePath || file.name, file }));
      if (!drop) input.value = '';
      const items = uploadable(picked);
      if (!items.length) return void toast.info($i18n.t('No files to upload.'));
      // Another editor may have changed the list since this page read it.
      await load('refresh');
      if (!canUpload()) return;
      results = null;
      report = null;
      try {
        const outcome = await uploadAll(
          id,
          items,
          files.map((file) => file.filename),
          (update) => {
            if (!progress) pollLater();
            progress = update;
          },
          () => !canUpload()
        );
        if (!mounted) return;
        if (outcome.failed.length || outcome.unsent || outcome.interrupted) report = outcome;
        else {
          const added = $i18n.t('{{count}} files added.', { count: outcome.added });
          toast.success(outcome.skipped
            ? added + ' ' + $i18n.t('{{count}} skipped (same name).', { count: outcome.skipped })
            : added);
        }
      } finally {
        // The panel stays until the list has the stored files, also in a knowledge base that had none.
        if (progress) await load('refresh');
        progress = null;
      }
    });

  const browse = (after = '') =>
    action(async () => {
      const params = new URLSearchParams({ q: query.trim() });
      if (after) params.set('after', after);
      const page = await catalog<{ data: Original[]; last_id: string; has_more: boolean }>('/files?' + params);
      originals = after ? [...originals, ...page.data] : page.data;
      next = page.has_more ? page.last_id : '';
    });

  const pick = () => {
    selected = [];
    originals = [];
    next = query = '';
    picker = true;
    void browse();
  };

  const attach = () =>
    action(async () => {
      await catalog('/' + id + '/attach', 'POST', selected);
      picker = false;
      results = null;
      await load('refresh');
    });

  const retry = (file?: Attachment) =>
    action(async () => {
      try {
        const skipped = await retryFiles(id, file ? [file] : files, canUpload);
        if (skipped) toast.warning($i18n.t('Could not retry {{count}} files. Check status and ownership.', { count: skipped }));
      } finally {
        await load('refresh');
      }
    });

  const drag = (event: DragEvent) => {
    if (!event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    dragged = !busy && canUpload();
    if (!dragged) event.dataTransfer.dropEffect = 'none';
  };

  const drop = (event: DragEvent) => {
    dragged = false;
    if (!event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    if (canUpload()) void upload(event.dataTransfer);
  };

  const open = (hit: Hit) =>
    action(async () => {
      if (await pane.reveal(hit.file_id)) return;
      // Someone else may have added the file after this list was read.
      await load('refresh');
      await tick();
      if (pane && !(await pane.reveal(hit.file_id))) toast.info($i18n.t('This file is no longer in the knowledge base.'));
    });

  const remove = () =>
    action(async () => {
      await catalog('/' + id + (target ? '/files/' + encodeURIComponent(target.id) : ''), 'DELETE');
      confirm = false;
      results = null;
      if (target) await load('refresh');
      else await visit();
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

<PageTitle title={$i18n.t('Knowledge') + ' / ' + $WEBUI_NAME} />

<section class="catalog mx-auto max-w-5xl px-1 pt-2 pb-16 sm:px-3">
  {#if report}
    <div class="panel mb-3 p-3" role="status">
      <div class="flex items-center justify-between gap-2">
        <p class="font-medium">{$i18n.t('{{added}} of {{count}} files added', { added: report.added, count: report.total })}</p>
        <button class="plain" aria-label={$i18n.t('Dismiss')} on:click={() => (report = null)}
          ><XMark /></button
        >
      </div>
      <p class="muted mt-1">
        {#if report.skipped}{$i18n.t('{{count}} skipped (same name).', { count: report.skipped })}{/if}
        {report.error || ''}
        {#if report.unsent}{$i18n.t('{{count}} not sent.', { count: report.unsent })}{/if}
        {#if report.interrupted}{$i18n.t('{{count}} interrupted and may still appear in the list.', { count: report.interrupted })}{/if}
        {#if report.interrupted || report.error !== undefined}{$i18n.t('Check the list first. Retry only the files you still want.')}{/if}
      </p>
      {#if report.failed.length}
        <details class="mt-1" open={report.failed.length === 1}>
          <summary class="cursor-pointer">{$i18n.t('{{count}} failed', { count: report.failed.length })}</summary>
          <ul class="muted mt-1 max-h-40 overflow-auto text-xs">
            {#each report.failed as name}<li class="break-all">{name}</li>{/each}
          </ul>
        </details>
      {/if}
    </div>
  {/if}
  {#if loading}
    <div class="flex justify-center py-16"><Spinner /></div>
  {:else if error}
    <div role="alert" class="py-10 text-center">
      <p>{error}</p>
      <div class="mt-4 flex justify-center gap-2">
        {#if id}<button class="plain" on:click={() => visit()}>{$i18n.t('All knowledge bases')}</button>{/if}
        <button class="primary" on:click={() => load()}>{$i18n.t('Retry')}</button>
      </div>
    </div>
  {:else if !store}
    <div class="flex flex-wrap justify-between items-center gap-3 mb-5">
      <label class="field flex flex-1 items-center gap-2 min-w-40">
        <Search /><input
          class="flex-1 min-w-0 bg-transparent outline-none"
          bind:value={filter}
          placeholder={$i18n.t('Search knowledge bases')}
          aria-label={$i18n.t('Search knowledge bases')}
        />
      </label>
      <button class="primary" disabled={busy} on:click={edit}><Plus />{$i18n.t('New knowledge base')}</button>
    </div>
    {#if shown.length}
      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        {#each shown as item (item.id)}
          <button
            on:click={() => visit(item.id)}
            class="panel flex flex-col gap-3 p-4 text-start min-w-0 transition hover:bg-base-50 dark:hover:bg-base-850"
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
              {#if item.owner_kind === 'service_account'}<LockClosed />{$i18n.t('Service account')}
              {:else if item.owner_kind === 'group'}<UserGroup />{$i18n.t('Department')}
              {:else if item.shared_group_id}<UserGroup />{$i18n.t('Shared')}
              {:else}<LockClosed />{$i18n.t('Private')}{/if}
              <span aria-hidden="true">·</span>
              {$i18n.t('{{count}} files', { count: item.file_counts.total })}
              {#if item.status === 'expired'}<span class="warn">{$i18n.t('Expired')}</span>
              {:else if item.file_counts.in_progress}<span class="working">{$i18n.t('Indexing')}</span>
              {:else if item.file_counts.failed}<span class="warn"
                  >{$i18n.t('{{count}} failed', { count: item.file_counts.failed })}</span
                >{/if}
            </div>
          </button>
        {/each}
      </div>
    {:else}
      <div class="panel flex flex-col gap-2 items-center py-16 px-4 text-center">
        <Database className="size-7 mb-2" />
        <h2 class="text-base font-medium">
          {filter ? $i18n.t('No matching knowledge bases') : $i18n.t('Create your first knowledge base')}
        </h2>
        <p class="muted text-sm">
          {filter
            ? $i18n.t('Try a different name.')
            : $i18n.t('Add documents here, then choose + → {{attachments}} → {{knowledge}} in chat.', chatMenu)}
        </p>
      </div>
    {/if}
    {#if local}
      <a class="inline-block mt-5 text-xs muted hover:underline" href={base + '?local=1'}
        >{$i18n.t('Local knowledge')}</a
      >
    {/if}
  {:else}
    <button
      class="text-sm muted inline-flex items-center gap-1.5 hover:underline"
      on:click={() => visit()}><ArrowLeft />{$i18n.t('All knowledge bases')}</button
    >
    <header class="flex items-start justify-between gap-3 mt-4">
      <div class="min-w-0">
        <h1 class="text-2xl font-semibold tracking-tight break-words">{store.name || store.id}</h1>
        {#if store.description}<p class="muted text-sm mt-1 break-words">
            {store.description}
          </p>{/if}
        <div class="flex flex-wrap gap-2 items-center text-xs muted pt-2 break-all">
          {#if store.owner_kind === 'service_account'}<LockClosed />{$i18n.t('Service account')}
          {:else if store.owner_kind === 'group'}<UserGroup />{$i18n.t('Department · {{id}}', { id: store.group_id })}
          {:else if store.shared_group_id}<UserGroup />{$i18n.t('Shared with {{id}}', { id: store.shared_group_id })}
          {:else}<LockClosed />{$i18n.t('Private')}{/if}
          <span>·</span>{store.indexing_profile}
          {#if !store.permissions?.write_stores}<span>· {$i18n.t('Read only')}</span>{/if}
        </div>
        <code class="block select-all text-xs muted mt-2 break-all" title={$i18n.t('Vector Store ID')}>{store.id}</code>
      </div>
      {#if store.permissions?.manage_stores}
        <div class="flex gap-1">
          {#if store.status !== 'expired'}<button
              class="plain"
              aria-label={$i18n.t('Edit knowledge base')}
              disabled={busy}
              on:click={edit}><Pencil /></button
            >{/if}
          <button
            class="plain"
            aria-label={$i18n.t('Delete knowledge base')}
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
      <div class="panel p-4 my-6">{$i18n.t('This knowledge base has expired.')}</div>
    {:else}
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <section
        class="relative mt-7 mb-7"
        on:dragover={drag}
        on:dragleave={() => (dragged = false)}
        on:drop={drop}
      >
        <FilesOverlay show={dragged} />
        <div class="flex justify-between items-center mb-3 gap-2">
          <h2 class="font-medium">
            {$i18n.t('Files')} <span class="muted text-sm ms-1">{files.length.toLocaleString($i18n.language)}</span>
            {#if indexing}<span class="working text-xs ms-2">{$i18n.t('{{count}} indexing', { count: indexing })}</span>{/if}
            {#if failed}<span class="warn text-xs ms-2">{$i18n.t('{{count}} failed', { count: failed })}</span>{/if}
            {#if failed > 1 && store.permissions?.write_stores && files.filter(canRetry).length > 1}
              <button type="button" class="ms-2 text-xs underline" disabled={busy}
                on:click={() => retry()}>{$i18n.t('Retry eligible files')}</button>
            {/if}
          </h2>
          {#if store.permissions?.write_stores}
            <input
              class="hidden"
              bind:this={input}
              type="file"
              multiple
              on:change={() => upload()}
            />
            <Dropdown closeOnSelect align="end" ariaLabel={$i18n.t('Upload')}>
              <button class="primary" disabled={busy}><ArrowUpTray />{$i18n.t('Upload')}</button>
              <div slot="content">
                <DropdownMenu className="min-w-44">
                  <button type="button" on:click={() => choose()}
                    ><ArrowUpCircle strokeWidth="2" />{$i18n.t('Upload files')}</button
                  >
                  <button type="button" on:click={() => choose(true)}
                    ><FolderOpen strokeWidth="2" />{$i18n.t('Upload directory')}</button
                  >
                  <button type="button" on:click={pick}><DocumentPage />{$i18n.t('Add from Files')}</button>
                </DropdownMenu>
              </div>
            </Dropdown>
          {/if}
        </div>
        {#if (store.group_id || store.shared_group_id) && store.permissions?.write_stores}
          <p class="text-sm muted mb-3">
            {$i18n.t('Members of this team and its subteams can download the original files, even while indexing is in progress.')}
          </p>
        {/if}
        <StoreFiles
          bind:this={pane}
          bind:opened
          {store}
          {files}
          {progress}
          {busy}
          onRetry={retry}
          onRemove={(file) => {
            target = file;
            confirm = true;
          }}
        />
        <p aria-live="polite" class="text-xs mt-2 muted">
          {#if indexing}{$i18n.t('Indexing documents. This list updates automatically.')}
          {:else if store.file_counts.completed}{$i18n.t('In chat, use + → {{attachments}} → {{knowledge}} to ask about these files.', chatMenu)}{/if}
        </p>
      </section>
      <section>
        <h2 class="font-medium mb-3">{$i18n.t('Test retrieval')}</h2>
        <form class="flex gap-2" on:submit|preventDefault={search}>
          <input
            class="field flex-1 min-w-0"
            aria-label={$i18n.t('Search documents')}
            bind:value={question}
            maxlength="8192"
            placeholder={$i18n.t('Ask a question to see the matching passages')}
          />
          <button
            class="primary"
            disabled={busy || !question.trim() || !store.file_counts.completed}
            ><Search />{$i18n.t('Search')}</button
          >
        </form>
        {#if results}
          <div class="mt-3 space-y-3" aria-live="polite">
            {#each results as hit}
              <article class="panel p-4">
                <div class="flex items-center gap-2 text-sm font-medium">
                  <button
                    type="button"
                    class="flex min-w-0 flex-1 items-center gap-2 text-start hover:underline"
                    title={$i18n.t('Open in the viewer')}
                    disabled={busy}
                    on:click={() => open(hit)}
                    ><DocumentPage /><span class="truncate">{hit.filename}</span></button
                  >
                  <span class="text-xs muted">{$i18n.t('Score {{score}}', { score: hit.score.toLocaleString($i18n.language, { minimumFractionDigits: 3, maximumFractionDigits: 3 }) })}</span>
                </div>
                {#each hit.content as part}
                  <p class="text-sm mt-3 whitespace-pre-wrap break-words max-h-64 overflow-auto">
                    {part.text}
                  </p>
                {/each}
              </article>
            {:else}
              <p class="text-sm muted">{$i18n.t('No matching passages.')}</p>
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
  ariaLabel={editing ? $i18n.t('Edit knowledge base') : $i18n.t('New knowledge base')}
>
  <form class="catalog p-5 space-y-4" on:submit|preventDefault={save}>
    <h2 class="font-semibold text-lg">{editing ? $i18n.t('Edit knowledge base') : $i18n.t('New knowledge base')}</h2>
    <label class="block"
      >{$i18n.t('Name')}
      <input
        class="field mt-1 w-full"
        required
        maxlength="512"
        bind:value={name}
        placeholder={$i18n.t('Engineering handbook')}
      />
    </label>
    <label class="block"
      >{$i18n.t('Description')}
      <textarea
        class="field mt-1 w-full"
        maxlength="4096"
        rows="2"
        bind:value={description}
        placeholder={$i18n.t('What belongs here?')}
      ></textarea>
    </label>
    {#if !editing && options?.group_ids.length}
      <label class="block"
        >{$i18n.t('Owner')}
        <select class="field mt-1 w-full" bind:value={group}>
          <option value="">{$i18n.t('Personal')}</option>
          {#each options.group_ids as value}<option {value}>{$i18n.t('Department · {{id}}', { id: value })}</option>{/each}
        </select>
      </label>
    {/if}
    {#if !group && options}
      <label class="block"
        >{$i18n.t('Access')}
        <select class="field mt-1 w-full" bind:value={sharedGroup}>
          <option value="">{$i18n.t('Private')}</option>
          {#if originalShare && !options.share_group_ids.includes(originalShare)}
            <option value={originalShare} disabled>{$i18n.t('Current team · {{id}}', { id: originalShare })}</option>
          {/if}
          {#each options.share_group_ids as value}
            <option {value}>{$i18n.t('Team · {{id}} (read only)', { id: value })}</option>
          {/each}
        </select>
      </label>
      <p class="text-xs muted">
        {#if sharedGroup}
          {$i18n.t('The team and its subteams can search and download all original files, including existing uploads. Verify the Keycloak group ID.')}
        {:else}
          {$i18n.t('The owner, system administrators and designated admin services can access this knowledge base. Managers can still read their employees’ original uploads in Files.')}
        {/if}
      </p>
    {:else if group && !editing}
      <p class="text-xs muted">
        {$i18n.t('The department owns this knowledge base. Members and subteams can download the original files. Verify the Keycloak group ID.')}
      </p>
    {/if}
    {#if !editing && options}
      <label class="block"
        >{$i18n.t('Indexing profile')}
        <select class="field mt-1 w-full" bind:value={profile}>
          {#each options.profiles as choice}<option value={choice}>{choice}</option>{/each}
        </select>
      </label>
      <p class="text-xs muted">{$i18n.t('Owner and indexing profile are fixed at creation.')}</p>
    {/if}
    <div class="flex justify-end gap-2 pt-2">
      <button class="plain" type="button" disabled={busy} on:click={() => (modal = false)}
        >{$i18n.t('Cancel')}</button
      >
      <button class="primary" type="submit" disabled={busy || !name.trim()}
        >{editing ? $i18n.t('Save') : $i18n.t('Create')}</button
      >
    </div>
  </form>
</Modal>

<Modal bind:show={picker} size="md" ariaLabel={$i18n.t('Add from Files')}>
  <div class="catalog p-5 space-y-4">
    <h2 class="font-semibold text-lg">{$i18n.t('Add from Files')}</h2>
    <p class="muted">
      {$i18n.t('Choose files you uploaded in chat or knowledge.')}
      {#if store?.group_id || store?.shared_group_id}
        {$i18n.t('Team members will be able to download the originals.')}
      {/if}
    </p>
    <form class="flex gap-2" on:submit|preventDefault={() => browse()}>
      <input class="field flex-1 min-w-0" placeholder={$i18n.t('Search filenames')} maxlength="512" bind:value={query} />
      <button class="plain" disabled={busy}>{$i18n.t('Search')}</button>
    </form>
    <div class="max-h-[45vh] overflow-y-auto" aria-busy={busy}>
      {#each originals as file (file.id)}
        {@const added = attached.has(file.id)}
        <label class="flex items-center gap-3 py-2" class:opacity-50={added}>
          <input type="checkbox" value={file.id} bind:group={selected}
            disabled={busy || added || (selected.length >= 500 && !selected.includes(file.id))} />
          <span class="min-w-0">
            <span class="block break-words">{file.filename}</span>
            <span class="text-xs muted">
              {#if added}{$i18n.t('Already added')} · {/if}
              {new Date(file.created_at * 1000).toLocaleString($i18n.language)} ·
              {$i18n.t('{{bytes}} bytes', { count: file.bytes, bytes: file.bytes.toLocaleString($i18n.language) })}
            </span>
          </span>
        </label>
      {:else}
        <p class="muted py-3">{busy ? $i18n.t('Loading…') : $i18n.t('No matching files')}</p>
      {/each}
      {#if next}<button class="plain" disabled={busy} on:click={() => browse(next)}>{$i18n.t('Show more')}</button>{/if}
    </div>
    <div class="flex justify-end gap-2">
      <button class="plain" disabled={busy} on:click={() => (picker = false)}>{$i18n.t('Cancel')}</button>
      <button class="primary" disabled={busy || !selected.length} on:click={attach}>
        {selected.length ? $i18n.t('Add {{count}} files', { count: selected.length }) : $i18n.t('Add Files')}
      </button>
    </div>
  </div>
</Modal>

<Modal bind:show={confirm} size="sm" ariaLabel={$i18n.t('Confirm removal')}>
  <div class="catalog p-5 space-y-4">
    <h2 class="font-semibold text-lg break-words">
      {target
        ? $i18n.t('Remove {{filename}}?', { filename: target.filename })
        : $i18n.t('Delete {{name}}?', { name: store?.name || $i18n.t('Knowledge Base') })}
    </h2>
    <p>
      {target
        ? $i18n.t('This removes the file from this knowledge base.')
        : $i18n.t('This deletes the knowledge base and removes all indexed passages.')}
      {$i18n.t('Original uploads stay in Files.')}
    </p>
    <div class="flex justify-end gap-2">
      <button class="plain" disabled={busy} on:click={() => (confirm = false)}>{$i18n.t('Cancel')}</button>
      <button class="primary destructive" disabled={busy} on:click={remove}
        >{target ? $i18n.t('Remove') : $i18n.t('Delete')}</button
      >
    </div>
  </div>
</Modal>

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
  .working {
    color: #946207;
  }
  .warn {
    color: #b9332b;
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
