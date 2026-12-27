import {
  getDocument,
  PDFDataRangeTransport,
} from "pdfjs-dist/legacy/build/pdf.mjs";
import { expect, it } from "vitest";

const chunkSize = 4096;

// Put a range of padding between page dictionaries like the images in a
// scan. Page widths identify the leaves even when a subtree is empty.
function scan(pages: (number | number[])[], count = pages.flat().length) {
  const objects = ["<< /Type /Catalog /Pages 2 0 R >>", ""];
  const leaf = (width: number, parent: number) =>
    objects.push(
      `<< /Type /Page /Parent ${parent} 0 R /MediaBox [0 0 ${width} 800] /Resources << >> >>\n%${" ".repeat(chunkSize)}`,
    ) + " 0 R";
  const kids = pages.map((page) => {
    if (typeof page === "number") return leaf(page, 2);
    const id = objects.push("");
    const refs = page.map((width) => leaf(width, id));
    objects[id - 1] =
      `<< /Type /Pages /Parent 2 0 R /Count ${refs.length} /Kids [${refs.join(" ")}] >>`;
    return `${id} 0 R`;
  });
  objects[1] = `<< /Type /Pages /Count ${count} /Kids [${kids.join(" ")}] >>`;

  let body = "%PDF-1.7\n";
  let xref = `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
  objects.forEach((object, i) => {
    xref += `${String(body.length).padStart(10, "0")} 00000 n \n`;
    body += `${i + 1} 0 obj\n${object}\nendobj\n`;
  });
  return new TextEncoder().encode(
    `${body}${xref}trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${body.length}\n%%EOF\n`,
  );
}

async function preview(pages: (number | number[])[], count?: number) {
  const bytes = scan(pages, count);
  let read = 0;
  const range = new PDFDataRangeTransport(bytes.length, new Uint8Array());
  range.requestDataRange = (begin, end) => {
    read += end - begin;
    queueMicrotask(() => range.onDataRange(begin, bytes.slice(begin, end)));
  };
  const task = getDocument({
    range,
    rangeChunkSize: chunkSize,
    disableStream: true,
    disableAutoFetch: true,
  });
  try {
    const doc = await task.promise;
    const widths = pages.flat();
    expect(doc.numPages).toBe(widths.length);
    expect((await doc.getPage(1)).view[2]).toBe(widths[0]);
    expect((await doc.getPage(2)).view[2]).toBe(widths[1]);
    const openingBytes = read;
    for (let n = 3; n <= widths.length; n++) {
      expect((await doc.getPage(n)).view[2]).toBe(widths[n - 1]);
    }
    return openingBytes;
  } finally {
    await task.destroy();
  }
}

it("opens the first two pages of a flat scan without reading the whole file", async () => {
  const pages = Array.from({ length: 20 }, (_, i) => 500 + i);
  expect(await preview(pages)).toBeLessThanOrEqual(5 * chunkSize);
});

it("walks nested pages even if the root count equals its child count", async () => {
  await preview([501, [], 502, [503, 504]]);
  await preview([501, [502, 503], 504, [], 505]);
  await preview([501, [502, 503], 504]);
});

it("preserves PDF.js recovery when the root overstates its page count", async () => {
  await preview([501, 502, 503], 4);
});
