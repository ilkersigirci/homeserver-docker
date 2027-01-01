import rxjs from "../../lib/rx.js";
import { isAlreadyFocused } from "./helper.js";
import { search } from "./model_files.js";
import { clearSelection } from "./state_selection.js";

function freshness(status) {
  const groups = new Map();
  for (const { dataset, state, scanned } of status) {
    if (state === "watching") continue;
    if (state === "excluded")
      return "This folder is outside the filename index";
    const pool = dataset.split("/")[0];
    const label = {
      pending: "awaiting first scan",
      scanning: "updating",
      unavailable: "unavailable, will retry automatically",
      partial: "some folders inaccessible",
      stale: "update failed, will retry automatically",
      cached: "cached, updates automatically",
      unwatched: "cached, will retry live updates",
    }[state];
    const key = pool + " · " + label;
    // Show the oldest completed pass for each group.
    groups.set(key, Math.min(groups.get(key) ?? Infinity, scanned || 0));
  }
  return [...groups]
    .map(([label, date]) =>
      date ? label + " · " + new Date(date * 1000).toLocaleString() : label,
    )
    .join("  /  ");
}

export default function searchPages(state, bar) {
  const cursors = [""];
  const change = new rxjs.Subject();
  const refresh = rxjs
    .fromEvent(window, "keydown")
    .pipe(
      rxjs.filter(
        (e) =>
          (e.key === "Enter" && !e.isComposing && e.target.type === "search") ||
          (e.keyCode === 82 && !isAlreadyFocused()),
      ),
    );
  return rxjs.merge(rxjs.timer(100), refresh).pipe(
    rxjs.take(1),
    rxjs.switchMap(() =>
      rxjs.merge(change, refresh).pipe(rxjs.startWith(null)),
    ),
    rxjs.switchMap(() =>
      search(state.search, cursors.at(-1), state.show_hidden).pipe(
        rxjs.catchError(() => rxjs.of({ files: [], error: true })),
      ),
    ),
    rxjs.map(({ files, next, status, error }) => {
      // A refresh can change which path occupies a selected row.
      clearSelection();
      bar.replaceChildren();
      const button = (label, move) => {
        const el = document.createElement("button");
        el.type = "button";
        el.textContent = label;
        el.onclick = () => {
          bar.replaceChildren();
          move();
          change.next();
        };
        bar.append(el);
      };
      if (error) {
        bar.append("Search unavailable");
        button("Retry", () => {});
        return [];
      }
      if (cursors.length > 1) button("Previous", () => cursors.pop());
      if (cursors.length > 1 || next) bar.append("Page " + cursors.length);
      if (next) button("Next", () => cursors.push(next));
      const note = freshness(status);
      if (note) bar.append(note);
      return files;
    }),
  );
}
