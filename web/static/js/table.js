// A table for live data. Values change in place, and rows never move while the
// pointer or keyboard is on them, so nobody acts on the wrong one.
import { h, icon } from "./ui.js";

const ROW = 32, HEAD = 30;
const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

// columns: [{ key, label, num, first }], where first is the initial sort direction.
// open shows the children of new items at once.
// Items: { key, cells: {column: text}, sort: {column: value}, heat, count, note, dim, children }.
export function createTable(root, { label, columns, sort, multi = true, open = false, onOpen, onMenu, onRemove, onChange }) {
  let items = [];             // as displayed: sorted, with rows that ended while held
  let latest = [];            // as last supplied
  let flat = [];              // items and the children of expanded ones
  const rank = new Map();     // key -> last position, reused while held
  const expanded = new Set(), met = new Set(), nodes = new Map();
  let selected = new Set(), active = null, anchor = null; // keys
  let over = false, keyUntil = 0, timer = 0, wasHeld = false, busy = () => false;

  const heads = columns.map((c) => h("button", { class: `c-${c.key}${c.num ? " num" : ""}`, onclick: () => sortBy(c) }, c.label));
  const head = h("div", { class: "lhead lrow" }, ...heads);
  const rows = h("div", { class: "lrows", role: "treegrid", "aria-label": label, "aria-multiselectable": multi, tabindex: "0" });
  const scroller = h("div", { class: "lscroll" }, head, rows);
  root.append(scroller);

  const held = () => over || Date.now() < keyUntil || busy();
  const holdKeys = (ms = 4000) => {
    keyUntil = Date.now() + ms;
    clearTimeout(timer);
    timer = setTimeout(arrange, ms + 20);
  };

  function sortBy(c) {
    sort = sort.key === c.key ? { key: c.key, dir: -sort.dir } : { key: c.key, dir: c.first ?? 1 };
    arrange(true);
  }

  function compare(a, b) {
    const x = a.sort[sort.key], y = b.sort[sort.key];
    const d = typeof x === "number" ? x - y : collator.compare(x, y);
    return d * sort.dir || collator.compare(a.sort[columns[0].key], b.sort[columns[0].key]) || (a.key < b.key ? -1 : 1);
  }

  // order sorts a list, or while held keeps every row where it was: ended rows
  // stay as placeholders and new ones go last.
  function order(list, before, hold) {
    if (!hold) return [...list].sort(compare);
    const now = new Set(list.map((i) => i.key));
    const ended = before.filter((i) => !now.has(i.key)).map((i) => ({ ...i, ended: true, children: undefined }));
    return [...list, ...ended].sort((a, b) => (rank.get(a.key) ?? 1e9) - (rank.get(b.key) ?? 1e9) || compare(a, b));
  }

  function arrange(force = false) {
    const hold = force !== true && held();
    const sorted = (list, before) => {
      const old = new Map(before.map((i) => [i.key, i]));
      return order(list, before, hold).map((i) => (i.children && !i.ended
        ? { ...i, children: sorted(i.children, old.get(i.key)?.children ?? []) } : i));
    };
    items = sorted(latest, items);
    if (!hold) rank.clear();
    let n = rank.size;
    const seat = (list) => { for (const i of list) if (!rank.has(i.key)) rank.set(i.key, n++); for (const i of list) if (i.children) seat(i.children); };
    seat(items);
    wasHeld = hold;
    flatten();
  }

  function flatten() {
    if (open) for (const i of items) if (i.children && !met.has(i.key)) { met.add(i.key); expanded.add(i.key); }
    flat = [];
    const add = (list, depth) => { for (const i of list) { flat.push({ ...i, depth }); if (i.children && expanded.has(i.key)) add(i.children, depth + 1); } };
    add(items, 0);
    const usable = new Set(flat.filter((i) => !i.ended).map((i) => i.key));
    selected = new Set([...selected].filter((k) => usable.has(k)));
    draw();
    onChange?.();
  }

  function draw() {
    columns.forEach((c, i) => {
      const on = c.key === sort.key, text = c.label + (on ? (sort.dir > 0 ? " ↑" : " ↓") : "");
      if (heads[i].textContent !== text) heads[i].textContent = text;
      heads[i].setAttribute("aria-pressed", on);
    });
    rows.style.minHeight = `${flat.length * ROW + 8}px`;
    const first = Math.max(0, Math.floor(scroller.scrollTop / ROW) - 8);
    const last = Math.min(flat.length, Math.ceil((scroller.scrollTop + scroller.clientHeight) / ROW) + 8);
    const keep = new Set();
    rows.removeAttribute("aria-activedescendant");
    for (let i = first; i < last; i++) {
      const item = flat[i];
      keep.add(item.key);
      let el = nodes.get(item.key);
      if (!el) { el = makeRow(item.key); nodes.set(item.key, el); rows.append(el.row); }
      update(el, item, i);
    }
    for (const [key, el] of nodes) if (!keep.has(key)) { el.row.remove(); nodes.delete(key); }
  }

  let ids = 0;
  function makeRow(key) {
    const el = { cells: {}, twist: h("span", { class: "twist" }, icon("chevron")), name: h("span", { class: "lname" }), count: h("span", { class: "tally" }), note: h("span", { class: "rownote" }) };
    el.row = h("div", { class: "lrow", role: "row", id: `${root.id}-r${ids++}` }, ...columns.map((c, i) => (el.cells[c.key] =
      h("span", { class: `c-${c.key}${c.num ? " num" : ""}`, role: "gridcell" }, ...(i ? [] : [el.twist, el.name, el.count, el.note])))));
    el.row.dataset.key = key;
    return el;
  }

  const text = (el, s = "") => { if (el.textContent !== s) { el.textContent = s; el.title = s; } };
  function update(el, item, i) {
    el.row.style.top = `${i * ROW + 2}px`;
    el.row.style.setProperty("--depth", Math.min(item.depth, 8));
    columns.forEach((c, n) => {
      text(n ? el.cells[c.key] : el.name, item.cells[c.key]);
      const heat = item.ended ? 0 : item.heat?.[c.key];
      if (heat !== undefined) el.cells[c.key].style.setProperty("--heat", `${heat}%`);
    });
    text(el.count, item.count);
    text(el.note, item.ended ? "Ended" : item.note);
    const open = expanded.has(item.key);
    el.row.className = `lrow${item.depth ? " child" : ""}${item.children ? " group" : ""}${open ? " open" : ""}${item.ended ? " ended" : ""}${item.dim ? " dim" : ""}${item.bad ? " bad" : ""}${item.key === active ? " active" : ""}`;
    el.row.setAttribute("aria-selected", selected.has(item.key));
    el.row.setAttribute("aria-level", item.depth + 1);
    if (item.children) el.row.setAttribute("aria-expanded", open); else el.row.removeAttribute("aria-expanded");
    if (item.key === active) rows.setAttribute("aria-activedescendant", el.row.id);
  }

  const at = (key) => flat.findIndex((i) => i.key === key);
  const itemOf = (target) => flat[at(target.closest?.(".lrows .lrow")?.dataset.key)];

  function select(item, { range, toggle } = {}) {
    if (item.ended) return;
    if (multi && range && at(anchor) >= 0) {
      const [a, b] = [at(anchor), at(item.key)].sort((x, y) => x - y);
      selected = new Set(flat.slice(a, b + 1).filter((i) => !i.ended).map((i) => i.key));
    } else {
      if (!multi || !toggle) selected = new Set([item.key]);
      else if (!selected.delete(item.key)) selected.add(item.key);
      anchor = item.key;
    }
    active = item.key;
    draw();
    onChange?.();
  }

  function clear() { selected.clear(); draw(); onChange?.(); }

  function toggle(item, open = !expanded.has(item.key)) {
    if (!item.children) return;
    if (open) expanded.add(item.key); else expanded.delete(item.key);
    flatten();
  }

  function reveal(i) {
    const y = i * ROW, room = scroller.clientHeight - HEAD;
    if (y < scroller.scrollTop) scroller.scrollTop = y;
    else if (y + ROW + 6 > scroller.scrollTop + room) scroller.scrollTop = y + ROW + 6 - room;
  }

  rows.addEventListener("click", (e) => {
    const item = itemOf(e.target);
    if (!item) return clear();
    if (e.target.closest(".twist")) return toggle(item);
    select(item, { range: e.shiftKey, toggle: e.metaKey || e.ctrlKey });
  });
  rows.addEventListener("dblclick", (e) => {
    const item = itemOf(e.target);
    if (!item || item.ended || e.target.closest(".twist")) return;
    if (item.children) toggle(item); else onOpen?.(item);
  });
  rows.addEventListener("contextmenu", (e) => {
    e.preventDefault();
    const item = itemOf(e.target);
    if (!item || item.ended) return;
    if (!selected.has(item.key)) select(item);
    rows.focus({ preventScroll: true });
    onMenu?.(e.clientX, e.clientY);
  });
  rows.addEventListener("keydown", (e) => {
    const n = flat.length, i = at(active), item = flat[i];
    const step = (to, by) => {
      to = Math.max(0, Math.min(n - 1, to));
      while (flat[to]?.ended && flat[to + by]) to += by;
      if (flat[to] && !flat[to].ended) { reveal(to); select(flat[to], { range: e.shiftKey }); }
    };
    const page = Math.max(1, Math.floor((scroller.clientHeight - HEAD) / ROW) - 1);
    const run = {
      ArrowDown: () => step(i + 1, 1), ArrowUp: () => step(i < 0 ? n - 1 : i - 1, -1), PageDown: () => step(i + page, 1), PageUp: () => step(i - page, -1),
      Home: () => step(0, 1), End: () => step(n - 1, -1),
      ArrowRight: () => item && toggle(item, true), ArrowLeft: () => item && toggle(item, false),
      Enter: () => item && !item.ended && (item.children ? toggle(item) : onOpen?.(item)),
      Delete: () => onRemove?.(), Escape: clear,
      ContextMenu: () => { const r = nodes.get(active)?.row.getBoundingClientRect(); if (r) onMenu?.(r.left + 40, r.bottom); },
    }[e.key] ?? (e.key === "Backspace" && (e.metaKey || e.ctrlKey) ? () => onRemove?.() : null);
    if (!run || ((e.metaKey || e.ctrlKey) && e.key !== "Backspace")) return;
    e.preventDefault();
    holdKeys();
    run();
  });
  rows.addEventListener("pointerenter", (e) => { if (e.pointerType === "mouse") over = true; });
  rows.addEventListener("pointerleave", (e) => { if (e.pointerType === "mouse") { over = false; arrange(); } });
  rows.addEventListener("pointerdown", (e) => { if (e.pointerType !== "mouse") holdKeys(); });
  scroller.addEventListener("scroll", draw, { passive: true });
  new ResizeObserver(draw).observe(scroller);

  return {
    set(list, { resort = false } = {}) { latest = list; arrange(resort); },
    selection: () => flat.filter((i) => selected.has(i.key)),
    count: () => latest.length,
    held: () => wasHeld,
    holdWhile(fn) { busy = fn; },
    top() { scroller.scrollTop = 0; },
    focus: () => rows.focus({ preventScroll: true }),
    first() { const i = flat.find((x) => !x.ended); if (i) { reveal(0); select(i); } rows.focus({ preventScroll: true }); },
  };
}
