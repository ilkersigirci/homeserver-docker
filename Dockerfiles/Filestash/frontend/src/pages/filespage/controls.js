import { createElement, onDestroy } from "../../lib/skeleton/index.js";
import { isStarred } from "./shortcuts.js";
import icon from "./icons.js";

// Toolbar order. Menus draw a rule between the groups.
export const GROUPS = [
  ["preview", "download", "rename"],
  ["share", "move", "star", "tag", "locate", "unlist"],
  ["delete"],
];

export function button(label, action, glyph) {
  const el = document.createElement("button");
  el.type = "button";
  el.textContent = label;
  if (glyph) el.insertAdjacentHTML("afterbegin", icon(glyph));
  el.onclick = action;
  return el;
}

export function command(name, label, action, glyph = name) {
  const el = button(label, action, glyph);
  el.dataset.action = name;
  el.title = label;
  return el;
}

export function showStar(el, paths) {
  const on = paths.every(isStarred);
  const label = on ? "Remove from Starred" : "Add to Starred";
  // Replacing the icon under the pointer would swallow the click.
  if (el.title !== label) {
    el.replaceChildren(el.dataset.action ? label : "");
    el.insertAdjacentHTML("afterbegin", icon(on ? "starred" : "star"));
    el.title = label;
    el.setAttribute("aria-label", label);
  }
  return !on;
}

export function positionMenu(menu, x, y) {
  menu.style.left =
    Math.max(8, Math.min(x, innerWidth - menu.offsetWidth - 8)) + "px";
  menu.style.top =
    Math.max(8, Math.min(y, innerHeight - menu.offsetHeight - 8)) + "px";
}

// Native popovers handle light dismiss, Escape and focus return.
export function popover(shell, label) {
  const panel = createElement(
    '<div class="file-actions-menu" popover="auto"></div>',
  );
  panel.setAttribute("aria-label", label);
  shell.append(panel);
  onDestroy(() => panel.remove());
  return panel;
}
