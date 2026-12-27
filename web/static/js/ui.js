// Small shared building blocks: elements, icons, dialogs, menus, notices.
export const $ = (id) => document.getElementById(id);

export function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (k in el && typeof v !== "string") el[k] = v;
    else el.setAttribute(k, v);
  }
  el.append(...children.filter((c) => c != null)); // strings become text, never HTML
  return el;
}

const ICONS = {
  folder: "M1.75 4.25c0-.8.6-1.5 1.4-1.5h2.7l1.6 1.75h5.4c.8 0 1.4.7 1.4 1.5v5.75c0 .8-.6 1.5-1.4 1.5H3.15c-.8 0-1.4-.7-1.4-1.5z",
  file: "M9 1.75H4.5c-.7 0-1.25.55-1.25 1.25v10c0 .7.55 1.25 1.25 1.25h7c.7 0 1.25-.55 1.25-1.25V5.5zM9 1.75V5.5h3.75",
  upload: "M8 10.5v-8M4.75 5.5 8 2.25l3.25 3.25M2.25 10.5v2.25c0 .55.45 1 1 1h9.5c.55 0 1-.45 1-1V10.5",
  download: "M8 2.25v8M4.75 7.25 8 10.5l3.25-3.25M2.25 10.5v2.25c0 .55.45 1 1 1h9.5c.55 0 1-.45 1-1V10.5",
  pencil: "m2.5 13.5.6-2.9 7.8-7.8a1.2 1.2 0 0 1 1.7 0l.6.6a1.2 1.2 0 0 1 0 1.7l-7.8 7.8z",
  trash: "M2.75 4.25h10.5M6 4.25v-1.5h4v1.5M4 4.25l.6 8.5c0 .6.5 1 1 1h4.8c.5 0 1-.4 1-1l.6-8.5",
  terminal: "m3 4.5 3.5 3.5L3 11.5M8.5 11.5H13",
  up: "M8 13V3M3.75 7.25 8 3l4.25 4.25",
  plus: "M8 3v10M3 8h10",
  x: "m4 4 8 8M12 4l-8 8",
  play: "M5 3.25v9.5L12.5 8z",
  chevron: "m6 4 4 4-4 4",
  back: "M13 8H3M7.25 3.75 3 8l4.25 4.25",
  refresh: "M13.25 8A5.25 5.25 0 1 1 11.6 4.2l1.65 1.55M13.25 2.5v3.25H10",
  panel: "M2.25 3.25h11.5v9.5H2.25zM2.25 9h11.5",
};

export function icon(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", ICONS[name]);
  svg.append(path);
  return svg;
}

export function label(button, iconName, text) {
  button.replaceChildren(icon(iconName), ...(text ? [h("span", {}, text)] : []));
  if (text) button.title = text;
}

export const plural = (n, one, many = one + "s") => `${n.toLocaleString()} ${n === 1 ? one : many}`;

export function formatSize(n) {
  if (n < 1000) return `${n} B`;
  let unit = -1;
  do { n /= 1000; unit++; } while (n >= 999.5 && unit < 4);
  return `${n < 9.95 ? n.toFixed(1) : Math.round(n)} ${["KB", "MB", "GB", "TB", "PB"][unit]}`;
}

function open(dialog) {
  document.body.append(dialog);
  dialog.addEventListener("close", () => setTimeout(() => dialog.remove(), 250), { once: true });
  dialog.showModal();
}

// choose resolves to the picked action's value, or null when dismissed.
export function choose({ title, text, items = [], actions }) {
  return new Promise((resolve) => {
    let picked = null;
    const shown = items.slice(0, 50);
    const dialog = h("dialog", { "aria-label": title },
      h("h2", {}, title), text ? h("p", {}, text) : null,
      shown.length ? h("ul", {}, ...shown.map((i) => h("li", {}, i)),
        items.length > shown.length ? h("li", {}, `and ${items.length - shown.length} more`) : null) : null,
      h("div", { class: "actions" },
        h("button", { class: "btn quiet", onclick: () => dialog.close() }, "Cancel"),
        ...actions.map((a) => h("button", {
          class: `btn ${a.style || "quiet"}`, onclick: () => { picked = a.value; dialog.close(); },
        }, a.label))));
    dialog.addEventListener("close", () => resolve(picked), { once: true });
    open(dialog);
  });
}

// askName keeps the dialog open until submit succeeds, showing its error.
export function askName({ title, value = "", action, submit }) {
  const input = h("input", { type: "text", "aria-label": title, autocomplete: "off", spellcheck: "false" });
  input.value = value;
  const error = h("p", { class: "error", role: "alert" });
  const ok = h("button", { class: "btn primary", type: "submit" }, action);
  const form = h("form", {
    onsubmit: async (e) => {
      e.preventDefault();
      const name = input.value;
      if (!name.trim() || name === "." || name === "..") return void (error.textContent = "Enter a name.");
      if (name.includes("/")) return void (error.textContent = "A name can’t contain “/”.");
      ok.disabled = true;
      try { await submit(name); dialog.close(); }
      catch (err) { error.textContent = err.message; }
      ok.disabled = false;
    },
  }, h("h2", {}, title), input, error,
    h("div", { class: "actions" },
      h("button", { class: "btn quiet", type: "button", onclick: () => dialog.close() }, "Cancel"), ok));
  const dialog = h("dialog", { "aria-label": title }, form);
  open(dialog);
  const dot = value.lastIndexOf(".");
  input.focus();
  input.setSelectionRange(0, dot > 0 ? dot : value.length); // leave the extension alone
}

// menu opens at a point. Items are {label, icon, run} or null for a divider.
export function menu(x, y, items) {
  const back = document.activeElement;
  const el = h("div", { class: "menu", role: "menu", popover: "auto" }, ...items.map((i) => i
    ? h("button", { role: "menuitem", tabindex: "-1", onclick: () => { el.hidePopover(); i.run(); } }, icon(i.icon), i.label)
    : h("hr")));
  const buttons = [...el.querySelectorAll("button")];
  el.addEventListener("keydown", (e) => {
    const at = buttons.indexOf(document.activeElement), n = buttons.length;
    const to = { ArrowDown: at + 1, ArrowUp: at < 0 ? n - 1 : at - 1 + n, Home: 0, End: n - 1 }[e.key];
    if (e.key === "Tab") { e.preventDefault(); el.hidePopover(); }
    if (to === undefined) return;
    e.preventDefault();
    buttons[to % n].focus();
  });
  el.addEventListener("toggle", (e) => {
    if (e.newState !== "closed") return;
    if (el.contains(document.activeElement) || document.activeElement === document.body) back?.focus?.({ preventScroll: true });
    el.remove();
  });
  document.body.append(el);
  el.showPopover();
  // offsetWidth ignores the opening scale, unlike getBoundingClientRect.
  const left = Math.max(8, Math.min(x, innerWidth - el.offsetWidth - 8));
  const top = Math.max(8, Math.min(y, innerHeight - el.offsetHeight - 8));
  el.style.left = `${left}px`;
  el.style.top = `${top}px`;
  el.style.transformOrigin = `${x - left}px ${y - top}px`;
  el.tabIndex = -1;
  el.focus();
}

// notice shows a card in the corner and returns a function that removes it.
export function notice(content, { bad = false, action, dismiss, timeout = bad ? 0 : 5000 } = {}) {
  const close = () => {
    clearTimeout(timer);
    el.classList.add("leaving");
    setTimeout(() => {
      el.remove();
      if (!$("notices").childElementCount) $("notices").hidePopover();
    }, 220);
  };
  const el = h("div", { class: `notice${bad ? " bad" : ""}` },
    h("div", {}, content),
    action ? h("button", { class: "btn quiet", onclick: () => { close(); action.run(); } }, action.label) : null,
    h("button", { class: "btn icon", "aria-label": dismiss ? "Cancel" : "Dismiss", onclick: dismiss || close }, icon("x")));
  const box = $("notices");
  if (box.matches(":popover-open")) box.hidePopover(); // reopen above any dialog
  box.append(el);
  box.showPopover();
  const timer = timeout ? setTimeout(close, timeout) : 0;
  return close;
}

export const fail = (err) => { if (err.name !== "AbortError") notice(err.message, { bad: true }); };
