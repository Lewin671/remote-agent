// Light, dark or following the system, paired with a per-device color palette.

import { DEFAULT_PALETTE, PALETTE_CHROME, PALETTES, type Palette } from "./palettes.generated";
import { WIDE_MEDIA_QUERY } from "./viewport";

export type Theme = "auto" | "light" | "dark";
export type WallKind = "home" | "read";
export { PALETTES, type Palette };

const THEME_KEY = "ra-theme";
const PALETTE_KEY = "ra-palette";

export function isPalette(v: unknown): v is Palette {
  return PALETTES.some((p) => p === v);
}

export function getTheme(): Theme {
  try {
    const t = localStorage.getItem(THEME_KEY);
    return t === "light" || t === "dark" ? t : "auto";
  } catch {
    return "auto";
  }
}

export function getPalette(): Palette {
  try {
    const p = localStorage.getItem(PALETTE_KEY);
    return isPalette(p) ? p : DEFAULT_PALETTE;
  } catch {
    return DEFAULT_PALETTE;
  }
}

function activeTheme(): Theme {
  const ds = document.documentElement.dataset.theme;
  return ds === "light" || ds === "dark" ? ds : getTheme();
}

function activePalette(): Palette {
  const ds = document.documentElement.dataset.palette;
  return isPalette(ds) ? ds : getPalette();
}

function currentWall(): WallKind {
  return document.documentElement.dataset.wall === "read" ? "read" : "home";
}

function isWideViewport(): boolean {
  return typeof matchMedia === "function" && matchMedia(WIDE_MEDIA_QUERY).matches;
}

export function syncThemeColor(t: Theme = activeTheme(), p: Palette = activePalette(), wall: WallKind = currentWall()) {
  const colors = PALETTE_CHROME[p];
  const wide = isWideViewport();
  for (const meta of document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')) {
    const media = meta.getAttribute("media") ?? "";
    const scheme =
      t !== "auto"
        ? t
        : media.includes("dark")
          ? "dark"
          : media.includes("light")
            ? "light"
            : typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches
              ? "dark"
              : "light";
    const c = colors[scheme];
    meta.content = wide ? c.base : wall === "read" ? c.topRead : c.topHome;
  }
}

/** Updates the active phone wall kind ("home" vs "read") and refreshes <meta name="theme-color">. */
export function setWallKind(wall: WallKind) {
  document.documentElement.dataset.wall = wall;
  syncThemeColor(activeTheme(), activePalette(), wall);
}

/** Keeps <meta name="theme-color"> synced when the viewport crosses the 900px wide breakpoint. */
export function watchThemeColorViewport(): () => void {
  if (typeof matchMedia !== "function") return () => {};
  const mq = matchMedia(WIDE_MEDIA_QUERY);
  const onChange = () => syncThemeColor();
  mq.addEventListener?.("change", onChange);
  return () => mq.removeEventListener?.("change", onChange);
}

function withoutTransition(fn: () => void) {
  const root = document.documentElement;
  root.dataset.themeSwitch = "";
  fn();
  requestAnimationFrame(() => requestAnimationFrame(() => delete root.dataset.themeSwitch));
}

/** Applies theme and palette to :root and updates <meta name="theme-color">. */
export function applyTheme(t: Theme = getTheme(), p: Palette = getPalette()) {
  const root = document.documentElement;
  if (t === "auto") delete root.dataset.theme;
  else root.dataset.theme = t;
  root.dataset.palette = p;
  syncThemeColor(t, p, currentWall());
}

/** Applies a palette while keeping the current theme. */
export function applyPalette(p: Palette = getPalette()) {
  const root = document.documentElement;
  root.dataset.palette = p;
  syncThemeColor(activeTheme(), p, currentWall());
}

export function setTheme(t: Theme) {
  try {
    if (t === "auto") localStorage.removeItem(THEME_KEY);
    else localStorage.setItem(THEME_KEY, t);
  } catch {
    /* ignore restricted storage */
  }
  withoutTransition(() => applyTheme(t, activePalette()));
}

export function setPalette(p: Palette) {
  try {
    localStorage.setItem(PALETTE_KEY, p);
  } catch {
    /* ignore restricted storage */
  }
  withoutTransition(() => applyPalette(p));
}

/**
 * Apple devices draw the mockup's weights with SF and PingFang. Elsewhere
 * Chinese comes from fonts that draw each weight heavier, so the page asks
 * for one step lighter (design-system §3; the weights live in styles.css).
 * iPadOS reports itself as a Mac.
 */
export function shiftedWeights(ua: string): boolean {
  return !/Macintosh|Mac OS X|iPhone|iPad|iPod/.test(ua);
}

export function applyFonts(ua: string = navigator.userAgent) {
  if (shiftedWeights(ua)) document.documentElement.dataset.weights = "shifted";
  else delete document.documentElement.dataset.weights;
}
