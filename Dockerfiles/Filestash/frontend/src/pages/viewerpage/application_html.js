import { createElement } from "../../lib/skeleton/index.js";
import rxjs, { effect } from "../../lib/rx.js";
import { qs, safe } from "../../lib/dom.js";
import ctrlError from "../ctrl_error.js";
import { buttonDownload, renderMenubar } from "./component_menubar.js";

// Material Symbols by Google, Apache License 2.0.
const icon = (path) =>
  "data:image/svg+xml," +
  encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -960 960 960"><path fill="#f2f2f2" d="${path}"/></svg>`,
  );
const PLAY = icon("M320-200v-560l440 280-440 280Z");
const STOP = icon("M240-240v-480h480v480H240Z");
const CODE = icon(
  "M320-240 80-480l240-240 57 57-184 184 183 183-56 56Zm320 0-57-57 184-184-183-183 56-56 240 240-240 240Z",
);

// A stored page is untrusted, so it opens without its scripts. On request
// Traefik lets them run in a frame of Drive, sandboxed away from the session.
export default function (render, opts) {
  const { getFilename, getDownloadUrl } = opts;
  const url = getDownloadUrl(false);
  const page = createElement(`
    <div class="component_htmlviewer">
      <component-menubar filename="${safe(getFilename())}"></component-menubar>
      <iframe sandbox></iframe>
    </div>`);
  render(page);
  const run = createElement(`
    <button role="button" style="display:flex;align-items:center;color:inherit;font:inherit">
      <img class="component_icon" draggable="false" alt=""><span></span>
    </button>`);
  // Each mode gets a new frame: the page before it stops at once and leaves no history.
  const show = (scripts) => {
    const frame = createElement(`
      <iframe referrerpolicy="no-referrer" title="${safe(getFilename())}"
        style="flex:1;border:0;background:#fff"></iframe>`);
    frame.setAttribute("sandbox", scripts ? "allow-scripts" : "");
    frame.src = url + (scripts ? "&render=sandbox" : "");
    qs(page, "iframe").replaceWith(frame);
    qs(run, "img").src = scripts ? STOP : PLAY;
    qs(run, "span").textContent = scripts ? "Stop scripts" : "Run scripts";
  };
  run.onclick = () => show(qs(page, "iframe").getAttribute("sandbox") === "");
  show(false);
  const source = createElement(`
    <button role="button" title="Edit source" aria-label="Edit source">
      <img class="component_icon" draggable="false" src="${CODE}" alt="">
    </button>`);
  // The effect ends with this page, so a slow editor never starts on the next one.
  effect(
    rxjs.fromEvent(source, "click").pipe(
      rxjs.first(),
      rxjs.tap(() => (source.disabled = true)),
      rxjs.mergeMap(() => import("./application_editor.js")),
      rxjs.mergeMap((editor) => editor.init().then(() => editor)),
      rxjs.mergeMap(async (editor) => editor.default(render, opts)),
      rxjs.catchError(ctrlError()),
    ),
  );
  // Traefik runs no scripts for a shared link, so its visitors get no button.
  const shared = new URLSearchParams(url.split("?")[1]).has("share");
  renderMenubar(
    qs(page, "component-menubar"),
    buttonDownload(getDownloadUrl()),
    source,
    !shared && run,
  );
}
