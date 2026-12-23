import { get } from "svelte/store";
import { toast } from "svelte-sonner";
import { WEBUI_API_BASE_URL } from "$lib/constants";
import { config } from "$lib/stores";
import { getAccessToken } from "$lib/stores/session";
import { searchKnowledgeBases } from "$lib/apis/knowledge";

export type Store = {
  id: string;
  name: string;
  description?: string;
  indexing_profile: string;
  owner_kind: "user" | "service_account" | "group";
  group_id?: string | null;
  shared_group_id?: string | null;
  status: "completed" | "in_progress" | "expired";
  file_counts: {
    total: number;
    completed: number;
    failed: number;
    in_progress: number;
  };
  permissions?: { manage_stores: boolean; write_stores: boolean };
};
export type Attachment = {
  id: string;
  filename: string;
  status: "completed" | "in_progress" | "failed" | "cancelled";
  last_error?: { message: string };
  usage_bytes: number;
};
export type Hit = {
  file_id: string;
  filename: string;
  content: { text: string }[];
  score: number;
};
export type Options = {
  profiles: string[];
  default: string;
  group_ids: string[];
  share_group_ids: string[];
};

export class CatalogError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

export async function catalog<T>(
  path = "",
  method = "GET",
  body?: FormData | object,
  signal?: AbortSignal,
): Promise<T> {
  const token = getAccessToken();
  const multipart = body instanceof FormData;
  const response = await fetch(WEBUI_API_BASE_URL + "/vector_stores" + path, {
    method,
    signal,
    cache: "no-store",
    headers: {
      ...(token && { authorization: `Bearer ${token}` }),
      ...(body && !multipart ? { "Content-Type": "application/json" } : {}),
    },
    body: multipart ? body : body ? JSON.stringify(body) : undefined,
  });
  if (!response.ok) {
    const reason = await response.json().catch(() => null);
    throw new CatalogError(
      response.status,
      typeof reason?.detail === "string"
        ? reason.detail
        : "Knowledge service unavailable.",
    );
  }
  return response.json();
}

type Page<T> = { data: T[]; has_more: boolean; last_id: string | null };

export async function allItems<T>(path = "", signal?: AbortSignal) {
  const items: T[] = [];
  let cursor = "";
  do {
    const page = await catalog<Page<T>>(
      path + (cursor ? "?after=" + encodeURIComponent(cursor) : ""),
      "GET",
      undefined,
      signal,
    );
    items.push(...page.data);
    if (!page.has_more) break;
    if (!page.last_id || page.last_id === cursor)
      throw new Error("Incomplete knowledge catalog.");
    cursor = page.last_id;
  } while (cursor);
  return items;
}

// Keep local Knowledge available. These remote choices carry only a store
// reference. The backend checks access at retrieval time on every turn.
export const searchChatKnowledge: typeof searchKnowledgeBases = async (
  ...args
) => {
  if (!get(config)?.features?.enable_openai_vector_stores)
    return searchKnowledgeBases(...args);
  const [, query, , page, , , , signal] = args;
  const [local, stores] = await Promise.all([
    searchKnowledgeBases(...args),
    !page || page === 1
      ? allItems<Store>("", signal).catch((error) => {
          if (signal?.aborted) throw error;
          toast.warning("Gateway knowledge is unavailable.", {
            id: "knowledge-catalog",
          });
          return [];
        })
      : Promise.resolve([]),
  ]);
  const term = (query || "").toLocaleLowerCase();
  const remote = stores
    .filter(
      (s) =>
        s.status !== "expired" &&
        (s.name || s.id).toLocaleLowerCase().includes(term),
    )
    .map((s) => ({
      id: s.id,
      name: s.name || s.id,
      description: s.description,
      vector_store: true,
    }));
  return {
    items: [...remote, ...(local?.items || [])],
    total: remote.length + (local?.total || 0),
  };
};
