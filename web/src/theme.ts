// Light, dark or following the system, paired with a per-device color palette.

export type Theme = "auto" | "light" | "dark";
export type Palette = "blue" | "teal" | "green" | "gray" | "wine";

export const PALETTES: readonly Palette[] = ["blue", "teal", "green", "gray", "wine"];

const THEME_KEY = "ra-theme";
const PALETTE_KEY = "ra-palette";

/** The opaque page color (--base in palettes.generated.css) for browser chrome. */
const BASE: Record<Palette, { light: string; dark: string }> = {
  blue: { light: "#e0f0fe", dark: "#0a2758" },
  teal: { light: "#def3f4", dark: "#00313f" },
  green: { light: "#e2f3e9", dark: "#013326" },
  gray: { light: "#eceef1", dark: "#272a30" },
  wine: { light: "#fce9ea", dark: "#44192a" },
};

export function isPalette(v: unknown): v is Palette {
  return v === "blue" || v === "teal" || v === "green" || v === "gray" || v === "wine";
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
    return isPalette(p) ? p : "blue";
  } catch {
    return "blue";
  }
}

function syncThemeColor(t: Theme, p: Palette) {
  const pair = BASE[p];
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
    meta.content = pair[scheme];
  }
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
  syncThemeColor(t, p);
}

/** Applies a palette while keeping the current theme. */
export function applyPalette(p: Palette = getPalette()) {
  const root = document.documentElement;
  root.dataset.palette = p;
  const activeTheme: Theme = root.dataset.theme === "light" || root.dataset.theme === "dark" ? root.dataset.theme : getTheme();
  syncThemeColor(activeTheme, p);
}

export function setTheme(t: Theme) {
  try {
    if (t === "auto") localStorage.removeItem(THEME_KEY);
    else localStorage.setItem(THEME_KEY, t);
  } catch {
    /* ignore restricted storage */
  }
  const p = isPalette(document.documentElement.dataset.palette) ? document.documentElement.dataset.palette : getPalette();
  withoutTransition(() => applyTheme(t, p));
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
