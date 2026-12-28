import "./i18n";
import { changeLanguage } from "$lib/i18n";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { toast } from "svelte-sonner";
import {
  catalog,
  matcher,
  pollFiles,
  retryFiles,
  sameProgress,
  type Store,
  createKnowledgePicker,
  uploadable,
  uploadAll,
  viewFiles,
  type Attachment,
  type FileView,
  type UploadProgress,
} from "$lib/apis/vector_stores";
import {
  clearAccessToken,
  setBrowserSession,
  setNativeSession,
} from "$lib/stores/session";

const features = vi.hoisted(() => ({
  enable_openai_vector_stores: true,
  enable_local_knowledge: true,
}));
const limits = vi.hoisted(() => ({ max_size: null as number | null }));

vi.mock("$lib/constants", () => ({ WEBUI_API_BASE_URL: "/api/v1" }));
vi.mock("$lib/stores", async () => {
  const { readable } = await import("svelte/store");
  return { config: readable({ features, file: limits }) };
});
vi.mock("$lib/apis/knowledge", () => ({
  searchKnowledgeBases: async () => ({ items: [{ id: "local" }], total: 1 }),
  searchKnowledgeFiles: async () => ({ items: [{ id: "file" }], total: 1 }),
}));
vi.mock("svelte-sonner", () => ({ toast: { warning: vi.fn() } }));

// The browser's upload request. A test answers it, or lets every one be answered.
class Sent {
  static all: Sent[] = [];
  static each?: (upload: Sent) => void;
  upload: {
    onprogress?: (event: { loaded: number; total: number }) => void;
  } = {};
  // The request is the file and the form around it.
  total = 0;
  onload?: () => void;
  onerror?: () => void;
  onabort?: () => void;
  responseType = "";
  status = 0;
  response: unknown = null;
  method = "";
  url = "";
  headers = new Headers();
  name = "";
  aborted = false;
  open(method: string, url: string) {
    this.method = method;
    this.url = url;
  }
  setRequestHeader(name: string, value: string) {
    this.headers.set(name, value);
  }
  send(body: FormData) {
    expect(this.method).toBe("POST");
    expect(this.url).toBe("/api/v1/vector_stores/vs_1/files");
    expect(body.get("purpose")).toBe("assistants");
    const file = body.get("file") as File;
    this.name = file.name;
    this.total = file.size + 40;
    Sent.all.push(this);
    queueMicrotask(() => Sent.each?.(this));
  }
  abort() {
    this.aborted = true;
    this.onabort?.();
  }
  progress(loaded: number) {
    this.upload.onprogress?.({ loaded, total: this.total });
  }
  // Every byte goes out, then the server answers.
  answer(status = 200, response: unknown = { id: "file-a" }) {
    this.progress(this.total);
    this.cut(status, response);
  }
  // The server answers before it has read the request.
  cut(status: number, response: unknown) {
    this.status = status;
    this.response = response;
    this.onload?.();
  }
}

let picker: ReturnType<typeof createKnowledgePicker>;

beforeEach(() => {
  picker = createKnowledgePicker();
  vi.stubGlobal("XMLHttpRequest", Sent);
});

afterEach(() => {
  picker.destroy();
  Sent.all = [];
  Sent.each = undefined;
  features.enable_openai_vector_stores = true;
  features.enable_local_knowledge = true;
  limits.max_size = null;
  clearAccessToken(false);
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

it("uses the selected locale for file and knowledge searches", async () => {
  const store = { id: "vs_1", name: "İZİN" };
  vi.stubGlobal("fetch", async () => Response.json({ data: [store] }));
  try {
    await changeLanguage("tr-TR");
    expect(matcher("ışık", "tr-TR")("IŞIK.pdf")).toBe(true);
    expect(
      (await picker.searchKnowledgeBases("", "izin")).items[0],
    ).toMatchObject(store);
  } finally {
    await changeLanguage("en-US");
  }
});

it("uses the current Open WebUI session for each catalog request", async () => {
  const fetch = vi.fn().mockImplementation(() => Response.json({}));
  vi.stubGlobal("fetch", fetch);
  setNativeSession("native", null);
  await catalog();
  setBrowserSession(Date.now() / 1000 + 3600);
  await catalog();
  const headers = fetch.mock.calls.map(([, init]) => new Headers(init.headers));
  expect(headers[0].get("authorization")).toBe("Bearer native");
  expect(headers[1].has("authorization")).toBe(false);
});

it("only searches local knowledge when gateway stores are disabled", async () => {
  features.enable_openai_vector_stores = false;
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  expect(await picker.searchKnowledgeBases()).toEqual({
    items: [{ id: "local" }],
    total: 1,
  });
  expect(fetch).not.toHaveBeenCalled();
});

it("merges matching active stores from all pages into the first chat page", async () => {
  const guide = { id: "vs_1", name: "Product guide", status: "completed" };
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({
        data: [guide, { id: "vs_2", name: "Other" }],
        has_more: true,
        last_id: "vs_2",
      }),
    )
    .mockResolvedValueOnce(
      Response.json({
        data: [
          { ...guide, id: "vs_3", status: "expired" },
          { ...guide, id: "vs_4" },
        ],
        has_more: false,
      }),
    );
  vi.stubGlobal("fetch", fetch);
  const first = await picker.searchKnowledgeBases("", "GUIDE", null, 1);
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/vector_stores?after=vs_2");
  expect(first.total).toBe(3);
  expect(first.items).toEqual([
    { id: "vs_1", name: guide.name, vector_store: true },
    { id: "vs_4", name: guide.name, vector_store: true },
    { id: "local" },
  ]);
  const second = await picker.searchKnowledgeBases("", "GUIDE", null, 2);
  expect(second.total).toBe(1);
  expect(second.items).toEqual([{ id: "local" }]);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("shows only external stores when local vectors are disabled", async () => {
  features.enable_local_knowledge = false;
  const file = { id: "vs_1", name: "Handbook", status: "completed" };
  vi.stubGlobal("fetch", async () =>
    Response.json({ data: [file], has_more: false }),
  );
  expect(await picker.searchKnowledgeFiles("")).toEqual({
    items: [],
    total: 0,
  });
  const page = await picker.searchKnowledgeBases();
  expect(page.total).toBe(1);
  expect(page.items).toMatchObject([{ id: "vs_1" }]);
});

it("keeps local chat knowledge available during a gateway outage", async () => {
  vi.stubGlobal("fetch", async () => new Response(null, { status: 503 }));
  expect(await picker.searchKnowledgeBases()).toEqual({
    items: [{ id: "local" }],
    total: 1,
  });
  expect(toast.warning).toHaveBeenCalledOnce();
  vi.stubGlobal("fetch", async () => Response.json({ data: [{ id: "vs_1" }] }));
  expect((await picker.searchKnowledgeBases()).total).toBe(2);
});

it("shares a pending catalog across keystrokes and reloads on reopening", async () => {
  const fetch = vi.fn(async () =>
    Response.json({ data: [{ id: "vs_1", name: "Guide" }] }),
  );
  vi.stubGlobal("fetch", fetch);
  const first = new AbortController();
  const stale = picker.searchKnowledgeBases(
    "",
    "G",
    null,
    null,
    null,
    null,
    null,
    first.signal,
  );
  first.abort();
  const next = picker.searchKnowledgeBases("", "Gui");
  await expect(stale).rejects.toMatchObject({ name: "AbortError" });
  expect((await next).items[0].id).toBe("vs_1");
  expect((await picker.searchKnowledgeBases("", "Other")).items).toEqual([
    { id: "local" },
  ]);
  expect(fetch).toHaveBeenCalledTimes(1);
  picker.destroy();
  picker = createKnowledgePicker();
  await picker.searchKnowledgeBases();
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("finds a store by its description or ID in the chat picker, as the workspace list does", async () => {
  const store = {
    id: "vs_1",
    name: "Handbook",
    description: "Leave policy and travel rules",
    status: "completed",
  };
  vi.stubGlobal("fetch", async () =>
    Response.json({ data: [store], has_more: false }),
  );
  for (const term of ["TRAVEL", "vs_1", "handb"])
    expect(
      (await picker.searchKnowledgeBases("", term)).items[0],
    ).toMatchObject({
      id: "vs_1",
      vector_store: true,
    });
  expect((await picker.searchKnowledgeBases("", "payroll")).items).toEqual([
    { id: "local" },
  ]);
});

it("narrows and sorts the file list without reordering the catalog's own list", () => {
  const catalogOrder = [
    "notes/file10.md",
    "notes/file2.md",
    "Budget.xlsx",
    "agenda.md",
  ];
  const files = catalogOrder.map((filename, index) => ({
    id: "file-" + index,
    filename,
    status: index ? "completed" : "failed",
    usage_bytes: 0,
  })) as Attachment[];
  const newestFirst: FileView = {
    query: "",
    status: "",
    sort: "created",
    descending: true,
  };
  const names = (view: Partial<FileView>) =>
    viewFiles(files, { ...newestFirst, ...view }).map((file) => file.filename);

  expect(names({})).toEqual(catalogOrder);
  expect(names({ descending: false })).toEqual([...catalogOrder].reverse());
  expect(names({ sort: "name", descending: false })).toEqual([
    "agenda.md",
    "Budget.xlsx",
    "notes/file2.md",
    "notes/file10.md",
  ]);
  expect(names({ sort: "name" })).toEqual([
    "notes/file10.md",
    "notes/file2.md",
    "Budget.xlsx",
    "agenda.md",
  ]);
  expect(names({ query: " NOTES/ " })).toEqual(catalogOrder.slice(0, 2));
  expect(names({ query: "budget" })).toEqual(["Budget.xlsx"]);
  expect(names({ status: "failed" })).toEqual(["notes/file10.md"]);
  expect(names({ query: "file", status: "completed" })).toEqual([
    "notes/file2.md",
  ]);
  expect(names({ query: "missing" })).toEqual([]);
  expect(files.map((file) => file.filename)).toEqual(catalogOrder);
});

const entries = (...paths: string[]) =>
  paths.map((path) => ({ path, file: new File([path], "name-on-disk") }));
const sized = (path: string, bytes: number) => ({
  path,
  file: new File([new Uint8Array(bytes)], "name-on-disk"),
});
function upload(
  files: ReturnType<typeof entries>,
  changed: (progress: UploadProgress) => void = () => {},
  existing: string[] = [],
  halted = () => false,
) {
  return uploadAll("vs_1", files, existing, changed, halted);
}
const sentNames = () => Sent.all.map((upload) => upload.name);
const sent = (name: string) => Sent.all.find((upload) => upload.name === name)!;

// Snapshot each notification before the next progress event changes a row.
function watch() {
  const told: string[][] = [];
  let progress: UploadProgress;
  const transfer = (path: string) =>
    progress.left.find((row) => row.path === path)!;
  return {
    told,
    last: () => told.at(-1),
    transfer,
    cancel: (path?: string) =>
      progress.cancel(path ? transfer(path) : undefined),
    changed: (update: UploadProgress) => {
      progress = update;
      told.push(
        update.left.map(({ path, percent }) =>
          percent === undefined ? path : `${path} ${percent}%`,
        ),
      );
    },
  };
}

it("leaves out a directory's dot entries, as upstream's directory upload does, but keeps a dotfile chosen by name", () => {
  const [{ file }] = entries("any");
  expect(
    uploadable([
      { path: "docs" },
      { path: "docs/guide.md", file },
      { path: "docs/.git/config", file },
      { path: "docs/.DS_Store", file },
      { path: ".notes/todo.md", file },
      { path: ".env.example", file },
    ]).map((entry) => entry.path),
  ).toEqual(["docs/guide.md", ".env.example"]);
});

it("sends an upload with the current Open WebUI session, as it does a catalog request", async () => {
  Sent.each = (upload) => upload.answer();
  setNativeSession("native", null);
  await upload(entries("a.md"));
  setBrowserSession(Date.now() / 1000 + 3600);
  await upload(entries("b.md"));
  expect(Sent.all[0].headers.get("authorization")).toBe("Bearer native");
  expect(Sent.all[1].headers.has("authorization")).toBe(false);
});

it("continues after file-level refusals and skips duplicate paths", async () => {
  const errors = new Map([
    ["docs/a.exe", 400],
    ["b.exe", 413],
    ["c.exe", 415],
    ["d.exe", 422],
  ]);
  Sent.each = (request) => request.answer(errors.get(request.name));
  const { told, last, changed } = watch();
  const refused = [...errors.keys()];
  const report = await upload(
    entries(...refused, "docs/e.md", "docs/e.md", "old.md"),
    changed,
    ["old.md"],
  );
  expect(sentNames()).toEqual([...refused, "docs/e.md"]);
  expect(report).toMatchObject({
    total: 7,
    added: 1,
    skipped: 2,
    failed: refused,
    unsent: 0,
  });
  expect(told[0]).toEqual([
    "docs/a.exe 0%",
    "b.exe",
    "c.exe",
    "d.exe",
    "docs/e.md",
  ]);
  expect(last()).toEqual([]);
});

it("refuses an empty file and one over the upload limit without sending or listing them, and sends the rest", async () => {
  limits.max_size = 1;
  Sent.each = (upload) => upload.answer(200, { id: "file-a" });
  const { told, last, changed } = watch();
  const report = await upload(
    [
      sized("scans/over.pdf", 1024 * 1024 + 1),
      sized("exact.pdf", 1024 * 1024),
      sized("old.pdf", 1024 * 1024 + 1),
      sized("blank.md", 0),
      ...entries("note.md"),
    ],
    changed,
    ["old.pdf"],
  );
  expect(sentNames()).toEqual(["exact.pdf", "note.md"]);
  expect(report).toEqual({
    total: 5,
    added: 2,
    skipped: 1,
    failed: ["scans/over.pdf (over 1 MB)", "blank.md (empty)"],
    unsent: 0,
    interrupted: 0,
  });
  expect(told[0]).toEqual(["exact.pdf 0%", "note.md"]);
  expect(last()).toEqual([]);
});

it("treats a zero upload limit as unlimited like Open WebUI", async () => {
  limits.max_size = 0;
  Sent.each = (upload) => upload.answer();
  const report = await upload(entries("note.md"));
  expect(report.added).toBe(1);
});

it("reports per-file percentages until each request finishes", async () => {
  const { told, last, changed } = watch();
  const running = upload(
    [sized("big.pdf", 300), sized("small.md", 100)],
    changed,
  );
  const [big, small] = Sent.all;
  expect(last()).toEqual(["big.pdf 0%", "small.md 0%"]);
  big.progress(big.total / 2);
  expect(last()).toEqual(["big.pdf 50%", "small.md 0%"]);
  big.progress(big.total - 1);
  expect(last()).toEqual(["big.pdf 99%", "small.md 0%"]);
  // A report within the same percentage tells nothing new.
  const count = told.length;
  big.progress(big.total - 2);
  expect(told).toHaveLength(count);
  big.progress(big.total);
  expect(last()).toEqual(["big.pdf 100%", "small.md 0%"]);
  // A refused file leaves the list as a stored one does.
  small.cut(400, { detail: "Refused" });
  await vi.waitFor(() => expect(last()).toEqual(["big.pdf 100%"]));
  big.answer();
  expect(await running).toMatchObject({ added: 1, failed: ["small.md"] });
  expect(last()).toEqual([]);
});

it("omits progress when every file is rejected or skipped", async () => {
  const { told, changed } = watch();
  // No upload limit is set here: an empty file is refused all the same.
  const report = await upload(
    [...entries("old.md"), sized("blank.md", 0)],
    changed,
    ["old.md"],
  );
  expect(Sent.all).toEqual([]);
  expect(report.failed).toEqual(["blank.md (empty)"]);
  expect(told).toEqual([]);
});

it.each([
  [
    "a network failure",
    (upload: Sent) => upload.onerror?.(),
    "Knowledge service unavailable.",
  ],
  [
    "a 503",
    (upload: Sent) => upload.answer(503, null),
    "Knowledge service unavailable.",
  ],
  [
    "a 503 without a message",
    (upload: Sent) => upload.answer(503, { detail: "" }),
    "",
  ],
  [
    "an answer that is not the service's, such as a sign-in page",
    (upload: Sent) => upload.answer(200, null),
    "Knowledge service unavailable.",
  ],
])(
  "sends four files at a time, and after %s starts no more and lists none as waiting",
  async (_kind, fail, error) => {
    const { last, changed } = watch();
    const names = Array.from({ length: 10 }, (_, index) => "file-" + index);
    const running = upload(entries(...names), changed);
    expect(sentNames()).toEqual(names.slice(0, 4));

    sent("file-0").answer();
    await vi.waitFor(() => expect(Sent.all).toHaveLength(5));
    fail(sent("file-2"));
    await vi.waitFor(() =>
      expect(last()).toEqual(["file-1 0%", "file-3 0%", "file-4 0%"]),
    );
    for (const name of ["file-1", "file-4"]) sent(name).answer();
    sent("file-3").answer(503, { detail: "Later" });

    expect(await running).toEqual({
      total: 10,
      added: 3,
      skipped: 0,
      failed: ["file-2", "file-3"],
      unsent: 5,
      interrupted: 0,
      error,
    });
    expect(Sent.all).toHaveLength(5);
  },
);

it("cancels individual files by full path while waiting or sending and lets a sent file finish", async () => {
  const { told, last, changed, transfer, cancel } = watch();
  const running = upload(
    entries("a", "b", "c", "d", "A/n.md", "B/n.md", "g"),
    changed,
  );
  cancel("A/n.md");
  expect(last()).toEqual(["a 0%", "b 0%", "c 0%", "d 0%", "B/n.md", "g"]);
  sent("a").answer();
  await vi.waitFor(() =>
    expect(sentNames()).toEqual(["a", "b", "c", "d", "B/n.md"]),
  );

  sent("b").progress(1);
  const count = told.length;
  cancel("b");
  // Told at once and listed until its request ends, for the page to show that it was asked.
  expect(told).toHaveLength(count + 1);
  expect(transfer("b").cancelled).toBe(true);
  expect(last()).toContain("b 2%");
  expect(sent("b").aborted).toBe(false);
  // The same percentage as before the cancel: every report is a chance to stop.
  sent("b").progress(1);
  expect(sent("b").aborted).toBe(true);
  sent("c").progress(1);
  expect(sent("c").aborted).toBe(false);
  await vi.waitFor(() => expect(sentNames()).toHaveLength(6));
  expect(last()).toEqual(["c 2%", "d 0%", "B/n.md 0%", "g 0%"]);

  sent("d").progress(sent("d").total);
  cancel("d");
  sent("d").progress(sent("d").total);
  expect(sent("d").aborted).toBe(false);
  for (const name of ["c", "d", "B/n.md", "g"]) sent(name).answer();
  expect(await running).toEqual({
    total: 7,
    added: 5,
    skipped: 0,
    failed: [],
    unsent: 1,
    interrupted: 1,
  });
});

it("cancels pending transfers and skips stored paths on the next upload", async () => {
  const selection = entries("A/n.md", "B/n.md", "c", "d", "e", "f");
  const { last, changed, cancel, told } = watch();
  const running = upload(selection, changed);
  expect(sentNames()).toEqual(["A/n.md", "B/n.md", "c", "d"]);
  const [whole, part, silent, late] = Sent.all;
  part.progress(1);
  const count = told.length;
  cancel();
  expect(told).toHaveLength(count + 1);
  expect(last()).toEqual(["A/n.md 0%", "B/n.md 2%", "c 0%", "d 0%"]);
  // Every byte of the first is out: it may already be stored.
  whole.progress(whole.total);
  part.progress(part.total - 1);
  // The third reports nothing more, so nothing says it is still being sent.
  late.progress(1);
  expect(Sent.all.map((upload) => upload.aborted)).toEqual([
    false,
    true,
    false,
    true,
  ]);
  whole.answer();
  silent.answer();
  expect(await running).toEqual({
    total: 6,
    added: 2,
    skipped: 0,
    failed: [],
    unsent: 2,
    interrupted: 2,
  });
  expect(last()).toEqual([]);

  Sent.each = (upload) => upload.answer();
  const resumed = await upload(selection, changed, ["A/n.md", "c"]);
  expect(resumed).toMatchObject({ added: 4, unsent: 0, skipped: 2 });
  expect(sentNames().slice(4)).toEqual(["B/n.md", "d", "e", "f"]);
});

it("halts queued and active uploads when the user loses access", async () => {
  const { last, changed } = watch();
  let halted = false;
  const running = upload(
    entries("a", "b", "c", "d", "e", "f"),
    changed,
    [],
    () => halted,
  );
  halted = true;
  sent("a").progress(1);
  expect(sent("a").aborted).toBe(true);
  await vi.waitFor(() => expect(last()).toEqual(["b 0%", "c 0%", "d 0%"]));
  // Getting write access back cannot restart files that have already left the list.
  halted = false;
  Sent.each = (upload) => upload.answer();
  for (const name of ["b", "c", "d"]) sent(name).answer();
  expect(await running).toEqual({
    total: 6,
    added: 3,
    skipped: 0,
    failed: [],
    unsent: 2,
    interrupted: 1,
  });
  expect(Sent.all).toHaveLength(4);
});

it("notices a deferred job even when the number of pending files stays the same", () => {
  const store = {
    id: "vs_1",
    status: "in_progress",
    file_counts: { total: 1, in_progress: 1 },
    retrying_count: 0,
  } as Store;
  expect(sameProgress(store, null)).toBe(false);
  expect(sameProgress(store, structuredClone(store))).toBe(true);
  expect(sameProgress(store, { ...store, retrying_count: 1 })).toBe(false);
  expect(sameProgress(store, { ...store, status: "expired" })).toBe(false);
});

it("retries only failed files, skips stale rows and stops on service errors or departure", async () => {
  const failed = (id: string) => ({ id, status: "failed" }) as Attachment;
  const files = [
    failed("a"),
    { id: "b", status: "completed" } as Attachment,
    {
      ...failed("large"),
      last_error: { message: "Split the file.", retryable: false },
    },
    failed("c"),
    failed("d"),
  ];
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({}, { status: 409 }))
    .mockResolvedValueOnce(Response.json({}, { status: 404 }))
    .mockResolvedValueOnce(Response.json({}))
    .mockResolvedValueOnce(Response.json({}, { status: 503 }));
  vi.stubGlobal("fetch", fetch);
  expect(await retryFiles("vs_1", files, () => true)).toBe(2);
  expect(fetch.mock.calls.map(([url, init]) => [url, init.method])).toEqual(
    ["a", "c", "d"].map((id) => [
      `/api/v1/vector_stores/vs_1/files/${id}/retry`,
      "POST",
    ]),
  );
  await expect(retryFiles("vs_1", files, () => true)).rejects.toMatchObject({
    status: 503,
  });
  await retryFiles("vs_1", files, () => false);
  expect(fetch).toHaveBeenCalledTimes(4);
});

it("polls through the last indexing file and reuses only a settled tail at the expected cursor", async () => {
  const file = (
    id: string,
    status: Attachment["status"] = "completed",
  ): Attachment => ({ id, filename: id, status, usage_bytes: 0 });
  const store = { id: "vs_1", file_counts: { total: 4 } } as Store;
  const signal = new AbortController().signal;
  const fetch = vi.fn(async (url: string) => {
    const next = url.endsWith("?after=a");
    return Response.json({
      data: next ? [file("b", "failed"), file("c")] : [file("new"), file("a")],
      has_more: !next,
      last_id: next ? "c" : "a",
    });
  });
  vi.stubGlobal("fetch", fetch);
  const files = [file("a", "in_progress"), file("b"), file("c")];
  const updated = await pollFiles(store, files, signal);
  expect(updated).toEqual([file("new"), file("a"), file("b"), file("c")]);
  expect(fetch).toHaveBeenCalledTimes(1);
  for (const first of [file("a"), file("gone")]) {
    const previous = [
      first,
      file("b", first.id === "a" ? "in_progress" : "completed"),
      file("c"),
    ];
    const refreshed = await pollFiles(store, previous, signal);
    expect(refreshed[2].status).toBe("failed");
  }
  expect(fetch).toHaveBeenCalledTimes(5);
});
