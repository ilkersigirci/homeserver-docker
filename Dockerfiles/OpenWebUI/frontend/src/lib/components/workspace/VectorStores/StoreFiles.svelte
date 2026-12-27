<script lang="ts">
  import type { i18n as i18nType } from 'i18next';
  import type { Writable } from 'svelte/store';
  import { getContext, tick } from 'svelte';
  import { mobile } from '$lib/stores';
  import {
    canRetry,
    fileSource,
    matcher,
    viewFiles,
    type Attachment,
    type FileView,
    type Store,
    type Transfer,
    type UploadProgress
  } from '$lib/apis/vector_stores';
  import Drawer from '$lib/components/common/Drawer.svelte';
  import Dropdown from '$lib/components/common/Dropdown.svelte';
  import DropdownMenu from '$lib/components/common/DropdownMenu.svelte';
  import Pagination from '$lib/components/common/Pagination.svelte';
  import ResizableSidePanel from '$lib/components/common/ResizableSidePanel.svelte';
  import AdjustmentsHorizontal from '$lib/components/icons/AdjustmentsHorizontal.svelte';
  import DocumentPage from '$lib/components/icons/DocumentPage.svelte';
  import Search from '$lib/components/icons/Search.svelte';
  import Trash from '$lib/components/icons/Trash.svelte';
  import XMark from '$lib/components/icons/XMark.svelte';
  import EntryRow from '$lib/components/workspace/Knowledge/KnowledgeBase/EntryRow.svelte';
  import FileViewer from '$lib/components/workspace/Knowledge/KnowledgeBase/FileViewer.svelte';

  const i18n = getContext<Writable<i18nType>>('i18n');

  export let store: Pick<Store, 'id' | 'permissions'>;
  export let files: Attachment[];
  export let progress: UploadProgress | null = null;
  export let busy: boolean;
  export let onRetry: (file: Attachment) => void;
  export let onRemove: (file: Attachment) => void;
  export let opened = '';

  $: labels = {
    in_progress: $i18n.t('Indexing'),
    completed: $i18n.t('Ready'),
    failed: $i18n.t('Failed'),
    cancelled: $i18n.t('Cancelled')
  };
  $: statuses = [['', $i18n.t('All files')], ...Object.entries(labels)] as [FileView['status'], string][];
  $: sorts = [
    ['name', $i18n.t('Name')],
    ['created', $i18n.t('Created')]
  ] as const;
  const note = 'shrink-0 pe-1 text-[0.6875rem] text-base-500';
  const act =
    'me-1 flex size-6 shrink-0 items-center justify-center text-base-500 disabled:opacity-50';
  let view: FileView = { query: '', status: '', sort: 'name', descending: false };
  let frame: HTMLElement;
  let list: HTMLElement;
  let page = 1;
  const perPage = 100;
  const close = () => (opened = '');
  // On a narrow layout the workspace opens its own drawer. Opening a
  // second drawer in that same update would hide the preview behind it.
  $: if ($mobile) close();

  const place = (path: string) => {
    const slash = path.lastIndexOf('/');
    return { filename: path.slice(slash + 1), directory_path: slash < 0 ? '' : path.slice(0, slash) };
  };
  const entry = (file: Attachment) => ({
    ...file,
    ...place(file.filename),
    status: file.status === 'in_progress' ? 'processing' : file.status
  });
  // EntryRow opens only a row with an id, and shows its spinner for an upload.
  const row = (path: string, sending: boolean) => ({
    itemId: path,
    ...place(path),
    status: sending ? 'uploading' : ''
  });
  $: percent = new Intl.NumberFormat($i18n.language, { style: 'percent' });
  $: shown = viewFiles(files, view, $i18n.language);
  $: matches = matcher(view.query, $i18n.language);
  $: transfers = progress?.left ?? [];
  $: shownTransfers = view.query.trim() ? transfers.filter(({ path }) => matches(path)) : transfers;
  // Keep the queue searchable without mounting a component for every waiting file.
  $: count = shownTransfers.length + shown.length;
  $: if (view) page = 1;
  $: if (page > 1 && (page - 1) * perPage >= count) page = Math.max(1, Math.ceil(count / perPage));
  $: start = (page - 1) * perPage;
  $: fileStart = start - shownTransfers.length;
  $: if (page) list?.scrollTo({ top: 0 });
  // Once every byte is out the file may already be stored.
  const cancellable = ({ cancelled, percent }: Transfer) => !cancelled && percent !== 100;
  const fromTop = (_node: HTMLElement) => {
    page = 1;
    list?.scrollTo({ top: 0 });
  };
  // Polling can replace every row or remove the selected attachment.
  $: selected = files.find((file) => file.id === opened);
  $: if (opened && !selected) close();

  export const reveal = async (id: string) => {
    if (!files.some((file) => file.id === id)) return false;
    if (!shown.some((file) => file.id === id)) {
      view = { ...view, query: '', status: '' };
      await tick();
    }
    const index = shownTransfers.length + shown.findIndex((file) => file.id === id);
    page = Math.floor(index / perPage) + 1;
    opened = id;
    await tick();
    frame?.scrollIntoView({ block: 'nearest' });
    const row = list?.querySelector<HTMLElement>('[aria-current="true"]');
    if ($mobile) row?.scrollIntoView({ block: 'nearest' });
    else row?.focus();
    return true;
  };

  const navigate = (event: KeyboardEvent) => {
    const { key } = event;
    if (key !== 'ArrowDown' && key !== 'ArrowUp' && key !== 'Home' && key !== 'End') return;
    const entries = [...list.querySelectorAll<HTMLElement>('button[data-knowledge-entry]')];
    const index = entries.indexOf(event.target as HTMLElement);
    if (index < 0) return;
    event.preventDefault();
    const last = entries.length - 1;
    const next = { ArrowDown: index + 1, ArrowUp: index - 1, Home: 0, End: last }[key];
    entries[Math.max(0, Math.min(last, next))].focus();
  };
</script>

{#if files.length || progress}
  <div
    bind:this={frame}
    class="flex overflow-hidden rounded-2xl border border-base-100/80 bg-base-50/60 dark:border-base-0/[0.04] dark:bg-base-0/[0.03] {$mobile
      ? 'max-h-[70dvh]'
      : 'h-[70dvh] min-h-96'}"
  >
    {#if $mobile}
      {@render browser()}
    {:else}
      <ResizableSidePanel
        open
        side="left"
        width={280}
        minWidth={220}
        maxWidth={480}
        minSiblingWidth={320}
        className="flex min-h-0"
        resizerId="vector-store-files-resizer"
      >
        {@render browser()}
      </ResizableSidePanel>
      {@render viewer()}
    {/if}
  </div>
  {#if $mobile}
    <Drawer show={!!selected} className="h-full" ariaLabel={$i18n.t('File preview')} onRequestClose={close}>
      <div class="h-full">{@render viewer()}</div>
    </Drawer>
  {/if}
{:else}
  <div class="flex flex-col items-center gap-2 p-8 text-base-400 text-sm">
    <DocumentPage className="size-6" />{$i18n.t('No files yet')}
  </div>
{/if}

{#snippet browser()}
  <div class="flex min-h-0 w-full flex-col">
    <div class="flex shrink-0 items-center p-1.5">
      <Search className="mx-1 size-3.5 shrink-0 text-base-400" /><input
        type="search"
        aria-label={$i18n.t('Search Files')}
        placeholder={$i18n.t('Search Files')}
        bind:value={view.query}
        class="h-7 min-w-0 flex-1 rounded-lg bg-transparent px-1 text-xs"
      />
      <Dropdown align="end" ariaLabel={$i18n.t('Filter and sort')}
        ><button
          type="button"
          aria-label={$i18n.t('Filter and sort')}
          class="flex h-7 w-6 shrink-0 items-center justify-center px-1 text-base-500"
          ><AdjustmentsHorizontal className="size-3.5" /></button
        >
        <div slot="content">
          <DropdownMenu className="min-w-44">
            {#each statuses as [value, label]}<button
                type="button"
                role="menuitemradio"
                aria-checked={view.status === value}
                on:click={() => (view.status = value)}
                >{view.status === value ? '✓ ' : ''}{label}</button
              >{/each}
            <hr class="border-base-100 dark:border-base-800" />
            {#each sorts as [value, label]}<button
                type="button"
                role="menuitemradio"
                aria-checked={view.sort === value}
                on:click={() => (view.sort = value)}
                >{view.sort === value ? '✓ ' : ''}{label}</button
              >{/each}
            <button type="button" on:click={() => (view.descending = !view.descending)}
              >{view.descending ? $i18n.t('Descending') : $i18n.t('Ascending')}</button
            >
          </DropdownMenu>
        </div></Dropdown
      >
    </div>
    {#if progress}
      <div class="flex shrink-0 items-center gap-2 px-3.5 pb-1.5 text-xs text-base-500" use:fromTop>
        {#if transfers.length}
          <span class="min-w-0 flex-1 truncate">{$i18n.t('Uploading · {{count}} left', { count: transfers.length })}</span>
          <button
            type="button"
            class="shrink-0 hover:underline disabled:opacity-50"
            disabled={!transfers.some(cancellable)}
            on:click={() => progress?.cancel()}>{$i18n.t('Cancel all')}</button
          >
        {:else}
          {$i18n.t('Refreshing…')}
        {/if}
      </div>
    {/if}
    <!-- Limit repainting in long lists. A focused row needs room for its outline. -->
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div
      bind:this={list}
      class="min-h-0 flex-1 overflow-auto p-1.5 [&>[data-knowledge-row]:not(:focus-within)]:contain-paint"
      on:keydown={navigate}
    >
      {#each shownTransfers.slice(start, start + perPage) as transfer (transfer.path)}
        <!-- Passing the transfer itself to row() would rebuild every item on each progress event. -->
        {@const path = transfer.path}
        {@const started = transfer.percent !== undefined}
        <EntryRow item={row(path, started)} search>
          <svelte:fragment slot="actions">
            {#if !started}
              <span class={note}>{$i18n.t('Waiting')}</span>
            {:else if transfer.percent === 100}
              <span class={note}>{$i18n.t('Storing…')}</span>
            {:else}
              <span
                class="{note} tabular-nums"
                role="progressbar"
                aria-label={path}
                aria-valuenow={transfer.percent}>{percent.format(transfer.percent / 100)}</span
              >
            {/if}
            <button
              type="button"
              class={act}
              aria-label={$i18n.t('Cancel upload of {{filename}}', { filename: path })}
              disabled={!cancellable(transfer)}
              on:click={() => progress?.cancel(transfer)}><XMark className="size-3.5" /></button
            >
          </svelte:fragment>
        </EntryRow>
      {/each}
      {#if files.length && fileStart + perPage > 0}
        <!-- No <p> beside the rows. Upstream's `:checked ~ p` can trigger a full restyle on each removal. -->
        <div class="mb-1 px-2 py-1 text-xs text-base-400" aria-live="polite" aria-atomic="true">
          {view.query.trim() || view.status
            ? $i18n.t('{{shown}} of {{count}} files', { shown: shown.length, count: files.length })
            : $i18n.t('All files')}
        </div>
        {#each shown.slice(Math.max(0, fileStart), fileStart + perPage) as file (file.id)}
          <EntryRow
            item={entry(file)}
            search
            active={opened === file.id}
            onOpen={() => (opened = file.id)}
          >
            <svelte:fragment slot="actions">
              {#if file.status !== 'completed'}
                <span class={note} class:text-red-500={file.status === 'failed'}
                  >{labels[file.status]}</span
                >
              {/if}
              {#if store.permissions?.write_stores}
                {#if canRetry(file)}
                  <button type="button" class="me-2 text-xs underline" disabled={busy}
                    aria-label={$i18n.t('Retry indexing {{filename}}', { filename: file.filename })}
                    on:click={() => onRetry(file)}>{$i18n.t('Retry')}</button>
                {/if}
                <button
                  type="button"
                  class={act}
                  aria-label={$i18n.t('Remove {{filename}}', { filename: file.filename })}
                  disabled={busy}
                  on:click={() => onRemove(file)}><Trash className="size-3.5" /></button
                >
              {/if}
            </svelte:fragment>
          </EntryRow>
          {#if file.last_error}
            {@const message = file.last_error.message}
            <div class="ms-6 break-words text-xs" class:text-red-500={file.status === 'failed'}>
              {$i18n.exists(message) ? $i18n.t(message) : message}
            </div>
          {/if}
        {:else}
          <div class="px-2 py-1 text-xs text-base-400">{$i18n.t('No matching files')}</div>
        {/each}
      {/if}
    </div>
    {#if count > perPage}
      <Pagination bind:page {count} {perPage} />
    {/if}
  </div>
{/snippet}

{#snippet viewer()}
  {#if selected}
    {#key selected.id}
      {@const file = entry(selected)}
      <FileViewer
        {file}
        source={fileSource(store.id, file)}
        mobile={$mobile}
        onClose={close}
      />
    {/key}
  {:else}
    <div
      class="flex min-w-0 flex-1 items-center justify-center bg-base-0 text-xs text-base-400 dark:bg-base-900"
    >
      {$i18n.t('Select a file to preview')}
    </div>
  {/if}
{/snippet}
