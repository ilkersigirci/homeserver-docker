import { currentPath, extractPath, isDir } from "./helper.js";
import { files$ } from "./ctrl_filesystem.js";
import { hooks, refresh } from "./model_files.js";
import ajax from "../../lib/ajax.js";
import { createElement } from "../../lib/skeleton/index.js";
import { forwardURLParams } from "../../lib/path.js";
import notification from "../../components/notification.js";
import cache from "./cache.js";
import { expandSelection, clearSelection } from "./state_selection.js";
import { button } from "./controls.js";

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

export default function chooseDestination(shell, permissions, showHidden) {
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
