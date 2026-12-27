// The process view: a server summary, and a live list grouped by program.
import { api } from "./api.js";
import { $, choose, fail, h, label, menu, notice, plural } from "./ui.js";
import { createTable } from "./table.js";
import { poll } from "./live.js";
import { heat, memory, percent, shownCPU } from "./format.js";

const EVERY = 2000, PATIENCE = 5000, WINDOW = 120_000;
let data = null, error = null;
let openTerminal = null, hasServices = false;
const stopping = new Map(); // "pid:start" -> the stop request it belongs to
const history = [];         // { at, cpu, memory } in percent

const id = (p) => `${p.pid}:${p.start}`;
const filter = $("procfilter");
const live = poll(load, EVERY);

const table = createTable($("proctable"), {
  label: "Processes",
  columns: [
    { key: "name", label: "Name" }, { key: "cpu", label: "CPU", num: true, first: -1 }, { key: "memory", label: "Memory", num: true, first: -1 },
    { key: "user", label: "User" }, { key: "ports", label: "Ports", first: -1 }, { key: "pid", label: "PID", num: true },
  ],
  sort: { key: "cpu", dir: -1 },
  onMenu: (x, y) => {
    const all = chosen();
    if (!all.length) return;
    menu(x, y, [
      ...(canStop(all) ? [{ label: "Stop", icon: "x", run: () => stop(false) }, { label: "Force stop", icon: "x", run: () => stop(true) }, null] : []),
      { label: "Copy command", icon: "file", run: () => copy(all.map((p) => p.command || p.name).join("\n")) },
      { label: "Copy PID", icon: "file", run: () => copy(all.map((p) => p.pid).join(" ")) },
    ]);
  },
  onRemove: () => stop(false),
  onChange: drawSelection,
});
table.holdWhile(() => !!document.querySelector(".menu, dialog[open]"));

const copy = (s) => navigator.clipboard.writeText(s).then(() => notice("Copied", { timeout: 1500 }), fail);

async function load() {
  try {
    data = await api.processes();
    error = null;
    const now = Date.now();
    history.push({ at: now, cpu: data.cpu, memory: data.memUsed ? (100 * data.memUsed) / data.memTotal : null });
    while (history[0].at < now - WINDOW) history.shift();
    settle();
  } catch (err) { error = err; }
  draw();
}

// ---- drawing ----

function draw(options) {
  if (data) table.set(group(data.processes), options);
  drawSummary();
  drawSelection();
  const none = !data || !table.count(), message = $("procmessage");
  message.hidden = !none;
  if (none) message.textContent = error ? error.message : data ? "No process matches the filter." : "Reading processes…";
}

function row(p) {
  return {
    key: `p:${id(p)}`, list: [p],
    cells: { name: p.name, cpu: percent(p.cpu), memory: p.memory ? memory(p.memory) : "", user: p.user, ports: (p.ports ?? []).join(", "), pid: String(p.pid) },
    sort: { name: p.name, cpu: shownCPU(p.cpu), memory: p.memory, user: p.user, ports: p.ports?.length ?? 0, pid: p.pid },
    heat: { cpu: heat(p.cpu), memory: heat(data.memTotal ? (100 * p.memory) / data.memTotal : 0) },
    note: stopping.has(id(p)) ? "Stopping…" : p.state === "Z" ? "Finished, waiting for its parent" : "",
    dim: stopping.has(id(p)) || p.kernel,
  };
}

// group puts processes with the same name and user on one row.
function group(list) {
  const q = filter.value.trim().toLowerCase();
  const match = (p) => p.name.toLowerCase().includes(q) || p.user.toLowerCase() === q || String(p.pid) === q
    || (p.ports ?? []).some((x) => x === q || x === `${q}/udp`) || p.command.toLowerCase().includes(q);
  const groups = new Map();
  for (const p of q ? list.filter(match) : list) {
    const key = p.kernel ? "kernel" : `g:${p.name}\0${p.user}`;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(p);
  }
  return [...groups].map(([key, all]) => {
    if (all.length === 1) return { ...row(all[0]), key };
    const sum = (f) => all.reduce((n, p) => n + f(p), 0);
    const cpu = Math.min(100, sum((p) => p.cpu)), bytes = sum((p) => p.memory);
    const name = key === "kernel" ? "Linux kernel" : all[0].name;
    const ports = [...new Set(all.flatMap((p) => p.ports ?? []))].sort((a, b) => parseInt(a, 10) - parseInt(b, 10));
    return {
      key, list: all, children: all.map(row), count: String(all.length),
      cells: { name, cpu: percent(cpu), memory: bytes ? memory(bytes) : "", user: all[0].user, ports: ports.join(", "), pid: "" },
      sort: { name, cpu: shownCPU(cpu), memory: bytes, user: all[0].user, ports: ports.length, pid: Math.min(...all.map((p) => p.pid)) },
      heat: { cpu: heat(cpu), memory: heat(data.memTotal ? (100 * bytes) / data.memTotal : 0) },
      note: all.some((p) => stopping.has(id(p))) ? "Stopping…" : "", dim: key === "kernel",
    };
  });
}

// chosen returns the selected processes, each once.
const chosen = () => [...new Map(table.selection().flatMap((i) => i.list).map((p) => [id(p), p])).values()];
const canStop = (all) => !!data?.control && all.length > 0 && all.every((p) => p.pid > 1 && !p.kernel);

function drawSelection() {
  const all = chosen(), n = data?.processes.length ?? 0;
  $("procstop").disabled = !canStop(all);
  $("procstop").title = all.length && !canStop(all) ? (data?.control ? "System processes can’t be stopped" : "View only") : "Stop (Delete)";
  const one = all.length === 1 ? all[0] : null;
  const about = $("procabout"), command = one ? one.command || one.name : all.length ? all.map((p) => p.pid).join(", ") : "";
  if (about.firstChild?.textContent !== command) about.replaceChildren(h("code", { title: command }, command));
  const parent = one && data.processes.find((p) => p.pid === one.ppid);
  $("procwhat").textContent = one ? `PID ${one.pid}${parent ? `, started by ${parent.name} (${parent.pid})` : ""}` : all.length ? `${all.length} processes: PIDs` : "Select a process to see its command";
  $("procstatus").textContent = !data ? "" : error ? `Out of date: ${error.message}`
    : `${plural(n, "process", "processes")}${data.average ? ". CPU is each process’s lifetime average" : ""}${table.held() ? ". Order held while you’re using the list" : ""}`;
  $("procstatus").classList.toggle("bad", !!error);
}

// ---- summary ----

function tile(name, chart) {
  const value = h("b"), sub = h("span", { class: "tilesub" });
  const el = h("div", { class: "tile" }, h("span", { class: "tilename" }, name), value, sub);
  const set = (v, s) => { value.textContent = v; sub.textContent = s; };
  const graph = chart ? sparkline(name, chart) : null;
  if (graph) el.append(graph.el);
  $("summary").append(el);
  return { set, draw: () => graph?.draw() };
}

// sparkline shows the last two minutes on a fixed 0 to 100% scale.
function sparkline(name, key) {
  const W = 120, H = 32, ns = "http://www.w3.org/2000/svg";
  const make = (tag, attrs) => { const e = document.createElementNS(ns, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e; };
  const line = make("path", { class: "line" }), mark = make("line", { class: "mark", y1: 0, y2: H, visibility: "hidden" });
  const svg = make("svg", { viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: "none", role: "img" });
  svg.append(make("line", { class: "base", x1: 0, x2: W, y1: H - 0.5, y2: H - 0.5 }), line, mark);
  const tip = h("span", { class: "tip", hidden: true });
  const el = h("div", { class: "spark" }, svg, tip);
  let pointer = null;
  const x = (p, now) => W - (W * (now - p.at)) / WINDOW, y = (p) => 1.5 + (H - 3) * (1 - p[key] / 100);
  function draw() {
    const now = history.at(-1)?.at ?? 0, points = history.filter((p) => p[key] !== null);
    let d = "", last = 0;
    for (const p of points) { d += `${p.at - last > 3 * EVERY ? "M" : "L"}${x(p, now).toFixed(1)} ${y(p).toFixed(1)}`; last = p.at; }
    line.setAttribute("d", d); // a gap means updates were paused
    svg.setAttribute("aria-label", `${name}, last two minutes${points.length ? `, now ${percent(points.at(-1)[key])}` : ""}`);
    const near = pointer === null ? null : points.reduce((a, b) => (!a || Math.abs(x(b, now) - pointer * W) < Math.abs(x(a, now) - pointer * W) ? b : a), null);
    tip.hidden = !near;
    mark.setAttribute("visibility", near ? "visible" : "hidden");
    if (!near) return;
    mark.setAttribute("x1", x(near, now)); mark.setAttribute("x2", x(near, now));
    const ago = Math.round((now - near.at) / 1000);
    tip.textContent = `${percent(near[key])}, ${ago ? `${ago} s ago` : "now"}`;
  }
  el.addEventListener("pointermove", (e) => { const r = el.getBoundingClientRect(); pointer = (e.clientX - r.left) / r.width; draw(); });
  el.addEventListener("pointerleave", () => { pointer = null; draw(); });
  return { el, draw };
}

const tiles = { cpu: tile("CPU", "cpu"), memory: tile("Memory", "memory"), load: tile("Load"), uptime: tile("Uptime") };

function drawSummary() {
  $("summary").classList.toggle("stale", !!error);
  if (!data) return;
  tiles.cpu.set(percent(data.cpu), plural(data.cores, "core"));
  tiles.memory.set(data.memUsed ? memory(data.memUsed) : data.memTotal ? memory(data.memTotal) : "Unknown", data.memUsed ? `of ${memory(data.memTotal)}` : "in total");
  const [one, five, fifteen] = data.load;
  tiles.load.set(one?.toFixed(2) ?? "Unknown", one === undefined ? "" : `${five.toFixed(2)} over 5 min, ${fifteen.toFixed(2)} over 15 min`);
  const m = Math.floor(data.uptime / 60), hours = Math.floor(m / 60), days = Math.floor(hours / 24);
  tiles.uptime.set(...(days ? [plural(days, "day"), plural(hours % 24, "hour")] : hours ? [plural(hours, "hour"), plural(m % 60, "minute")] : [plural(m, "minute"), ""]));
  tiles.cpu.draw();
  tiles.memory.draw();
}

// ---- stopping ----

async function stop(force) {
  const all = chosen();
  if (!canStop(all)) return;
  const names = [...new Set(all.map((p) => p.name))];
  const what = all.length === 1 ? names[0] : names.length === 1 ? `${all.length} ${names[0]} processes` : `${all.length} processes`;
  const text = [
    all.some((p) => p.link) ? "This carries copycat’s own SSH connection. Stopping it can disconnect you, and may keep you from connecting again." : "",
    force ? "It ends at once, without a chance to save its work." : "It’s asked to finish and close.",
    hasServices && !force ? "If it belongs to a service, the server may start it again. Use Services to stop it for good." : "",
  ].filter(Boolean).join(" ");
  const ok = await choose({
    title: `${force ? "Force stop" : "Stop"} ${what}?`, text,
    items: all.map((p) => `${p.name}, PID ${p.pid}, ${p.user}`), actions: [{ label: force ? "Force stop" : "Stop", value: true, style: "danger" }],
  });
  if (ok) request(all, what, force);
  table.focus();
}

async function request(all, what, force) {
  const job = { all, what, force, at: Date.now(), asked: false };
  for (const p of all) stopping.set(id(p), job);
  draw();
  try {
    const result = await api.stopProcesses(all.map(({ pid, start }) => ({ pid, start })), force);
    if (result.denied.length) {
      for (const p of all) if (result.denied.includes(p.pid)) stopping.delete(id(p));
      notice(`${result.denied.length === all.length ? what : plural(result.denied.length, "process", "processes")} can’t be stopped by your user. It needs root access.`, {
        bad: true, action: openTerminal && { label: "Finish in terminal", run: () => openTerminal("", true, result.command) },
      });
    }
  } catch (err) {
    for (const p of all) if (stopping.get(id(p)) === job) stopping.delete(id(p));
    fail(err);
  }
  draw();
  live.soon(1000);
}

// settle compares stop requests with what is still running.
function settle() {
  const running = new Map(data.processes.filter((p) => p.state !== "Z").map((p) => [id(p), p]));
  const late = new Map();
  for (const [key, job] of stopping) {
    if (!running.has(key)) { stopping.delete(key); continue; }
    if (Date.now() - job.at < PATIENCE || job.asked) continue;
    if (!late.has(job)) late.set(job, []);
    late.get(job).push(running.get(key));
  }
  for (const [job, left] of late) {
    job.asked = true;
    for (const p of left) stopping.delete(id(p));
    const what = left.length === job.all.length ? job.what : plural(left.length, "process", "processes");
    notice(job.force ? `${what} still hasn’t ended. It may be waiting for a disk or network.` : `${what} hasn’t stopped yet.`,
      job.force ? { bad: true } : { timeout: 0, action: { label: "Force stop", run: () => request(left, what, true) } });
  }
}

export function start(options) {
  ({ openTerminal, hasServices } = options);
  label($("procstop"), "x", "Stop");
  $("procstop").addEventListener("click", () => stop(false));
  filter.addEventListener("input", () => { table.top(); draw({ resort: true }); });
  filter.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { filter.value = ""; draw({ resort: true }); table.focus(); }
    if (e.key === "ArrowDown" || e.key === "Enter") { e.preventDefault(); table.first(); }
  });
  draw();
}
export const shown = () => { live.start(); table.focus(); };
export const hidden = () => live.stop();
