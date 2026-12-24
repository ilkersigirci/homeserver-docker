import { derived } from "svelte/store";
import { config } from "$lib/stores";
import { safeImageUrl } from "$lib/utils/safeImageUrl";

export const siteIconUrl = derived(config, ($config) => {
  // /api/config omits offline_mode for signed-out viewers of shared chats.
  const allowExternal = $config?.features?.offline_mode === false;
  return (site: string) =>
    safeImageUrl(
      `https://www.google.com/s2/favicons?sz=32&domain=${site}`,
      allowExternal,
    );
});
