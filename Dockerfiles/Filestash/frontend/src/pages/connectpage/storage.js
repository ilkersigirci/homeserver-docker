import { createElement } from "../../lib/skeleton/index.js";
import { loadCSS } from "../../helpers/loader.js";
import { get as getConfig } from "../../model/config.js";
import { backendType } from "../filespage/cache.js";
import icon from "../filespage/icons.js";

export function authURL(label, params) {
  const query = new URLSearchParams({ action: "redirect", label });
  if (params && Object.keys(params).length) {
    const bytes = new TextEncoder().encode(JSON.stringify(params));
    query.set("state", btoa(String.fromCharCode(...bytes)));
  }
  return "api/session/auth/?" + query;
}

const glyphs = {
  local: "drive",
  s3: "bucket",
  samba: "network",
  gdrive: "google-drive",
  virtualfs: "layers",
};

export function storageIcon(type) {
  return icon(glyphs[type] || "storage", 22);
}

// With only mapped connections, each row can go straight to Filestash SSO.
// Leave single-connection auto-login and password forms to ctrl_form.
export function storagePicker(params) {
  const choices = getConfig("connections", []);
  const auth = getConfig("auth", []);
  if (
    !getConfig("sso_only") ||
    choices.length < 2 ||
    !choices.every(({ label }) => auth.includes(label))
  )
    return null;

  loadCSS(import.meta.url, "./storage.css");
  const picker = createElement(
    '<div class="storage-picker" role="group" aria-labelledby="storage-title"><h2 id="storage-title"></h2></div>',
  );
  picker.firstElementChild.textContent = params
    ? "Choose storage"
    : "Switch storage";
  const matches = choices.filter(({ type }) => type === backendType);
  for (const choice of choices) {
    const { type, label } = choice;
    const current = matches.length === 1 && matches[0] === choice;
    const row = createElement(`<button type="button">
      <span class="storage-icon">${storageIcon(type)}</span>
      <span class="storage-name"></span>${icon(current ? "check" : "chevron", 20)}
    </button>`);
    row.dataset.storage = type;
    row.value = label;
    row.querySelector(".storage-name").textContent = label;
    if (current) row.setAttribute("aria-current", "true");
    // /login can also request reauthentication for the current storage.
    row.disabled = current && !params;
    row.onclick = () => location.assign(authURL(label, params));
    picker.append(row);
  }
  return picker;
}
