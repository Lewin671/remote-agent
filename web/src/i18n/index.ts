import { useSyncExternalStore } from "react";
import { defaultMessages, localeData, localeLoaders, selectionEnabled, type Locale, type MessageArgs, type MessageKey } from "./generated";
import { currentLocale, LOCALE_STORAGE_KEY, resolveLocale, setDebugLocale } from "./locale-state";
export type { Locale, MessageKey } from "./generated";
export { resolveLocale };

type MessageValue = string | { readonly plural?: string; readonly select?: string; readonly forms: Readonly<Record<string, string>> };
type MessageCatalog = Readonly<Record<MessageKey, MessageValue>>;
type LocaleLoader = () => Promise<{ readonly messages: MessageCatalog }>;

const catalogs: Partial<Record<Locale, MessageCatalog>> = {
  [localeData.default]: defaultMessages,
};
const pendingLoads = new Map<Locale, Promise<void>>();

const listeners = new Set<() => void>();
let catalogVersion = 0;
function changed() {
  const active = currentLocale();
  if (typeof document !== "undefined") document.documentElement.lang = active;
  if (selectionEnabled && typeof window !== "undefined" && !catalogs[active]) {
    void loadLocale(active).catch(() => {});
  }
  listeners.forEach(fn => fn());
}

export async function loadLocale(locale: Locale): Promise<void> {
  if (catalogs[locale]) return;
  const loader = (localeLoaders as Partial<Record<Locale, LocaleLoader>>)[locale];
  if (!loader) return;
  let pending = pendingLoads.get(locale);
  if (!pending) {
    pending = loader().then(
      (mod) => {
        catalogs[locale] = mod.messages;
        catalogVersion++;
        pendingLoads.delete(locale);
        changed();
      },
      (err) => {
        pendingLoads.delete(locale);
        throw err;
      },
    );
    pendingLoads.set(locale, pending);
  }
  await pending;
}

export const localeStore = {
  snapshot: currentLocale,
  subscribe(fn: () => void) { listeners.add(fn); return () => { listeners.delete(fn); }; },
  setPreference(value: "auto" | Locale) {
    try { localStorage.setItem(LOCALE_STORAGE_KEY, value); } catch { /* Private storage can be unavailable. */ }
    changed();
  },
  /** Test/development override, intentionally absent from the product settings. */
  overrideForTesting(value?: Locale) {
    setDebugLocale(value);
    if (import.meta.env.DEV && value && !catalogs[value]) void loadLocale(value).catch(() => {});
    changed();
  },
};
if (typeof window !== "undefined") {
  window.addEventListener("languagechange", changed);
  window.addEventListener("storage", e => { if (e.key === LOCALE_STORAGE_KEY || e.key === null) changed(); });
  changed();
}
if (import.meta.env.MODE === "test") {
  await Promise.all(
    (Object.entries(localeLoaders) as Array<[Locale, LocaleLoader]>).map(async ([loc, loader]) => {
      if (!catalogs[loc]) catalogs[loc] = (await loader()).messages;
    }),
  );
}
function localeSnapshotKey(): string { return `${currentLocale()}:${catalogVersion}`; }
export function useLocale(): Locale {
  useSyncExternalStore(localeStore.subscribe, localeSnapshotKey, () => `${localeData.default}:0`);
  return currentLocale();
}

const pluralRulesCache = new Map<string, Intl.PluralRules>();
function pluralRules(locale: string): Intl.PluralRules {
  let rules = pluralRulesCache.get(locale);
  if (!rules) {
    rules = new Intl.PluralRules(locale);
    pluralRulesCache.set(locale, rules);
  }
  return rules;
}

type Args<K extends MessageKey> = MessageArgs[K] extends Record<string, never> ? [args?: MessageArgs[K], locale?: Locale] : [args: MessageArgs[K], locale?: Locale];
export function t<K extends MessageKey>(key: K, ...[args, locale = currentLocale()]: Args<K>): string {
  let value: MessageValue = catalogs[locale]?.[key] ?? defaultMessages[key];
  if (!value) throw new Error("Unknown UI message key");
  const values = (args ?? {}) as Record<string, string | number>;
  if (typeof value !== "string") {
    const selected = value.plural ? values[value.plural] : values[value.select!];
    if (value.plural && (typeof selected !== "number" || !Number.isSafeInteger(selected) || selected < 0)) throw new Error("Invalid plural count");
    const form = value.plural ? pluralRules(locale).select(selected as number) : String(selected);
    value = value.forms[form] ?? value.forms.other;
  }
  return value.replace(/\{([a-z][a-zA-Z0-9]*)\}/g, (_, name: string) => {
    if (!(name in values)) throw new Error("Missing message parameter");
    return String(values[name]);
  });
}
