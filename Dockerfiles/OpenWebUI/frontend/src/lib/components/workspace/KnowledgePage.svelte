<script lang="ts">
  import { config, user } from '$lib/stores';
  import { getPageContext } from '$lib/utils/page';
  import Knowledge from '$lib/components/workspace/Knowledge.svelte';
  import VectorStores from '$lib/components/workspace/VectorStores.svelte';

  const { url } = getPageContext();
  $: id = $url.searchParams.get('store') || '';
  $: local = $user?.role === 'admin' || $user?.permissions?.workspace?.knowledge;
</script>

{#if $config?.features?.enable_openai_vector_stores && !(local && $url.searchParams.has('local'))}
  {#key id}
    <VectorStores {id} />
  {/key}
{:else if local}
  <Knowledge />
{/if}
