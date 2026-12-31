import rxjs, { effect } from "../../lib/rx.js";
import { createElement } from "../../lib/skeleton/index.js";
import { getState$, setState } from "./state_config.js";
import { clearSelection } from "./state_selection.js";
import icon from "./icons.js";

const DATES = { recent: "Opened", starred: "Added" };

// Sort and layout stay in reach while the list scrolls.
export default function installListHeader(shell, list) {
  const columns = createElement(`
    <div class="list-header" role="toolbar" aria-label="Sort and layout">
      <button type="button" data-sort="name" title="Sort by name">Name</button>
      <button type="button" data-sort="date" title="Sort by date"></button>
      <button type="button" data-sort="size" title="Sort by size">Size</button>
      <span class="view-switch" role="group" aria-label="Layout">
        <button type="button" data-view="list" title="List layout" aria-label="List layout">
          ${icon("check", 18)}${icon("list")}
        </button>
        <button type="button" data-view="grid" title="Grid layout" aria-label="Grid layout">
          ${icon("check", 18)}${icon("grid")}
        </button>
      </span>
    </div>`);
  columns.children[1].textContent = DATES[list] || "Modified";
  if (list) {
    columns.dataset.list = list;
    columns.children[2].textContent = "Location";
  }
  for (const el of columns.querySelectorAll("[data-sort]"))
    el.insertAdjacentHTML("beforeend", icon("sort", 18));
  let state = {};
  columns.onclick = ({ target }) => {
    const { view, sort } = target.closest("button")?.dataset || {};
    if (view) return setState("view", view);
    if (!sort) return;
    // Filestash tracks a selection by position, which sorting changes.
    clearSelection();
    if (state.sort !== sort) setState("sort", sort, "order", "asc");
    else if (state.order !== "des") setState("order", "des");
    else setState("sort", "type", "order", "asc");
  };
  shell.querySelector(".component_filesystem").prepend(columns);

  effect(
    getState$().pipe(
      rxjs.tap((current) => {
        state = current;
        columns.dataset.view = state.view;
        for (const el of columns.querySelectorAll("[data-sort]")) {
          // Filestash keeps the order of both lists and of search results.
          el.disabled = !!list || !!state.search;
          // Filestash lists the newest and largest first when ascending.
          const up = (el.dataset.sort === "name") === (state.order !== "des");
          const active = !el.disabled && el.dataset.sort === state.sort;
          el.dataset.arrow = active ? (up ? "up" : "down") : "";
          el.setAttribute(
            "aria-label",
            el.title + (active ? (up ? ", ascending" : ", descending") : ""),
          );
        }
        for (const el of columns.querySelectorAll("[data-view]"))
          el.setAttribute("aria-pressed", el.dataset.view === state.view);
      }),
    ),
  );
}
