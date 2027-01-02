import rxjs, { effect } from "../../lib/rx.js";
import { currentPath, extractPath } from "./helper.js";
import { createLink, files$ } from "./ctrl_filesystem.js";
import { previewURL, workspace } from "./workspace.js";
import { onDestroy } from "../../lib/skeleton/index.js";
import { navigate, toHref } from "../../lib/skeleton/router.js";
import { get as getConfig } from "../../model/config.js";
import { currentShare } from "./cache.js";
import { getPermission, calculatePermission } from "./model_acl.js";
import { getState$ } from "./state_config.js";
import { expandSelection, clearSelection } from "./state_selection.js";
import {
  currentList,
  isStarred,
  listLabel,
  setShortcut,
  shortcutsEnabled,
} from "./shortcuts.js";
import {
  GROUPS,
  command,
  popover,
  positionMenu,
  showStar,
} from "./controls.js";
import installHeader from "./file_header.js";
import installListHeader from "./list_header.js";
import installRowActions from "./row_actions.js";
import chooseDestination from "./move_picker.js";
import icon from "./icons.js";

// A click on any of these keeps the selection.
const CONTROLS =
  "a, button, input, label, dialog, [popover], .component_submenu, .list-header, .component_newitem, .component_upload";

// Whether the last folder with known permissions offered nothing to create.
// A share link rarely does.
let lastNone = !!currentShare();

// Filestash's own commands are plain text.
function decorate(el) {
  if (!el.querySelector("svg"))
    el.insertAdjacentHTML("afterbegin", icon(el.dataset.action));
  el.title ||= el.textContent.trim();
  return el;
}

export default function installFileActions(toolbar, selectionLength$) {
  const shell = toolbar.closest(".component_filemanager_shell");
  const actions = toolbar.querySelector(".action.left");
  const list = currentList();
  // The address changes before this page closes. Keep to its own folder.
  const here = currentPath();
  const header = installHeader(shell, list);
  const input = header.querySelector("input");
  installListHeader(shell, list);
  const showRows = installRowActions(shell, actions, list);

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
  // New can be pressed before Filestash knows what the folder allows.
  createMenu.onbeforetoggle = (event) => {
    if (event.newState === "open" && !createMenu.childElementCount)
      event.preventDefault();
  };
  createMenu.ontoggle = ({ newState }) => {
    if (newState !== "open") return;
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
    root.insertAdjacentHTML("beforeend", '<span class="root-label"></span>');
    lists.unshift(root);
  }
  const selected = () => expandSelection().map(({ path }) => path);
  const preview = command("preview", "Preview in Filestash");
  const star = command("star", "", () => {
    const paths = selected();
    setShortcut("starred", paths, !paths.every(isStarred));
    clearSelection();
  });
  const unlist = command(
    "unlist",
    `Remove from ${listLabel(list)}`,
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
      const { link } = createLink({ type: "directory", path: parent });
      navigate(toHref("/" + link));
    },
    "folder",
  );

  let count = 0;
  const controller = new AbortController();
  const options = { capture: true, signal: controller.signal };
  onDestroy(() => {
    controller.abort();
    box.disconnect();
    shell.querySelector(".move-picker")?.remove();
  });

  // Filestash replaces both toolbars on selection changes. Run after its
  // renderer so the built-in commands and their permission checks stay intact.
  effect(
    rxjs.combineLatest(selectionLength$, getPermission(here), getState$()).pipe(
      rxjs.tap(([length, permissions, state]) => {
        count = length;
        // Both lists show paths from several folders, kept under the root.
        const can = (action) => !list && calculatePermission(here, action);
        showRows(count, can("rename"));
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
        }
        // A search deep link never lists the folder to learn its permissions.
        const none =
          list || permissions
            ? !createMenu.childElementCount
            : !!state.search || lastNone;
        if (permissions && !list) lastNone = none;
        createMenu.toggleAttribute("data-none", none);
        for (const el of shell.querySelectorAll(".sidebar-new"))
          el.disabled = none;
        if (!count) {
          // The header and the list header replace the native controls.
          toolbar.querySelector(".action.right").replaceChildren();
          if (folder && !none) actions.append(create);
          if (folder) actions.append(...lists);
          return;
        }
        const paths = selected();
        // Find the entry even if virtual scrolling has recycled its row.
        const doc =
          count === 1 &&
          paths[0].endsWith(".pdf") &&
          files$.value?.find(
            (file) => (file.path || here + file.name) === paths[0],
          );
        const info = doc && workspace(doc.name, doc.metadata?.google);
        if (info) {
          const { link } = createLink(doc, here);
          preview.onclick = () => navigate(previewURL(link, info.google));
        }
        const [parent] = extractPath(paths[0]);
        // Filestash edits within the open folder and deletes within one.
        const unsafe = list
          ? ["rename", "delete", "share"]
          : paths.some((path) => extractPath(path)[0] !== parent)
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
          [preview, !!info],
          [move, sameFolder && can("rename")],
          [star, shortcutsEnabled() && list !== "starred"],
          [locate, !!list && count === 1],
          [unlist, !!list],
        ];
        for (const [el, show] of extra) show ? actions.append(el) : el.remove();
        if (star.isConnected) showStar(star, paths);
        for (const name of GROUPS.flat()) {
          const el = actions.querySelector(`[data-action="${name}"]`);
          if (el) actions.append(decorate(el).closest("a") || el);
        }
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

  // A click on empty space lets go of the selection, as file managers do.
  // The click that ends a dragged box keeps what the box took, and the one
  // that closes a menu does only that.
  let pressed = false;
  let boxed = false;
  const box = new MutationObserver(
    ([{ target }]) => (boxed ||= target.style.display === "block"),
  );
  shell.addEventListener(
    "pointerdown",
    () => {
      pressed = !shell.querySelector(".file-actions-menu:popover-open");
      boxed = false;
      const el = shell.querySelector('[data-target="dragselect"]');
      if (el) box.observe(el, { attributeFilter: ["style"] });
    },
    options,
  );
  shell.addEventListener(
    "click",
    ({ target }) => {
      if (
        count &&
        pressed &&
        !boxed &&
        target.closest("main, component-breadcrumb") &&
        !target.closest(CONTROLS)
      )
        clearSelection();
    },
    { signal: controller.signal },
  );

  const search = getConfig("enable_search") && !currentShare();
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
}
