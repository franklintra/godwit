import { type CatalogData, createCatalog, isPseudoLocale } from "mygo-runtime/i18n";

type Strings = Record<string, string>;

/** A catalog whose languages load on demand; the source language is there from the start. */
export interface LazyCatalog<M> {
  /** The messages in the language the page shows, read at each call (catalog.messages()). */
  readonly messages: M;
  /** The messages in the language of locale; one not loaded yet says them in its fallbacks. */
  messagesIn(locale: string): M;
  readonly languages: readonly string[];
  /** Loads what a page in locale shows: its language and the ones it falls back along. */
  load(locale: string): Promise<void>;
  /** Whether everything locale shows is loaded. */
  loaded(locale: string): boolean;
}

/**
 * The catalog `mygo generate` writes, split by language at build time (scripts/i18n-split.ts): the
 * source language's messages come with the page, every other language's from its own chunk, which
 * load() imports. Lookups read the messages per call, so a language loaded later is used from then
 * on; until then its keys say the source's text.
 */
export function lazyCatalog<M>(
  data: Omit<CatalogData, "messages">,
  source: Strings,
  loaders: Record<string, () => Promise<{ default: Strings }>>,
): LazyCatalog<M> {
  const messages: Record<string, Strings> = { [data.source]: source };
  const catalog = createCatalog<M>({ ...data, messages });
  const pending = new Map<string, Promise<void>>();
  const chain = (locale: string) => {
    const lang = isPseudoLocale(locale) ? data.source : catalog.resolve(locale);
    return data.fallbacks[lang] ?? [data.source];
  };
  const one = (lang: string): Promise<void> => {
    if (Object.hasOwn(messages, lang) || !loaders[lang]) return Promise.resolve();
    let p = pending.get(lang);
    if (!p) {
      p = loaders[lang]().then(
        (m) => {
          messages[lang] = m.default;
        },
        (e) => {
          pending.delete(lang); // a later load tries again
          throw e;
        },
      );
      pending.set(lang, p);
    }
    return p;
  };
  return {
    messages: catalog.messages(),
    messagesIn: (locale) => catalog.messagesIn(locale),
    languages: catalog.languages,
    load: async (locale) => {
      await Promise.all(chain(locale).map(one));
    },
    loaded: (locale) => chain(locale).every((l) => Object.hasOwn(messages, l) || !loaders[l]),
  };
}
