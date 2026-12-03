import { act, renderHook, waitFor } from "@testing-library/react";
import type { Runtime } from "mygo-runtime";

// The catalog as a build splits it (scripts/i18n-split.ts): French and German load on demand, and
// each load waits until the test lets it finish.
const h = vi.hoisted(() => ({
  release: new Map<string, () => void>(),
}));
vi.mock("@/i18n", async () => {
  const { lazyCatalog } = await import("./lazyCatalog");
  const later = (lang: string, m: Record<string, string>) => () =>
    new Promise<{ default: Record<string, string> }>((r) =>
      h.release.set(lang, () => r({ default: m })),
    );
  const c = lazyCatalog(
    {
      source: "en",
      languages: ["en", "fr", "de"],
      fallbacks: { en: ["en"], fr: ["fr", "en"], de: ["de", "en"] },
      params: { common_save: [] },
    },
    { common_save: "Save" },
    {
      fr: later("fr", { common_save: "Enregistrer" }),
      de: later("de", { common_save: "Speichern" }),
    },
  );
  return {
    messages: c.messages,
    messagesIn: c.messagesIn,
    languages: c.languages,
    loadMessages: c.load,
  };
});

import { loadLocale, localeReady, makeT, useT } from "./i18n";

afterEach(() => {
  vi.unstubAllGlobals();
});

test("a page waits for its language before it renders", async () => {
  expect(localeReady("fr")).toBe(false);
  expect(makeT("fr")("common.save")).toBe("Save"); // the source's text until then
  const loaded = loadLocale("fr");
  h.release.get("fr")?.();
  await loaded;
  expect(localeReady("fr")).toBe(true);
  expect(makeT("fr")("common.save")).toBe("Enregistrer");
});

test("a language change shows the new language once it is loaded", async () => {
  let change: (payload: { locale: string; dir: string }) => void = () => {};
  vi.stubGlobal("mygo", {
    locale: "fr",
    on: (_: string, fn: typeof change) => {
      change = fn;
      return () => {};
    },
  } as unknown as Runtime);
  const { result } = renderHook(() => useT());
  expect(result.current("common.save")).toBe("Enregistrer");
  act(() => change({ locale: "de", dir: "ltr" }));
  // German is still loading: the page stays in French rather than show the fallback
  expect(result.current("common.save")).toBe("Enregistrer");
  await act(async () => h.release.get("de")?.());
  await waitFor(() => expect(result.current("common.save")).toBe("Speichern"));
  act(() => change({ locale: "fr", dir: "ltr" })); // loaded already: at once
  expect(result.current("common.save")).toBe("Enregistrer");
});
