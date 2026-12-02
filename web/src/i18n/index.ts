import { useSyncExternalStore } from "react";
import { defaultMessages, localeData, localeLoaders, selectionEnabled, type Locale, type MessageArgs, type MessageKey } from "./generated";
export type { Locale, MessageKey } from "./generated";

type MessageValue = string | { readonly plural?: string; readonly select?: string; readonly forms: Readonly<Record<string, string>> };
type MessageCatalog = Readonly<Record<MessageKey, MessageValue>>;
type LocaleLoader = () => Promise<{ readonly messages: MessageCatalog }>;

const catalogs: Partial<Record<Locale, MessageCatalog>> = {
  [localeData.default]: defaultMessages,
};
const pendingLoads = new Map<Locale, Promise<void>>();

export function resolveLocale(preference = "auto", system: readonly string[] = typeof navigator === "undefined" ? [] : navigator.languages): Locale {
  const explicit = localeData.locales.find(l => l.id === preference);
  if (explicit) return explicit.id;
  for (const tag of system) {
    const base = tag.replaceAll("_", "-").toLowerCase().split(/[.@-]/)[0];
    const match = localeData.locales.find(l => (l.languages as readonly string[]).includes(base));
    if (match) return match.id;
  }
  return localeData.default;
}

const storageKey = "ra.language";
const listeners = new Set<() => void>();
let debugLocale: Locale | undefined;
let catalogVersion = 0;
function preference(): string {
  try { return localStorage.getItem(storageKey) ?? "auto"; } catch { return "auto"; }
}
function current(): Locale {
  // Stage 0: preserve every existing Chinese screen, regardless of OS language.
  return debugLocale ?? (selectionEnabled ? resolveLocale(preference()) : localeData.default);
}
function changed() {
  const active = current();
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
  snapshot: current,
  subscribe(fn: () => void) { listeners.add(fn); return () => { listeners.delete(fn); }; },
  setPreference(value: "auto" | Locale) {
    try { localStorage.setItem(storageKey, value); } catch { /* Private storage can be unavailable. */ }
    changed();
  },
  /** Test/development override, intentionally absent from the product settings. */
  overrideForTesting(value?: Locale) {
    debugLocale = value;
    if (import.meta.env.DEV && value && !catalogs[value]) void loadLocale(value).catch(() => {});
    changed();
  },
};
if (typeof window !== "undefined") {
  window.addEventListener("languagechange", changed);
  window.addEventListener("storage", e => { if (e.key === storageKey || e.key === null) changed(); });
  changed();
}
if (import.meta.env.MODE === "test") {
  await Promise.all(
    (Object.entries(localeLoaders) as Array<[Locale, LocaleLoader]>).map(async ([loc, loader]) => {
      if (!catalogs[loc]) catalogs[loc] = (await loader()).messages;
    }),
  );
}
function localeSnapshotKey(): string { return `${current()}:${catalogVersion}`; }
export function useLocale(): Locale {
  useSyncExternalStore(localeStore.subscribe, localeSnapshotKey, () => `${localeData.default}:0`);
  return current();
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
export function t<K extends MessageKey>(key: K, ...[args, locale = current()]: Args<K>): string {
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
