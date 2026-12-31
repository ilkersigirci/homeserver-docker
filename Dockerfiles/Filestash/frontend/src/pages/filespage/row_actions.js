import { createElement, onDestroy } from "../../lib/skeleton/index.js";
import { get as getConfig } from "../../model/config.js";
import { currentShare } from "./cache.js";
import { extractPath } from "./helper.js";
import { clearSelection } from "./state_selection.js";
import { loadStarred, setShortcut, shortcutsEnabled } from "./shortcuts.js";
import { GROUPS, button, popover, positionMenu, showStar } from "./controls.js";

const THING = ".component_thing[href][data-selectable=true]";
const ROW = ".list > .view-list[href][data-selectable=true]";

// The strip, the three dots and the context menu of a row all press the
// toolbar's own commands, so permissions are checked in one place. The
// toolbar calls the returned function when the selection changes.
export default function installRowActions(shell, actions, list) {
  const menu = popover(shell, "File actions");
  const strip = createElement('<span class="row-actions"></span>');
  for (const name of ["share", "download", "rename", "star"]) {
    const el = button("", null, name);
    el.dataset.quick = name;
    el.title = name[0].toUpperCase() + name.slice(1);
    el.setAttribute("aria-label", el.title);
    strip.append(el);
  }
  const [quickShare, , quickRename, quickStar] = strip.children;
  // Filestash resolves a share against the open folder, which a list is not.
  quickShare.hidden = !getConfig("enable_share") || !!currentShare() || !!list;
  quickStar.hidden = !shortcutsEnabled();
  function showStrip(row) {
    if (!row) return;
    showStar(quickStar, [row.dataset.path]);
    if (strip.parentElement !== row) row.append(strip);
  }
  loadStarred();

  function dress(row) {
    const more = row.matches?.(THING) && row.querySelector(".component_action");
    if (!more) return;
    // Filestash draws the three dots as a bare element. Let the keyboard in.
    more.tabIndex = 0;
    more.setAttribute("role", "button");
    more.setAttribute("aria-label", "More actions");
    if (!list || !row.matches(ROW)) return;
    const [parent] = extractPath(row.dataset.path);
    const place = createElement('<span class="component_location"></span>');
    place.textContent = extractPath(parent)[1];
    place.title = parent;
    row.append(place);
  }

  let count = 0;
  // Filestash recycles rows while scrolling. Dress the new ones.
  const rows = new MutationObserver((records) => {
    for (const { addedNodes } of records) addedNodes.forEach(dress);
    if (count === 1) showStrip(shell.querySelector(ROW + ".selected"));
  });
  rows.observe(shell.querySelector(".component_filesystem .list"), {
    childList: true,
  });

  const controller = new AbortController();
  const options = { capture: true, signal: controller.signal };
  onDestroy(() => {
    controller.abort();
    rows.disconnect();
  });

  const focusRow = ({ target, pointerType }) =>
    pointerType !== "touch" && showStrip(target.closest?.(ROW));
  shell.addEventListener("pointerover", focusRow, options);
  shell.addEventListener("focusin", focusRow, options);

  // Delegate through the grid because Filestash recycles rows when scrolling.
  function rowAction(event) {
    const item = event.target.closest?.(THING);
    const quick =
      event.type === "click"
        ? event.target.closest(".row-actions button")
        : null;
    const more = event.target.closest?.(".component_action");
    if (
      !item ||
      (event.type === "click" && !quick && !more) ||
      (event.type === "keydown" &&
        !(more && ["Enter", " "].includes(event.key)))
    )
      return;
    event.preventDefault();
    event.stopPropagation();
    const { path } = item.dataset;
    if (quick?.dataset.quick === "star") {
      // Removing a row moves the ones a selection points at.
      if (list === "starred") clearSelection();
      setShortcut("starred", [path], showStar(quick, [path])).then(() => {
        // The strip may have moved to another row meanwhile.
        const row = quick.closest(ROW);
        if (row) showStar(quick, [row.dataset.path]);
      });
      return;
    }
    // A row action applies to its own row. The menu keeps a wider selection.
    const own = item.classList.contains("selected");
    if (quick ? !own || count !== 1 : !own) {
      clearSelection();
      item.querySelector(".component_checkbox").click();
    }
    if (quick) {
      actions
        .querySelector(`button[data-action="${quick.dataset.quick}"]`)
        ?.click();
      return;
    }
    menu.replaceChildren();
    let group;
    for (const command of actions.querySelectorAll("button[data-action]")) {
      if (!command.getClientRects().length) continue;
      const next = GROUPS.findIndex((names) =>
        names.includes(command.dataset.action),
      );
      if (menu.childElementCount && next !== group)
        menu.append(document.createElement("hr"));
      group = next;
      const entry = button(command.textContent.trim(), () => {
        menu.hidePopover();
        command.click();
      });
      entry.prepend(command.querySelector("svg").cloneNode(true));
      menu.append(entry);
    }
    menu.showPopover();
    // The keyboard has no pointer. Open below the three dots.
    const { left, bottom } = (more || item).getBoundingClientRect();
    positionMenu(menu, event.clientX ?? left, event.clientY ?? bottom);
    menu.firstElementChild?.focus();
  }
  shell.addEventListener("contextmenu", rowAction, options);
  shell.addEventListener("click", rowAction, options);
  shell.addEventListener("keydown", rowAction, options);

  return (length, rename) => {
    count = length;
    quickRename.hidden = !rename;
    // Touch screens have no hover. Offer the row actions on the selection.
    if (count === 1)
      queueMicrotask(() => showStrip(shell.querySelector(ROW + ".selected")));
  };
}
