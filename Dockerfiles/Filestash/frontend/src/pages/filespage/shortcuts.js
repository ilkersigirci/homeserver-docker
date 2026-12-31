import rxjs from "../../lib/rx.js";
import ajax from "../../lib/ajax.js";
import notification from "../../components/notification.js";
import { currentBackend, currentShare } from "./cache.js";

const LABELS = { starred: "Starred", recent: "Recent" };
const changes$ = new rxjs.Subject();
const query$ = new rxjs.BehaviorSubject("");
let starred = new Set();
let loaded = { backend: null, at: 0 };

async function request(list, method, path) {
  const response = await ajax({
    url: "api/shortcuts/" + list,
    method,
    body: path ? { path } : undefined,
    responseType: "json",
  }).toPromise();
  return response.responseJSON.results;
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
    // History is best effort. Never block the viewer or interrupt playback.
    request("recent", "PUT", path).catch(() => {});
  }
}

// Every page asks. Reuse the last answer for a minute unless told otherwise.
export async function loadStarred(force) {
  const backend = currentBackend();
  if (!shortcutsEnabled()) return;
  if (loaded.backend !== backend) starred = new Set();
  else if (!force && Date.now() - loaded.at < 60000) return;
  loaded = { backend, at: Date.now() };
  try {
    const files = await request("starred", "GET");
    if (currentBackend() === backend)
      starred = new Set(files.map((file) => file.path));
  } catch {
    loaded.at = 0;
  }
}

export const isStarred = (path) => starred.has(path);

export const reloadList = (list) => changes$.next(list);

export const searchList = (text) => query$.next(text.trim().toLowerCase());

export async function setShortcut(list, paths, add) {
  try {
    for (const path of paths) {
      await request(list, add ? "PUT" : "DELETE", path);
      if (list === "starred") starred[add ? "add" : "delete"](path);
    }
    changes$.next(list);
    notification.info((add ? "Added to " : "Removed from ") + LABELS[list]);
  } catch {
    notification.error(
      "Could not update " + LABELS[list] + ". Try signing in again.",
    );
  }
}

// Swap the root listing for the saved paths, as Filestash's tag filter does,
// so both lists reuse the file rows, thumbnails and selection.
export const shortcutList = () =>
  rxjs.switchMap((listing) => {
    const list = currentList();
    if (!list) return rxjs.of(listing);
    return changes$.pipe(
      rxjs.startWith(list),
      rxjs.filter((changed) => changed === list),
      rxjs.switchMap(() =>
        request(list, "GET").catch(() => {
          notification.error("Could not load " + LABELS[list] + ".");
          return [];
        }),
      ),
      rxjs.tap((files) => {
        if (list === "starred")
          starred = new Set(files.map((file) => file.path));
      }),
      rxjs.switchMap((files) =>
        query$.pipe(
          rxjs.distinctUntilChanged(),
          rxjs.map((query) => ({
            ...listing,
            files: files.filter((file) =>
              file.name.toLowerCase().includes(query),
            ),
          })),
        ),
      ),
    );
  });
