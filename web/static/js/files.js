// The file list: navigation, selection, keyboard, drag and drop, actions.
import { api, base, join, parent } from "./api.js";
import { $, askName, choose, fail, formatSize, h, icon, menu, notice, plural } from "./ui.js";
import { download, moved, openFile, removed } from "./editor.js";
import { show } from "./views.js";
import { fromDrop, fromPicker, upload } from "./uploads.js";

const ROW = 32, HEAD = 30;
const INTERNAL = "application/x-copycat";
const rows = $("rows"), scroller = $("scroller"), pane = $("files"), filter = $("filter");

let path = null;        // folder on screen
let entries = [];       // everything in it
let shown = [];         // after filter and sort
let selected = new Set(); // names
let active = -1, anchor = -1; // indexes into shown
let sort = { key: "name", dir: 1 };
let loading = null;     // AbortController of the listing in flight
let error = null;
let openTerminal = null;
let readOnly = false;
const nodes = new Map(); // name -> row element

export const currentPath = () => path ?? "";
export const absolute = (p) => join(rootPath.replace(/\/$/, ""), p);
// within returns an absolute path relative to the opened folder, or null if it
// is outside.
export function within(p) {
  const root = rootPath.replace(/\/$/, "");
  return p === root ? "" : p.startsWith(`${root}/`) ? p.slice(root.length + 1) : null;
}
export const openFolder = (p) => go(p);
export const focus = () => rows.focus({ preventScroll: true });
// saved shows a file's new size and time without asking the server for the
// whole folder again.
export function saved(p, file) {
  if (parent(p) !== path) return;
  const entry = entries.find((e) => e.name === base(p));
  if (!entry || loading) { reload(); return; }
  entry.size = file.size;
  if (!entry.link) entry.mtime = new Date(file.mtime * 1000).toISOString(); // a link has its own time
  refresh();
}

// ---- navigation: the folder lives in the URL hash, so Back works ----

const hashFor = (p) => "#/" + p.split("/").map(encodeURIComponent).join("/");
const pathFromHash = () => {
  try { return location.hash.replace(/^#\/?/, "").split("/").map(decodeURIComponent).filter(Boolean).join("/"); }
  catch { return ""; }
};
const go = (p) => { location.hash = hashFor(p); };

async function load(to, { select } = {}) {
  loading?.abort();
  const mine = (loading = new AbortController());
  $("busy").classList.add("on");
  const moved = to !== path;
  try {
    const data = await api.list(to, mine.signal);
    if (loading !== mine) return;
    error = null;
    entries = data.entries;
    if (moved) { filter.value = ""; selected.clear(); scroller.scrollTop = 0; }
    path = to;
    drawCrumbs(data.root);
  } catch (err) {
    if (err.name === "AbortError" || loading !== mine) return;
    if (!moved && err.status !== 404 && entries.length) { fail(err); return; }
    error = err;
    entries = [];
    path = to;
    drawCrumbs();
  } finally {
    if (loading === mine) { loading = null; $("busy").classList.remove("on"); }
  }
  const names = new Set(entries.map((e) => e.name));
  selected = new Set((select ?? [...selected]).filter((n) => names.has(n)));
  refresh();
  if (select || moved) {
    active = anchor = shown.findIndex((e) => selected.has(e.name));
    if (active >= 0) reveal(active);
    draw();
  }
}
const reload = (select) => load(path, { select });

let rootName = "Files", rootPath = "";
function drawCrumbs(root) {
  if (root) { rootPath = root; rootName = base(root) || "/"; }
  const parts = path ? path.split("/") : [];
  const links = [["", rootName, rootPath], ...parts.map((p, i) => [parts.slice(0, i + 1).join("/"), p, p])];
  $("crumbs").replaceChildren(...links.flatMap(([to, text, title], i) => {
    const a = h("a", { href: hashFor(to), title, draggable: "false" }, printable(text));
    a.dataset.folder = to;
    if (i === links.length - 1) a.setAttribute("aria-current", "page");
    return i ? [h("i", { "aria-hidden": "true" }, "/"), a] : [a];
  }));
  $("crumbs").scrollLeft = 1e6;
  $("up").disabled = !path;
  document.title = `${path ? base(path) : rootName} · copycat`;
}

// ---- drawing: only rows in view exist, so huge folders stay fast ----

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });
function refresh() {
  const activeName = shown[active]?.name;
  const q = filter.value.trim().toLowerCase();
  shown = q ? entries.filter((e) => e.name.toLowerCase().includes(q)) : [...entries];
  const by = {
    name: () => 0,
    size: (a, b) => (a.dir || b.dir ? 0 : a.size - b.size),
    mtime: (a, b) => Date.parse(a.mtime) - Date.parse(b.mtime),
  }[sort.key];
  shown.sort((a, b) => b.dir - a.dir || (by(a, b) || collator.compare(a.name, b.name)) * sort.dir);
  const visible = new Set(shown.map((e) => e.name));
  selected = new Set([...selected].filter((n) => visible.has(n))); // never act on hidden rows
  active = anchor = activeName === undefined ? -1 : shown.findIndex((e) => e.name === activeName);
  for (const b of document.querySelectorAll("[data-sort]")) {
    const on = b.dataset.sort === sort.key;
    b.setAttribute("aria-pressed", on);
    b.textContent = { name: "Name", size: "Size", mtime: "Modified" }[b.dataset.sort] + (on ? (sort.dir > 0 ? " ↑" : " ↓") : "");
  }
  for (const el of nodes.values()) el.remove();
  nodes.clear();
  draw();
}

function draw() {
  rows.style.minHeight = `${shown.length * ROW + 8}px`;
  const top = scroller.scrollTop, first = Math.max(0, Math.floor(top / ROW) - 8);
  const last = Math.min(shown.length, Math.ceil((top + scroller.clientHeight) / ROW) + 8);
  const keep = new Set();
  for (let i = first; i < last; i++) {
    const e = shown[i];
    keep.add(e.name);
    let el = nodes.get(e.name);
    if (!el) {
      el = makeRow(e, i);
      nodes.set(e.name, el);
      rows.append(el);
    }
    el.setAttribute("aria-selected", selected.has(e.name));
    el.classList.toggle("active", i === active);
  }
  for (const [name, el] of nodes) if (!keep.has(name)) { el.remove(); nodes.delete(name); }
  if (active >= first && active < last) rows.setAttribute("aria-activedescendant", `row-${active}`);
  else rows.removeAttribute("aria-activedescendant");

  const n = selected.size;
  $("download").disabled = $("delete").disabled = n === 0;
  $("rename").disabled = n !== 1;
  const bytes = picked().reduce((sum, e) => sum + (e.dir ? 0 : e.size), 0);
  $("count").textContent = error || path === null ? ""
    : n ? `${n.toLocaleString()} of ${shown.length.toLocaleString()} selected${bytes ? `, ${formatSize(bytes)}` : ""}`
    : filter.value.trim() ? `${shown.length.toLocaleString()} of ${plural(entries.length, "item")}` : plural(entries.length, "item");

  const message = $("message");
  message.hidden = path === null || shown.length > 0;
  if (!message.hidden) {
    message.replaceChildren(...(error
      ? [error.message, h("button", { class: "btn quiet", onclick: () => reload() }, "Try again")]
      : [entries.length ? "Nothing here matches the filter." : readOnly ? "This folder is empty." : "This folder is empty. Drop files here to upload them."]));
  }
}

const printable = (s) => s.replace(/[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]/g, "�");

// The end of a file name often matters most, so long names lose their middle.
function splitName(name) {
  const chars = [...new Intl.Segmenter().segment(name)].map((s) => s.segment);
  if (chars.length < 24) return [name];
  return [chars.slice(0, -10).join(""), chars.slice(-10).join("")];
}

const thisYear = new Date().getFullYear();
const recent = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const older = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short", year: "numeric" });

function makeRow(e, i) {
  const date = new Date(e.mtime), name = printable(e.name);
  const el = h("div", {
    class: `row${e.dir ? " dir" : ""}${name.startsWith(".") ? " dot" : ""}`, role: "option", id: `row-${i}`,
    draggable: true, "aria-setsize": String(shown.length), "aria-posinset": String(i + 1),
    "aria-label": `${name}, ${e.dir ? "folder" : formatSize(e.size)}`,
  },
    h("div", { class: "file", title: name }, icon(e.dir ? "folder" : "file"),
      h("span", { class: "name" }, ...splitName(name).map((s) => h("span", {}, s))),
      e.link ? h("span", { class: "link-mark" }, "link") : null),
    h("span", { class: "num" }, e.dir ? "" : formatSize(e.size)),
    h("span", { class: "num", title: date.toLocaleString() }, (date.getFullYear() === thisYear ? recent : older).format(date)),
    h("span", { class: "mode" }, e.mode));
  el.style.top = `${i * ROW + 2}px`;
  el.dataset.index = i;
  if (e.dir) el.dataset.folder = join(path, e.name);
  return el;
}

function reveal(i) {
  const y = i * ROW, room = scroller.clientHeight - HEAD;
  if (y < scroller.scrollTop) scroller.scrollTop = y;
  else if (y + ROW + 6 > scroller.scrollTop + room) scroller.scrollTop = y + ROW + 6 - room;
}

// ---- selection ----

const picked = () => shown.filter((e) => selected.has(e.name));
const indexOf = (target) => { const el = target.closest?.("#rows .row"); return el ? Number(el.dataset.index) : -1; };

function select(i, { range, toggle } = {}) {
  const name = shown[i].name;
  if (range && anchor >= 0) {
    selected = new Set(shown.slice(Math.min(anchor, i), Math.max(anchor, i) + 1).map((e) => e.name));
  } else {
    if (!toggle) selected = new Set([name]);
    else if (!selected.delete(name)) selected.add(name);
    anchor = i;
  }
  active = i;
  draw();
}

function open(e) {
  if (e.dir) go(join(path, e.name));
  else openFile(join(path, e.name), e.size, Math.floor(Date.parse(e.mtime) / 1000)).catch(fail);
}

// ---- actions ----

const actions = {
  upload: () => $("pickfiles").click(),
  uploadFolder: () => $("pickfolder").click(),
  mkfile() {
    const dir = path;
    askName({ title: "New file", action: "Create", submit: async (name) => {
      const p = join(dir, name), file = await api.save(p, "", null); // refuses a name that is taken
      if (path === dir) reload([name]);
      openFile(p, file.size, file.mtime).catch(fail);
    } });
  },
  mkdir() {
    const dir = path;
    askName({ title: "New folder", action: "Create", submit: async (name) => {
      await api.mkdir(join(dir, name));
      if (path === dir) reload([name]);
    } });
  },
  rename() {
    const [e] = picked(), dir = path;
    if (!e || selected.size !== 1) return;
    askName({ title: `Rename ${printable(e.name)}`, value: e.name, action: "Rename", submit: async (name) => {
      await rename(join(dir, e.name), join(dir, name));
      if (path === dir) reload([name]);
    } });
  },
  download() {
    const list = picked();
    if (!list.length) return;
    if (list.length === 1 && !list[0].dir) return download(api.fileURL(join(path, list[0].name)));
    download(api.zipURL(list.map((e) => join(path, e.name))));
  },
  async delete() {
    const list = picked(), dir = path;
    if (!list.length) return;
    const ok = await choose({
      title: list.length === 1 ? `Delete ${printable(list[0].name)}?` : `Delete ${list.length} items?`,
      text: `${list.some((e) => e.dir) ? "Folders are deleted with everything in them. " : ""}This can’t be undone.`,
      items: list.length > 1 ? list.map((e) => printable(e.name)) : [],
      actions: [{ label: "Delete", value: true, style: "danger" }],
    });
    if (!ok) return;
    await each(list.map((e) => join(dir, e.name)), async (p) => { await api.remove(p); removed(p); }, "deleted");
    if (path === dir) reload();
  },
};

// rename also moves any open editor tabs.
async function rename(from, to) {
  await api.rename(from, to);
  moved(from, to);
}

// each runs fn over paths, reports failures together, and returns successes.
async function each(paths, fn, verb) {
  const done = [], failed = [];
  for (const p of paths) {
    try { await fn(p); done.push(p); } catch (err) { failed.push(`${printable(base(p))}: ${err.message}`); }
  }
  if (failed.length) notice(`${plural(failed.length, "item")} couldn’t be ${verb}\n${failed.slice(0, 20).join("\n")}`, { bad: true });
  return done;
}

async function move(paths, dest) {
  paths = paths.filter((p) => parent(p) !== dest && p !== dest);
  if (!paths.length) return;
  const done = await each(paths, (p) => rename(p, join(dest, base(p))), "moved");
  reload();
  if (!done.length) return;
  notice(`${done.length === 1 ? printable(base(done[0])) : plural(done.length, "item")} moved to ${dest ? printable(base(dest)) : rootName}`, {
    timeout: 8000,
    action: { label: "Undo", run: async () => {
      await each(done, (p) => rename(join(dest, base(p)), p), "moved back");
      reload();
    } },
  });
}

const send = (collected, dir) => upload(collected, dir, () => { if (path === dir || parent(dir) === path) reload(); });

function contextMenu(x, y) {
  const list = picked(), one = list.length === 1 ? list[0] : null;
  const item = (label, iconName, run) => ({ label, icon: iconName, run });
  if (readOnly) {
    return menu(x, y, [
      ...(one ? [item("Open", one.dir ? "folder" : "file", () => open(one))] : []),
      ...(list.length ? [item(one && !one.dir ? "Download" : "Download as zip", "download", actions.download)] : []),
      item("Refresh", "refresh", () => reload()),
    ]);
  }
  if (!list.length) {
    return menu(x, y, [
      item("New file", "file", actions.mkfile), item("New folder", "folder", actions.mkdir),
      item("Upload files", "upload", actions.upload), item("Upload a folder", "upload", actions.uploadFolder), null,
      ...(openTerminal ? [item("Open terminal here", "terminal", () => openTerminal(path))] : []),
      item("Refresh", "refresh", () => reload()),
    ]);
  }
  menu(x, y, [
    ...(one ? [item("Open", one.dir ? "folder" : "file", () => open(one))] : []),
    ...(one?.dir && openTerminal ? [item("Open terminal here", "terminal", () => openTerminal(join(path, one.name)))] : []),
    item(one && !one.dir ? "Download" : "Download as zip", "download", actions.download), null,
    ...(one ? [item("Rename", "pencil", actions.rename)] : []),
    item("Delete", "trash", actions.delete),
  ]);
}

// ---- drag and drop ----

function wireDrag() {
  let mark = null;
  const unmark = () => { mark?.classList.remove("drop"); mark = null; };
  // Where a drop would go: a folder row, a breadcrumb, or the open folder.
  const targetOf = (e, internal) => {
    if (readOnly) return null;
    const folder = e.target.closest?.("[data-folder]");
    if (folder && !(internal && folder.getAttribute("aria-selected") === "true")) return { el: folder, dir: folder.dataset.folder };
    if (!internal && pane.contains(e.target) && !error && path !== null) return { el: pane, dir: path };
    return null;
  };

  rows.addEventListener("dragstart", (e) => {
    const i = indexOf(e.target);
    if (i < 0) return;
    if (!selected.has(shown[i].name)) select(i);
    const list = picked();
    e.dataTransfer.effectAllowed = "copyMove";
    e.dataTransfer.setData(INTERNAL, JSON.stringify(list.map((x) => join(path, x.name))));
    // Chrome and Edge can drag a file straight out to the desktop.
    if (list.length === 1) {
      const p = join(path, list[0].name), dir = list[0].dir;
      const href = new URL(dir ? api.zipURL([p]) : api.fileURL(p), location.href);
      e.dataTransfer.setData("DownloadURL", `application/octet-stream:${list[0].name.replaceAll(":", "_")}${dir ? ".zip" : ""}:${href}`);
    }
  });
  document.addEventListener("dragover", (e) => {
    const types = e.dataTransfer.types, internal = types.includes(INTERNAL);
    if (!internal && !types.includes("Files")) return;
    e.preventDefault(); // also stops a missed drop from opening the file
    const t = document.querySelector("dialog[open]") ? null : targetOf(e, internal);
    e.dataTransfer.dropEffect = t ? (internal ? "move" : "copy") : "none";
    if (t?.el === mark) return;
    unmark();
    if (!t) return;
    mark = t.el;
    if (mark === pane) pane.dataset.hint = `Drop to upload to ${path ? printable(base(path)) : rootName}`;
    mark.classList.add("drop");
  });
  document.addEventListener("dragleave", (e) => { if (!e.relatedTarget) unmark(); });
  document.addEventListener("dragend", unmark);
  document.addEventListener("drop", (e) => {
    const internal = e.dataTransfer.types.includes(INTERNAL);
    if (!internal && !e.dataTransfer.types.includes("Files")) return;
    e.preventDefault();
    const t = document.querySelector("dialog[open]") ? null : targetOf(e, internal);
    unmark();
    if (!t) return;
    if (internal) move(JSON.parse(e.dataTransfer.getData(INTERNAL)), t.dir);
    else send(fromDrop(e.dataTransfer), t.dir);
  });
}

// ---- keyboard ----

let typed = "", typedAt = 0;
function onKey(e) {
  const mod = e.metaKey || e.ctrlKey, n = shown.length;
  const step = (i) => { if (n) { i = Math.max(0, Math.min(n - 1, i)); reveal(i); select(i, { range: e.shiftKey }); } };
  const page = Math.max(1, Math.floor((scroller.clientHeight - HEAD) / ROW) - 1);
  const keys = {
    ArrowDown: () => step(active + 1), ArrowUp: () => (mod ? path && go(parent(path)) : step(active < 0 ? n - 1 : active - 1)),
    PageDown: () => step(active + page), PageUp: () => step(active - page), Home: () => step(0), End: () => step(n - 1),
    Enter: () => shown[active] && open(shown[active]),
    Backspace: () => (mod ? actions.delete() : path && go(parent(path))),
    Delete: actions.delete, F2: actions.rename,
    Escape: () => { selected.clear(); draw(); },
    ContextMenu: () => { const r = nodes.get(shown[active]?.name)?.getBoundingClientRect(); contextMenu(r ? r.left + 40 : 60, r ? r.bottom : 120); },
  };
  if (mod && e.key.toLowerCase() === "a") {
    e.preventDefault(); selected = new Set(shown.map((x) => x.name)); return draw();
  }
  if (keys[e.key]) { e.preventDefault(); return keys[e.key](); }
  if (e.key.length === 1 && !mod && !e.altKey) { // type to jump
    e.preventDefault();
    typed = Date.now() - typedAt < 800 ? typed + e.key : e.key;
    typedAt = Date.now();
    const i = shown.findIndex((x) => x.name.toLowerCase().startsWith(typed.toLowerCase()));
    if (i >= 0) { reveal(i); select(i); }
  }
}

export function start({ terminal, viewOnly }) {
  openTerminal = terminal;
  readOnly = viewOnly;
  if (readOnly) for (const name of ["upload", "uploadFolder", "mkfile", "mkdir", "rename", "delete"]) actions[name] = () => {};
  for (const id of ["upload", "mkdir", "download", "rename", "delete"]) $(id).addEventListener("click", actions[id]);
  $("up").addEventListener("click", () => go(parent(path)));
  $("refresh").addEventListener("click", () => reload());
  for (const id of ["pickfiles", "pickfolder"]) {
    $(id).addEventListener("change", (e) => { send(fromPicker(e.target.files), path); e.target.value = ""; });
  }
  filter.addEventListener("input", () => { scroller.scrollTop = 0; refresh(); });
  filter.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { filter.value = ""; refresh(); rows.focus({ preventScroll: true }); }
    if ((e.key === "ArrowDown" || e.key === "Enter") && shown.length) { e.preventDefault(); rows.focus({ preventScroll: true }); reveal(0); select(0); }
  });
  for (const b of document.querySelectorAll("[data-sort]")) {
    b.addEventListener("click", () => {
      const key = b.dataset.sort;
      sort = sort.key === key ? { key, dir: -sort.dir } : { key, dir: key === "name" ? 1 : -1 };
      refresh();
    });
  }
  scroller.addEventListener("scroll", draw, { passive: true });
  new ResizeObserver(draw).observe(scroller);

  rows.addEventListener("click", (e) => {
    const i = indexOf(e.target);
    if (i < 0) { selected.clear(); return draw(); }
    if (e.pointerType === "touch") return open(shown[i]); // no double-click on touch
    select(i, { range: e.shiftKey, toggle: e.metaKey || e.ctrlKey });
  });
  rows.addEventListener("dblclick", (e) => {
    const i = indexOf(e.target);
    if (i >= 0 && !e.shiftKey && !e.metaKey && !e.ctrlKey) open(shown[i]);
  });
  rows.addEventListener("contextmenu", (e) => {
    e.preventDefault();
    const i = indexOf(e.target);
    if (i < 0) { selected.clear(); draw(); } else if (!selected.has(shown[i].name)) select(i);
    rows.focus({ preventScroll: true });
    contextMenu(e.clientX, e.clientY);
  });
  rows.addEventListener("keydown", onKey);
  wireDrag();
  addEventListener("hashchange", () => { show("files"); load(pathFromHash()); });
  rows.focus({ preventScroll: true });
  return load(pathFromHash());
}
