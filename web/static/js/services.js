// The service view: systemd services, their logs, and start, stop and restart.
import { api } from "./api.js";
import { $, choose, fail, label, menu, notice, plural } from "./ui.js";
import { createTable } from "./table.js";
import { poll } from "./live.js";
import { showLogs } from "./logs.js";

let data = null, error = null, openTerminal = null;
const busy = new Map(); // name -> "Restarting…"
const filter = $("svcfilter");
const live = poll(load, 5000);
const DOING = { start: "Starting…", stop: "Stopping…", restart: "Restarting…" };
const DONE = { start: "started", stop: "stopped", restart: "restarted" };

// Failed services sort first, then the ones that are doing something.
function status(s) {
  if (s.active === "failed") return [0, "Failed"];
  if (s.sub === "auto-restart") return [1, "Restarting after a failure"];
  if (s.active === "activating" || s.active === "reloading") return [1, "Starting"];
  if (s.active === "deactivating") return [1, "Stopping"];
  if (s.active === "active") return s.sub === "exited" ? [3, "Finished"] : [2, "Running"];
  return [4, "Stopped"];
}
const boot = (s) => ({ enabled: "Yes", "enabled-runtime": "Yes", disabled: "No", masked: "Blocked", "masked-runtime": "Blocked" }[s.boot] ?? "When needed");

const table = createTable($("svctable"), {
  label: "Services", multi: false,
  columns: [{ key: "name", label: "Name" }, { key: "status", label: "Status" }, { key: "boot", label: "Starts at boot" }, { key: "description", label: "Description" }],
  sort: { key: "status", dir: 1 },
  onOpen: () => logs(),
  onMenu: (x, y) => {
    const s = chosen();
    if (!s) return;
    const can = allowed(s), item = (text, name) => ({ label: text, icon: { start: "play", stop: "x", restart: "refresh" }[name], run: () => act(name) });
    menu(x, y, [
      ...(can.start ? [item("Start", "start")] : []), ...(can.restart ? [item("Restart", "restart")] : []), ...(can.stop ? [item("Stop", "stop")] : []),
      ...(can.start || can.restart || can.stop ? [null] : []), { label: "Logs", icon: "file", run: logs },
    ]);
  },
  onChange: drawSelection,
});
table.holdWhile(() => !!document.querySelector(".menu, dialog[open]"));

const chosen = () => table.selection()[0]?.service;
function allowed(s) {
  if (!s || !data.control || busy.has(s.name)) return {};
  const on = !["inactive", "failed"].includes(s.active), blocked = s.boot.startsWith("masked");
  return { start: !on && !blocked, stop: on, restart: on && !blocked };
}

// available tells whether the server has systemd, and keeps the first list.
export async function available() {
  try { data = await api.services(); } catch { return false; }
  return data.available;
}

async function load() {
  try { data = await api.services(); error = null; } catch (err) { error = err; }
  draw();
}

function draw(options) {
  const q = filter.value.trim().toLowerCase();
  table.set(data.services.filter((s) => `${s.name}\n${s.description}\n${status(s)[1]}`.toLowerCase().includes(q)).map((s) => {
    const [rank, text] = status(s);
    return {
      key: s.name, service: s, bad: rank === 0, dim: rank === 4, note: busy.get(s.name) ?? "",
      cells: { name: s.name, status: text, boot: boot(s), description: s.description },
      sort: { name: s.name, status: rank, boot: boot(s), description: s.description },
    };
  }), options);
  $("svcmessage").hidden = table.count() > 0;
  $("svcmessage").textContent = q ? "No service matches the filter." : "No services found.";
  drawSelection();
}

function drawSelection() {
  if (!data) return;
  const s = chosen(), can = allowed(s);
  for (const name of ["start", "stop", "restart"]) $(`svc${name}`).disabled = !can[name];
  $("svclogs").disabled = !s;
  const failed = data.services.filter((x) => x.active === "failed").length;
  $("svcstatus").textContent = error ? `Out of date: ${error.message}`
    : `${plural(data.services.length, "service")}${failed ? `, ${failed} failed` : ""}${data.control ? "" : ". View only"}${table.held() ? ". Order held while you’re using the list" : ""}`;
  $("svcstatus").classList.toggle("bad", !!error);
}

async function act(action) {
  const s = chosen();
  if (!allowed(s)[action]) return;
  if (action !== "start") {
    const ssh = /^sshd?$/.test(s.name) && action === "stop";
    const ok = await choose({
      title: `${action === "stop" ? "Stop" : "Restart"} ${s.name}?`,
      text: ssh ? "This is the SSH service. Without it, you won’t be able to connect to this server again."
        : action === "stop" ? `${s.description ? `${s.description}. ` : ""}It stays off until it’s started again${boot(s) === "Yes" ? " or the server restarts" : ""}.` : "It will be unavailable for a moment.",
      actions: [{ label: action === "stop" ? "Stop" : "Restart", value: true, style: action === "stop" ? "danger" : "primary" }],
    });
    table.focus();
    if (!ok) return;
  }
  busy.set(s.name, DOING[action]);
  draw();
  try {
    const r = await api.serviceAction(s.name, action);
    if (r.result === "ok") notice(`${s.name} ${DONE[action]}`, { timeout: 3000 });
    else if (r.result === "denied") {
      notice(`You need root access to ${action} ${s.name}.`, { bad: true, action: openTerminal && { label: "Finish in terminal", run: () => openTerminal("", true, r.command) } });
    } else notice(`${s.name} couldn’t be ${DONE[action]}\n${r.message}`, { bad: true, action: { label: "Logs", run: () => logs(s) } });
  } catch (err) { fail(err); }
  busy.delete(s.name);
  draw();
  live.soon(0);
}

function logs(s = chosen()) {
  if (!s) return;
  showLogs(s.name, async () => {
    const r = await api.serviceLogs(s.name);
    return { command: r.command, text: r.result === "denied" ? "Your user isn’t allowed to read these logs. You can read them in the terminal with sudo." : r.text };
  }, openTerminal);
}

export function start(options) {
  ({ openTerminal } = options);
  label($("svcstart"), "play", "Start");
  label($("svcstop"), "x", "Stop");
  label($("svcrestart"), "refresh", "Restart");
  label($("svclogs"), "file", "Logs");
  for (const name of ["start", "stop", "restart"]) $(`svc${name}`).addEventListener("click", () => act(name));
  $("svclogs").addEventListener("click", () => logs());
  filter.addEventListener("input", () => { table.top(); draw({ resort: true }); });
  filter.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { filter.value = ""; draw({ resort: true }); table.focus(); }
    if (e.key === "ArrowDown" || e.key === "Enter") { e.preventDefault(); table.first(); }
  });
  draw();
}
export const shown = () => { live.start(); table.focus(); };
export const hidden = () => live.stop();
