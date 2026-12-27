// The server's HTTP API. Paths are relative to the opened directory.
export class ApiError extends Error {
  constructor(message, status) { super(message); this.status = status; }
}

const ENDED = "This shared link has ended.";
let offline = "copycat is no longer running. Start it again in your terminal.";

// visiting tells the API that this page was opened with a shared link.
export function visiting(ends) {
  offline = "The connection was lost, or the shared link was removed.";
  setTimeout(() => { offline = ENDED; }, ends - Date.now());
}

function url(path, query = {}) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) for (const x of [v].flat()) q.append(k, x);
  return `/api/${path}?${q}`;
}

async function request(method, target, { body, signal } = {}) {
  let res;
  try {
    res = await fetch(target, { method, body, signal });
  } catch (err) {
    if (err.name === "AbortError") throw err;
    throw new ApiError(offline, 0);
  }
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new ApiError(data.error || `The request failed (${res.status}).`, res.status);
  }
  return res;
}

const post = (path, data) => request("POST", url(path), { body: JSON.stringify(data) });

export const api = {
  info: async () => (await request("GET", url("info"))).json(),
  list: async (path, signal) => (await request("GET", url("files", { path }), { signal })).json(),
  remove: (path) => request("DELETE", url("files", { path })),
  mkdir: (path, parents = false) => post("files/mkdir", { path, parents }),
  rename: (from, to) => post("files/rename", { from, to }),
  existing: async (paths) => (await (await post("files/check", { paths })).json()).existing,
  read: (path) => request("GET", url("files/content", { path })),
  // mtime is the version being replaced, or null to create a file that must not exist.
  save: async (path, body, mtime) =>
    (await request("PUT", url("files/content", { path, ...(mtime !== null && { overwrite: 1, mtime }) }), { body })).json(),
  processes: async () => (await request("GET", url("processes"))).json(),
  stopProcesses: async (targets, force) => (await post("processes/stop", { targets, force })).json(),
  services: async () => (await request("GET", url("services"))).json(),
  serviceAction: async (name, action) => (await post("services/action", { name, action })).json(),
  serviceLogs: async (name) => (await request("GET", url("services/logs", { name }))).json(),
  containers: async () => (await request("GET", url("containers"))).json(),
  containerStats: async () => (await request("GET", url("containers/stats"))).json(),
  containerAction: async (ids, action) => (await post("containers/action", { ids, action })).json(),
  containerLogs: async (id) => (await request("GET", url("containers/logs", { id }))).json(),
  storage: async () => (await request("GET", url("storage"))).json(),
  scanStorage: async (signal) => (await request("POST", url("storage/scan"), { signal })).json(),
  update: async () => (await request("GET", url("update"))).json(),
  settings: async () => (await request("GET", url("settings"))).json(),
  saveSettings: (settings) => request("PUT", url("settings"), { body: JSON.stringify(settings) }),

  fileURL: (path) => url("files/content", { path }),
  imageURL: (path) => url("files/content", { path, inline: 1 }),
  zipURL: (paths) => url("files/zip", { path: paths }),

  // XMLHttpRequest, because fetch cannot report upload progress.
  upload(path, file, { overwrite, signal, onProgress }) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open("PUT", url("files/content", { path, ...(overwrite && { overwrite: 1 }) }));
      xhr.upload.onprogress = (e) => onProgress(e.loaded);
      xhr.onload = () => {
        if (xhr.status < 300) return resolve();
        let message = `The upload failed (${xhr.status}).`;
        try { message = JSON.parse(xhr.responseText).error || message; } catch { /* keep the default */ }
        reject(new ApiError(message, xhr.status));
      };
      xhr.onerror = () => reject(new ApiError("The connection was lost during the upload.", 0));
      xhr.onabort = () => reject(new DOMException("Cancelled", "AbortError"));
      signal.addEventListener("abort", () => xhr.abort(), { once: true });
      if (signal.aborted) return xhr.onabort();
      xhr.send(file);
    });
  },
};

export const join = (dir, name) => (dir ? `${dir}/${name}` : name);
export const parent = (path) => path.slice(0, Math.max(0, path.lastIndexOf("/")));
export const base = (path) => path.slice(path.lastIndexOf("/") + 1);
