// The session view last picked. The choice is kept per browser, and every
// session opens in it.

export type View = "chat" | "term" | "split";

const KEY = "ra-view";

export function getView(): View {
  try {
    const v = localStorage.getItem(KEY);
    return v === "term" || v === "split" ? v : "chat";
  } catch {
    return "chat";
  }
}

export function setView(v: View) {
  try {
    if (v === "chat") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, v);
  } catch {
    /* ignore restricted storage */
  }
}
