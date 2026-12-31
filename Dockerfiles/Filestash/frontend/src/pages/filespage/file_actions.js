import rxjs, { effect } from "../../lib/rx.js";
import { currentPath, extractPath, isDir } from "./helper.js";
import { files$ } from "./ctrl_filesystem.js";
import { hooks, refresh } from "./model_files.js";
import ajax from "../../lib/ajax.js";
import { createElement, onDestroy } from "../../lib/skeleton/index.js";
import { navigate, toHref } from "../../lib/skeleton/router.js";
import { forwardURLParams } from "../../lib/path.js";
import { get as getConfig } from "../../model/config.js";
import notification from "../../components/notification.js";
import { isAdmin$ } from "../adminpage/model_admin_session.js";
import cache, { currentShare } from "./cache.js";
import { getPermission, calculatePermission } from "./model_acl.js";
import { getState$, setState } from "./state_config.js";
import { expandSelection, clearSelection } from "./state_selection.js";
import { setAction } from "./state_newthing.js";
import {
  currentList,
  isStarred,
  listLabel,
  loadStarred,
  reloadList,
  searchList,
  setShortcut,
  shortcutsEnabled,
} from "./shortcuts.js";
import icon from "./icons.js";

// Toolbar order. Menus draw a rule between the groups.
const GROUPS = [
  ["download", "rename"],
  ["share", "move", "star", "tag", "locate", "unlist"],
  ["delete"],
];
const ROW = ".list > .view-list[href][data-selectable=true]";

function button(label, action, glyph) {
  const el = document.createElement("button");
  el.type = "button";
  el.textContent = label;
  if (glyph) el.insertAdjacentHTML("afterbegin", icon(glyph));
  el.onclick = action;
  return el;
}

function command(name, label, action, glyph = name) {
  const el = button(label, action, glyph);
  el.dataset.action = name;
  el.title = label;
  return el;
}

// Filestash's own commands are plain text.
function decorate(el) {
  if (!el.querySelector("svg"))
    el.insertAdjacentHTML("afterbegin", icon(el.dataset.action));
  el.title ||= el.textContent.trim();
  return el;
}

function showStar(el, paths) {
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

function positionMenu(menu, x, y) {
  menu.style.left =
    Math.max(8, Math.min(x, innerWidth - menu.offsetWidth - 8)) + "px";
  menu.style.top =
    Math.max(8, Math.min(y, innerHeight - menu.offsetHeight - 8)) + "px";
}

// Native popovers handle light dismiss, Escape and focus return.
function popover(shell, label) {
  const panel = createElement(
    '<div class="file-actions-menu" popover="auto"></div>',
  );
  panel.setAttribute("aria-label", label);
  shell.append(panel);
  onDestroy(() => panel.remove());
  return panel;
}

export default function installFileActions(toolbar, selectionLength$) {
  const shell = toolbar.closest(".component_filemanager_shell");
  const actions = toolbar.querySelector(".action.left");
  const list = currentList();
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
  header.querySelector("a").href = forwardURLParams(toHref("/files/"), [
    "share",
  ]);
  header.querySelector("[data-do=refresh]").onclick = () => {
    loadStarred(true);
    list ? reloadList(list) : refresh();
  };
  // Filestash keeps the collapse state. Proxy its own two controls.
  header.querySelector("[data-do=sidebar]").onclick = () =>
    (
      shell.querySelector(
        '[data-bind="sidebar"]:not(.hidden) img[alt="close"]',
      ) || shell.querySelector('img[alt="sidebar-open"]')
    )?.click();
  // Filestash offers no sign-out inside a frame.
  if (window.self === window.top) {
    const logout = createElement(
      `<a class="file-manager-logout" data-link title="Sign out" aria-label="Sign out">${icon("logout", 24)}</a>`,
    );
    logout.href = toHref("/logout");
    header.append(logout);
  }
  shell.prepend(header);

  // Only the verified group can receive an admin session in SSO-only mode.
  // The console has its own router, so use a regular same-window link.
  if (getConfig("sso_only") && !currentShare()) {
    const admin = createElement(
      `<a class="file-manager-admin" title="Admin console" aria-label="Admin console">${icon("admin", 24)}</a>`,
    );
    admin.href = toHref("/admin/storage");
    effect(
      isAdmin$().pipe(
        rxjs.catchError(() => rxjs.of(false)),
        rxjs.tap((allowed) => {
          if (allowed === true)
            header.querySelector("[data-do=refresh]").after(admin);
          else admin.remove();
        }),
      ),
    );
  }

  // Mirror a breadcrumb entry so the title takes its size from the theme.
  const title = createElement(`
    <span class="list-title" role="heading" aria-level="1">
      <div class="component_path-element">
        <div class="li component_path-element-wrapper"><div class="label"><div></div></div></div>
      </div>
    </span>
  `);
  if (list) {
    title.querySelector(".label div").textContent = listLabel(list);
    shell.querySelector("component-breadcrumb .ul")?.prepend(title);
  }

  const input = header.querySelector("input");
  const hint = list ? "Search in " + listLabel(list) : "Search this folder";
  input.placeholder = window.innerWidth < 410 ? "Search" : hint;
  input.setAttribute("aria-label", hint);
  const search = getConfig("enable_search");
  input.parentElement.hidden = !search;
  input.onfocus = () => setAction(null);
  // Both lists filter their own entries. Folders search the storage.
  input.oninput = () => {
    list ? searchList(input.value) : setState("search", input.value);
    clearSelection();
  };
  if (list) searchList("");

  // Sort and layout stay in reach while the list scrolls.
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
  const dates = { recent: "Opened", starred: "Added" };
  columns.children[1].textContent = dates[list] || "Modified";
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

  const move = command("move", "Move");
  move.title = "Move to folder (Shift+M)";
  move.setAttribute("aria-keyshortcuts", "Shift+M");
  const upload = command("upload", "Upload", () =>
    shell.querySelector("#mobilefileupload").click(),
  );
  const create = command("new", "New", null, "add");
  create.setAttribute("popovertarget", "file-menu-new");
  const createMenu = popover(shell, "New");
  createMenu.id = "file-menu-new";
  createMenu.onclick = () => createMenu.hidePopover();
  createMenu.ontoggle = ({ newState }) => {
    if (newState !== "open") return;
    if (!createMenu.childElementCount) return createMenu.hidePopover();
    // The sidebar and the toolbar each offer New. Only one is on screen.
    const opener = [
      ...document.querySelectorAll('[popovertarget="file-menu-new"]'),
    ].find((el) => !el.closest("aside.hidden") && el.getClientRects().length);
    const { left, bottom } = (opener || header).getBoundingClientRect();
    positionMenu(createMenu, left, bottom + 6);
    createMenu.querySelector("button")?.focus({ preventScroll: true });
  };
  // The sidebar links to the root and both lists. Offer them here when it
  // is hidden. CSS names the root, as it does in the sidebar.
  const lists = shortcutsEnabled()
    ? ["starred", "recent"].map((name) =>
        command(
          name,
          listLabel(name),
          () => navigate(toHref("/files/?list=" + name)),
          name === "starred" ? "star" : name,
        ),
      )
    : [];
  if (list) {
    lists.find((el) => el.dataset.action === list).disabled = true;
    const root = command(
      "root",
      "",
      () => navigate(toHref("/files/")),
      "drive",
    );
    root.append(createElement('<span class="root-label"></span>'));
    lists.unshift(root);
  }
  const selected = () => expandSelection().map(({ path }) => path);
  const star = command("star", "", () => {
    const paths = selected();
    setShortcut("starred", paths, !paths.every(isStarred));
    clearSelection();
  });
  const unlist = command(
    "unlist",
    "Remove from " + listLabel(list),
    () => {
      setShortcut(list, selected(), false);
      clearSelection();
    },
    "close",
  );
  const locate = command(
    "locate",
    "Show in folder",
    () => {
      const [parent] = extractPath(selected()[0]);
      const link = encodeURIComponent(parent).replaceAll("%2F", "/");
      navigate(toHref("/files" + link));
    },
    "folder",
  );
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

  let count = 0;
  // Filestash recycles rows while scrolling. Dress the new ones.
  const rows = new MutationObserver((records) => {
    if (list)
      for (const { addedNodes } of records)
        for (const row of addedNodes) {
          if (!row.matches?.(ROW)) continue;
          const [parent] = extractPath(row.dataset.path);
          const place = createElement(
            '<span class="component_location"></span>',
          );
          place.textContent = extractPath(parent)[1];
          place.title = parent;
          row.append(place);
        }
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
    header.remove();
    title.remove();
    shell.querySelector(".move-picker")?.remove();
  });

  // Filestash replaces both toolbars on selection changes. Run after its
  // renderer so the built-in commands and their permission checks stay intact.
  effect(
    rxjs
      .combineLatest(
        selectionLength$,
        getPermission(currentPath()),
        getState$(),
      )
      .pipe(
        rxjs.tap(([length, permissions, current]) => {
          count = length;
          state = current;
          if (!list) input.value = state.search || "";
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
          // Both lists show paths from several folders, kept under the root.
          const can = (action) =>
            !list && calculatePermission(currentPath(), action);
          quickRename.hidden = !can("rename");
          // Move the native commands, including their handlers, into New.
          const folder = actions.querySelector('[data-action="new-folder"]');
          if (!count && folder) {
            const file = actions.querySelector('[data-action="new-file"]');
            createMenu.replaceChildren();
            for (const command of [folder, file, upload]) {
              if (can(command.dataset.action))
                createMenu.append(decorate(command));
              else command.remove();
            }
            if (createMenu.childElementCount) actions.append(create);
            actions.append(...lists);
          }
          for (const el of shell.querySelectorAll(".sidebar-new"))
            el.disabled = !createMenu.childElementCount;
          if (!count) return;
          const paths = selected();
          const parents = new Set(paths.map((path) => extractPath(path)[0]));
          // Filestash edits within the open folder and deletes within one.
          const unsafe = list
            ? ["rename", "delete", "share"]
            : parents.size > 1
              ? ["delete"]
              : [];
          for (const name of unsafe)
            actions.querySelector(`[data-action="${name}"]`)?.remove();
          // Move starts from the open folder. Search and tag results span more.
          const sameFolder =
            !state.search && !new URLSearchParams(location.search).has("tag");
          move.onclick = () => {
            move.focus();
            chooseDestination(shell, permissions, state.show_hidden);
          };
          const extra = [
            [move, sameFolder && can("rename")],
            [star, shortcutsEnabled() && list !== "starred"],
            [locate, !!list && count === 1],
            [unlist, !!list],
          ];
          for (const [el, show] of extra)
            show ? actions.append(el) : el.remove();
          if (star.isConnected) showStar(star, paths);
          for (const name of GROUPS.flat()) {
            const el = actions.querySelector(`[data-action="${name}"]`);
            if (el) actions.append(decorate(el).closest("a") || el);
          }
          // Touch screens have no hover. Offer the row actions on the selection.
          if (count === 1)
            queueMicrotask(() =>
              showStrip(shell.querySelector(ROW + ".selected")),
            );
        }),
      ),
  );

  // Both lists span folders, so a drag or a dropped file has no target.
  if (list)
    for (const type of ["dragstart", "dragenter", "dragover", "drop"])
      document.addEventListener(
        type,
        (event) => {
          event.preventDefault();
          event.stopPropagation();
          if (event.dataTransfer) event.dataTransfer.dropEffect = "none";
        },
        options,
      );

  const focusRow = ({ target, pointerType }) =>
    pointerType !== "touch" && showStrip(target.closest?.(ROW));
  shell.addEventListener("pointerover", focusRow, options);
  shell.addEventListener("focusin", focusRow, options);

  window.addEventListener(
    "keydown",
    (event) => {
      // Replacing the folder list can move focus back to the document.
      // Keep Escape and Backspace from acting on the file manager below.
      if (
        shell.querySelector(
          ".move-picker[open], .file-actions-menu:popover-open",
        )
      ) {
        event.stopImmediatePropagation();
        return;
      }
      if (
        (event.target !== input &&
          event.target.closest?.(
            "input:not([type=checkbox]),textarea,[contenteditable]",
          )) ||
        document.querySelector("dialog[open],.component_modal")
      )
        return;
      if (
        event.key === "Escape" &&
        (event.target === input ||
          (input.value && !actions.querySelector('[data-action="download"]')))
      ) {
        input.value = "";
        input.oninput();
        input.blur();
      } else if (
        search &&
        ((event.key === "/" && event.target !== input) ||
          ((event.ctrlKey || event.metaKey) && event.key === "f"))
      ) {
        event.preventDefault();
        event.stopImmediatePropagation();
        input.select();
        input.focus();
      } else if (
        event.shiftKey &&
        event.target !== input &&
        event.key.toLowerCase() === "m" &&
        move.isConnected
      ) {
        event.preventDefault();
        move.click();
      }
    },
    options,
  );

  // Delegate through the grid because Filestash recycles rows when scrolling.
  function rowAction(event) {
    const item = event.target.closest?.(
      ".component_thing[href][data-selectable=true]",
    );
    const quick =
      event.type === "click"
        ? event.target.closest(".row-actions button")
        : null;
    if (
      !item ||
      (event.type === "click" &&
        !quick &&
        !event.target.closest(".component_action"))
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
    positionMenu(menu, event.clientX, event.clientY);
    menu.firstElementChild?.focus();
  }
  shell.addEventListener("contextmenu", rowAction, options);
  shell.addEventListener("click", rowAction, options);
}

// The normal listing opens a watch and the rename command announces each
// file. Use Filestash's one-shot API here and refresh once per batch.
async function request(action, params) {
  const url = "api/files/" + action + "?" + new URLSearchParams(params);
  const result = await ajax({
    url: forwardURLParams(url, ["share"]),
    method: action === "ls" ? "GET" : "POST",
    responseType: "json",
  }).toPromise();
  return result.responseJSON;
}

function checkDestination(target, listing, paths) {
  if (!listing.permissions || listing.permissions.can_move === false)
    return "This folder is read-only.";
  const names = new Set(listing.results.map(({ name }) => name));
  for (const path of paths) {
    const [parent, name] = extractPath(path);
    if (parent === target) return "Choose a different folder.";
    if (isDir(path) && target.startsWith(path))
      return "A folder cannot be moved inside itself.";
    if (names.has(name))
      return "Already here: " + name + ". Choose another folder.";
    names.add(name);
  }
  return "";
}

function chooseDestination(shell, permissions, showHidden) {
  const paths = expandSelection().map(({ path }) => path);
  if (!paths.length || shell.querySelector("dialog[open]")) return;
  const source = currentPath();
  const dialog = createElement(`
    <dialog class="move-picker" aria-labelledby="move-title">
      <h2 id="move-title"></h2>
      <nav aria-label="Destination path"></nav>
      <input type="search" placeholder="Filter folders" aria-label="Filter folders" hidden>
      <div class="move-folders"></div>
      <p role="status"></p>
      <footer>
        <button data-new>New folder</button>
        <button data-cancel>Cancel</button>
        <button data-submit disabled>Move here</button>
      </footer>
    </dialog>`);
  const title =
    paths.length === 1
      ? "“" + extractPath(paths[0])[1] + "”"
      : paths.length + " items";
  dialog.querySelector("h2").textContent = "Move " + title;
  const crumbs = dialog.querySelector("nav");
  const filter = dialog.querySelector("input");
  const folders = dialog.querySelector(".move-folders");
  const message = dialog.querySelector("p");
  const create = dialog.querySelector("[data-new]");
  const cancel = dialog.querySelector("[data-cancel]");
  const submit = dialog.querySelector("[data-submit]");
  let target,
    busy = false,
    created = false,
    revision = 0;
  shell.append(dialog);
  dialog.showModal();
  cancel.onclick = () => dialog.close();
  dialog.onclose = () => {
    dialog.remove();
    if (created && !busy) {
      clearSelection();
      refresh();
    }
  };

  dialog.oncancel = (event) => {
    if (busy) event.preventDefault();
  };

  const byName = new Intl.Collator(undefined, { numeric: true });
  const selected = new Set(paths);
  function showFolders(path, files) {
    const names = files
      .filter(
        (f) =>
          f.type === "directory" &&
          !f.loading &&
          (showHidden || !f.name.startsWith(".")),
      )
      .map((f) => f.name)
      .sort(byName.compare);
    filter.hidden = names.length <= 8;
    filter.oninput = () => {
      const query = filter.value.toLocaleLowerCase();
      const matches = query
        ? names.filter((name) => name.toLocaleLowerCase().includes(query))
        : names;
      folders.replaceChildren();
      folders.scrollTop = 0;
      if (!matches.length)
        folders.textContent = query ? "No matching folders" : "No subfolders";
      let offset = 0;
      function addPage() {
        for (const name of matches.slice(offset, offset + 100)) {
          const next = path + name + "/";
          const row = button(name, () => browse(next));
          row.setAttribute("aria-label", name);
          row.disabled = selected.has(next);
          folders.append(row);
        }
        offset += 100;
        if (offset < matches.length) {
          const more = button("Show more", () => {
            more.remove();
            addPage();
          });
          more.dataset.more = "";
          folders.append(more);
        }
      }
      addPage();
    };
    filter.oninput();
  }

  async function browse(path, initial) {
    const id = ++revision;
    target = path;
    create.disabled = submit.disabled = true;
    message.textContent = "Loading…";
    filter.hidden = true;
    filter.value = "";
    folders.replaceChildren();
    crumbs.replaceChildren(button("My files", () => browse("/")));
    let parent = "/";
    for (const name of path.split("/").filter(Boolean)) {
      const next = parent + name + "/";
      crumbs.append(button(name, () => browse(next)));
      parent = next;
    }
    crumbs.lastElementChild.setAttribute("aria-current", "location");
    crumbs.scrollLeft = crumbs.scrollWidth;
    try {
      const listing = initial || (await request("ls", { path }));
      if (id !== revision || !dialog.open) return;
      showFolders(path, listing.results);
      message.textContent =
        path === source
          ? "Choose a different folder."
          : checkDestination(path, listing, paths);
      submit.disabled = !!message.textContent;
      create.disabled =
        !listing.permissions ||
        listing.permissions.can_create_directory === false;
    } catch (error) {
      if (id === revision) message.textContent = error.message;
    }
  }

  create.onclick = async () => {
    const name = window.prompt("New folder name")?.trim();
    if (!name) return;
    if ([".", ".."].includes(name) || /[\\/]/.test(name)) {
      message.textContent = "Enter a folder name without slashes.";
      return;
    }
    const parent = target;
    const path = parent + name + "/";
    const id = revision;
    create.disabled = submit.disabled = true;
    try {
      await request("mkdir", { path });
      created = true;
      await cache().remove(parent);
      if (!dialog.open) refresh();
      if (id === revision && dialog.open) browse(path);
    } catch (error) {
      if (id === revision) {
        await browse(target);
        message.textContent = error.message;
      }
    }
  };

  submit.onclick = async () => {
    busy = true;
    filter.disabled = true;
    dialog.querySelectorAll("button").forEach((el) => (el.disabled = true));
    let moved = 0;
    try {
      // Recheck before moving any item. Only the local backend can also
      // guarantee no replacement during the rename itself.
      const problem = checkDestination(
        target,
        await request("ls", { path: target }),
        paths,
      );
      if (problem) throw new Error(problem);
      for (const from of paths) {
        if (!dialog.isConnected)
          throw new Error("Navigation interrupted the move.");
        message.textContent =
          "Moving " + (moved + 1) + " of " + paths.length + "…";
        const to = target + extractPath(from)[1] + (isDir(from) ? "/" : "");
        await request("mv", { from, to });
        moved++;
        // Replay the confirmed change as the built-in file watcher does.
        // A refresh alone leaves newly uploaded files in the virtual listing.
        hooks.watch.emit({ op: "mv", path: from, target: to });
      }
      notification.info(
        "Moved " +
          title +
          " to " +
          (target === "/" ? "My files" : extractPath(target)[1]),
      );
    } catch (error) {
      notification.error(
        "Moved " + moved + " of " + paths.length + ". " + error.message,
      );
    } finally {
      dialog.close();
      clearSelection();
      await Promise.all([cache().remove(source), cache().remove(target)]);
      refresh();
    }
  };
  // The current folder is already on screen and can never be a destination.
  browse(source, { results: files$.value, permissions });
}
