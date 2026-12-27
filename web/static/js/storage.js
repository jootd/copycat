// The storage view: free space, and which apps use the rest after a scan.
import { api, parent } from "./api.js";
import { $, fail, formatSize, h, label, menu, notice, plural } from "./ui.js";
import { createTable } from "./table.js";
import { percent } from "./format.js";
import { openFolder, within } from "./files.js";
import { show } from "./views.js";

let disks = [], scan = null, error = null, openTerminal = null;
let running = null, since = 0, timer = 0; // the scan in progress
const filter = $("stofilter");

const table = createTable($("stotable"), {
  label: "Storage", multi: false,
  columns: [
    { key: "name", label: "Name" }, { key: "size", label: "Size", num: true, first: -1 },
    { key: "share", label: "Share", num: true, first: -1 }, { key: "path", label: "Where" },
  ],
  sort: { key: "size", dir: -1 },
  onOpen: open,
  onMenu: (x, y) => {
    const dir = folder();
    if (!dir) return;
    menu(x, y, [
      ...(within(dir) !== null ? [{ label: "Open in Files", icon: "folder", run: files }] : []),
      ...(openTerminal && plain(dir) ? [{ label: "Open in terminal", icon: "terminal", run: shell }] : []),
      { label: "Copy path", icon: "file", run: () => navigator.clipboard.writeText(table.selection()[0].path).then(() => notice("Copied", { timeout: 1500 }), fail) },
    ]);
  },
  onChange: drawSelection,
});
table.holdWhile(() => !!document.querySelector(".menu, dialog[open]"));

// folder is where the selected row can be opened; for a file, the folder it is in.
function folder() {
  const [row] = table.selection();
  return row?.path ? (row.dir ? row.path : parent(row.path) || "/") : "";
}
const plain = (path) => !/[\x00-\x1f\x7f]/.test(path); // these would act as key presses in a terminal
const canShow = () => !!folder() && within(folder()) !== null;
const canType = () => !!folder() && !!openTerminal && plain(folder());

function files() {
  if (!canShow()) return;
  openFolder(within(folder()));
  show("files");
}
function shell() {
  if (canType()) openTerminal("", true, `cd -- '${folder().replaceAll("'", "'\\''")}'\r`);
}
function open() { if (canShow()) files(); else shell(); }

async function load() {
  try {
    const got = await api.storage();
    ({ disks } = got);
    if (!running) scan = got.last;
    error = null;
  } catch (err) { error = err; }
}

// available tells whether there is anything to show.
export async function available() {
  await load();
  return disks.length > 0;
}

async function toggleScan() {
  if (running) return running.abort();
  running = new AbortController();
  since = Date.now();
  timer = setInterval(drawSelection, 1000);
  draw();
  try {
    scan = await api.scanStorage(running.signal);
    error = null;
  } catch (err) { fail(err); }
  clearInterval(timer);
  running = null;
  draw({ resort: true });
}

function drawDisks() {
  // Boot partitions are only interesting when they fill up.
  const full = (d) => Math.max((100 * d.used) / Math.max(1, d.used + d.free), d.inodes);
  $("stodisks").replaceChildren(...disks.filter((d) => disks.length === 1 || !d.path.startsWith("/boot") || full(d) >= 90).map((d) => {
    const used = (100 * d.used) / Math.max(1, d.used + d.free), files = d.inodes >= 90, bad = used >= 90 || files;
    const bar = h("i");
    bar.style.transform = `scaleX(${Math.min(1, used / 100)})`;
    return h("div", { class: `disk${bad ? " bad" : ""}` },
      h("span", { class: "diskname", title: d.path }, d.path),
      h("span", { class: "disksize" }, h("b", {}, `${formatSize(d.free)} free`), ` of ${formatSize(d.total)}`),
      h("div", { class: "track" }, bar),
      ...(bad ? [h("span", { class: "diskwarn" }, files ? `${percent(d.inodes)} of the possible number of files is used` : "Almost full")] : []));
  }));
}

function draw(options) {
  drawDisks();
  const q = filter.value.trim().toLowerCase(), used = Math.max(1, scan?.used ?? 0);
  const row = (key, i, paths = i.path ?? "") => ({
    key, ...(i.parts && { children: i.parts.map((p) => row(`${key}\n${p.name}`, p)) }),
    path: i.path, dir: i.dir, cells: { name: i.name, size: formatSize(i.size), share: percent((100 * i.size) / used), path: paths },
    sort: { name: i.name, size: i.size, share: i.size, path: paths || "~" },
  });
  const apps = (scan?.apps ?? []).map((a) => row(a.name, a, a.paths.join(", ")));
  const rest = (scan?.used ?? 0) - (scan?.apps ?? []).reduce((n, a) => n + a.size, 0);
  if (rest >= 1 << 20) apps.push({ ...row("\n", { name: "Not accounted for", size: rest }), dim: true });
  // A filter finds things at any depth, and lists each with what is inside it.
  const find = (list) => list.flatMap((r) => (`${r.cells.name}\n${r.cells.path}`.toLowerCase().includes(q) ? [r] : find(r.children ?? [])));
  table.set(q ? find(apps) : apps, options);
  $("stomessage").hidden = table.count() > 0;
  $("stomessage").textContent = scan ? "Nothing matches the filter." : running ? "Measuring folders. This can take a few minutes on a large server."
    : "Scan to see which apps use the space. It reads every folder’s size and changes nothing.";
  drawSelection();
}

const length = (s) => (s < 60 ? `${Math.max(1, Math.round(s))} s` : `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`);
function drawSelection() {
  const button = running ? "Cancel" : scan ? "Scan again" : "Scan";
  if ($("stoscan").title !== button) label($("stoscan"), running ? "x" : "refresh", button);
  $("stofiles").disabled = !canShow();
  $("stoshell").disabled = !canType();
  $("stofiles").title = folder() && !canShow() ? `${folder()} is outside the folder you opened` : "Open in Files";
  $("stoshell").hidden = !openTerminal;
  const at = scan && new Date(scan.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  $("stostatus").textContent = running ? `Scanning for ${length((Date.now() - since) / 1000)}`
    : error ? `Out of date: ${error.message}`
    : scan ? `${plural(scan.apps.length, "item")}. Scanned at ${at} in ${length(scan.seconds)}${scan.incomplete ? ". Incomplete: some folders can’t be read" : ""}` : "Not scanned yet";
  $("stostatus").classList.toggle("bad", !running && !!error);
}

export function start(options) {
  ({ openTerminal } = options);
  label($("stofiles"), "folder", "Open in Files");
  label($("stoshell"), "terminal", "Open in terminal");
  $("stoscan").addEventListener("click", toggleScan);
  $("stofiles").addEventListener("click", files);
  $("stoshell").addEventListener("click", shell);
  filter.addEventListener("input", () => { table.top(); draw({ resort: true }); });
  filter.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { filter.value = ""; draw({ resort: true }); table.focus(); }
    if (e.key === "ArrowDown" || e.key === "Enter") { e.preventDefault(); table.first(); }
  });
  draw();
}
export const shown = () => { table.focus(); load().then(() => draw()); };
