import ajax from "../../lib/ajax.js";
import { createElement } from "../../lib/skeleton/index.js";
import { toHref } from "../../lib/skeleton/router.js";
import notification from "../../components/notification.js";
import { currentBackend, currentShare } from "./cache.js";
import { extractPath, isDir } from "./helper.js";

async function request(list, method, path) {
  const response = await ajax({
    url: "api/shortcuts/" + list,
    method,
    body: path ? { path } : undefined,
    responseType: "json",
  }).toPromise();
  return response.responseJSON.results;
}

export function remember(path) {
  if (!currentShare() && currentBackend()) {
    // History is best effort. Never block the viewer or interrupt playback.
    request("recent", "PUT", path).catch(() => {});
  }
}

export async function star(path) {
  try {
    await request("starred", "PUT", path);
    notification.info("Added to Starred");
  } catch {
    notification.error("Could not add to Starred. Try signing in again.");
  }
}

export async function showShortcuts(panel, list) {
  const starred = list === "starred";
  const heading = starred ? "Starred" : "Recent";
  const title = createElement("<h3></h3>");
  title.textContent = heading;
  const status = createElement('<p role="status">Loading…</p>');
  const rows = createElement("<div></div>");
  panel.replaceChildren(title, rows, status);
  try {
    const entries = await request(list, "GET");
    for (const { path } of entries) {
      const row = createElement(`
        <div class="shortcut">
          <a data-link><span></span><small></small></a>
          <button type="button">×</button>
        </div>`);
      const link = row.querySelector("a");
      const [parent, name] = extractPath(path);
      link.href = toHref(
        (isDir(path) ? "/files" : "/view") +
          path.split("/").map(encodeURIComponent).join("/"),
      );
      link.className = isDir(path) ? "folder" : "file";
      link.title = path;
      link.firstChild.textContent = name;
      link.lastChild.textContent = parent;
      const remove = row.querySelector("button");
      remove.title = "Remove from " + heading;
      remove.setAttribute("aria-label", remove.title + ": " + name);
      remove.onclick = async () => {
        try {
          await request(list, "DELETE", path);
          const next = row.nextElementSibling || row.previousElementSibling;
          row.remove();
          status.hidden = !!next;
          next?.querySelector("a").focus();
        } catch {
          notification.error("Could not remove shortcut.");
        }
      };
      rows.append(row);
    }
    status.textContent = starred
      ? "Select a file or folder and choose Star."
      : "Files you open will appear here.";
    status.hidden = entries.length > 0;
  } catch {
    status.textContent = "Could not load shortcuts. Try signing in again.";
  }
}
