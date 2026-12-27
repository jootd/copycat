// Terminal panel: tabs, each one shell over its own WebSocket.
import { Terminal } from "/vendor/xterm.js";
import { FitAddon } from "/vendor/addon-fit.js";
import { base } from "./api.js";
import { $, h, icon } from "./ui.js";
import { split } from "./split.js";

const panel = $("terminal");
const encoder = new TextEncoder();
const sessions = [];
let current = null;

const THEME = {
  background: "#151617", foreground: "#e8e8e6", cursor: "#ff9d5c", cursorAccent: "#151617", selectionBackground: "#5a4030",
  black: "#2b2d2f", red: "#ff8a80", green: "#8fce8b", yellow: "#e8c468", blue: "#86b3f5", magenta: "#d6a1e8", cyan: "#7fd0cf", white: "#d8d8d4",
  brightBlack: "#85898d", brightRed: "#ffaba3", brightGreen: "#aee3aa", brightYellow: "#f5d98c", brightBlue: "#aacbff", brightMagenta: "#e6c0f3", brightCyan: "#a5e5e4", brightWhite: "#ffffff",
};

const isToggle = (e) => e.ctrlKey && e.code === "Backquote";

class Session {
  // A fixed name stays, whatever title the shell sets.
  constructor(path, name, fixed) {
    this.path = path;
    this.term = new Terminal({
      theme: THEME, fontFamily: 'ui-monospace, "SF Mono", Menlo, "Cascadia Mono", "DejaVu Sans Mono", monospace',
      fontSize: 13, lineHeight: 1.2, cursorBlink: !matchMedia("(prefers-reduced-motion: reduce)").matches, scrollback: 10000, macOptionIsMeta: true,
    });
    this.fitter = new FitAddon();
    this.term.loadAddon(this.fitter);
    this.screen = h("div", { class: "screen", role: "tabpanel" });
    this.title = h("button", { role: "tab", onclick: () => show(this, true) }, name);
    this.tab = h("div", { class: "tab" }, this.title,
      h("button", { class: "x", "aria-label": `Close terminal ${name}`, onclick: () => close(this) }, icon("x")));
    $("screens").append(this.screen);
    $("tabs").append(this.tab);

    this.term.attachCustomKeyEventHandler((e) => !isToggle(e));
    this.term.onData((s) => (this.live() ? this.ws.send(encoder.encode(s)) : s === "\r" && this.ended && this.connect()));
    this.term.onBinary((s) => this.live() && this.ws.send(Uint8Array.from(s, (c) => c.charCodeAt(0))));
    this.term.onTitleChange((t) => {
      if (fixed) return;
      t = t.replace(/^\S+@[^\s:]+:\s*/, ""); // every tab is on the same server
      if (t.trim()) { this.title.textContent = /^[~/]/.test(t) ? base(t) || t : t; this.title.title = t; }
    });
    this.term.onResize(() => { // the shell redraws on every resize, so wait for a pause
      clearTimeout(this.timer);
      this.timer = setTimeout(() => this.sendSize(), 80);
    });
  }

  live() { return this.ws?.readyState === WebSocket.OPEN; }

  sendSize() { if (this.live()) this.ws.send(JSON.stringify({ cols: this.term.cols, rows: this.term.rows })); }

  connect() {
    this.ended = false;
    const q = new URLSearchParams({ path: this.path, cols: this.term.cols, rows: this.term.rows });
    const ws = (this.ws = new WebSocket(`ws://${location.host}/api/terminal?${q}`));
    ws.binaryType = "arraybuffer";
    ws.onopen = () => this.sendSize();
    ws.onmessage = (e) => {
      this.term.write(new Uint8Array(e.data));
      if (!this.typed) return;
      clearTimeout(this.typing); // wait until the prompt has been printed
      this.typing = setTimeout(() => { if (this.live()) ws.send(encoder.encode(this.typed)); this.typed = ""; }, 400);
    };
    ws.onclose = (e) => {
      if (this.closed) return;
      this.ended = true;
      const why = e.code === 1000 ? "Session ended" : e.reason || "Disconnected";
      // Leaving the full-screen buffer when not in it would move the cursor.
      const leave = this.term.buffer.active.type === "alternate" ? "\x1b[?1049l" : "";
      this.term.write(`\x1b[0m${leave}\r\n\x1b[90m${why}. Press Enter to start a new shell.\x1b[0m\r\n`);
    };
  }

  fit() { if (this.screen.clientWidth && this.screen.clientHeight) this.fitter.fit(); }
}

function show(s, focus) {
  current = s;
  for (const x of sessions) {
    x.screen.classList.toggle("on", x === s);
    x.tab.classList.toggle("on", x === s);
    x.title.setAttribute("aria-selected", x === s);
  }
  s.tab.scrollIntoView({ block: "nearest", inline: "nearest" });
  s.fit();
  if (focus) s.term.focus();
}

function close(s) {
  const i = sessions.indexOf(s);
  s.closed = true;
  s.ws?.close();
  s.term.dispose();
  s.screen.remove();
  s.tab.remove();
  sessions.splice(i, 1);
  if (current !== s) return;
  current = null;
  if (sessions.length) show(sessions[Math.min(i, sessions.length - 1)], true);
  else setOpen(false);
}

let getPath = () => "";

// openTerminal starts a shell in path. typed is put on the command line for the
// user to check. It only runs by itself if the caller ends it with "\r".
export function openTerminal(path, focus = true, typed = "", name = "") {
  panel.classList.remove("closed");
  const s = new Session(path, name || base(path) || "shell", !!name);
  s.typed = typed;
  sessions.push(s);
  show(s, false);
  s.term.open(s.screen);
  s.fit();
  s.connect();
  if (focus) s.term.focus();
}

function setOpen(on) {
  if (on && !sessions.length) return openTerminal(getPath());
  panel.classList.toggle("closed", !on);
  if (on) show(current, true);
  else $("rows").focus({ preventScroll: true });
}
const toggle = () => setOpen(panel.classList.contains("closed"));

export function start(pathOf) {
  getPath = pathOf;
  split($("splitter"), panel, { axis: "y", min: 110, reserve: 220 });
  let frame = 0;
  new ResizeObserver(() => { frame ||= requestAnimationFrame(() => { frame = 0; current?.fit(); }); }).observe($("screens"));
  $("newterm").addEventListener("click", () => openTerminal(getPath()));
  $("toggleterm").addEventListener("click", toggle);
  document.addEventListener("keydown", (e) => {
    if (isToggle(e) && !document.querySelector("dialog[open]")) { e.preventDefault(); toggle(); }
  }, true);
  openTerminal(getPath(), false);
}
