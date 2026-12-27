// Everything copycat uses from CodeMirror. The page imports only this file.
import { LanguageDescription, LanguageSupport, StreamLanguage } from "@codemirror/language";

export { EditorState, Compartment } from "@codemirror/state";
export {
  EditorView, keymap, lineNumbers, highlightActiveLine, highlightActiveLineGutter, highlightSpecialChars,
  drawSelection, dropCursor, rectangularSelection, crosshairCursor,
} from "@codemirror/view";
export { defaultKeymap, history, historyKeymap, indentWithTab, isolateHistory } from "@codemirror/commands";
export { bracketMatching, foldGutter, foldKeymap, indentOnInput, indentUnit, syntaxHighlighting, HighlightStyle } from "@codemirror/language";
export { search, searchKeymap, highlightSelectionMatches } from "@codemirror/search";
export { closeBrackets, closeBracketsKeymap } from "@codemirror/autocomplete";
export { MergeView } from "@codemirror/merge";
export { vim, Vim, getCM } from "@replit/codemirror-vim";
export { tags } from "@lezer/highlight";

const lang = (name, extensions, load, filename) => LanguageDescription.of({ name, extensions, filename, load });
const old = (load, pick) => () => load().then((m) => new LanguageSupport(StreamLanguage.define(m[pick])));
const js = (options) => () => import("@codemirror/lang-javascript").then((m) => m.javascript(options));

const languages = [
  lang("JavaScript", ["js", "mjs", "cjs", "jsx"], js({ jsx: true })),
  lang("TypeScript", ["ts", "mts", "cts"], js({ typescript: true })),
  lang("TSX", ["tsx"], js({ typescript: true, jsx: true })),
  lang("JSON", ["json", "jsonc", "map", "webmanifest"], () => import("@codemirror/lang-json").then((m) => m.json()), /^(\.babelrc|\.eslintrc|\.prettierrc|composer\.lock)$/),
  lang("HTML", ["html", "htm", "xhtml", "ejs", "hbs"], () => import("@codemirror/lang-html").then((m) => m.html())),
  lang("CSS", ["css"], () => import("@codemirror/lang-css").then((m) => m.css())),
  lang("SCSS", ["scss", "less"], old(() => import("@codemirror/legacy-modes/mode/css"), "sCSS")),
  lang("Vue", ["vue"], () => import("@codemirror/lang-vue").then((m) => m.vue())),
  lang("XML", ["xml", "svg", "xsd", "xsl", "plist", "rss"], () => import("@codemirror/lang-xml").then((m) => m.xml())),
  lang("YAML", ["yaml", "yml"], () => import("@codemirror/lang-yaml").then((m) => m.yaml())),
  lang("TOML", ["toml"], old(() => import("@codemirror/legacy-modes/mode/toml"), "toml"), /^(Cargo|poetry|uv)\.lock$|^Pipfile$/),
  lang("Markdown", ["md", "markdown", "mdx"], () => import("@codemirror/lang-markdown").then((m) => m.markdown())),
  lang("Go", ["go"], () => import("@codemirror/lang-go").then((m) => m.go())),
  lang("Python", ["py", "pyw", "pyi"], () => import("@codemirror/lang-python").then((m) => m.python())),
  lang("Rust", ["rs"], () => import("@codemirror/lang-rust").then((m) => m.rust())),
  lang("PHP", ["php", "phtml"], () => import("@codemirror/lang-php").then((m) => m.php())),
  lang("SQL", ["sql"], () => import("@codemirror/lang-sql").then((m) => m.sql())),
  lang("Java", ["java"], () => import("@codemirror/lang-java").then((m) => m.java())),
  lang("C/C++", ["c", "h", "cc", "cpp", "cxx", "hpp", "hh", "ino"], () => import("@codemirror/lang-cpp").then((m) => m.cpp())),
  lang("C#", ["cs"], old(() => import("@codemirror/legacy-modes/mode/clike"), "csharp")),
  lang("Kotlin", ["kt", "kts"], old(() => import("@codemirror/legacy-modes/mode/clike"), "kotlin")),
  lang("Ruby", ["rb", "rake", "gemspec"], old(() => import("@codemirror/legacy-modes/mode/ruby"), "ruby"), /^(Gemfile|Rakefile|Vagrantfile)$/),
  lang("Perl", ["pl", "pm"], old(() => import("@codemirror/legacy-modes/mode/perl"), "perl")),
  lang("Lua", ["lua"], old(() => import("@codemirror/legacy-modes/mode/lua"), "lua")),
  lang("Shell", ["sh", "bash", "zsh", "ksh", "fish"], old(() => import("@codemirror/legacy-modes/mode/shell"), "shell"), /^\.?(bash|zsh)(rc|_profile|_aliases|env)$|^\.?profile$|^crontab$/),
  lang("Dockerfile", ["dockerfile"], old(() => import("@codemirror/legacy-modes/mode/dockerfile"), "dockerFile"), /^(Dockerfile|Containerfile)(\..+)?$/),
  lang("nginx", ["nginx", "nginxconf"], old(() => import("@codemirror/legacy-modes/mode/nginx"), "nginx"), /^nginx.*\.conf$/),
  lang("Diff", ["diff", "patch"], old(() => import("@codemirror/legacy-modes/mode/diff"), "diff")),
  lang("Properties", ["ini", "properties", "conf", "cfg", "cnf", "env", "service", "socket", "timer", "desktop", "editorconfig"],
    old(() => import("@codemirror/legacy-modes/mode/properties"), "properties"), /^\.(env(\..+)?|gitconfig|npmrc)$/),
];

// languageFor finds a language by file name, or by #! line for scripts, and by
// folder for nginx sites. It resolves to null for plain text.
export async function languageFor(path, firstLine = "") {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const byName = (n) => languages.find((l) => l.name === n);
  let found = /(^|\/)sites-(available|enabled)\//.test(path) || /(^|\/)nginx\/(.*\/)?([^./]+|[^/]+\.conf)$/.test(path) ? byName("nginx")
    : LanguageDescription.matchFilename(languages, name);
  if (!found && firstLine.startsWith("#!")) {
    const guess = [[/python/, "Python"], [/\b(ba|z|k|da)?sh\b/, "Shell"], [/node|deno|bun/, "JavaScript"], [/perl/, "Perl"], [/ruby/, "Ruby"], [/php/, "PHP"], [/lua/, "Lua"]].find(([re]) => re.test(firstLine));
    found = guess && byName(guess[1]);
  }
  return found ? { name: found.name, support: await found.load() } : null;
}
