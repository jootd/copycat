import { api, visiting } from "./api.js";
import { $, fail, h, icon, label, notice } from "./ui.js";
import * as files from "./files.js";
import * as terminal from "./terminal.js";
import * as editor from "./editor.js";
import { uploading } from "./uploads.js";
import * as views from "./views.js";
import * as processes from "./processes.js";
import * as services from "./services.js";
import * as containers from "./containers.js";
import * as storage from "./storage.js";

label($("up"), "up");
label($("upload"), "upload", "Upload");
label($("mkdir"), "folder", "New folder");
label($("download"), "download", "Download");
label($("rename"), "pencil", "Rename");
label($("delete"), "trash", "Delete");
label($("refresh"), "refresh");
$("back").append(icon("back"));
$("newterm").append(icon("plus"));
$("toggleterm").append(icon("panel"));

addEventListener("beforeunload", (e) => { if (editor.editing() || uploading()) e.preventDefault(); });

// visit sets up the page for someone who opened a shared link.
function visit({ secondsLeft }) {
  const ends = Date.now() + secondsLeft * 1000, badge = $("shared");
  document.body.classList.add("viewonly");
  badge.hidden = false;
  badge.title = `This shared link ends at ${new Date(ends).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`;
  visiting(ends);
  const left = () => {
    const minutes = Math.ceil((ends - Date.now()) / 60000);
    if (minutes <= 0) {
      clearInterval(timer);
      badge.textContent = "Link ended";
      return notice("This shared link has ended. Ask the person who shared it if you need a new one.", { bad: true });
    }
    badge.textContent = `View only, ${minutes < 100 ? `${minutes} min` : `${Math.round(minutes / 60)} h`} left`;
  };
  const timer = setInterval(left, 1000);
  left();
}

try {
  const info = await api.info();
  $("target").textContent = $("target").title = info.target;
  if (info.secondsLeft !== undefined) visit(info);
  const hasTerminal = info.modules.includes("terminal");
  $("terminal").hidden = !hasTerminal;
  const openTerminal = hasTerminal ? terminal.openTerminal : null;
  const has = (name) => info.modules.includes(name);
  editor.start({ saved: files.saved, absolute: files.absolute, focusFiles: files.focus, viewOnly: !!info.readOnly, remember: has("settings") });
  // The switch appears once it is complete, so its buttons never move.
  const switches = (async () => {
    const [hasServices, hasContainers, hasStorage] = await Promise.all([has("services") && services.available(),
      has("containers") && containers.available(), has("storage") && storage.available()]);
    if (has("processes")) {
      views.add("files", "Files", { shown: files.focus });
      processes.start({ openTerminal, hasServices });
      views.add("processes", "Processes", processes);
      if (hasServices) { services.start({ openTerminal }); views.add("services", "Services", services); }
      if (hasContainers) { containers.start({ openTerminal }); views.add("containers", "Containers", containers); }
      if (hasStorage) { storage.start({ openTerminal }); views.add("storage", "Storage", storage); }
    }
  })();
  await files.start({ terminal: openTerminal, viewOnly: !!info.readOnly });
  if (hasTerminal) terminal.start(files.currentPath);
  await switches;
  if (has("update")) {
    const { message } = await api.update().catch(() => ({})); // not worth an error
    const command = "copycat -update";
    if (message) notice(`${message} To update, run ${command} on your computer.`, { timeout: 0, action: { label: "Copy command",
      run: () => navigator.clipboard.writeText(command).then(() => notice("Copied", { timeout: 1500 }), fail) } });
  }
} catch (err) {
  $("message").hidden = false;
  $("message").replaceChildren(h("p", {}, err.message));
}
