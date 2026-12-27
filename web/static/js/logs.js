// A dialog with the last log lines of something. read returns { text, command },
// where command follows the log in the terminal.
import { h, icon } from "./ui.js";

export function showLogs(name, read, openTerminal) {
  const text = h("pre", { tabindex: "0", "aria-label": `Logs of ${name}` }, "Reading logs…");
  const follow = h("button", { class: "btn quiet", hidden: true }, "Follow in terminal");
  const dialog = h("dialog", { class: "logs", "aria-label": `Logs of ${name}` },
    h("header", {}, h("h2", {}, `${name}, last 200 log lines`), follow,
      h("button", { class: "btn icon", "aria-label": "Refresh", title: "Refresh", onclick: () => load() }, icon("refresh")),
      h("button", { class: "btn icon", "aria-label": "Close", title: "Close", onclick: () => dialog.close() }, icon("x"))), text);
  async function load() {
    try {
      const r = await read();
      text.textContent = r.text || "Nothing logged yet.";
      follow.hidden = !openTerminal;
      follow.onclick = () => { dialog.close(); openTerminal("", true, r.command); };
    } catch (err) { text.textContent = err.message; }
    text.scrollTop = text.scrollHeight; // the newest lines are last
  }
  document.body.append(dialog);
  dialog.addEventListener("close", () => { setTimeout(() => dialog.remove(), 250); }, { once: true });
  dialog.showModal();
  text.focus();
  load();
}
