// The editor pane: one tab per open file, text in CodeMirror, images as a
// preview. Files that are neither are offered as downloads.
import { api, base } from "./api.js";
import { $, choose, fail, formatSize, h, icon, notice } from "./ui.js";
import { split } from "./split.js";
import { showing } from "./views.js";

const MAX_TEXT = 2_000_000;
const IMAGE = /\.(png|jpe?g|gif|webp|avif)$/i;
const work = $("work"), pane = $("editor"), panes = $("panes");
const dark = matchMedia("(prefers-color-scheme: dark)");

const tabs = [];
let current = null;
let cm = null;            // the CodeMirror bundle, loaded with the first file
let vimOn = false;
const opening = new Map(); // path -> promise, so a double open makes one tab
const live = new Map();    // every EditorView -> { tab, vim, theme }
let hooks = { saved() {}, absolute: (p) => p, focusFiles() {}, viewOnly: false, remember: true };

const changed = (t) => !!t.view && (t.deleted || !t.view.state.doc.eq(t.saved));
export const editing = () => tabs.some(changed);

export function download(url) {
  const a = h("a", { href: url, download: "" });
  document.body.append(a);
  a.click();
  a.remove();
}

// ---- opening ----

// openFile shows a file from the listing. mtime is its Unix time there.
export async function openFile(path, size, mtime) {
  const tab = tabs.find((t) => t.path === path);
  if (tab) {
    show(tab, true);
    if (tab.view && !tab.conflict && !changed(tab) && tab.mtime !== mtime) await reload(tab);
    return;
  }
  if (!opening.has(path)) opening.set(path, open(path, size).finally(() => opening.delete(path)));
  return opening.get(path);
}

async function open(path, size) {
  const name = base(path);
  if (IMAGE.test(name)) return openImage(path, name);
  const offer = (why) => { notice(`${name} ${why}`, { action: { label: "Download", run: () => download(api.fileURL(path)) }, timeout: 8000 }); };
  if (size > MAX_TEXT) return offer(`is ${formatSize(size)}, too large to open here.`);
  const [file] = await Promise.all([read(path), loadEditor()]);
  if (!file) return offer("isn’t a text file.");

  const tab = addTab(path);
  Object.assign(tab, { mtime: file.mtime, crlf: file.crlf });
  // The editor splits lines at \n, \r\n and \r. If joining them again does not
  // give back the same file, saving would silently rewrite it.
  const probe = cm.EditorState.create({ doc: file.text });
  const mixed = restore(tab, probe.doc) !== file.text;
  tab.readonly = hooks.viewOnly || mixed;
  tab.language = new cm.Compartment();
  tab.view = makeView(tab, probe.doc, tab.pane, [tab.language.of([]), cm.EditorView.updateListener.of((u) => {
    if (!u.docChanged) return;
    if (!tab.busy) tab.note = "";
    draw();
  })]);
  tab.saved = tab.view.state.doc;
  if (tab.readonly) tab.note = hooks.viewOnly ? "View only" : "Read-only: mixed line endings";
  show(tab, true);
  setLanguage(tab);
}

async function loadEditor() {
  if (cm) return;
  const [module, settings] = await Promise.all([import("/vendor/codemirror/codemirror.js"), hooks.remember ? api.settings().catch(() => ({})) : {}]);
  if (cm) return;
  cm = module;
  vimOn = !!settings.vim;
  $("vim").checked = vimOn;
  const own = (editor) => live.get(editor.cm6)?.tab;
  const force = (params) => params.argString?.trim() === "!";
  // Vim still uses the editor after a command returns, so act once it is done.
  const define = (name, short, run) => cm.Vim.defineEx(name, short, (e, p) => { const t = own(e); setTimeout(() => run(t, p)); });
  define("write", "w", (t) => store(t));
  define("quit", "q", (t, p) => close(t, force(p)));
  define("wq", "wq", async (t) => { if (await store(t)) close(t); });
  define("xit", "x", async (t) => { if (await store(t)) close(t); });
}

// read resolves to null when the file is not text.
async function read(path) {
  const res = await api.read(path);
  const bytes = new Uint8Array(await res.arrayBuffer());
  if (bytes.includes(0)) return null;
  try {
    const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    return { text, crlf: text.includes("\r\n"), mtime: Number(res.headers.get("X-Mtime")) };
  } catch { return null; }
}

const restore = (tab, doc) => doc.sliceString(0, doc.length, tab.crlf ? "\r\n" : "\n");

async function reload(tab) {
  const file = await read(tab.path);
  if (!file || changed(tab)) return;
  adopt(tab, file);
}

// adopt makes the server's version the tab's content. It can be undone.
function adopt(tab, file) {
  replace(tab.view, file.text);
  Object.assign(tab, { saved: tab.view.state.doc, mtime: file.mtime, crlf: file.crlf, deleted: false });
  draw();
}

function replace(view, text) {
  const doc = view.state.toText(text);
  if (doc.eq(view.state.doc)) return;
  view.dispatch({
    annotations: cm.isolateHistory.of("full"), // one undo step of its own
    changes: { from: 0, to: view.state.doc.length, insert: doc },
    selection: { anchor: Math.min(view.state.selection.main.head, doc.length) },
  });
}

function openImage(path, name) {
  const tab = addTab(path);
  const img = h("img", { src: api.imageURL(path), alt: name });
  img.onerror = () => tab.pane.replaceChildren(h("p", {}, "This image can’t be displayed."));
  img.onload = () => { tab.note = `${img.naturalWidth} × ${img.naturalHeight}`; draw(); };
  tab.pane.classList.add("image");
  tab.pane.append(img);
  show(tab, true);
}

// ---- CodeMirror setup ----

const highlight = () => {
  const t = cm.tags, style = (tag, name, more) => ({ tag, color: `var(--syn-${name})`, ...more });
  return cm.HighlightStyle.define([
    style([t.comment, t.meta, t.processingInstruction], "comment"),
    style([t.keyword, t.operatorKeyword, t.modifier, t.controlKeyword], "keyword"),
    style([t.string, t.special(t.string), t.regexp, t.inserted], "string"),
    style([t.number, t.bool, t.null, t.atom, t.unit, t.color], "number"),
    style([t.typeName, t.className, t.namespace, t.tagName], "type"),
    style([t.propertyName, t.attributeName, t.definition(t.variableName), t.function(t.variableName), t.labelName], "name"),
    style(t.deleted, "bad"), style(t.invalid, "bad"),
    { tag: t.heading, fontWeight: "600" }, { tag: t.strong, fontWeight: "600" }, { tag: t.emphasis, fontStyle: "italic" },
    { tag: [t.link, t.url], textDecoration: "underline" },
  ]);
};

// The indentation a file already uses, so Tab matches it.
function indentOf(doc) {
  let best = 0;
  for (let i = 1; i <= Math.min(doc.lines, 500); i++) {
    const [space] = doc.line(i).text.match(/^\s*/);
    if (space.startsWith("\t")) return "\t";
    if (space.length > 1 && (!best || space.length < best)) best = space.length;
  }
  return " ".repeat(best && best <= 8 ? best : 4);
}

function setup(tab, doc, vim, theme, { readonly = tab.readonly, label = base(tab.path) } = {}) {
  return [
    vim.of(vimOn ? cm.vim() : []), // must come before the other keys
    theme.of(cm.EditorView.darkTheme.of(dark.matches)),
    cm.lineNumbers(), cm.foldGutter(), cm.highlightSpecialChars(), cm.history(), cm.drawSelection(), cm.dropCursor(),
    cm.EditorState.allowMultipleSelections.of(true), cm.indentOnInput(), cm.syntaxHighlighting(highlight()),
    cm.bracketMatching(), cm.closeBrackets(), cm.rectangularSelection(), cm.crosshairCursor(),
    cm.highlightActiveLine(), cm.highlightActiveLineGutter(), cm.highlightSelectionMatches(), cm.search({ top: true }),
    cm.keymap.of([...cm.closeBracketsKeymap, ...cm.searchKeymap, ...cm.historyKeymap, ...cm.foldKeymap, ...cm.defaultKeymap, cm.indentWithTab]),
    cm.indentUnit.of(indentOf(doc)), cm.EditorState.tabSize.of(4), cm.EditorState.readOnly.of(readonly),
    cm.EditorView.contentAttributes.of({ "aria-label": label }),
  ];
}

function makeView(tab, doc, parent, extra) {
  const vim = new cm.Compartment(), theme = new cm.Compartment();
  const view = new cm.EditorView({ doc, parent, extensions: [setup(tab, doc, vim, theme), extra] });
  live.set(view, { tab, vim, theme });
  return view;
}

async function setLanguage(tab) {
  try {
    const found = await cm.languageFor(hooks.absolute(tab.path), tab.view.state.doc.line(1).text);
    if (!tabs.includes(tab)) return;
    tab.languageName = found?.name ?? "Plain text";
    tab.support = found?.support ?? [];
    tab.view.dispatch({ effects: tab.language.reconfigure(tab.support) });
    draw();
  } catch { /* highlighting is optional */ }
}

function setVim(on) {
  vimOn = on;
  for (const [view, { vim }] of live) view.dispatch({ effects: vim.reconfigure(on ? cm.vim() : []) });
  if (hooks.remember) api.saveSettings({ vim: on }).catch(fail);
  focus();
}

dark.addEventListener("change", () => {
  for (const [view, { theme }] of live) view.dispatch({ effects: theme.reconfigure(cm.EditorView.darkTheme.of(dark.matches)) });
});

// ---- tabs ----

function addTab(path) {
  const tab = { path, note: "", bad: false };
  tab.title = h("button", { role: "tab", onclick: () => show(tab, true) });
  tab.cross = h("button", { class: "x", onclick: () => close(tab) }, icon("x"));
  tab.el = h("div", { class: "tab", onauxclick: (e) => { if (e.button === 1) { e.preventDefault(); close(tab); } } },
    tab.title, h("span", { class: "unsaved", "aria-hidden": "true" }), tab.cross);
  tab.pane = h("div", { class: "pane", role: "tabpanel" });
  tabs.push(tab);
  $("filetabs").append(tab.el);
  panes.append(tab.pane);
  return tab;
}

function draw() {
  pane.hidden = tabs.length === 0;
  if (!tabs.length) work.classList.remove("away");
  $("showeditor").hidden = !tabs.length;
  $("showeditor").textContent = `Open files (${tabs.length})`;
  for (const t of tabs) {
    const name = base(t.path), dirty = changed(t);
    t.title.textContent = name;
    t.title.title = t.path;
    t.title.setAttribute("aria-label", dirty ? `${name}, unsaved` : name);
    t.title.setAttribute("aria-selected", t === current);
    t.cross.setAttribute("aria-label", `Close ${name}`);
    t.el.classList.toggle("on", t === current);
    t.el.classList.toggle("dirty", dirty);
    t.pane.classList.toggle("on", t === current);
  }
  if (!current) return;
  const dirty = changed(current);
  $("save").disabled = !dirty || !!current.busy || !!current.conflict;
  const note = $("note");
  note.textContent = current.note || (current.deleted ? "Deleted on the server" : dirty ? "Edited" : "");
  note.title = note.textContent;
  note.classList.toggle("bad", !!current.note && current.bad);
  $("language").textContent = current.view ? current.languageName ?? "" : "Image";
}

const say = (tab, note, bad = false) => { tab.note = note; tab.bad = bad; draw(); };

function focus() { (current?.conflict?.merge.b ?? current?.view)?.focus(); }

function show(tab, focused) {
  current = tab;
  work.classList.remove("away");
  draw();
  tab.el.scrollIntoView({ block: "nearest", inline: "nearest" });
  if (focused) tab.view ? focus() : tab.title.focus();
}

async function close(tab, force = false) {
  if (!tab || !tabs.includes(tab)) return;
  if (!force && (changed(tab) || tab.conflict)) {
    show(tab);
    const answer = await choose({
      title: `Save your changes to ${base(tab.path)}?`, text: "Your changes will be lost if you don’t save them.",
      actions: [{ label: "Don’t save", value: "discard" }, { label: "Save", value: "save", style: "primary" }],
    });
    if (!answer || (answer === "save" && !(await store(tab)))) return;
    if (!tabs.includes(tab)) return;
  }
  endConflict(tab);
  if (tab.view) { live.delete(tab.view); tab.view.destroy(); }
  const i = tabs.indexOf(tab);
  tabs.splice(i, 1);
  tab.el.remove();
  tab.pane.remove();
  if (current === tab) {
    current = null;
    if (tabs.length) return show(tabs[Math.min(i, tabs.length - 1)], true);
    hooks.focusFiles();
  }
  draw();
}

// ---- saving ----

// store resolves to true when the tab's content is on the server.
async function store(tab) {
  if (!tab?.view || tab.busy) return false;
  if (tab.conflict) return saveMine(tab);
  if (!changed(tab)) return true;
  tab.busy = true;
  say(tab, "Saving…");
  const doc = tab.view.state.doc, path = tab.path;
  try {
    const file = await api.save(path, restore(tab, doc), tab.deleted ? null : tab.mtime);
    Object.assign(tab, { mtime: file.mtime, saved: doc, deleted: false, busy: false });
    say(tab, file.newOwner ? "Saved, but the file’s owner changed" : changed(tab) ? "" : "Saved");
    hooks.saved(path, file);
    return true;
  } catch (err) {
    tab.busy = false;
    if (err.status !== 409) { say(tab, err.message, true); return false; }
    say(tab, "");
    try { return await compare(tab); }
    catch (e) { say(tab, e.message, true); return false; }
  }
}

// compare handles a save that was refused because the server's copy is not the
// one this tab was opened from.
async function compare(tab) {
  const name = base(tab.path);
  let theirs;
  try { theirs = await read(tab.path); }
  catch (err) {
    if (err.status !== 404) throw err;
    tab.deleted = true;
    draw();
    const again = await choose({
      title: `${name} was deleted on the server`, text: "You can create it again with your version.",
      actions: [{ label: "Create again", value: true, style: "primary" }],
    });
    return again ? store(tab) : false;
  }
  tab.deleted = false;
  if (!theirs) {
    say(tab, "The server’s copy is no longer a text file. Nothing was saved.", true);
    return false;
  }
  if (theirs.text === restore(tab, tab.view.state.doc)) {
    Object.assign(tab, { saved: tab.view.state.doc, mtime: theirs.mtime });
    say(tab, "Saved");
    return true;
  }

  const body = h("div", { class: "compare" });
  const el = h("div", { class: "conflict", role: "group", "aria-label": "Compare versions" },
    h("div", { class: "why" }, h("p", {}, h("b", {}, `${name} changed on the server`), " after you opened it. Nothing has been saved yet."),
      h("button", { class: "btn", onclick: () => { endConflict(tab); draw(); focus(); } }, "Cancel"),
      h("button", { class: "btn quiet", onclick: () => { endConflict(tab); adopt(tab, theirs); say(tab, "Using the server’s version"); focus(); } }, "Use server version"),
      h("button", { class: "btn primary", onclick: () => store(tab) }, "Save mine")),
    h("div", { class: "sides" }, h("span", {}, "On the server"), h("span", {}, "Yours (you can edit this side)")), body);
  tab.pane.append(el);
  const side = (doc, options) => {
    const vim = new cm.Compartment(), theme = new cm.Compartment();
    return { parts: { tab, vim, theme }, config: { doc, extensions: [setup(tab, cm.EditorState.create({ doc }).doc, vim, theme, options), tab.support ?? []] } };
  };
  const a = side(theirs.text, { readonly: true, label: `${name} on the server` });
  const b = side(tab.view.state.doc, { label: `${name}, your version` });
  const merge = new cm.MergeView({ a: a.config, b: b.config, parent: body, revertControls: "a-to-b", collapseUnchanged: { margin: 3, minSize: 6 } });
  live.set(merge.a, a.parts);
  live.set(merge.b, b.parts);
  tab.conflict = { el, merge, mtime: theirs.mtime };
  show(tab, true);
  return false;
}

// endConflict returns to the normal editor, keeping edits made while comparing.
function endConflict(tab) {
  if (!tab.conflict) return;
  const { el, merge } = tab.conflict;
  tab.conflict = null;
  replace(tab.view, merge.b.state.doc.toString());
  live.delete(merge.a);
  live.delete(merge.b);
  merge.destroy();
  el.remove();
}

function saveMine(tab) {
  tab.mtime = tab.conflict.mtime; // the version just reviewed; a newer one asks again
  endConflict(tab);
  focus();
  return store(tab);
}

// ---- keeping up with the file list ----

const under = (path, dir) => path === dir || path.startsWith(`${dir}/`);

export function moved(from, to) {
  for (const t of tabs) {
    if (!under(t.path, from)) continue;
    t.path = to + t.path.slice(from.length);
    if (t.view) setLanguage(t);
  }
  draw();
}

export function removed(path) {
  for (const t of tabs.filter((x) => under(x.path, path))) {
    if (changed(t) || t.conflict) { endConflict(t); t.deleted = true; t.note = ""; } else close(t, true);
  }
  draw();
}

export function start(options) {
  hooks = options;
  split($("editorsplit"), pane, { axis: "x", min: 280, reserve: 240 });
  $("save").addEventListener("click", () => store(current));
  $("vim").addEventListener("change", (e) => setVim(e.target.checked));
  $("back").addEventListener("click", () => { work.classList.add("away"); hooks.focusFiles(); });
  $("showeditor").addEventListener("click", () => show(current, true));
  document.addEventListener("keydown", (e) => {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || e.key.toLowerCase() !== "s" || !current || $("terminal").contains(e.target)) return;
    e.preventDefault(); // the browser would save the page
    if (showing("files") && !document.querySelector("dialog[open]")) store(current);
  }, true);
}
