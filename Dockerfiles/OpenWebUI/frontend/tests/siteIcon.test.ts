import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { ComponentProps } from "svelte";
import { render } from "svelte/server";
import { readable } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import Citations from "$lib/components/chat/Messages/Citations.svelte";
import WebSearchResults from "$lib/components/chat/Messages/ResponseMessage/WebSearchResults.svelte";
import { config } from "$lib/stores";
import { siteIconUrl } from "$lib/utils/siteIcon";

vi.mock(
  "$lib/components/common/Collapsible.svelte",
  () => import("./Expanded.svelte"),
);
vi.mock("$lib/components/chat/Messages/Citations/CitationModal.svelte", () => ({
  default: () => {},
}));

type Config = Parameters<typeof config.set>[0];
const online = { features: { offline_mode: false } } as Config;
const offline = { features: { offline_mode: true } } as Config;
const signedOut = { features: {} } as Config;
const site = "https://example.org/page?q=a&lang=en";
const google = `https://www.google.com/s2/favicons?sz=32&domain=${site}`;
const local = "/favicon.png";

afterEach(() => config.set(undefined));

it("updates the icon URL on sign-in and config changes", () => {
  config.set(signedOut);
  const icons: string[] = [];
  const stop = siteIconUrl.subscribe((url) => icons.push(url(site)));
  config.set(online);
  config.set(offline);
  config.set(online);
  config.set(signedOut);
  stop();
  expect(icons).toEqual([local, google, local, google, local]);
});

it.each([
  ["before config loads", undefined, false, local],
  ["offline", offline, false, local],
  ["online", online, false, google],
  ["on a signed-out share", signedOut, true, local],
  ["on a signed-in share online", online, true, google],
] as const)("renders site icons %s", (_, value, readOnly, expected) => {
  config.set(value);
  const src = `src="${expected.replaceAll("&", "&amp;")}"`;
  const context = new Map([["i18n", readable({ t: (key: string) => key })]]);
  const sources = [{ document: ["excerpt"], metadata: [{ source: site }] }];
  const citation = render(Citations, { props: { sources, readOnly }, context });
  expect(citation.body).toContain(src);
  for (const status of [{ items: [{ link: site }] }, { urls: [site] }]) {
    const props = { status } as ComponentProps<typeof WebSearchResults>;
    expect(render(WebSearchResults, { props }).body).toContain(src);
  }
});

it("flags new external favicon URLs outside the site icon helper", () => {
  const favicon = /s2\/favicons|\/\/[^\s"'`]*favicon/i;
  const source = /\.(svelte|[cm]?[jt]sx?|html|css)$/;
  const matches = readdirSync("src", { recursive: true, withFileTypes: true })
    .filter((file) => file.isFile() && source.test(file.name))
    .map((file) => join(file.parentPath, file.name))
    .filter((path) => favicon.test(readFileSync(path, "utf8")));
  expect(matches).toEqual([join("src", "lib", "utils", "siteIcon.ts")]);
});
