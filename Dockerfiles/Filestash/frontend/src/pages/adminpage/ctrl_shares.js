import { createElement } from "../../lib/skeleton/index.js";
import { toHref } from "../../lib/skeleton/router.js";
import ajax from "../../lib/ajax.js";
import { CSS } from "../../helpers/loader.js";
import notification from "../../components/notification.js";
import transition from "./animate.js";
import AdminHOC from "./decorator.js";

const endpoint = "admin/api/shares";
const expired = (link) => link.expire != null && Date.now() > link.expire;

function role({ can_read, can_write, can_upload }) {
  if (can_read && can_write && can_upload) return "Editor";
  if (can_read && !can_write && !can_upload) return "Viewer";
  if (!can_read && !can_write && can_upload) return "Uploader";
  return (
    [can_read && "Read", can_write && "Write", can_upload && "Upload"]
      .filter(Boolean)
      .join(", ") || "No access"
  );
}

function audience(link) {
  return (
    [link.has_password && "Password required", link.users]
      .filter(Boolean)
      .join(" · ") || "Anyone with the link"
  );
}

const filters = {
  "All links": () => true,
  Active: (link) => !expired(link),
  Expired: expired,
  "No expiry": (link) => link.expire == null,
  "Anyone with the link": (link) => !link.has_password && !link.users,
  "Password required": (link) => link.has_password,
  "Email restricted": (link) => link.users,
  "Can edit": (link) => link.can_write,
  "Can upload": (link) => link.can_upload,
  Managed: (link) => link.managed,
};

export default AdminHOC(async function (render) {
  const page = createElement(`
    <div class="admin-shares">
      <style>${await CSS(import.meta.url, "ctrl_shares.css")}</style>
      <h2>Shared links</h2>
      <div class="tools">
        <input type="search" aria-label="Search shared links" placeholder="Search paths, links or emails">
        <select aria-label="Filter shared links"></select>
        <button class="refresh">Refresh</button>
      </div>
      <p role="status"></p>
      <table hidden>
        <thead><tr><th>Path and link</th><th>Access</th><th>Expires</th><th>Actions</th></tr></thead>
        <tbody></tbody>
      </table>
      <dialog aria-labelledby="revoke-title">
        <h3 id="revoke-title">Revoke this link?</h3>
        <strong></strong>
        <p>Anyone using this link will lose access. The original files will stay in place.</p>
        <footer><button autofocus>Cancel</button><button class="danger">Revoke link</button></footer>
      </dialog>
    </div>`);
  render(transition(page));

  const search = page.querySelector("input");
  const filter = page.querySelector("select");
  const refresh = page.querySelector(".refresh");
  const status = page.querySelector("[role=status]");
  const table = page.querySelector("table");
  const rows = table.querySelector("tbody");
  const dialog = page.querySelector("dialog");
  const submit = dialog.querySelector(".danger");
  let links = [];

  for (const name of Object.keys(filters)) filter.add(new Option(name, name));
  search.oninput = filter.onchange = display;
  refresh.onclick = load;
  const cancel = dialog.querySelector("[autofocus]");
  cancel.onclick = () => dialog.close();
  dialog.oncancel = (event) => {
    if (submit.disabled) event.preventDefault();
  };

  async function load() {
    search.disabled = filter.disabled = refresh.disabled = true;
    status.textContent = "Loading shared links…";
    table.hidden = true;
    try {
      const { responseJSON } = await ajax({
        url: endpoint,
        responseType: "json",
      }).toPromise();
      links = responseJSON.results.sort(
        (a, b) => a.path.localeCompare(b.path) || a.id.localeCompare(b.id),
      );
      search.disabled = filter.disabled = false;
      display();
    } catch {
      status.textContent =
        "Unable to load shared links. Check your admin session and refresh.";
    } finally {
      refresh.disabled = false;
    }
  }

  function display() {
    const query = search.value.trim().toLowerCase();
    const matches = links.filter(
      (link) =>
        filters[filter.value](link) &&
        [link.path, "/s/" + link.id, link.users, role(link)].some((value) =>
          value?.toLowerCase().includes(query),
        ),
    );
    rows.replaceChildren(...matches.map(row));
    table.hidden = !matches.length;
    status.textContent = !links.length
      ? "No shared links yet."
      : !matches.length
        ? "No links match your search or filter."
        : matches.length +
          " of " +
          links.length +
          (links.length === 1 ? " link" : " links");
  }

  function row(link) {
    const tr = document.createElement("tr");
    const path = tr.insertCell();
    const access = tr.insertCell();
    const expiry = tr.insertCell();
    const actions = tr.insertCell();
    const anchor = document.createElement("a");
    anchor.href = toHref("/s/" + encodeURIComponent(link.id));
    anchor.textContent = "/s/" + link.id;
    anchor.target = "_blank";
    anchor.rel = "noreferrer";
    path.append(link.path, anchor);
    const detail = document.createElement("small");
    detail.textContent = audience(link);
    access.append(role(link), detail);
    expiry.textContent =
      link.expire == null
        ? "No expiry"
        : new Date(link.expire).toLocaleDateString();
    if (link.expire != null)
      expiry.title = new Date(link.expire).toLocaleString();
    if (expired(link)) {
      const date = document.createElement("small");
      date.textContent = expiry.textContent;
      expiry.replaceChildren("Expired", date);
      expiry.className = "expired";
      anchor.removeAttribute("href");
    } else {
      const copy = createElement("<button>Copy link</button>");
      copy.onclick = async () => {
        try {
          await navigator.clipboard.writeText(anchor.href);
          notification.success("Link copied");
        } catch {
          notification.error("Copy the link directly from the path column.");
        }
      };
      actions.append(copy);
    }
    if (link.managed) {
      const managed = createElement(
        '<span title="This link is protected by the deployment configuration.">Managed</span>',
      );
      actions.append(managed);
    } else {
      const revoke = createElement('<button class="danger">Revoke</button>');
      revoke.onclick = () => confirmRevoke(link);
      actions.append(revoke);
    }
    return tr;
  }

  function confirmRevoke(link) {
    dialog.querySelector("strong").textContent = link.path + " · /s/" + link.id;
    submit.onclick = async () => {
      submit.disabled = cancel.disabled = true;
      try {
        await ajax({
          url: endpoint,
          method: "DELETE",
          responseType: "json",
          body: { id: link.id },
        }).toPromise();
        dialog.close();
        links = links.filter((item) => item.id !== link.id);
        display();
        notification.success("Link revoked");
      } catch {
        dialog.close();
        notification.error(
          "Could not revoke this link. Refresh to check its status.",
        );
      } finally {
        submit.disabled = cancel.disabled = false;
      }
    };
    dialog.showModal();
  }

  await load();
});
