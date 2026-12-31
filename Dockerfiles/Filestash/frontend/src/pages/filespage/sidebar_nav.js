import ajax from "../../lib/ajax.js";
import { createElement } from "../../lib/skeleton/index.js";
import { fromHref, toHref } from "../../lib/skeleton/router.js";
import { loadCSS } from "../../helpers/loader.js";
import { forwardURLParams } from "../../lib/path.js";
import { currentBackend } from "./cache.js";
import { currentList, listLabel, shortcutsEnabled } from "./shortcuts.js";
import icon from "./icons.js";

let usage = { backend: null, at: 0, volumes: null };

function formatSize(bytes) {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let unit = 0;
  while (bytes >= 1024 && unit < units.length - 1) {
    bytes /= 1024;
    unit++;
  }
  return +bytes.toPrecision(3) + " " + units[unit];
}

function showUsage(box, volumes) {
  box.hidden = !volumes.length;
  box.lastElementChild.replaceChildren(
    ...volumes.map(({ name, used, total }) => {
      const row = createElement(
        "<div><span></span><progress></progress><small></small></div>",
      );
      const [label, meter, text] = row.children;
      label.textContent = name;
      meter.max = total;
      meter.value = used;
      meter.setAttribute("aria-label", (name || "Storage") + " used");
      text.textContent =
        formatSize(used) + " of " + formatSize(total) + " used";
      return row;
    }),
  );
}

// The sidebar is rebuilt on every navigation. Reuse the last answer for a minute.
function loadUsage() {
  const backend = currentBackend();
  if (usage.backend !== backend || Date.now() - usage.at > 60000)
    usage = {
      backend,
      at: Date.now(),
      volumes: ajax({ url: "api/storage", responseType: "json" })
        .toPromise()
        .then((response) => response.responseJSON.results || [])
        .catch(() => []),
    };
  return usage.volumes;
}

export default function installSidebarNav($sidebar) {
  // The viewer shows the sidebar without the file list's styles.
  loadCSS(import.meta.url, "./sidebar_nav.css");
  // Filestash restores a copy of the previous sidebar before rendering.
  $sidebar.querySelectorAll(".sidebar-nav").forEach(($el) => $el.remove());
  const $files = $sidebar.querySelector('[data-bind="your-files"]');
  const route = fromHref(location.pathname);
  const list = currentList();

  const top = createElement(`
    <nav class="sidebar-nav" aria-label="Files">
      <button type="button" class="sidebar-new" popovertarget="file-menu-new">
        ${icon("add", 24)}New
      </button>
      <a data-link class="sidebar-root">${icon("drive")}<div></div></a>
    </nav>`);
  // Only the file list provides the New menu, and it says when it is empty.
  if (!route.startsWith("/files/")) top.firstElementChild.remove();
  else
    top.firstElementChild.disabled = !!document.querySelector(
      "#file-menu-new[data-none]",
    );
  const root = top.lastElementChild;
  root.href = forwardURLParams(toHref("/files/"), ["share", "canary"]);
  root.setAttribute("aria-selected", route === "/files/" && !list);
  $files.before(top);
  if (!shortcutsEnabled()) return;

  const lists = createElement(
    '<nav class="sidebar-nav" aria-label="Shortcuts"></nav>',
  );
  for (const name of ["recent", "starred"]) {
    const link = createElement(
      `<a data-link>${icon(name === "starred" ? "star" : name)}<div></div></a>`,
    );
    link.href = toHref("/files/?list=" + name);
    link.lastElementChild.textContent = listLabel(name);
    link.setAttribute("aria-selected", list === name);
    lists.append(link);
  }
  $files.after(lists);

  const storage = createElement(`
    <section class="sidebar-nav sidebar-storage" aria-label="Storage" hidden>
      <h4>${icon("storage")}Storage</h4>
      <div></div>
    </section>`);
  $sidebar.querySelector('[data-bind="your-tags"]').after(storage);
  loadUsage().then((volumes) => showUsage(storage, volumes));
}
