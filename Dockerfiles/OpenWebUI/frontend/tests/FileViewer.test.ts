import { render } from "svelte/server";
import { get } from "svelte/store";
import { context } from "./i18n";
import { config, settings } from "$lib/stores";
import { afterEach, expect, it, vi } from "vitest";
import { FileContentError } from "$lib/apis/files";
import {
  fileSource,
  textPreviewName,
  type Attachment,
} from "$lib/apis/vector_stores";
import FilePreview from "$lib/components/chat/FileNav/FilePreview.svelte";
import EntryRow from "$lib/components/workspace/Knowledge/KnowledgeBase/EntryRow.svelte";
import FileViewer from "$lib/components/workspace/Knowledge/KnowledgeBase/FileViewer.svelte";
import { newViewerState } from "$lib/components/workspace/Knowledge/KnowledgeBase/types";
import { clearAccessToken, setNativeSession } from "$lib/stores/session";

const file: Attachment = {
  id: "file-a",
  filename: "report.csv",
  status: "completed",
  usage_bytes: 42,
};
const indexedUrl = "/api/v1/vector_stores/vs_1/files/file-a/content";
const contentUrl = indexedUrl + "?format=original";
const source = fileSource("vs_1", file);

const originalResponse = (body: BodyInit, status = 200) =>
  new Response(body, {
    status,
    headers: { "Content-Type": "application/octet-stream" },
  });

const renderPreview = async (
  source: ReturnType<typeof fileSource>,
  blob: Blob,
) => renderText(source.previewName, await blob.text());

afterEach(() => {
  clearAccessToken(false);
  vi.unstubAllGlobals();
});

it("keeps local knowledge actions when the store adapters are absent", () => {
  const row = render(EntryRow, {
    props: { item: file, writeAccess: true },
    context,
  });
  const viewer = render(FileViewer, {
    props: { file, writeAccess: true },
    context,
  });
  expect(row.body).toContain('aria-label="More"');
  expect(viewer.body).toContain(">Edit<");
});

it("loads the CSV once for preview and requests the parsed text separately", async () => {
  const signal = new AbortController().signal;
  const fetch = vi.fn(async (url: string, options: RequestInit) => {
    expect(options.signal).toBe(signal);
    expect(options.cache).toBe("no-store");
    expect(new Headers(options.headers).get("authorization")).toBe(
      "Bearer member",
    );
    if (url === contentUrl) return originalResponse("Name,Total\nA,7");
    if (url === indexedUrl + "?format=excerpt")
      return Response.json({ text: "| Name |\n| A |", truncated: true });
    throw new Error(url);
  });
  vi.stubGlobal("fetch", fetch);
  setNativeSession("member", null);
  const original = await source.blob({ signal });
  const body = await renderPreview(source, original);
  expect(body).toContain("<table");
  expect(body).toContain("Total");
  expect(fetch).toHaveBeenCalledTimes(1);
  expect((await source.preview(signal)).text).toBe("| Name |\n| A |");
  expect(fetch).toHaveBeenCalledTimes(2);
});

const renderText = (selectedFile: string, fileContent: string) =>
  render(FilePreview, {
    props: { selectedFile, fileContent, readOnly: true, allowScripts: false },
    context,
  }).body;

const wideHeader = "h" + ",h".repeat(199) + "\n";

it.each([
  ["many rows", "a,b\n" + "1,2\n".repeat(7000)],
  ["one wide row", "x" + ",x".repeat(20000)],
  [
    "wide rows under a short header",
    "report\n" + ("x" + ",x".repeat(9999) + "\n").repeat(3),
  ],
  ["rows wider than the header", "a\n" + "1,2,3\n".repeat(9000)],
  ["one long column", "x\n".repeat(10001)],
  ["short rows under a wide header", wideHeader + "1\n".repeat(100)],
  ["a blank line above a wide header", "\n" + wideHeader + "1\n".repeat(100)],
  [
    "a line break inside the first header cell",
    '"first\nline",' + wideHeader + "1\n".repeat(100),
  ],
])(
  "shows a CSV with %s as text, where upstream's table would freeze the tab",
  (_shape, text) => {
    expect(textPreviewName("report.csv", text)).toBe("report.csv.txt");
  },
);

it("keeps the table for a CSV within the cell budget, and counts a TSV by its tabs", () => {
  const rows = "x\n".repeat(10000);
  expect(textPreviewName("report.csv", rows)).toBe("report.csv");
  expect(renderText("report.csv", rows)).toContain("<table");
  const many = "a,b\n" + "1,2\n".repeat(7000);
  expect(textPreviewName("export.TSV", many)).toBe("export.TSV");
  expect(textPreviewName("export.TSV", many.replaceAll(",", "\t"))).toBe(
    "export.TSV.txt",
  );
  expect(textPreviewName("notes.md", many)).toBe("notes.md");
});

it.each(["md", "MARKDOWN", "mdx"])(
  "renders a shared .%s with the knowledge viewer's Markdown component",
  async (ext) => {
    const filename = "notes." + ext;
    const source = fileSource("vs_1", { ...file, filename });
    const markdown = "# Team notes\n\n**Ready**";
    const fetch = vi.fn(async (_url: string) => originalResponse(markdown));
    vi.stubGlobal("fetch", fetch);
    const blob = await source.blob();
    const body = await renderPreview(source, blob);
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([contentUrl]);
    expect(source.previewName).toBe(filename);
    expect(body).toContain("document-markdown");
    expect(body).toContain("<h1");
    expect(body).toContain("Team notes");
    expect(body).toContain("<strong");
    expect(await blob.text()).toBe(markdown);
  },
);

it.each(["html", "HTM"])(
  "renders a complete .%s in an isolated HTML frame",
  async (ext) => {
    const filename = "page." + ext;
    const source = fileSource("vs_1", { ...file, filename });
    const html = "<!doctype html><h1>Team notes</h1>";
    vi.stubGlobal("fetch", async () => originalResponse(html, 206));
    const preview = await source.previewText(new AbortController().signal);
    expect(preview).toMatchObject({
      name: filename,
      truncated: false,
      text: html,
    });
    const show = (allowScripts?: boolean) =>
      render(FilePreview, {
        props: {
          selectedFile: preview.name,
          fileContent: preview.text,
          readOnly: true,
          isolatedHtml: true,
          allowScripts,
        },
        context,
      }).body;
    const initial = get(settings);
    const server = get(config);
    try {
      settings.set({
        iframeSandboxAllowSameOrigin: true,
        iframeSandboxAllowForms: true,
        iframeSandboxAllowDownloads: true,
      });
      config.set({
        ...server,
        ui: { iframe_csp: "media-src data:" },
      } as typeof server);
      expect(show(false)).toContain('sandbox=""');
      const body = show(true);
      expect(body).toContain('sandbox="allow-scripts"');
      expect(body).toContain('referrerpolicy="no-referrer"');
      expect(body).toContain("default-src");
      expect(body).toContain("media-src data:");
      expect(body).toContain("about:srcdoc");
      expect(body).toContain("Team notes");
      settings.set({ iframeSandboxAllowScripts: false });
      expect(show()).toContain('sandbox=""');
    } finally {
      settings.set(initial);
      config.set(server);
    }
  },
);

it("never renders an incomplete HTML document", async () => {
  const source = fileSource("vs_1", { ...file, filename: "large.html" });
  vi.stubGlobal("fetch", async () =>
    originalResponse("x".repeat(1024 * 1024 + 1), 206),
  );
  const preview = await source.previewText(new AbortController().signal);
  expect(preview).toMatchObject({ name: "large.html.txt", truncated: true });
});

it.each(["svg", "ipynb"])(
  "uses the text renderer for a shared .%s without changing its name or bytes",
  async (ext) => {
    const attachment = { ...file, filename: "page." + ext };
    const source = fileSource("vs_1", attachment);
    const markup = "<h1>Team notes</h1>";
    vi.stubGlobal("fetch", async () => originalResponse(markup));
    const blob = await source.blob();
    expect(blob.type).toBe("application/octet-stream");
    expect(await blob.text()).toBe(markup);
    expect(source.previewName).toBe(attachment.filename + ".txt");
    const body = await renderPreview(source, blob);
    expect(body).toContain("file-code-editor");
    expect(body).not.toContain("<iframe");
    expect(body).not.toContain("<h1>");
    expect(
      render(FileViewer, { props: { file: attachment, source }, context }).body,
    ).toContain('title="' + attachment.filename + '"');
  },
);

it("distinguishes an indexed page from an identical JSON upload", async () => {
  const source = fileSource("vs_1", { ...file, filename: "page.json" });
  const page = { data: [{ text: "Indexed" }] };
  const bytes = JSON.stringify(page);
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json(page))
    .mockResolvedValueOnce(originalResponse(bytes));
  vi.stubGlobal("fetch", fetch);
  const error = await source.blob().catch((e) => e);
  expect(error).toBeInstanceOf(FileContentError);
  expect(error.status).toBe(404);
  const original = await source.blob();
  expect(await original.text()).toBe(bytes);
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    contentUrl,
    contentUrl,
  ]);
});

it("reports a missing original without fetching indexed text", async () => {
  const fetch = vi.fn(async () =>
    Response.json({ detail: "Unavailable" }, { status: 404 }),
  );
  vi.stubGlobal("fetch", fetch);
  await expect(source.blob()).rejects.toMatchObject({
    status: 404,
    message: "Unavailable",
  });
  expect(fetch).toHaveBeenCalledOnce();
});

it("opens on indexed text when the viewer already knows the original is unavailable", () => {
  const viewer = (originalUnavailable: boolean) =>
    render(FileViewer, {
      props: {
        file,
        source,
        mobile: true,
        state: {
          ...newViewerState(),
          originalUnavailable,
          indexed: "Indexed",
          draft: "Indexed",
        },
      },
      context,
    }).body;
  expect(viewer(false)).not.toContain("file-code-editor");
  const fallback = viewer(true);
  expect(fallback).toContain("Back to files");
  expect(fallback).toContain("Indexed text");
  expect(fallback).toContain('aria-pressed="true"');
  expect(fallback).toContain("file-code-editor");
});

it("downloads indexed text without retrying the missing original", async () => {
  const fetch = vi.fn(async (_url: string) => originalResponse("Indexed"));
  vi.stubGlobal("fetch", fetch);
  const text = await source.blob({ indexedOnly: true });
  expect([text.type, await text.text()]).toEqual([
    "application/octet-stream",
    "Indexed",
  ]);
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    indexedUrl + "?format=text",
  ]);
});

it("cancels the stream if the server ignores the preview range", async () => {
  const cancel = vi.fn();
  vi.stubGlobal("fetch", async () =>
    originalResponse(new ReadableStream({ cancel })),
  );
  await expect(
    source.previewText(new AbortController().signal),
  ).rejects.toMatchObject({
    status: 502,
  });
  expect(cancel).toHaveBeenCalledOnce();
});

it("limits text previews without truncating downloads or rendering an incomplete table", async () => {
  const data = "a,b\n" + "x".repeat(1024 * 1024);
  const fetch = vi.fn(async (url: string, init: RequestInit) => {
    expect(url).toBe(contentUrl);
    const range = new Headers(init.headers).get("Range");
    if (!range) return originalResponse(data);
    expect(range).toBe("bytes=0-1048576");
    return originalResponse(data.slice(0, 1048577), 206);
  });
  vi.stubGlobal("fetch", fetch);
  const preview = await source.previewText(new AbortController().signal);
  expect(preview.truncated).toBe(true);
  expect(preview.name).toBe("report.csv.txt");
  expect(preview.text.length).toBe(1024 * 1024);
  expect(renderText(preview.name, preview.text)).toContain("file-code-editor");
  expect(source.url).toBe(contentUrl);
  setNativeSession("native", null);
  expect(source.url).toBeNull();
  expect(await (await source.blob()).text()).toBe(data);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("shows the indexing status while waiting for the indexed text", () => {
  const body = render(FileViewer, {
    context,
    props: {
      source,
      file: { ...file, status: "processing" },
      state: { ...newViewerState(), mode: "indexed" },
    },
  }).body;
  expect(body).toContain("Indexing…");
  expect(body).not.toContain("Retry");
});

it("offers the workbook print layout alongside a small sample of the first sheet", async () => {
  const fetch = vi.fn(async (_url: string) =>
    Response.json({ text: "A,B\n1,2", truncated: true, table: true }),
  );
  vi.stubGlobal("fetch", fetch);
  const sheet = fileSource("vs_1", { ...file, filename: "big.XLSX" });
  expect(sheet.previewName).toBe("big.XLSX.txt");
  const data = await sheet.previewText(new AbortController().signal);
  expect(data.truncated).toBe(true);
  expect(renderText(data.name, data.text)).toContain("<table");
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    indexedUrl + "?format=spreadsheet",
  ]);
  expect(sheet.pdf?.url).toBe(indexedUrl + "?format=preview");
});

it.each(["a.pptx", "report.DOCX", "a.doc", "a.ppt", "a.odp", "a.rtf"])(
  "previews %s as a PDF even during indexing and keeps the original download",
  (filename) => {
    const item = { ...file, filename, status: "processing" };
    const office = fileSource("vs_1", item);
    const viewer = render(FileViewer, {
      context,
      props: { file: item, source: office },
    }).body;
    expect(viewer).toContain("Preview");
    expect(viewer).toContain("Indexed text");
    expect(viewer).toContain("Preparing preview…");
    expect(office.url).toBe(contentUrl);
    expect(office.pdf?.url).toBe(indexedUrl + "?format=preview");
  },
);

it("prepares a deck on demand and only retries an unsuccessful conversion on request", async () => {
  const route = indexedUrl + "?format=preview";
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ detail: "Unable to prepare preview" }, { status: 422 }),
    )
    .mockResolvedValueOnce(new Response(null, { status: 202 }))
    .mockResolvedValueOnce(new Response("%", { status: 206 }));
  vi.stubGlobal("fetch", fetch);
  const office = fileSource("vs_1", { ...file, filename: "a.pptx" });
  const { signal } = new AbortController();
  await expect(office.preparePdf(signal)).rejects.toThrow("Unable to prepare");
  await office.preparePdf(signal, true);
  expect(
    fetch.mock.calls.map(([url, init]) => [url, init.headers.get("range")]),
  ).toEqual([
    [route, "bytes=0-0"],
    [route + "&retry=true", "bytes=0-0"],
    [route, "bytes=0-0"],
  ]);
  expect(office.pdf?.url).toBe(route);
});

it("stops polling when a viewer closes", async () => {
  const controller = new AbortController();
  const fetch = vi.fn(async () => {
    controller.abort();
    return new Response(null, { status: 202 });
  });
  vi.stubGlobal("fetch", fetch);
  const office = fileSource("vs_1", { ...file, filename: "a.pptx" });
  await expect(office.preparePdf(controller.signal)).rejects.toMatchObject({
    name: "AbortError",
  });
  expect(fetch).toHaveBeenCalledOnce();
});

it("keeps a PDF original seekable with either a browser or a native session", async () => {
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  const pdf = fileSource("vs_1", { ...file, filename: "scan.PDF" });
  await pdf.preparePdf(new AbortController().signal);
  expect(fetch).not.toHaveBeenCalled();
  expect(pdf.pdf).toEqual({ url: contentUrl, httpHeaders: undefined });
  setNativeSession("member", null);
  expect(pdf.pdf).toEqual({
    url: contentUrl,
    httpHeaders: { Authorization: "Bearer member" },
  });
});
