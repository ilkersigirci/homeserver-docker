<script lang="ts">
  import type { i18n as i18nType } from 'i18next';
  import type { Writable } from 'svelte/store';
  import { getContext } from 'svelte';
  import { toast } from 'svelte-sonner';
  import { catalog, teamPath, type Options, type Store } from '$lib/apis/vector_stores';
  import Modal from '$lib/components/common/Modal.svelte';

  const i18n = getContext<Writable<i18nType>>('i18n');
  const field = 'mt-1 w-full rounded-xl py-2 px-3 bg-transparent border border-base-200 dark:border-base-700';

  export let busy: boolean;
  export let action: (operation: () => Promise<void>) => Promise<void>;
  export let onSaved: (id: string) => Promise<void> | void;

  let modal = false;
  let store: Store | null = null;
  let name = '';
  let description = '';
  let group = '';
  let originalShare = '';
  let sharedGroup = '';
  let profile = '';
  let options: Options | undefined;
  $: title = store ? $i18n.t('Edit knowledge base') : $i18n.t('New knowledge base');

  export const open = (item: Store | null) =>
    action(async () => {
      store = item;
      name = store?.name || '';
      description = store?.description || '';
      group = store?.group_id || '';
      originalShare = store?.shared_group_id || '';
      sharedGroup = originalShare;
      try {
        options = !store || store.owner_kind === 'user' ? await catalog<Options>('/options') : undefined;
      } catch (e) {
        if (!store) throw e;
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
      const data = store
        ? fields
        : { ...fields, indexing_profile: profile, group_id: group || null };
      const saved = await catalog<Store>(store ? '/' + store.id : '', 'POST', data);
      modal = false;
      await onSaved(saved.id);
    });
</script>

<Modal
  bind:show={modal}
  size="sm"
  ariaLabel={title}
>
  <form class="p-5 space-y-4 text-sm" on:submit|preventDefault={save}>
    <h2 class="font-semibold text-lg">{title}</h2>
    <label class="block"
      >{$i18n.t('Name')}
      <input
        class={field}
        required
        maxlength="512"
        bind:value={name}
        placeholder={$i18n.t('Engineering handbook')}
      />
    </label>
    <label class="block"
      >{$i18n.t('Description')}
      <textarea
        class={field}
        maxlength="4096"
        rows="2"
        bind:value={description}
        placeholder={$i18n.t('What belongs here?')}
      ></textarea>
    </label>
    {#if !store && options?.group_ids.length}
      <label class="block"
        >{$i18n.t('Owner')}
        <select class={field} bind:value={group}>
          <option value="">{$i18n.t('Personal')}</option>
          {#each options.group_ids as value}
            {@const team = teamPath(options.group_names?.[value])}
            <option {value} disabled={!team}>
              {team ? $i18n.t('Department · {{team}}', { team }) : $i18n.t('Team name unavailable')}
            </option>
          {/each}
        </select>
      </label>
    {/if}
    {#if !group && options}
      <label class="block"
        >{$i18n.t('Access')}
        <select class={field} bind:value={sharedGroup}>
          <option value="">{$i18n.t('Private')}</option>
          {#if originalShare && !options.share_group_ids.includes(originalShare)}
            <option value={originalShare} disabled>{teamPath(store?.group_name) || $i18n.t('Current team')}</option>
          {/if}
          {#each options.share_group_ids as value}
            {@const team = teamPath(options.group_names?.[value])}
            <option {value} disabled={!team}>
              {#if team}{$i18n.t('{{team}} (read only)', { team })}
              {:else if value === originalShare}{$i18n.t('Current team')}
              {:else}{$i18n.t('Team name unavailable')}{/if}
            </option>
          {/each}
        </select>
      </label>
      <p class="text-xs text-base-500 dark:text-base-400">
        {#if sharedGroup}
          {$i18n.t('The team and its subteams can search and download all original files, including existing uploads.')}
        {:else}
          {$i18n.t('The owner, system administrators and designated admin services can access this knowledge base. Managers can still read their employees’ original uploads in Files.')}
        {/if}
      </p>
    {:else if group && !store}
      <p class="text-xs text-base-500 dark:text-base-400">
        {$i18n.t('The department owns this knowledge base. Members and subteams can download the original files.')}
      </p>
    {/if}
    {#if !store && options}
      <label class="block"
        >{$i18n.t('Indexing profile')}
        <select class={field} bind:value={profile}>
          {#each options.profiles as choice}<option value={choice}>{choice}</option>{/each}
        </select>
      </label>
      <p class="text-xs text-base-500 dark:text-base-400">{$i18n.t('Owner and indexing profile are fixed at creation.')}</p>
    {/if}
    <div class="flex justify-end gap-2 pt-2">
      <button class="rounded-xl px-3.5 py-2 border border-base-200 dark:border-base-700 hover:bg-base-100 dark:hover:bg-base-800 disabled:opacity-50" type="button" disabled={busy} on:click={() => (modal = false)}
        >{$i18n.t('Cancel')}</button
      >
      <button class="rounded-xl px-3.5 py-2 bg-base-950 text-white dark:bg-white dark:text-base-950 hover:opacity-90 disabled:opacity-50" type="submit" disabled={busy || !name.trim()}
        >{store ? $i18n.t('Save') : $i18n.t('Create')}</button
      >
    </div>
  </form>
</Modal>
