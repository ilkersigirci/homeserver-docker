import { render } from "svelte/server";
import { expect, it, vi } from "vitest";
import { changeLanguage } from "$lib/i18n";
import type { Attachment, Transfer } from "$lib/apis/vector_stores";
import { context } from "./i18n";
import StoreFiles from "$lib/components/workspace/VectorStores/StoreFiles.svelte";

const file: Attachment = {
  id: "file-a",
  filename: "report.csv",
  status: "completed",
  usage_bytes: 42,
};

function panel(
  files: Attachment[],
  {
    opened = "",
    write = true,
    left,
  }: {
    opened?: string;
    write?: boolean;
    left?: Transfer[];
  } = {},
) {
  return render(StoreFiles, {
    context,
    props: {
      store: {
        id: "vs_1",
        permissions: { write_stores: write, manage_stores: false },
      },
      files,
      opened,
      busy: !!left,
      onRemove: vi.fn(),
      onRetry: vi.fn(),
      progress: left && { left, cancel: vi.fn() },
    },
  }).body.replace(/<!--.*?-->/g, "");
}

it("renders the selected attachment in the read-only knowledge viewer", async () => {
  const files: Attachment[] = [
    file,
    { ...file, id: "file-b", status: "in_progress" },
    {
      ...file,
      id: "file-c",
      status: "failed",
      last_error: { message: "Parse failed" },
    },
    { ...file, id: "file-d", status: "cancelled" },
  ];
  const reader = panel(files, { write: false, opened: file.id });
  for (const text of [
    ">Indexing<",
    ">Failed<",
    ">Cancelled<",
    "Parse failed",
    "Indexed text",
    'aria-current="true"',
  ])
    expect(reader).toContain(text);
  expect(reader).not.toContain(">Ready<");
  expect(reader).not.toContain("Remove report.csv");
  expect(reader).not.toContain('aria-label="More"');
  const writer = panel(files, { opened: file.id });
  expect(writer).toContain("Remove report.csv");
  expect(writer).not.toContain(">Edit<");
  const unselected = panel(files, { opened: "removed" });
  expect(unselected).toContain("Select a file to preview");

  try {
    await changeLanguage("tr-TR");
    const localized = panel(files, { opened: file.id });
    expect(localized).toContain("Dosyaları Ara");
    expect(localized).toContain("Dizinleniyor");
    expect(localized).toContain("report.csv dosyasını kaldır");
    expect(localized).toContain("Dizinlenmiş metin");
  } finally {
    await changeLanguage("en-US");
  }
});

it("orders by full path and shows the directory beside the base name", () => {
  const body = panel(
    [
      file,
      { ...file, id: "file-c", filename: "handbook/it/leave.md" },
      { ...file, id: "file-b", filename: "handbook/hr/leave.md" },
    ],
    { opened: "file-b" },
  );
  expect(body.indexOf("handbook/hr")).toBeLessThan(body.indexOf("handbook/it"));
  expect(body.indexOf("handbook/it")).toBeLessThan(body.indexOf("report.csv"));
  expect(body).toContain('title="leave.md"');
  expect(body).toContain('aria-label="Remove handbook/hr/leave.md"');
  expect(body).toContain('aria-label="Remove handbook/it/leave.md"');
  expect(body).toContain('title="handbook/hr"');
  expect(body).toContain('placeholder="Search Files"');
  expect(body).toContain('aria-label="Filter and sort"');
  expect(body).toMatch(/>\s*All files\s*</);
});

it("shows each transfer and enables cancel only until its bytes have been sent", () => {
  const transfer = (path: string, percent?: number, cancelled = false) =>
    ({ path, percent, cancelled }) satisfies Transfer;
  const transfers = [
    transfer("handbook/hr/leave.md", 100),
    transfer("scan.pdf", 42),
    transfer("stopped.pdf", 7, true),
    transfer("notes.md"),
  ];
  expect(panel([])).toContain("No files yet");
  const empty = panel([], { left: transfers });
  expect(empty).toContain("Uploading · 4 left");
  for (const text of ["No files yet", "All files", "No matching files"])
    expect(empty).not.toContain(text);
  expect(empty).toContain("Cancel all");
  expect(empty).toContain("Storing…");
  expect(empty).toContain("Waiting");
  expect(empty).toContain('aria-valuenow="42"');
  expect(empty).toContain("42%");
  for (const { path, percent, cancelled } of transfers) {
    const button = empty
      .split(`aria-label="Cancel upload of ${path}"`)[1]
      ?.split(">")[0];
    expect(button).toBeDefined();
    expect(button.includes("disabled")).toBe(cancelled || percent === 100);
  }

  // The panel stays while the list is read a last time.
  const finishing = panel([], { left: [] });
  expect(finishing).toContain("Refreshing…");
  expect(finishing).not.toContain("Cancel all");
  expect(finishing).not.toContain("No files yet");

  const stored = panel([file], { left: transfers.slice(0, 1) });
  expect(stored).toMatch(/leave\.md.*All files.*report\.csv/s);
  expect(stored).toMatch(/ disabled="">Cancel all</);
});

it("keeps the DOM bounded while uploading a large directory", () => {
  const rows = Array.from({ length: 2000 }, (_, i) => ({
    path: `docs/${i}.txt`,
    cancelled: false,
  }));
  const body = panel([file], { left: rows });
  expect(body).toContain("2000 left");
  expect(body).toContain("Next page");
  expect(body.match(/data-knowledge-row=/g)).toHaveLength(100);
  expect(body).not.toContain("docs/101.txt");
});
