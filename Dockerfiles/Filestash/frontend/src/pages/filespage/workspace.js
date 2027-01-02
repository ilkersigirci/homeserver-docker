import { forwardURLParams } from "../../lib/path.js";
import { currentShare } from "./cache.js";
import { isMobile } from "./helper.js";
import { remember } from "./shortcuts.js";

const types = new Set(["Docs", "Sheets", "Slides", "Drawings"]);
// A new tab can leave the installed app before Filestash sees its session
// cookie. Let the current tab authenticate the redirect on mobile and in apps.
const newTab = !isMobile && matchMedia("(display-mode: browser)").matches;

// The final extension belongs to the export. Keep it in every storage path.
export function workspace(name, google) {
  if (!types.has(google) || !name.endsWith(".pdf")) return null;
  return {
    google,
    title: name.slice(0, -4),
    type: "Google " + google,
  };
}

export function previewURL(link, google) {
  const url = new URL(
    forwardURLParams(link, ["share", "canary"]),
    document.baseURI,
  );
  url.searchParams.set("google", google);
  return url.href;
}

export function workspaceRow(
  row,
  extension,
  { title, type, google },
  openOriginal,
) {
  row.dataset.google = google;
  const badge = extension.parentElement;
  badge.className = "google-type";
  extension.textContent = type;
  row.querySelector(".component_filename").after(badge);

  const original = openOriginal === true && !currentShare();
  row.title = original
    ? `${title} · Open in ${type}${newTab ? " (new tab)" : ""}`
    : `${title} · ${type} preview`;
  row.setAttribute("aria-label", row.title);
  if (!original) {
    row.href = previewURL(row.getAttribute("href"), google);
    return;
  }

  // Let the browser handle activation, including modified and middle clicks.
  // Only the authenticated redirect endpoint knows the Google URL.
  const { path } = row.dataset;
  row.removeAttribute("data-link");
  row.href = "api/gdrive/open?path=" + encodeURIComponent(path);
  if (newTab) row.target = "_blank";
  row.rel = "noopener noreferrer";
  const opened = (event) => {
    if (!event.defaultPrevented && event.button < 2) remember(path);
  };
  row.addEventListener("click", opened);
  row.addEventListener("auxclick", opened);
}
