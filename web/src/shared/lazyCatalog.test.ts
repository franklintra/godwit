import { lazyCatalog } from "./lazyCatalog";

interface M {
  save(): string;
  files(n: number): string;
}

const data = {
  source: "en",
  languages: ["en", "fr", "pt", "pt-PT"],
  fallbacks: { en: ["en"], fr: ["fr", "en"], pt: ["pt", "en"], "pt-PT": ["pt-PT", "pt", "en"] },
  params: { save: [], files: ["n"] },
};
const en = { save: "Save", files: "{n, plural, one {# file} other {# files}}" };
const fr = { save: "Enregistrer", files: "{n, plural, one {# fichier} other {# fichiers}}" };
const pt = { save: "Salvar" };
const ptPT = { save: "Guardar" };

function make() {
  const calls: string[] = [];
  const loader = (lang: string, m: Record<string, string>) => () => {
    calls.push(lang);
    return Promise.resolve({ default: m });
  };
  const c = lazyCatalog<M>(data, en, {
    fr: loader("fr", fr),
    pt: loader("pt", pt),
    "pt-PT": loader("pt-PT", ptPT),
  });
  return { c, calls };
}

test("the source language is there before any load", () => {
  const { c } = make();
  expect(c.loaded("en")).toBe(true);
  expect(c.messagesIn("en").files(2)).toBe("2 files");
  // not loaded yet: the fallback's text
  expect(c.loaded("fr")).toBe(false);
  expect(c.messagesIn("fr").save()).toBe("Save");
});

test("a load brings a language and its fallbacks; lookups made before use it after", async () => {
  const { c, calls } = make();
  const t = c.messagesIn("pt-PT");
  await c.load("pt-PT");
  expect(calls.sort()).toEqual(["pt", "pt-PT"]);
  expect(t.save()).toBe("Guardar");
  expect(c.loaded("pt")).toBe(true);
  await c.load("fr-CA"); // a region resolves to its language
  expect(c.messagesIn("fr-CA").files(1)).toBe("1 fichier");
  await c.load("fr");
  expect(calls.filter((l) => l === "fr")).toHaveLength(1); // once
});

test("pseudo and unknown locales need only the source", async () => {
  const { c, calls } = make();
  await c.load("en-XA");
  await c.load("sw");
  expect(calls).toEqual([]);
  expect(c.loaded("sw")).toBe(true);
});

test("a load that failed is tried again", async () => {
  let fail = true;
  const c = lazyCatalog<M>(data, en, {
    fr: () => (fail ? Promise.reject(new Error("offline")) : Promise.resolve({ default: fr })),
  });
  await expect(c.load("fr")).rejects.toThrow("offline");
  fail = false;
  await c.load("fr");
  expect(c.messagesIn("fr").save()).toBe("Enregistrer");
});
