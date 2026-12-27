// The container view: Docker containers grouped by Compose project, with their
// logs, a shell inside them, and start, stop and restart.
import { api } from "./api.js";
import { $, choose, fail, label, menu, notice, plural } from "./ui.js";
import { createTable } from "./table.js";
import { poll } from "./live.js";
import { showLogs } from "./logs.js";
import { heat, memory, percent, shownCPU } from "./format.js";
import { openFolder, within } from "./files.js";
import { show } from "./views.js";

let data = null, error = null, openTerminal = null, usage = {};
const busy = new Map(); // id -> "Restarting…"
const filter = $("ctrfilter");
const live = poll(load, 5000), liveUsage = poll(loadUsage, 10000); // Docker measures slowly
const DOING = { start: "Starting…", stop: "Stopping…", restart: "Restarting…" };
const DONE = { start: "started", stop: "stopped", restart: "restarted" };

// status returns a rank for sorting, where 0 needs attention, and a text.
function status(c) {
  const since = c.status.match(/^(?:Up|\w+ \(\d+\)) (.+?)(?: ago)?(?: \([^)]*\))?$/)?.[1]?.toLowerCase();
  const time = (text) => (since ? `${text}, ${since}` : text);
  const code = Number(c.status.match(/^\w+ \((\d+)\)/)?.[1] ?? 0);
  if (c.state === "restarting") return [0, `Keeps restarting (${code})`];
  if (c.state === "dead") return [0, "Failed"];
  // 130, 137 and 143 are what a program returns when it was told to stop.
  if (c.state === "exited") return ![0, 130, 137, 143].includes(code) ? [0, `${time(`Failed (${code})`)} ago`] : [4, since ? `Stopped, ${since} ago` : "Stopped"];
  if (c.state === "created") return [4, "Never started"];
  if (c.state === "paused") return [3, "Paused"];
  if (c.status.includes("(unhealthy)")) return [0, time("Unhealthy")];
  if (c.status.includes("(health: starting)")) return [1, "Starting"];
  return [2, time("Running")];
}
const on = (c) => !["exited", "created", "dead"].includes(c.state);

const table = createTable($("ctrtable"), {
  label: "Containers", multi: false, open: true,
  columns: [
    { key: "name", label: "Name" }, { key: "status", label: "Status" }, { key: "cpu", label: "CPU", num: true, first: -1 },
    { key: "memory", label: "Memory", num: true, first: -1 }, { key: "ports", label: "Ports" }, { key: "image", label: "Image" },
  ],
  sort: { key: "status", dir: 1 },
  onOpen: () => logs(),
  onMenu: (x, y) => {
    const can = allowed();
    menu(x, y, [
      ...(can.start ? [{ label: "Start", icon: "play", run: () => act("start") }] : []),
      ...(can.restart ? [{ label: "Restart", icon: "refresh", run: () => act("restart") }] : []),
      ...(can.stop ? [{ label: "Stop", icon: "x", run: () => act("stop") }] : []),
      ...(can.start || can.restart || can.stop ? [null] : []),
      ...(can.logs ? [{ label: "Logs", icon: "file", run: logs }] : []),
      ...(can.shell ? [{ label: "Open shell", icon: "terminal", run: shell }] : []),
      ...(can.folder ? [{ label: "Open project folder", icon: "folder", run: folder }] : []),
      { label: "Copy name", icon: "file", run: () => navigator.clipboard.writeText(chosen().map((c) => c.name).join(" ")).then(() => notice("Copied", { timeout: 1500 }), fail) },
    ]);
  },
  onChange: drawSelection,
});
table.holdWhile(() => !!document.querySelector(".menu, dialog[open]"));

const chosen = () => table.selection()[0]?.list ?? [];
const title = () => { const i = table.selection()[0]; return i.children ? `all ${i.list.length} containers of ${i.cells.name}` : i.list[0].name; };
function allowed() {
  const all = chosen(), one = all.length === 1 ? all[0] : null;
  if (!all.length) return {};
  const change = data.control && !all.some((c) => busy.has(c.id));
  return {
    start: change && !all.every(on), stop: change && all.some(on), restart: change && all.some(on),
    logs: !!one, shell: !!one && !!openTerminal && one.state === "running",
    folder: !!all[0].folder && within(all[0].folder) !== null,
  };
}

// available tells whether the server has Docker and this user may use it, and
// keeps the first list.
export async function available() {
  try { data = await api.containers(); } catch { return false; }
  return data.available;
}

async function load() {
  try {
    const got = await api.containers();
    if (!got.available) throw new Error("Docker can’t be used any more.");
    data = got;
    error = null;
  } catch (err) { error = err; }
  draw();
}

async function loadUsage() {
  if (!data.containers.some(on)) { usage = {}; return; }
  try { usage = await api.containerStats(); } catch { usage = {}; } // the list reports problems
  draw();
}

function row(c) {
  const [rank, text] = status(c), u = on(c) ? usage[c.id] : null, image = c.image.replace(/^sha256:(.{12}).*/, "$1");
  return {
    key: c.id, list: [c], bad: rank === 0, dim: rank === 4, note: busy.get(c.id) ?? "",
    cells: { name: c.name, status: text, cpu: u ? percent(u.cpu) : "", memory: u ? memory(u.memory) : "", ports: c.ports.join(", "), image },
    sort: { name: c.name, status: rank, cpu: u ? shownCPU(u.cpu) : -1, memory: u?.memory ?? -1, ports: c.ports.join() || "~", image },
    heat: { cpu: u ? heat(u.cpu) : 0, memory: 0 },
  };
}

function draw(options) {
  const q = filter.value.trim().toLowerCase(), groups = new Map();
  for (const c of data.containers) {
    if (q && !`${c.name}\n${c.image}\n${c.project}\n${c.ports.join("\n")}\n${status(c)[1]}`.toLowerCase().includes(q)) continue;
    const key = c.project ? `p:${c.project}` : c.id;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(c);
  }
  table.set([...groups].map(([key, all]) => {
    const rows = all.map(row);
    if (rows.length === 1) return rows[0];
    const sum = (f) => all.reduce((n, c) => n + (on(c) && usage[c.id] ? f(usage[c.id]) : 0), 0);
    const known = all.some((c) => on(c) && usage[c.id]), cpu = sum((u) => u.cpu), bytes = sum((u) => u.memory);
    const rank = Math.min(...rows.map((r) => r.sort.status)), running = all.filter(on).length, bad = rows.filter((r) => r.bad).length;
    return {
      key, list: all, children: rows, count: String(all.length), bad: bad > 0, dim: !running && !bad,
      cells: {
        name: all[0].project, status: bad ? `${bad} of ${all.length} failing` : running === all.length ? "Running" : running ? `${running} of ${all.length} running` : "Stopped",
        cpu: known ? percent(cpu) : "", memory: known ? memory(bytes) : "", ports: "", image: "",
      },
      sort: { name: all[0].project, status: rank, cpu: known ? shownCPU(cpu) : -1, memory: known ? bytes : -1, ports: "~", image: "~" },
      heat: { cpu: known ? heat(cpu) : 0, memory: 0 },
    };
  }), options);
  $("ctrmessage").hidden = table.count() > 0;
  $("ctrmessage").textContent = q ? "No container matches the filter." : "There are no containers on this server.";
  drawSelection();
}

function drawSelection() {
  if (!data) return;
  const can = allowed();
  for (const name of ["start", "stop", "restart", "logs", "shell", "folder"]) $(`ctr${name}`).disabled = !can[name];
  $("ctrshell").hidden = !openTerminal;
  const outside = chosen()[0]?.folder && !can.folder;
  $("ctrfolder").title = outside ? `${chosen()[0].folder} is outside the folder you opened` : "Open the Compose project’s folder";
  const n = data.containers.length, running = data.containers.filter(on).length;
  $("ctrstatus").textContent = error ? `Out of date: ${error.message}`
    : `${plural(n, "container")}${n ? `, ${running} running` : ""}${data.control ? "" : ". View only"}${table.held() ? ". Order held while you’re using the list" : ""}`;
  $("ctrstatus").classList.toggle("bad", !!error);
}

const docker = (rest) => `${data.sudo ? "sudo " : ""}docker ${rest}`;

async function act(action) {
  if (!allowed()[action]) return;
  const what = title(), all = chosen().filter((c) => on(c) === (action !== "start")), many = all.length > 1;
  if (action !== "start") {
    const ok = await choose({
      title: `${action === "stop" ? "Stop" : "Restart"} ${what}?`,
      text: action === "restart" ? `${many ? "They" : "It"} will be unavailable for a moment.`
        : `${many ? "They stay" : "It stays"} off until started again. Some containers also start when the server does.`,
      actions: [{ label: action === "stop" ? "Stop" : "Restart", value: true, style: action === "stop" ? "danger" : "primary" }],
    });
    table.focus();
    if (!ok) return;
  }
  for (const c of all) busy.set(c.id, DOING[action]);
  draw();
  const name = many ? plural(all.length, "container") : all[0].name;
  try {
    const r = await api.containerAction(all.map((c) => c.id), action);
    if (r.result === "ok") notice(`${name} ${DONE[action]}`, { timeout: 3000 });
    else if (r.result === "denied") notice(`Your user isn’t allowed to ${action} containers.`, { bad: true });
    else notice(`${name} couldn’t be ${DONE[action]}\n${r.message}`, { bad: true });
  } catch (err) { fail(err); }
  for (const c of all) busy.delete(c.id);
  await load();
}

function logs() {
  const c = chosen()[0];
  if (!allowed().logs) return;
  showLogs(c.name, async () => {
    const r = await api.containerLogs(c.id);
    if (r.result !== "ok") throw new Error(r.text || "Your user isn’t allowed to read these logs.");
    return { text: r.text, command: docker(`logs -f --tail 200 ${c.name}`) };
  }, openTerminal);
}

// The new line at the end runs the command. It only opens a shell, and the
// server side made sure that the name is safe on a command line.
function shell() {
  const [c] = chosen();
  if (allowed().shell) openTerminal("", true, `${docker(`exec -it ${c.name} sh -c 'command -v bash >/dev/null && exec bash; exec sh'`)}\r`, c.name);
}

function folder() {
  if (!allowed().folder) return;
  openFolder(within(chosen()[0].folder));
  show("files");
}

export function start(options) {
  ({ openTerminal } = options);
  label($("ctrstart"), "play", "Start");
  label($("ctrstop"), "x", "Stop");
  label($("ctrrestart"), "refresh", "Restart");
  label($("ctrlogs"), "file", "Logs");
  label($("ctrshell"), "terminal", "Shell");
  label($("ctrfolder"), "folder", "Project folder");
  for (const name of ["start", "stop", "restart"]) $(`ctr${name}`).addEventListener("click", () => act(name));
  $("ctrlogs").addEventListener("click", logs);
  $("ctrshell").addEventListener("click", shell);
  $("ctrfolder").addEventListener("click", folder);
  filter.addEventListener("input", () => { table.top(); draw({ resort: true }); });
  filter.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { filter.value = ""; draw({ resort: true }); table.focus(); }
    if (e.key === "ArrowDown" || e.key === "Enter") { e.preventDefault(); table.first(); }
  });
  draw();
}
export const shown = () => { live.start(); liveUsage.start(); table.focus(); };
export const hidden = () => { live.stop(); liveUsage.stop(); };
