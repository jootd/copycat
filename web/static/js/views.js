// Switches the main area between views. Hidden views stay as they are, so
// unsaved edits, scroll positions and selections survive.
import { $, h } from "./ui.js";

const views = new Map(); // name -> { shown, hidden }
let current = "files";
export const showing = (name) => current === name;

export function add(name, label, hooks = {}) {
  views.set(name, hooks);
  $("switch").append(h("button", { "aria-pressed": String(name === current), "data-view": name, onclick: () => show(name) }, label));
}

export function show(name) {
  if (name === current) return;
  views.get(current)?.hidden?.();
  current = name;
  for (const b of $("switch").children) b.setAttribute("aria-pressed", b.dataset.view === name);
  for (const v of document.querySelectorAll(".view")) v.classList.toggle("off", v.id !== `view-${name}`);
  document.body.dataset.view = name;
  views.get(name)?.shown?.();
}
