import { afterEach, expect, it, vi } from "vitest";
import { toast } from "svelte-sonner";
import { catalog, searchChatKnowledge } from "$lib/apis/vector_stores";
import {
  clearAccessToken,
  setBrowserSession,
  setNativeSession,
} from "$lib/stores/session";

const features = vi.hoisted(() => ({ enable_openai_vector_stores: true }));

vi.mock("$lib/constants", () => ({ WEBUI_API_BASE_URL: "/api/v1" }));
vi.mock("$lib/stores", async () => {
  const { readable } = await import("svelte/store");
  return { config: readable({ features }) };
});
vi.mock("$lib/apis/knowledge", () => ({
  searchKnowledgeBases: async () => ({ items: [{ id: "local" }], total: 1 }),
}));
vi.mock("svelte-sonner", () => ({ toast: { warning: vi.fn() } }));

afterEach(() => {
  features.enable_openai_vector_stores = true;
  clearAccessToken(false);
  vi.clearAllMocks();
  vi.unstubAllGlobals();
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
  expect(await searchChatKnowledge()).toEqual({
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
  const first = await searchChatKnowledge("", "GUIDE", null, 1);
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/vector_stores?after=vs_2");
  expect(first.total).toBe(3);
  expect(first.items).toEqual([
    { id: "vs_1", name: guide.name, vector_store: true },
    { id: "vs_4", name: guide.name, vector_store: true },
    { id: "local" },
  ]);
  const second = await searchChatKnowledge("", "GUIDE", null, 2);
  expect(second.total).toBe(1);
  expect(second.items).toEqual([{ id: "local" }]);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("keeps local chat knowledge available during a gateway outage", async () => {
  vi.stubGlobal("fetch", async () => new Response(null, { status: 503 }));
  expect(await searchChatKnowledge()).toEqual({
    items: [{ id: "local" }],
    total: 1,
  });
  expect(toast.warning).toHaveBeenCalledOnce();
});
