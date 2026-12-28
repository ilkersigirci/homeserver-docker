import { get } from "svelte/store";
import i18next from "i18next";
import { toast } from "svelte-sonner";
import { WEBUI_API_BASE_URL } from "$lib/constants";
import { config } from "$lib/stores";
import { getAccessToken } from "$lib/stores/session";
import { parseCsv } from "$lib/utils";
import type { DroppedEntry } from "$lib/utils/drop";
import { FileContentError as CatalogError } from "$lib/apis/files";
import {
  searchKnowledgeBases,
  searchKnowledgeFiles,
} from "$lib/apis/knowledge";

export type Store = {
  id: string;
  name: string;
  description?: string;
  indexing_profile: string;
  owner_kind: "user" | "service_account" | "group";
  access: "owner" | "shared" | "department" | "admin";
  group_name?: string;
  group_id?: string | null;
  shared_group_id?: string | null;
  status: "completed" | "in_progress" | "expired";
  retrying_count?: number;
  file_counts: {
    total: number;
    completed: number;
    failed: number;
    in_progress: number;
  };
  permissions?: { manage_stores: boolean; write_stores: boolean };
};
export type Attachment = {
  delete_on_detach?: boolean;
  id: string;
  filename: string;
  status: "completed" | "in_progress" | "failed" | "cancelled";
  last_error?: { message: string; retryable?: boolean };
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
  group_names?: Record<string, string>;
};
export type FileView = {
  query: string;
  status: Attachment["status"] | "";
  sort: "created" | "name";
  descending: boolean;
};
type Upload = Required<DroppedEntry>;
export type Transfer = {
  path: string;
  // Unset while the file waits, 100 once every byte is out.
  percent?: number;
  cancelled: boolean;
};
export type UploadProgress = {
  left: Transfer[];
  cancel: (one?: Transfer) => void;
};
export type UploadReport = {
  total: number;
  added: number;
  skipped: number;
  failed: string[];
  unsent: number;
  // Stopped while being sent. One may still be stored.
  interrupted: number;
  error?: string;
};

export { CatalogError };

const unavailable = () => i18next.t("Knowledge service unavailable.");
const reason = (detail: unknown) => {
  if (typeof detail !== "string") return unavailable();
  return i18next.exists(detail) ? i18next.t(detail) : detail;
};
const BASE = WEBUI_API_BASE_URL + "/vector_stores";

async function request(path: string, options: RequestInit) {
  const token = getAccessToken();
  const headers = new Headers(options.headers);
  if (token) headers.set("authorization", `Bearer ${token}`);
  const response = await fetch(BASE + path, {
    ...options,
    headers,
    cache: "no-store",
  });
  if (!response.ok) {
    const error = await response.json().catch(() => null);
    throw new CatalogError(reason(error?.detail), response.status);
  }
  return response;
}

export async function catalog<T>(
  path = "",
  method = "GET",
  body?: object,
  signal?: AbortSignal,
): Promise<T> {
  const response = await request(path, {
    method,
    signal,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  return response.json();
}

// fetch does not report how much of an upload has been sent, so an upload uses
// XMLHttpRequest. halted() interrupts it only at a progress report that still
// shows bytes outstanding: once they are all sent the file may already be
// stored, and only a report says how far the upload really is.
const HALTED = Symbol();

function send(
  path: string,
  body: FormData,
  progress: (loaded: number, total: number) => void,
  halted: () => boolean,
) {
  return new Promise<void>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", BASE + path);
    xhr.responseType = "json";
    const token = getAccessToken();
    if (token) xhr.setRequestHeader("authorization", `Bearer ${token}`);
    xhr.upload.onprogress = ({ loaded, total }) => {
      if (loaded < total && halted()) xhr.abort();
      else progress(loaded, total);
    };
    xhr.onabort = () => reject(HALTED);
    xhr.onerror = () => reject(new Error(unavailable()));
    xhr.onload = () => {
      const answer = xhr.response;
      if (xhr.status >= 200 && xhr.status < 300)
        // A sign-in page, for example, is not the service's answer.
        return typeof answer?.id === "string"
          ? resolve()
          : reject(new Error(unavailable()));
      reject(new CatalogError(reason(answer?.detail), xhr.status));
    };
    xhr.send(body);
  });
}

// Upstream's table renders every cell, numbers each row and pads it to the
// header's width. A large one freezes the tab, so it is shown as text.
const TABLE_CELLS = 20_000;
// Keep parsers and the editor bounded even on a very long single line.
const TEXT_BYTES = 1024 * 1024;

export function textPreviewName(shown: string, text: string) {
  const ext = shown.split(".").pop()?.toLowerCase();
  if (ext !== "csv" && ext !== "tsv") return shown;
  const asText = `${shown}.txt`;
  // The rows as FilePreview builds them.
  const rows = parseCsv(text, ext === "tsv" ? "\t" : ",").filter((row) =>
    row.some((cell) => cell !== ""),
  );
  const width = rows[0]?.length ?? 0;
  const cells = rows.reduce(
    (sum, row) => sum + 1 + Math.max(row.length, width),
    0,
  );
  return cells > TABLE_CELLS ? asText : shown;
}

export function fileSource(
  store: string,
  file: Pick<Attachment, "id" | "filename">,
) {
  const path = `/${encodeURIComponent(store)}/files/${encodeURIComponent(file.id)}/content`;
  const original = path + "?format=original";
  const indexed = path + "?format=text";
  const read = async (path: string, signal?: AbortSignal, range?: string) => {
    const response = await request(path, {
      signal,
      headers: range ? { Range: range } : undefined,
    });
    // A server that ignores format answers 200 with the indexed page.
    if (response.headers.get("content-type") !== "application/octet-stream")
      throw new CatalogError(i18next.t("Original unavailable."), 404);
    // A proxy can ignore Range and send an unbounded, chunked response.
    if (range && response.status !== 206) {
      await response.body?.cancel();
      throw new CatalogError(
        i18next.t("The server cannot preview part of this file."),
        502,
      );
    }
    return response.blob();
  };

  // Render only complete HTML documents in the isolated viewer.
  const name = file.filename;
  const spreadsheet = /\.xlsx?$/i.test(name);
  const office = spreadsheet || /\.(docx?|pptx?|odp|rtf)$/i.test(name);
  const pdf = office
    ? path + "?format=preview"
    : /\.pdf$/i.test(name)
      ? original
      : null;
  const source = /(^|\.)(svg|ipynb|xlsx?)$/i.test(name);
  const preview = (signal: AbortSignal, format = "excerpt") =>
    catalog<{ text: string; truncated: boolean; table: boolean }>(
      path + "?format=" + format,
      "GET",
      undefined,
      signal,
    );
  const previewName = source ? `${name}.txt` : name;
  return {
    async preparePdf(signal: AbortSignal, retry = false) {
      if (!office || !pdf) return;
      // PDF.js needs a ready URL. Probe one byte, including on cache hits.
      const until = AbortSignal.any([signal, AbortSignal.timeout(255_000)]);
      let url = retry ? pdf + "&retry=true" : pdf;
      while (true) {
        until.throwIfAborted();
        const response = await request(url, {
          signal: until,
          headers: { Range: "bytes=0-0" },
        });
        await response.body?.cancel();
        if (response.status === 206) return;
        if (response.status !== 202)
          throw new Error(i18next.t("Unable to load the document preview."));
        url = pdf;
        const seconds = Number(response.headers.get("retry-after")) || 1;
        await new Promise((resolve) => setTimeout(resolve, seconds * 1000));
      }
    },
    get pdf() {
      if (!pdf) return null;
      const token = getAccessToken();
      return {
        url: BASE + pdf,
        httpHeaders: token ? { Authorization: `Bearer ${token}` } : undefined,
      };
    },
    // The browser can stream directly with its session cookie. Native clients
    // need the bearer header that request() adds.
    get url() {
      return getAccessToken() ? null : BASE + original;
    },
    get textUrl() {
      return getAccessToken() ? null : BASE + indexed;
    },
    async blob({
      signal,
      indexedOnly = false,
    }: { signal?: AbortSignal; indexedOnly?: boolean } = {}) {
      return read(indexedOnly ? indexed : original, signal);
    },
    async previewText(signal: AbortSignal) {
      if (spreadsheet) {
        const result = await preview(signal, "spreadsheet");
        return { ...result, name: result.table ? name + ".csv" : previewName };
      }
      // The extra byte distinguishes a complete document from a prefix.
      const blob = await read(original, signal, `bytes=0-${TEXT_BYTES}`);
      const truncated = blob.size > TEXT_BYTES;
      const text = await blob.slice(0, TEXT_BYTES).text();
      return {
        text,
        truncated,
        // A prefix can end in the middle of a record or markup.
        name: truncated ? `${name}.txt` : textPreviewName(previewName, text),
      };
    },
    preview,
    spreadsheet,
    office,
    previewName,
  };
}

export const matcher = (query: string, locale?: string) => {
  const term = query.trim().toLocaleLowerCase(locale);
  return (path: string) =>
    !term || path.toLocaleLowerCase(locale).includes(term);
};

export function storeMatcher(query: string, locale: string) {
  const matches = matcher(query, locale);
  return (store: Pick<Store, "id" | "name" | "description" | "group_name">) =>
    matches(
      [store.name, store.id, store.description, store.group_name].join(" "),
    );
}

export function viewFiles(
  files: Attachment[],
  view: FileView,
  locale?: string,
) {
  const matches = matcher(view.query, locale);
  const shown = files.filter(
    (file) =>
      (!view.status || file.status === view.status) && matches(file.filename),
  );
  // The catalog already orders by creation time, newest first.
  if (view.sort === "created") return view.descending ? shown : shown.reverse();
  const byName = new Intl.Collator(locale, {
    numeric: true,
    sensitivity: "base",
  });
  shown.sort((a, b) => byName.compare(a.filename, b.filename));
  return view.descending ? shown.reverse() : shown;
}

// Upstream's directory upload leaves out the same paths.
export const uploadable = (entries: DroppedEntry[]) =>
  entries.filter(
    (entry): entry is Upload =>
      !!entry.file &&
      (!entry.path.includes("/") ||
        !entry.path.split("/").some((part) => part.startsWith("."))),
  );

// Leave room for previews and catalog refreshes during an import.
const UPLOADS = 4;

export async function uploadAll(
  store: string,
  entries: Upload[],
  existing: Iterable<string>,
  changed: (progress: UploadProgress) => void,
  halted: () => boolean,
) {
  const report: UploadReport = {
    total: entries.length,
    added: 0,
    skipped: 0,
    failed: [],
    unsent: 0,
    interrupted: 0,
  };
  // The API has no hash to compare, so a name already in the store is skipped.
  const taken = new Set(existing);
  const limit = get(config)?.file?.max_size ?? null;
  let left: (Upload & Transfer)[] = [];
  for (const { path, file } of entries) {
    if (taken.has(path)) {
      report.skipped++;
      continue;
    }
    taken.add(path);
    if (!file.size) report.failed.push(i18next.t("{{path}} (empty)", { path }));
    else if (limit && limit > 0 && file.size > limit * 1024 * 1024)
      report.failed.push(
        i18next.t("{{path}} (over {{limit}} MB)", { path, limit }),
      );
    else left.push({ path, file, cancelled: false });
  }
  report.unsent = left.length;
  const tell = () => changed({ left, cancel });
  function cancel(one?: Transfer) {
    for (const item of one ? [one] : left) item.cancelled = true;
    left = left.filter((item) => !item.cancelled || item.percent !== undefined);
    tell();
  }

  const worker = async () => {
    while (true) {
      // Only the other workers' active transfers can precede the first waiting file.
      const transfer = left.find((item) => item.percent === undefined);
      if (!transfer) return;
      if (report.error !== undefined || halted()) {
        left = left.filter((item) => item.percent !== undefined);
        tell();
        return;
      }
      report.unsent--;
      const body = new FormData();
      body.set("purpose", "assistants");
      body.set("file", transfer.file, transfer.path);
      const at = (percent: number) => {
        if (percent === transfer.percent) return;
        transfer.percent = percent;
        tell();
      };
      at(0);
      try {
        await send(
          "/" + store + "/files",
          body,
          (loaded, total) =>
            at(loaded < total ? Math.floor((loaded / total) * 100) : 100),
          () => halted() || transfer.cancelled,
        );
        report.added++;
      } catch (e) {
        if (e === HALTED) report.interrupted++;
        else {
          report.failed.push(transfer.path);
          // Only a refusal of this one file lets the rest go on. An interrupted
          // POST may have committed, and an outage would fail every file.
          if (
            !(e instanceof CatalogError) ||
            ![400, 413, 415, 422].includes(e.status)
          )
            report.error ??= e instanceof Error ? e.message : String(e);
        }
      }
      left.splice(left.indexOf(transfer), 1);
      tell();
    }
  };
  await Promise.all(Array.from({ length: UPLOADS }, worker));
  return report;
}

type Page<T> = { data: T[]; has_more: boolean; last_id: string | null };

async function* pages<T>(path: string, signal?: AbortSignal) {
  let cursor = "";
  do {
    const page = await catalog<Page<T>>(
      path + (cursor ? "?after=" + encodeURIComponent(cursor) : ""),
      "GET",
      undefined,
      signal,
    );
    yield page;
    if (!page.has_more) break;
    if (!page.last_id || page.last_id === cursor)
      throw new Error(i18next.t("Incomplete knowledge catalog."));
    cursor = page.last_id;
  } while (cursor);
}

export async function allItems<T>(path = "", signal?: AbortSignal) {
  const items: T[] = [];
  for await (const page of pages<T>(path, signal)) items.push(...page.data);
  return items;
}

export function sameProgress(a: Store, b?: Store | null) {
  return (
    a.id === b?.id &&
    a.status === b.status &&
    a.retrying_count === b.retrying_count &&
    JSON.stringify(a.file_counts) === JSON.stringify(b.file_counts)
  );
}

export const canRetry = (file: Attachment) =>
  file.status === "failed" && file.last_error?.retryable !== false;

// Retrying reuses the existing uploads. Keep one POST in flight and let the
// caller refresh the list once, even when another editor already retried a file.
export async function retryFiles(
  store: string,
  files: Attachment[],
  active: () => boolean,
) {
  let skipped = 0;
  for (const file of files) {
    if (!canRetry(file)) continue;
    if (!active()) break;
    try {
      await catalog(
        `/${store}/files/${encodeURIComponent(file.id)}/retry`,
        "POST",
      );
    } catch (e) {
      if (
        !(e instanceof CatalogError) ||
        ![400, 403, 404, 409].includes(e.status)
      )
        throw e;
      skipped++;
    }
  }
  return skipped;
}

// During an import new attachments arrive at the front. Read past the
// oldest pending file, then reuse the settled tail only if the cursor is
// still at the expected position. The final refresh reads every page.
export async function pollFiles(
  store: Store,
  previous: Attachment[],
  signal: AbortSignal,
) {
  const added = store.file_counts.total - previous.length;
  const pending = previous.findLastIndex(
    (file) => file.status === "in_progress",
  );
  const items: Attachment[] = [];
  for await (const page of pages<Attachment>(
    "/" + store.id + "/files",
    signal,
  )) {
    items.push(...page.data);
    const end = items.length - added - 1;
    if (
      page.has_more &&
      added >= 0 &&
      end >= pending &&
      previous[end]?.id === page.last_id
    )
      return items.concat(previous.slice(end + 1));
  }
  return items;
}

// Keep the directory path so teams with identical names remain distinguishable.
export const teamPath = (alias?: string) =>
  alias?.split("/").filter(Boolean).join(" / ");

// One instance per open picker. A new keystroke cancels its own local search,
// while the same in-flight catalog can answer the next query.
export function createKnowledgePicker() {
  const controller = new AbortController();
  let catalog: Promise<Store[]> | undefined;
  const localEnabled = () =>
    get(config)?.features?.enable_local_knowledge !== false;

  function stores() {
    return (catalog ??= allItems<Store>("", controller.signal).catch(
      (error) => {
        catalog = undefined;
        if (controller.signal.aborted) throw error;
        toast.warning(i18next.t("Gateway knowledge is unavailable."), {
          id: "knowledge-catalog",
        });
        return [];
      },
    ));
  }

  const search: typeof searchKnowledgeBases = async (...args) => {
    const [, query, , page, , , , signal] = args;
    const [local, remote] = await Promise.all([
      localEnabled() ? searchKnowledgeBases(...args) : null,
      get(config)?.features?.enable_openai_vector_stores &&
      (!page || page === 1)
        ? stores()
        : [],
    ]);
    signal?.throwIfAborted();
    const matches = storeMatcher(query || "", i18next.language);
    const items = remote
      .filter((s) => s.status !== "expired" && matches(s))
      .map((s) => ({
        id: s.id,
        name: s.name || s.id,
        description: s.description,
        vector_store: true,
      }));
    return {
      items: [...items, ...(local?.items || [])],
      total: items.length + (local?.total || 0),
    };
  };

  const files: typeof searchKnowledgeFiles = async (...args) =>
    localEnabled() ? searchKnowledgeFiles(...args) : { items: [], total: 0 };

  return {
    searchKnowledgeBases: search,
    searchKnowledgeFiles: files,
    destroy: () => controller.abort(),
  };
}
