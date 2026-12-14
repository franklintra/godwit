import { isMyGo, onLocaleChange, locale as runtimeLocale } from "mygo-runtime";
import { useEffect, useMemo, useState } from "react";
import * as catalog from "@/i18n";
import { messages, messagesIn } from "@/i18n";

export type T = (key: string, ...args: (string | number)[]) => string;

/** Keep dynamic page keys while the generated catalog owns arguments and plural rules. */
export function makeT(locale?: string): T {
  const catalog = (locale ? messagesIn(locale) : messages) as unknown as Record<
    string,
    (...args: (string | number)[]) => string
  >;
  return (key, ...args) => {
    const name = key.replace(/[.-]/g, "_");
    return Object.hasOwn(catalog, name) ? catalog[name](...args) : key;
  };
}

// A build splits the catalog by language (scripts/i18n-split.ts): its module adds loadMessages,
// which imports what a locale shows. The file mygo writes, which the dev server and the tests use,
// has every language already.
const loadMessages = (catalog as { loadMessages?: (locale: string) => Promise<void> }).loadMessages;
const loads = new Map<string, Promise<void>>();
const ready = new Set<string>();

/** Whether everything a page in locale shows is loaded. */
export const localeReady = (locale: string) => !loadMessages || ready.has(locale);

/**
 * Loads the messages a page in locale shows: its language and the ones it falls back along. A page
 * awaits it before its first render; it never rejects (a language that failed to load shows the
 * source's text, and the next call tries again).
 */
export function loadLocale(locale: string = currentLocale()): Promise<void> {
  if (localeReady(locale) || !loadMessages) return Promise.resolve();
  let p = loads.get(locale);
  if (!p) {
    p = loadMessages(locale).then(
      () => {
        ready.add(locale);
      },
      (e) => {
        loads.delete(locale);
        console.error(`i18n: loading ${locale}`, e);
      },
    );
    loads.set(locale, p);
  }
  return p;
}

export function currentLocale(): string {
  if (isMyGo()) {
    const l = runtimeLocale();
    if (l) return l;
  }
  return navigator.language || "en";
}

/** The IANA time zone, read per call: the core's own goes stale when the OS zone changes. */
export function timeZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

export function useT(locale?: string): T {
  const [changed, setChanged] = useState<string | undefined>(() =>
    isMyGo() ? runtimeLocale() : undefined,
  );
  const shown = changed ?? locale ?? currentLocale();
  // A language not loaded yet (a locale other than the one the page booted in) renders in its
  // fallbacks, then again once it is.
  const ok = localeReady(shown);
  const [, setLoaded] = useState(0);
  useEffect(() => {
    if (ok) return;
    let live = true;
    void loadLocale(shown).then(() => live && setLoaded((n) => n + 1));
    return () => {
      live = false;
    };
  }, [shown, ok]);
  useEffect(() => {
    const l = changed ?? locale ?? currentLocale();
    if (typeof document !== "undefined" && l) {
      document.documentElement.lang = l;
    }
  }, [changed, locale]);
  useEffect(() => {
    if (!isMyGo()) return;
    let n = 0; // the latest change wins, whichever language loads first
    const off = onLocaleChange((next) => {
      const m = ++n;
      if (localeReady(next)) setChanged(next);
      else void loadLocale(next).then(() => m === n && setChanged(next));
    });
    setChanged(runtimeLocale());
    return off;
  }, []);
  // biome-ignore lint/correctness/useExhaustiveDependencies: ok makes a new t once the language loaded
  return useMemo(() => makeT(changed ?? locale), [changed, locale, ok]);
}
