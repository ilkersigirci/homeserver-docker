import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import VectorStoreManagement from "@/app/(dashboard)/vector-stores/_components";
import {
  fireEvent,
  jsonResponse,
  renderWithProviders,
  screen,
} from "./test-utils";

const store = {
  id: "vs_first",
  name: "Engineering",
  created_at: 1700000000,
  status: "completed",
  file_counts: { completed: 3, total: 3 },
};

const catalog = (
  <VectorStoreManagement
    accessToken="reader"
    userID="reader"
    userRole="Admin"
    isViewOnly={false}
  />
);

afterEach(() => vi.unstubAllGlobals());

function mockGateway() {
  let available = true;
  let second = true;
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, window.location.origin);
    const auth = new Headers(init.headers).get("Authorization");
    if (auth === "Bearer other")
      return jsonResponse({ data: [], has_more: false });
    if (auth !== "Bearer reader") return jsonResponse({}, 401);
    if (pathname === "/vector_store/list")
      return jsonResponse({
        data: [
          {
            vector_store_id: "provider-id",
            vector_store_name: "Provider store",
            custom_llm_provider: "openai",
          },
          {
            vector_store_id: store.id,
            vector_store_name: "Duplicate",
            custom_llm_provider: "openai",
          },
        ],
      });
    if (pathname === "/vector_store/info")
      return jsonResponse({
        vector_store: {
          vector_store_id: "provider-id",
          vector_store_name: "Provider store",
          custom_llm_provider: "openai",
        },
      });
    if (pathname === "/v1/vector_stores") {
      if (!available) return jsonResponse({}, 403);
      if (!second) return jsonResponse({ data: [store], has_more: false });
      if (searchParams.get("after") === store.id)
        return jsonResponse({
          data: [{ ...store, id: "vs_second", name: "Operations" }],
          has_more: false,
        });
      return jsonResponse({ data: [store], has_more: true, last_id: store.id });
    }
    if (
      pathname === "/v1/vector_stores/vs_second/search" &&
      init.method === "POST" &&
      JSON.parse(String(init.body)).query === "When?"
    ) {
      return jsonResponse({
        data: [
          {
            filename: "hours.md",
            score: 0.75,
            content: [{ type: "text", text: "Open Tuesday" }],
          },
        ],
      });
    }
    return jsonResponse({ data: [], credentials: [] });
  });
  return {
    deny: () => {
      available = false;
    },
    removeSecond: () => {
      second = false;
    },
  };
}

it("lists both sources once and searches a second-page store from its native details", async () => {
  const user = userEvent.setup();
  mockGateway();
  renderWithProviders(catalog);
  expect(
    screen.getByRole("tab", { name: "Manage Vector Stores" }),
  ).toHaveAttribute("aria-selected", "true");
  expect(await screen.findByText("Engineering")).toBeInTheDocument();
  expect(screen.getByText("Operations")).toBeInTheDocument();
  expect(screen.getByText("Provider store")).toBeInTheDocument();
  expect(screen.queryByText("Duplicate")).not.toBeInTheDocument();
  expect(screen.getAllByText("3 / 3")).toHaveLength(2);
  await user.click(screen.getByRole("button", { name: "vs_second" }));
  expect(
    screen.queryByRole("button", { name: "Edit Vector Store" }),
  ).not.toBeInTheDocument();
  await user.click(screen.getByRole("tab", { name: "Test Vector Store" }));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "When?" } });
  await user.click(screen.getByRole("button", { name: "Search" }));
  await user.click(await screen.findByText("Result 1"));
  expect(screen.getByText("Open Tuesday")).toBeInTheDocument();
});

it("keeps registry writes off API rows and drops stale results on refresh", async () => {
  const user = userEvent.setup();
  const { deny, removeSecond } = mockGateway();
  renderWithProviders(catalog);
  await screen.findByText("Operations");
  await user.click(screen.getByTestId("vector-store-actions-vs_second"));
  for (const name of ["Edit", "Delete"]) {
    expect(await screen.findByRole("menuitem", { name })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  }
  await user.click(screen.getByText("Copy vector store ID"));
  expect(await window.navigator.clipboard.readText()).toBe("vs_second");
  await user.click(screen.getByRole("tab", { name: "Test Vector Store" }));
  await user.click(screen.getByPlaceholderText("Select a vector store"));
  await user.click(await screen.findByRole("option", { name: /Operations/ }));
  expect(screen.getByRole("button", { name: "Search" })).toBeVisible();
  removeSecond();
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await user.click(await screen.findByRole("combobox"));
  expect(
    await screen.findByRole("option", { name: /Engineering/ }),
  ).toBeVisible();
  expect(
    screen.queryByRole("option", { name: /Provider store|Operations/ }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Search" }),
  ).not.toBeInTheDocument();
  await user.keyboard("{Escape}");
  deny();
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await user.click(screen.getByRole("tab", { name: "Manage Vector Stores" }));
  expect(await screen.findByText("Provider store")).toBeInTheDocument();
  expect(screen.queryByText("Engineering")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "provider-id" }));
  expect(await screen.findByRole("tab", { name: "Details" })).toBeVisible();
  expect(
    screen.queryByRole("tab", { name: "Test Vector Store" }),
  ).not.toBeInTheDocument();
});

it("discards the previous caller's open details on an account change", async () => {
  const user = userEvent.setup();
  mockGateway();
  const { rerender } = renderWithProviders(catalog);
  await user.click(await screen.findByRole("button", { name: "vs_second" }));
  expect(await screen.findByRole("tab", { name: "Details" })).toBeVisible();
  rerender(
    <VectorStoreManagement
      accessToken="other"
      userID="other"
      userRole="Internal User"
      isViewOnly={false}
    />,
  );
  expect(screen.queryByText("Operations")).not.toBeInTheDocument();
  expect(
    screen.queryByRole("tab", { name: "Details" }),
  ).not.toBeInTheDocument();
  expect(await screen.findByText("No vector stores")).toBeInTheDocument();
});
