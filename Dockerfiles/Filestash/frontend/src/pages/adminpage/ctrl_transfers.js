import { createElement } from "../../lib/skeleton/index.js";
import rxjs, { effect } from "../../lib/rx.js";
import ajax from "../../lib/ajax.js";
import notification from "../../components/notification.js";
import transition from "./animate.js";
import AdminHOC from "./decorator.js";

const endpoint = "admin/api/transfers";
const directions = {
  upload: "Upload",
  download: "Download",
  zip: "ZIP download",
};

function bytes(n) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  const unit = Math.min(
    units.length - 1,
    Math.floor(Math.log2(Math.max(n, 1)) / 10),
  );
  return (n / 1024 ** unit).toFixed(unit ? 1 : 0) + " " + units[unit];
}

async function cancel(item) {
  const warning =
    item.direction === "upload"
      ? "\nSome storage services may keep a partial file."
      : "";
  if (!window.confirm(`Cancel this transfer?\n\n${item.path}${warning}`))
    return;
  try {
    await ajax({
      url: endpoint,
      method: "DELETE",
      responseType: "json",
      body: { id: item.id },
    }).toPromise();
    notification.info("Cancellation requested");
  } catch {
    notification.error("Could not cancel. The transfer may have finished.");
  }
}

export default AdminHOC(async function (render) {
  const page = createElement(`
    <div class="admin-transfers">
      <style>
        .component_page_admin .admin-transfers h2 { margin-inline: 0; padding-inline: 0 }
        .admin-transfers fieldset { min-width: 0; overflow-wrap: anywhere }
        .admin-transfers button { float: right; margin-left: 10px; padding: 6px 12px; color: #a1272c; cursor: pointer }
        .admin-transfers small { display: block; margin-top: 5px; line-height: 1.5; color: #56636e }
        .admin-transfers progress { width: 100%; margin-top: 8px; accent-color: #156f95 }
      </style>
      <h2>Transfers</h2>
      <p role="status">Loading transfers…</p>
    </div>`);
  render(transition(page));
  const status = page.querySelector("[role=status]");
  const rows = new Map();

  function display(items) {
    const pending = new Set(rows.keys());
    for (const item of items) {
      pending.delete(item.id);
      let row = rows.get(item.id);
      if (!row) {
        row = createElement(`<fieldset>
          <button>Cancel</button><strong></strong><small></small>
          <progress max="100"></progress><small></small>
        </fieldset>`);
        row.querySelector("strong").textContent = item.path;
        row.querySelector("small").textContent = [
          directions[item.direction],
          item.source,
          item.backend,
        ]
          .filter(Boolean)
          .join(" · ");
        row.querySelector("button").onclick = () => cancel(item);
        row.querySelector("progress").setAttribute("aria-label", item.path);
        page.append(row);
        rows.set(item.id, row);
      }
      if (item.cancelling) {
        const button = row.querySelector("button");
        button.disabled = true;
        button.textContent = "Cancelling…";
      }
      let amount = bytes(item.bytes);
      if (item.total > 0) {
        const percent = Math.min(
          100,
          Math.floor((100 * item.bytes) / item.total),
        );
        row.querySelector("progress").value = percent;
        amount += ` of ${bytes(item.total)} · ${percent}%`;
      }
      const rate = (item.bytes * 1000) / Math.max(item.elapsed_ms, 1);
      row.lastElementChild.textContent = `${amount} · ${bytes(rate)}/s avg`;
    }
    for (const id of pending) {
      rows.get(id).remove();
      rows.delete(id);
    }
    status.textContent = items.length
      ? items.length +
        (items.length === 1 ? " active transfer" : " active transfers")
      : "No transfers in progress.";
  }

  effect(
    rxjs.timer(0, 1000).pipe(
      // The admin session can expire and replace this page without navigation.
      rxjs.takeWhile(() => page.isConnected),
      rxjs.filter(() => !document.hidden),
      rxjs.exhaustMap(() =>
        ajax({ url: endpoint, responseType: "json", timeout: 10000 }).pipe(
          rxjs.catchError(() => {
            display([]);
            status.textContent = "Unable to load transfers. Retrying…";
            return rxjs.EMPTY;
          }),
        ),
      ),
      rxjs.tap(({ responseJSON }) => display(responseJSON.results)),
    ),
  );
});
