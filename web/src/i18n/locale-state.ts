// React-free, catalog-free locale resolution shared by the main app and the
// Service Worker push notification path.
import { localeData, selectionEnabled, type Locale } from "./sw-notify.generated";

export type { Locale };

export const LOCALE_STORAGE_KEY = "ra.language";
let debugLocale: Locale | undefined;

export function resolveLocale(
  preference = "auto",
  system: readonly string[] = typeof navigator === "undefined" ? [] : navigator.languages,
): Locale {
  const explicit = localeData.locales.find((l) => l.id === preference);
  if (explicit) return explicit.id;
  for (const tag of system) {
    const base = tag.replaceAll("_", "-").toLowerCase().split(/[.@-]/)[0];
    const match = localeData.locales.find((l) => (l.languages as readonly string[]).includes(base));
    if (match) return match.id;
  }
  return localeData.default;
}

export function localePreference(): string {
  try { return localStorage.getItem(LOCALE_STORAGE_KEY) ?? "auto"; } catch { return "auto"; }
}

export function currentLocale(): Locale {
  return debugLocale ?? (selectionEnabled ? resolveLocale(localePreference()) : localeData.default);
}

export function setDebugLocale(value?: Locale): void {
  debugLocale = value;
}
