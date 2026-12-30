import rxjs, { effect } from "../../lib/rx.js";
import { currentPath, extractPath, isDir } from "./helper.js";
import { files$ } from "./ctrl_filesystem.js";
import { hooks, refresh } from "./model_files.js";
import ajax from "../../lib/ajax.js";
import { createElement, onDestroy } from "../../lib/skeleton/index.js";
import { toHref } from "../../lib/skeleton/router.js";
import { forwardURLParams } from "../../lib/path.js";
import { get as getConfig } from "../../model/config.js";
import notification from "../../components/notification.js";
import { isAdmin$ } from "../adminpage/model_admin_session.js";
import cache, { currentShare } from "./cache.js";
import { getPermission, calculatePermission } from "./model_acl.js";
import { getState$, setState } from "./state_config.js";
import { expandSelection, clearSelection } from "./state_selection.js";
import { setAction } from "./state_newthing.js";
import { showShortcuts, star } from "./shortcuts.js";

function button(label, action) {
  const el = document.createElement("button");
  el.type = "button";
  el.textContent = label;
  el.onclick = action;
  return el;
}

function positionMenu(menu, x, y) {
  menu.style.left =
    Math.max(8, Math.min(x, innerWidth - menu.offsetWidth - 8)) + "px";
  menu.style.top =
    Math.max(8, Math.min(y, innerHeight - menu.offsetHeight - 8)) + "px";
}

// Native popovers handle light dismiss, Escape and focus return.
function menuButton(shell, name, label, icon) {
  const trigger = button(label);
  trigger.dataset.action = name;
  trigger.title = label;
  trigger.insertAdjacentHTML(
    "afterbegin",
    `
    <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d="${icon}"/>
    </svg>`,
  );
  const panel = createElement(
    '<div class="file-actions-menu" popover="auto"></div>',
  );
  panel.setAttribute("aria-label", label);
  panel.id = "file-menu-" + name;
  trigger.setAttribute("popovertarget", panel.id);
  if (name !== "new") panel.classList.add("shortcuts");
  panel.ontoggle = async ({ newState }) => {
    if (newState !== "open") return;
    const { left, bottom } = trigger.getBoundingClientRect();
    if (name !== "new") {
      const loading = showShortcuts(panel, name);
      positionMenu(panel, left, bottom + 6);
      await loading;
      if (!panel.matches(":popover-open")) return;
    }
    positionMenu(panel, left, bottom + 6);
    panel.querySelector("button, a")?.focus({ preventScroll: true });
  };
  shell.append(panel);
  onDestroy(() => panel.remove());
  return { trigger, panel };
}

export default function installFileActions(toolbar, selectionLength$) {
  const shell = toolbar.closest(".component_filemanager_shell");
  const actions = toolbar.querySelector(".action.left");
  const header = createElement(`
    <header class="file-manager-header">
      <a class="file-manager-home" data-link aria-label="File manager home">
        <svg viewBox="0 0 36 32" width="36" height="32" aria-hidden="true">
          <path fill="#1557ca" d="M1 5a4 4 0 0 1 4-4h9l5 5h12a4 4 0 0 1 4 4v16a4 4 0 0 1-4 4H5a4 4 0 0 1-4-4Z"/>
          <path fill="#bedaff" d="M5 9h26v12H5z"/>
          <path fill="#4285f4" d="M1 16a4 4 0 0 1 4-4h26a4 4 0 0 1 4 4v10a4 4 0 0 1-4 4H5a4 4 0 0 1-4-4Z"/>
        </svg>
        <span aria-hidden="true"></span>
      </a>
      <label class="file-manager-search">
        <svg viewBox="0 0 24 24" width="22" height="22" stroke="currentColor" fill="none" stroke-width="2" aria-hidden="true">
          <circle cx="10" cy="10" r="7"/><path d="m15 15 6 6"/>
        </svg>
        <input type="search" placeholder="Search this folder" aria-label="Search this folder" aria-keyshortcuts="/" autocomplete="off">
        <kbd>/</kbd>
      </label>
      <button title="Refresh files" aria-label="Refresh files">
        <svg viewBox="0 0 24 24" width="22" height="22" stroke="currentColor" fill="none" stroke-width="2" aria-hidden="true">
          <path d="M20 10a8 8 0 1 0 0 5M20 4v6h-6"/>
        </svg>
      </button>
    </header>`);
  header.querySelector("a").href = forwardURLParams(toHref("/files/"), [
    "share",
  ]);
  header.querySelector("button").onclick = refresh;
  shell.prepend(header);

  // Only the verified group can receive an admin session in SSO-only mode.
  // The console has its own router, so use a regular same-window link.
  if (getConfig("sso_only") && !currentShare()) {
    const admin = createElement(`
      <a class="file-manager-admin" href="${toHref("/admin/storage")}" aria-label="Admin console">
        <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round" aria-hidden="true">
          <path d="M12 2 3.5 5.5V11q0 7 8.5 11 8.5-4 8.5-11V5.5Z"/><path d="m8 12 3 3 5-6"/>
        </svg>
        Admin
      </a>`);
    effect(
      isAdmin$().pipe(
        rxjs.catchError(() => rxjs.of(false)),
        rxjs.tap((allowed) => {
          if (allowed === true) header.append(admin);
          else admin.remove();
        }),
      ),
    );
  }

  const input = header.querySelector("input");
  if (window.innerWidth < 410) input.placeholder = "Search";
  const search = getConfig("enable_search");
  input.parentElement.hidden = !search;
  input.onfocus = () => setAction(null);
  input.oninput = () => {
    setState("search", input.value);
    clearSelection();
  };

  const move = button("Move");
  move.dataset.action = "move";
  move.title = "Move to folder (Shift+M)";
  move.setAttribute("aria-keyshortcuts", "Shift+M");
  const upload = button("Upload", () =>
    shell.querySelector("#mobilefileupload").click(),
  );
  upload.dataset.action = "upload";
  const { trigger: create, panel: createMenu } = menuButton(
    shell,
    "new",
    "New",
    "M12 3v18M3 12h18",
  );
  createMenu.onclick = () => createMenu.hidePopover();
  const shortcuts = currentShare()
    ? []
    : [
        menuButton(
          shell,
          "starred",
          "Starred",
          "m12 3 2.9 5.9 6.6 1-4.8 4.6 1.1 6.5L12 18l-5.8 3 1.1-6.5-4.8-4.6 6.6-1Z",
        ),
        menuButton(
          shell,
          "recent",
          "Recent",
          "M3 12a9 9 0 1 0 9-9 9 9 0 0 0-8 5M3 3v5h5M12 7v5l3 2",
        ),
      ];
  const addStar = button("Star", () => {
    star(expandSelection()[0].path);
    clearSelection();
  });
  addStar.dataset.action = "star";
  addStar.title = "Add to Starred";
  const menu = createElement(
    '<div class="file-actions-menu" popover="auto"></div>',
  );
  shell.append(menu);
  const controller = new AbortController();
  const options = { capture: true, signal: controller.signal };
  onDestroy(() => {
    controller.abort();
    header.remove();
    menu.remove();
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
        rxjs.tap(([selected, permissions, state]) => {
          input.value = state.search || "";
          // Move the native commands, including their handlers, into New.
          const folder = actions.querySelector('[data-action="new-folder"]');
          if (!selected && folder) {
            const file = actions.querySelector('[data-action="new-file"]');
            createMenu.replaceChildren();
            for (const command of [folder, file, upload]) {
              if (calculatePermission(currentPath(), command.dataset.action))
                createMenu.append(command);
              else command.remove();
            }
            if (createMenu.childElementCount) actions.append(create);
            actions.append(...shortcuts.map((item) => item.trigger));
          }
          if (selected === 1 && shortcuts.length && !addStar.isConnected)
            actions.prepend(addStar);
          // Native range selection assumes one parent directory. Mixed path
          // results from search and tags cannot safely use that assumption.
          if (
            selected &&
            !state.search &&
            !new URLSearchParams(location.search).has("tag") &&
            calculatePermission(currentPath(), "rename")
          ) {
            move.onclick = () => {
              move.focus();
              chooseDestination(shell, permissions, state.show_hidden);
            };
            if (!move.isConnected) actions.prepend(move);
          } else {
            move.remove();
          }
        }),
      ),
  );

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
  function openMenu(event) {
    const item = event.target.closest(
      ".component_thing[href][data-selectable=true]",
    );
    if (
      !item ||
      (event.type === "click" && !event.target.closest(".component_action"))
    )
      return;
    event.preventDefault();
    event.stopPropagation();
    if (!item.classList.contains("selected")) {
      clearSelection();
      item.querySelector(".component_checkbox").click();
    }
    menu.replaceChildren();
    for (const command of actions.querySelectorAll("button[data-action]")) {
      if (!command.getClientRects().length) continue;
      menu.append(
        button(command.textContent.trim(), () => {
          menu.hidePopover();
          command.click();
        }),
      );
    }
    menu.showPopover();
    positionMenu(menu, event.clientX, event.clientY);
    menu.firstElementChild?.focus();
  }
  shell.addEventListener("contextmenu", openMenu, options);
  shell.addEventListener("click", openMenu, options);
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
