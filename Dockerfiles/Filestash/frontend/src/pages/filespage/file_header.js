import rxjs, { effect } from "../../lib/rx.js";
import { createElement } from "../../lib/skeleton/index.js";
import { toHref } from "../../lib/skeleton/router.js";
import { forwardURLParams } from "../../lib/path.js";
import { get as getConfig } from "../../model/config.js";
import { isAdmin$ } from "../adminpage/model_admin_session.js";
import { currentBackend, currentShare } from "./cache.js";
import { refresh } from "./model_files.js";
import { getState$, setState } from "./state_config.js";
import { clearSelection } from "./state_selection.js";
import { setAction } from "./state_newthing.js";
import { listLabel, loadStarred } from "./shortcuts.js";
import { storageIcon, storagePicker } from "../connectpage/storage.js";
import icon from "./icons.js";

// Tabs share the session cookie. Only replace file lists, never an open editor.
const storage = new BroadcastChannel("filestash::storage");
storage.onmessage = ({ data }) => {
  if (data !== currentBackend() && document.getElementById("storage-menu"))
    location.replace(toHref("/files/"));
};
// A page restored by Back may have missed the switch while it was frozen.
window.addEventListener("pageshow", ({ persisted }) => {
  if (persisted && document.getElementById("storage-menu")) location.reload();
});

function installStorageSwitch(header) {
  const picker = storagePicker();
  if (!picker) return;
  storage.postMessage(currentBackend());
  const current = picker.querySelector("[aria-current]");
  const trigger =
    createElement(`<button type="button" popovertarget="storage-menu">
    ${storageIcon(current?.dataset.storage)}<span></span>${icon("chevron", 18)}
  </button>`);
  const name = current?.value;
  trigger.querySelector("span").textContent = name || "Storage";
  trigger.title = name ? "Switch storage · " + name : "Switch storage";
  trigger.setAttribute("aria-label", trigger.title);
  picker.id = "storage-menu";
  picker.popover = "auto";
  picker.querySelector("button:enabled").autofocus = true;
  header.querySelector('[data-do="refresh"]').before(trigger, picker);
}

function createHeader() {
  const header = createElement(`
    <header class="file-manager-header">
      <button type="button" data-do="sidebar" title="Main menu" aria-label="Main menu">
        ${icon("menu", 24)}
      </button>
      <a class="file-manager-home" data-link aria-label="File manager home">
        <svg viewBox="0 0 36 32" width="36" height="32" aria-hidden="true">
          <path fill="#1557ca" d="M1 5a4 4 0 0 1 4-4h9l5 5h12a4 4 0 0 1 4 4v16a4 4 0 0 1-4 4H5a4 4 0 0 1-4-4Z"/>
          <path fill="#bedaff" d="M5 9h26v12H5z"/>
          <path fill="#4285f4" d="M1 16a4 4 0 0 1 4-4h26a4 4 0 0 1 4 4v10a4 4 0 0 1-4 4H5a4 4 0 0 1-4-4Z"/>
        </svg>
        <span aria-hidden="true"></span>
      </a>
      <label class="file-manager-search">
        ${icon("search", 24)}
        <input type="search" aria-keyshortcuts="/" autocomplete="off">
        <kbd>/</kbd>
      </label>
      <button type="button" data-do="refresh" title="Refresh files" aria-label="Refresh files">
        ${icon("refresh", 24)}
      </button>
    </header>`);
  // Filestash offers no sign-out inside a frame.
  if (window.self === window.top) {
    if (!currentShare()) installStorageSwitch(header);
    const logout = createElement(
      `<a class="file-manager-logout" data-link title="Sign out" aria-label="Sign out">${icon("logout", 24)}</a>`,
    );
    logout.href = toHref("/logout");
    header.append(logout);
  }
  return header;
}

// Filestash clears a page some frames before it draws the next one. The
// shell stays, so the header and the title stay in it until then. The
// styles of the whole page hang on the header.
export default function installHeader(shell, list) {
  let header = shell.querySelector(":scope > .file-manager-header");
  if (!header) shell.prepend((header = createHeader()));
  const reload = header.querySelector("[data-do=refresh]");
  header.querySelector("a").href = forwardURLParams(toHref("/files/"), [
    "share",
  ]);
  reload.onclick = () => {
    loadStarred(true);
    refresh();
  };
  // Filestash keeps the collapse state. Proxy its own two controls.
  header.querySelector("[data-do=sidebar]").onclick = () =>
    (
      shell.querySelector(
        '[data-bind="sidebar"]:not(.hidden) img[alt="close"]',
      ) || shell.querySelector('img[alt="sidebar-open"]')
    )?.click();
  // Only the verified group can receive an admin session in SSO-only mode.
  // The console has its own router, so use a regular same-window link.
  const admin =
    header.querySelector(".file-manager-admin") ||
    createElement(
      `<a class="file-manager-admin" title="Admin console" aria-label="Admin console">${icon("admin", 24)}</a>`,
    );
  admin.href = toHref("/admin/storage");
  effect(
    (getConfig("sso_only") && !currentShare()
      ? isAdmin$().pipe(rxjs.catchError(() => rxjs.of(false)))
      : rxjs.of(false)
    ).pipe(
      rxjs.tap((allowed) => {
        if (allowed !== true) admin.remove();
        else if (!admin.isConnected) reload.after(admin);
      }),
    ),
  );

  // Mirror a breadcrumb entry so the title takes its size from the theme.
  shell.querySelector(".list-title")?.remove();
  if (list) {
    const title = createElement(`
      <span class="list-title" role="heading" aria-level="1">
        <div class="component_path-element">
          <div class="li component_path-element-wrapper"><div class="label"><div></div></div></div>
        </div>
      </span>`);
    title.querySelector(".label div").textContent = listLabel(list);
    shell.querySelector("component-breadcrumb .ul")?.prepend(title);
  }

  const input = header.querySelector("input");
  const hint = list ? "Search in " + listLabel(list) : "Search this folder";
  input.placeholder = window.innerWidth < 500 ? "Search" : hint;
  input.setAttribute("aria-label", hint);
  input.parentElement.hidden =
    !getConfig("enable_search") || Boolean(currentShare());
  input.onfocus = () => setAction(null);
  input.oninput = () => {
    setState("search", input.value);
    clearSelection();
  };
  effect(
    getState$().pipe(
      rxjs.tap(({ search }) => {
        // Writing the same text again would move the caret to the end.
        if (input.value !== (search || "")) input.value = search || "";
      }),
    ),
  );
  return header;
}
