import rxjs from "../../lib/rx.js";
import ajax from "../../lib/ajax.js";
import notification from "../../components/notification.js";
import fscache, { currentBackend, currentShare } from "./cache.js";
import { extractPath } from "./helper.js";
import { clearSelection } from "./state_selection.js";

const LABELS = { starred: "Starred", recent: "Recent" };
const changes$ = new rxjs.Subject();
let starred = new Set();
let loaded = { backend: null, at: 0 };

function request(list, method, path) {
  return ajax({
    url: "api/shortcuts/" + list,
    method,
    body: path ? { path } : undefined,
    responseType: "json",
  }).pipe(rxjs.map(({ responseJSON }) => responseJSON.results));
}

// Shared links have no account to keep shortcuts for.
export const shortcutsEnabled = () => !currentShare();

export function currentList() {
  const list = new URLSearchParams(location.search).get("list");
  return shortcutsEnabled() && Object.hasOwn(LABELS, list) ? list : null;
}

export const listLabel = (list) => LABELS[list];

export function remember(path) {
  if (!currentShare() && currentBackend()) {
    // Firefox cancels ordinary XHR when the tab leaves for Google.
    fetch("api/shortcuts/recent", {
      method: "PUT",
      headers: {
        "X-Requested-With": "XmlHttpRequest",
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ path }),
      keepalive: true,
    }).catch(() => {});
  }
}

function rememberStars(backend, files) {
  starred = new Set(files.map((file) => file.path));
  loaded = { backend, at: Date.now() };
}

// The Starred page loads its own rows. Other pages only need the paths.
export async function loadStarred(force) {
  const backend = currentBackend();
  if (!shortcutsEnabled() || currentList() === "starred") return;
  if (loaded.backend !== backend) starred = new Set();
  else if (!force && Date.now() - loaded.at < 60000) return;
  const pending = { backend, at: Date.now() };
  loaded = pending;
  try {
    const files = await request("starred", "GET").toPromise();
    if (pending === loaded && currentBackend() === backend)
      rememberStars(backend, files);
  } catch {
    if (pending === loaded) loaded.at = 0;
  }
}

export const isStarred = (path) => starred.has(path);

export async function setShortcut(list, paths, add) {
  try {
    for (const path of paths) {
      await request(list, add ? "PUT" : "DELETE", path).toPromise();
      if (list === "starred") starred[add ? "add" : "delete"](path);
    }
    changes$.next(list);
    notification.info(
      add ? `Added to ${LABELS[list]}` : `Removed from ${LABELS[list]}`,
    );
  } catch {
    notification.error(
      "Could not update " + LABELS[list] + ". Try signing in again.",
    );
  }
}

// Shortcut records contain paths only. Reuse the last folder listing for
// Workspace labels without statting each shortcut or storing links.
async function withCachedTypes(files) {
  const folders = new Map();
  for (const file of files) {
    if (!file.name.endsWith(".pdf")) continue;
    const [dir] = extractPath(file.path);
    if (!folders.has(dir)) folders.set(dir, new Map());
    folders.get(dir).set(file.name, file);
  }
  await Promise.all(
    Array.from(folders, async ([dir, shortcuts]) => {
      const cached = await fscache()
        .get(dir)
        .catch(() => null);
      for (const { name, metadata } of cached?.files || []) {
        if (metadata?.google && shortcuts.has(name)) {
          shortcuts.get(name).metadata = metadata;
        }
      }
    }),
  );
  return files;
}

// These paths belong to the account. They need no folder listing or watch.
export function shortcutList(list, refresh$) {
  return rxjs
    .merge(refresh$, changes$.pipe(rxjs.filter((name) => name === list)))
    .pipe(
      rxjs.switchMap(() =>
        request(list, "GET").pipe(
          rxjs.switchMap(withCachedTypes),
          rxjs.tap((files) => {
            if (list === "starred") rememberStars(currentBackend(), files);
          }),
          rxjs.catchError((err) => {
            if (err.code?.() === "Unauthorized") throw err;
            notification.error(`Could not load ${LABELS[list]}. Try Refresh.`);
            return rxjs.of([]);
          }),
        ),
      ),
      rxjs.tap(() => clearSelection()),
      rxjs.map((files) => ({ files })),
    );
}
