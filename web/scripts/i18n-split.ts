// The i18n catalog by language. `mygo generate` writes src/i18n.ts with the messages of every
// language in one module (about 2.4 MB of the 15 languages), which every page loaded before it ran.
// In a build, this plugin rewrites that module: the source language's messages stay in it, each
// other language goes to a chunk of its own, and loadMessages(locale) imports the ones a locale
// shows (shared/i18n.ts, before a page renders and when the app's language changes). The module's
// exports stay as mygo writes them, so the dev server and the tests use the file unchanged.
import { normalizePath, type Plugin } from "vite";

/** The catalog data src/i18n.ts passes to createCatalog. */
export interface Data {
  source: string;
  languages: string[];
  fallbacks: Record<string, string[]>;
  params: Record<string, string[]>;
  messages: Record<string, Record<string, string>>;
}

const PREFIX = "virtual:godwit-i18n/";
const RESOLVED = "\0godwit-i18n-";

/** Reads the catalog data out of the module mygo wrote: the object literal createCatalog takes. */
export function catalogData(code: string): Data {
  const start = code.indexOf("createCatalog<Messages>(");
  const end = code.indexOf("\n});\n", start);
  if (start < 0 || end < 0)
    throw new Error(
      "i18n-split: src/i18n.ts has no createCatalog<Messages>({...}); (mygo changed?)",
    );
  const literal = code.slice(start + "createCatalog<Messages>(".length, end + 2);
  // mygo writes JSON strings and arrays under bare keys, with trailing commas: a JavaScript literal.
  const data = new Function(`return (${literal});`)() as Data;
  for (const k of ["source", "languages", "fallbacks", "params", "messages"] as const)
    if (!(k in data)) throw new Error(`i18n-split: the catalog has no ${k} (mygo changed?)`);
  return data;
}

// A large object parses faster from JSON.parse of a string than from a literal (V8).
const parse = (v: unknown) => `JSON.parse(${JSON.stringify(JSON.stringify(v))})`;

/** The module that replaces src/i18n.ts: mygo's exports, the source's messages, and loadMessages. */
export function splitModule(d: Data): string {
  const loaders = d.languages
    .filter((l) => l !== d.source)
    .map((l) => `  ${JSON.stringify(l)}: () => import(${JSON.stringify(PREFIX + l)}),`)
    .join("\n");
  return `import { lazyCatalog } from "@/shared/lazyCatalog";
const catalog = lazyCatalog(
  { source: ${JSON.stringify(d.source)}, languages: ${JSON.stringify(d.languages)}, fallbacks: ${parse(d.fallbacks)}, params: ${parse(d.params)} },
  ${parse(d.messages[d.source] ?? {})},
  {
${loaders}
  },
);
export const messages = catalog.messages;
export function messagesIn(locale) {
  return catalog.messagesIn(locale);
}
export const languages = catalog.languages;
export function loadMessages(locale) {
  return catalog.load(locale);
}
`;
}

/** The Vite plugin, for builds: file is src/i18n.ts's absolute path. */
export function i18nSplit(file: string): Plugin {
  const target = normalizePath(file); // Vite's ids have forward slashes, Windows paths do not
  let data: Data | undefined;
  return {
    name: "godwit-i18n-split",
    apply: "build",
    enforce: "pre",
    transform(code, id) {
      if (id.split("?")[0] !== target) return;
      data = catalogData(code);
      return { code: splitModule(data), map: null };
    },
    resolveId(id) {
      if (id.startsWith(PREFIX)) return RESOLVED + id.slice(PREFIX.length);
    },
    load(id) {
      if (!id.startsWith(RESOLVED)) return;
      const lang = id.slice(RESOLVED.length);
      if (!data?.messages[lang]) throw new Error(`i18n-split: no messages for ${lang}`);
      return `export default ${parse(data.messages[lang])};`;
    },
    buildEnd(err) {
      // a build that never saw the catalog ships every language in it: fail rather than grow
      if (!err && !data) throw new Error(`i18n-split: ${target} was never transformed`);
    },
  };
}
