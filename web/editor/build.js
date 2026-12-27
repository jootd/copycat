// Bundles CodeMirror into web/static/vendor/codemirror. Each language becomes
// its own file, loaded when a file of that kind is opened.
import { build } from "esbuild";
import { readFile, readdir, rm, writeFile } from "node:fs/promises";

const out = "../static/vendor/codemirror";
await rm(out, { recursive: true, force: true });
const { metafile } = await build({
  entryPoints: { codemirror: "entry.js" }, outdir: out, bundle: true, splitting: true, format: "esm",
  minify: true, target: "es2022", chunkNames: "[name]-[hash]", legalComments: "none", metafile: true,
});

// The licenses require their text to travel with the code.
const packages = new Set(Object.keys(metafile.inputs)
  .map((p) => p.match(/node_modules\/((?:@[^/]+\/)?[^/]+)\//)?.[1]).filter(Boolean));
let text = "";
for (const name of [...packages].sort()) {
  const files = await readdir(`node_modules/${name}`);
  const file = files.find((f) => /^licen[sc]e/i.test(f));
  if (!file) throw new Error(`${name} has no license file`);
  text += `${name}\n\n${(await readFile(`node_modules/${name}/${file}`, "utf8")).trim()}\n\n${"-".repeat(72)}\n\n`;
}
await writeFile(`${out}/LICENSES.txt`, text);
