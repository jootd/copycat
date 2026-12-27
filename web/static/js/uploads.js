// Uploads: collects dropped or picked files, asks about conflicts, and sends
// them a few at a time with one combined progress card.
import { api, join } from "./api.js";
import { choose, fail, formatSize, h, notice, plural } from "./ui.js";

const PARALLEL = 3;
let active = 0;
export const uploading = () => active > 0;

// fromDrop must be called synchronously in the drop event: the browser empties
// the data as soon as the handler returns.
export function fromDrop(data) {
  const entries = [...data.items].filter((i) => i.kind === "file").map((i) => i.webkitGetAsEntry?.() ?? i.getAsFile()).filter(Boolean);
  return collect(entries);
}

export const fromPicker = (list) =>
  Promise.resolve({ files: [...list].map((file) => ({ file, path: file.webkitRelativePath || file.name })), folders: [], unreadable: [] });

async function collect(entries) {
  const out = { files: [], folders: [], unreadable: [] };
  async function walk(entry, dir) {
    const path = join(dir, entry.name);
    try {
      if (entry instanceof File) return void out.files.push({ file: entry, path });
      if (entry.isFile) {
        out.files.push({ file: await new Promise((ok, no) => entry.file(ok, no)), path });
        return;
      }
      out.folders.push(path);
      const reader = entry.createReader();
      for (;;) { // each call returns only a batch
        const batch = await new Promise((ok, no) => reader.readEntries(ok, no));
        if (!batch.length) break;
        for (const child of batch) await walk(child, path);
      }
    } catch { out.unreadable.push(path); }
  }
  for (const e of entries) await walk(e, "");
  return out;
}

// upload sends a collected set into dir. changed() runs when files have arrived.
export async function upload(collected, dir, changed) {
  active++;
  try { await run(await collected, dir, changed); }
  catch (err) { fail(err); }
  finally { active--; }
}

async function run({ files, folders, unreadable }, dir, changed) {
  const failures = unreadable.map((p) => `${p}: could not be read`);
  let queue = files.map((f) => ({ ...f, path: join(dir, f.path), sent: 0 }));
  if (queue.length) {
    const existing = new Set(await api.existing(queue.map((f) => f.path)));
    if (existing.size) {
      const answer = await choose({
        title: existing.size === 1 ? "Replace the existing file?" : `Replace ${existing.size} existing files?`,
        text: "Replacing can’t be undone.",
        items: [...existing],
        actions: [
          ...(existing.size < queue.length ? [{ label: "Skip these", value: "skip" }] : []),
          { label: "Replace", value: "replace", style: "danger" },
        ],
      });
      if (!answer) return;
      if (answer === "skip") queue = queue.filter((f) => !existing.has(f.path));
      else for (const f of queue) f.overwrite = existing.has(f.path);
    }
  }
  for (const f of folders) {
    try { await api.mkdir(join(dir, f), true); } catch (err) { failures.push(`${f}: ${err.message}`); }
  }

  const total = queue.reduce((n, f) => n + f.file.size, 0);
  const count = queue.length;
  let done = 0, finished = 0, next = 0;
  const abort = new AbortController();
  if (count) {
    const title = h("b"), percent = h("span"), fill = h("i"), sub = h("div", { class: "sub" });
    const close = notice(h("div", {}, h("div", { class: "what" }, title, percent), h("div", { class: "track" }, fill), sub),
      { dismiss: () => abort.abort(), timeout: 0 });
    const draw = () => {
      const sent = queue.reduce((n, f) => n + f.sent, 0);
      const part = total ? Math.min(1, sent / total) : finished / count;
      title.textContent = count === 1 ? "Uploading" : `Uploading ${Math.min(finished + 1, count)} of ${count.toLocaleString()}`;
      percent.textContent = `${Math.floor(part * 100)}%`;
      fill.style.transform = `scaleX(${part})`;
      sub.textContent = `${formatSize(Math.min(sent, total))} of ${formatSize(total)}`;
    };
    let frame = 0;
    const schedule = () => { frame ||= requestAnimationFrame(() => { frame = 0; draw(); }); };
    draw();
    const worker = async () => {
      while (next < count && !abort.signal.aborted) {
        const f = queue[next++];
        try {
          await api.upload(f.path, f.file, {
            overwrite: f.overwrite, signal: abort.signal, onProgress: (n) => { f.sent = Math.min(n, f.file.size); schedule(); },
          });
          done++;
        } catch (err) {
          if (err.name !== "AbortError") failures.push(`${f.path}: ${err.message}`);
        }
        f.sent = f.file.size;
        finished++;
        schedule();
      }
    };
    await Promise.all(Array.from({ length: PARALLEL }, worker));
    close();
  }
  if (done || folders.length) changed();
  if (failures.length) {
    notice(`${plural(failures.length, "item")} couldn’t be uploaded\n${failures.slice(0, 20).join("\n")}`, { bad: true });
  } else if (abort.signal.aborted) {
    notice(`Upload cancelled. ${plural(done, "file")} had already finished.`);
  } else if (done) {
    notice(`${plural(done, "file")} uploaded`, { timeout: 3000 });
  }
}
