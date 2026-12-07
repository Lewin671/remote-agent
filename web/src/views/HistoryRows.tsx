import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { NEAR_END } from "./scroll-follow";
import { Virtuoso, type StateSnapshot, type VirtuosoHandle } from "react-virtuoso";
import type { Remote } from "../remote";

type Position = {
  state: StateSnapshot;
  count: number;
  width: number;
  first: number;
  version?: string;
  anchor?: { key: string; offset: number };
};
type Entry<T> = { at: "header" } | { at: "footer" } | { at: "row"; item: T };
const positions = new WeakMap<Remote, Map<string, Position>>();
type Props<T> = {
  items: T[];
  render: (item: T) => ReactNode;
  scroller: RefObject<HTMLDivElement | null>;
  remote: Remote;
  sid: string;
  follow: () => boolean;
  header: ReactNode;
  footer: ReactNode;
  /** All the history is here. */
  loaded: boolean;
  /** What is here is what the list ends with (the latest page, or the whole
   * copy kept in this browser): it can be drawn, and older records that come
   * in above are placed without moving what is on screen. */
  ready: boolean;
  focusKey?: string;
  /** A class for a row that has only now arrived (its entrance). */
  rowClass?: (item: T) => string | undefined;
  /** Opaque content fingerprint, computed on demand, so exact scroll snapshots
   * are only reused when row content also matches. */
  contentVersion?: () => string;
  /** The history is known to be long before all of it is here (the session's
   * event count), so the virtual list is used from the first draw instead of
   * replacing the plain one when the count passes 100. */
  long?: boolean;
};

// A first index well above zero, to have room to count down from as older
// records join above.
const FIRST = 1_000_000;
// Frames a drawn and measured list must keep its height before it is shown.
const STILL_FRAMES = 1;
// Fallback cap for unmeasured rows only when layout has been completely still
// (same scrollHeight, anchored, at target) for ~200 ms (e.g. subpixel DPR drift).
const FALLBACK_STILL_FRAMES = 12;
// Safety timeout once WindowedRows mounts (HistoryPlaceholder already handles
// network/history loading while !ready): 3 s gives slow devices/WebViews ample
// time to measure tall markdown/code rows without leaving a 6 s blank screen on
// pathological layout oscillation.
const HOLD_TIMEOUT_MS = 3000;
const SAVE_DEBOUNCE_MS = 50;

function computeEntryKey(_: number, entry: Entry<{ key: string }>): string {
  return entry.at === "row" ? "row-" + entry.item.key : "history-" + entry.at;
}

/** Keep complete event state, but mount only rows near the viewport. */
export function HistoryRows<T extends { key: string }>(props: Props<T>) {
  const { items, render, scroller, remote, sid, header, footer, loaded, rowClass, long } = props;
  // Once the virtual list is in use it stays: swapping it for the plain one
  // and back would redraw the whole chat.
  const windowed = useRef(false);
  if (items.length > 100 || long) windowed.current = true;
  const [parent, setParent] = useState<HTMLElement>();
  const [initial] = useState(() => ({ top: remote.scroll.get(sid), long: items.length > 100, loading: !loaded }));
  const shortRestored = useRef(false);
  const focused = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (!loaded || !props.focusKey || items.length > 100 || focused.current === props.focusKey) return;
    const index = items.findIndex(it => it.key === props.focusKey);
    const row = scroller.current?.querySelector<HTMLElement>(`[data-history-index="${index + 1}"]`);
    if (row) { row.scrollIntoView?.({ block: "start" }); focused.current = props.focusKey; }
  }, [loaded, props.focusKey, items, scroller, parent]);
  useLayoutEffect(() => {
    if (!props.focusKey && !shortRestored.current && loaded && items.length <= 100 && initial.loading && initial.top && !initial.top.stick && parent) {
      parent.scrollTop = initial.top.top;
      shortRestored.current = true;
    }
  }, [loaded, items.length, initial, parent, props.focusKey]);
  useEffect(() => { setParent(scroller.current ?? undefined); }, [scroller]);
  // A reclaimed history arrives in pages. Do not restore a position into an
  // incomplete prefix or overwrite its measurements with that prefix.
  if (initial.loading && initial.top && !initial.top.stick && !loaded) return parent ? <HistoryPlaceholder parent={parent} /> : null;
  if (!windowed.current) return <>{header}{items.map((it, index) => <div key={it.key} className={"history-row" + (rowClass?.(it) ? " " + rowClass(it) : "")} data-history-index={index + 1}>{render(it)}</div>)}{footer}</>;
  if (!parent) return null;
  // Initial positioning must use the page we intend to show, not an empty
  // list or an incomplete cached prefix. Virtuoso initializes only once.
  if (!props.ready) return <HistoryPlaceholder parent={parent} />;
  return <WindowedRows {...props} parent={parent} initialTop={initial.long || initial.loading ? initial.top : undefined} />;
}

function HistoryPlaceholder({ parent }: { parent: HTMLElement }) {
  useLayoutEffect(() => {
    parent.classList.add("mo-hold");
    return () => parent.classList.remove("mo-hold");
  }, [parent]);
  return null;
}

function WindowedRows<T extends { key: string }>({ items, contentVersion, render, parent, remote, sid, follow, header, footer, initialTop, focusKey, loaded, ready: isReady, rowClass }: Props<T> & {
  parent: HTMLElement;
  initialTop?: { top: number; stick: boolean };
}) {
  const list = useRef<VirtuosoHandle>(null);
  const focused = useRef<string | undefined>(undefined);
  // The list is drawn with estimated row heights and corrects them as the
  // rows are measured: that moves it. It is not shown until it holds rows,
  // what it ends with is here (the latest page, or the copy kept in this
  // browser: older records that come in above are placed without moving what
  // is on screen), it stands at the end if it follows it, and its height has
  // been the same for a frame once every row on the page is measured. A
  // placeholder stands in meanwhile. Plain
  // lists are placed in the frame they are drawn in and need none of this.
  const ready = useRef(isReady);
  ready.current = isReady;
  const currentItems = useRef(items);
  currentItems.current = items;
  const contentVersionRef = useRef(contentVersion);
  contentVersionRef.current = contentVersion;
  // Older records join above as the history comes in. The list is told how
  // many, as a lower index for its first row, and keeps what is on screen
  // where it is. Its indices from here on count from that first one.
  const head = useRef({ key: items[0]?.key, first: FIRST });
  if (items[0]?.key !== head.current.key) {
    const joined = head.current.key === undefined ? 0 : items.findIndex((it) => it.key === head.current.key);
    head.current = { key: items[0]?.key, first: joined > 0 ? head.current.first - joined : head.current.first };
  }
  const first = head.current.first;
  const firstAtMount = useRef(first);
  const count = useRef(items.length + 2);
  count.current = items.length + 2;
  const [saved] = useState(() => positions.get(remote)?.get(sid));
  const [top] = useState(() => initialTop ?? { top: parent.scrollTop, stick: follow() });
  const [matchesSavedSnapshot] = useState(
    () =>
      !!saved &&
      saved.count === items.length + 2 &&
      saved.width === parent.clientWidth &&
      saved.first === firstAtMount.current &&
      contentVersion !== undefined &&
      saved.version === contentVersion(),
  );
  // Crossing the small-list threshold must preserve the row being read,
  // including variable heights; a pixel offset based on estimated sizes cannot.
  const [anchor] = useState(() => {
    if (top.stick) return undefined;
    if (initialTop) {
      // A remount starts its indices at FIRST again. A snapshot from before
      // a prepend or content mutation uses stale heights/origin, even when
      // count and width match.
      if (!saved || matchesSavedSnapshot || !saved.anchor) return undefined;
      const index = items.findIndex((it) => it.key === saved.anchor!.key);
      return index >= 0 ? { index: index + 1, align: "start" as const, offset: saved.anchor.offset } : undefined;
    }
    const edge = parent.getBoundingClientRect().top;
    const row = [...parent.querySelectorAll<HTMLElement>("[data-history-index]")].find((el) => el.getBoundingClientRect().bottom > edge);
    return row ? { index: Number(row.dataset.historyIndex), align: "start" as const, offset: edge - row.getBoundingClientRect().top } : undefined;
  });
  const firstNow = useRef(first);
  firstNow.current = first;
  const restore = !focusKey && !top.stick && !anchor && matchesSavedSnapshot ? saved?.state : undefined;
  const hasExactRestore = useRef(!!restore);
  useLayoutEffect(() => {
    // Returning to a cached session with an exact Virtuoso snapshot (same count,
    // width, origin, AND contentVersion) already restores scroll position and
    // measured item sizes without hiding the viewport.
    if (hasExactRestore.current && ready.current) {
      parent.classList.remove("mo-hold");
      return;
    }
    parent.classList.add("mo-hold");
    const follows = !focusKey && (initialTop ? initialTop.stick : parent.scrollTop + parent.clientHeight >= parent.scrollHeight - NEAR_END);
    const needsRowAnchor = !follows && !focusKey && !!saved?.anchor && !hasExactRestore.current;
    const t0 = performance.now();
    let still = 0;
    let unmeasuredStill = 0;
    let last = -1;
    let requestedAt = -Infinity;
    let id = requestAnimationFrame(function tick() {
      // A snapshot can contain only the measured tail. Its first estimate on
      // remount can land on a different row; restore the actual reading row
      // before exposing it, and correct its offset as measurements arrive.
      let anchored = true;
      if (needsRowAnchor && saved?.anchor) {
        const index = currentItems.current.findIndex(it => it.key === saved.anchor!.key) + 1;
        if (index > 0) {
          const row = parent.querySelector<HTMLElement>(`[data-item-index="${firstNow.current + index}"]`);
          if (row) {
            const delta = row.getBoundingClientRect().top - parent.getBoundingClientRect().top + saved.anchor.offset;
            anchored = Math.abs(delta) < 1;
            if (!anchored) parent.scrollTop += delta;
          } else {
            anchored = false;
            if (performance.now() - requestedAt >= 100) {
              requestedAt = performance.now();
              list.current?.scrollToIndex({ index, align: "start", offset: saved.anchor.offset });
            }
          }
        }
      }
      // The list stops short of the chat's own bottom padding: take that last step.
      const sh = parent.scrollHeight;
      const ch = parent.clientHeight;
      let st = parent.scrollTop;
      if (follows && sh - st - ch < 40) {
        parent.scrollTop = sh;
        st = sh - ch;
      }
      const rows = parent.querySelectorAll<HTMLElement>("[data-item-index]");
      // Rows are on the page, and either the list is taller than it or its last
      // row (the footer) is there: a short chat has nothing more to wait for.
      const drawn = rows.length > 0 && (sh > ch || !!parent.querySelector(`[data-item-index="${firstNow.current + count.current - 1}"]`));
      const there = !follows || sh - st - ch < 4;
      // Primary release condition: every mounted row has been measured by Virtuoso
      // and scrollHeight has stayed constant for STILL_FRAMES.
      const measured = drawn && [...rows].every((el) => Math.abs(Number(el.dataset.knownSize) - el.offsetHeight) < 1);
      still = sh === last && there && measured && anchored ? still + 1 : 0;
      // Fallback cap only when layout is completely still (no height growth or
      // anchor drift) for FALLBACK_STILL_FRAMES, guarding against subpixel DPR
      // mismatch between knownSize and offsetHeight.
      unmeasuredStill = drawn && ready.current && anchored && there && sh === last ? unmeasuredStill + 1 : 0;
      last = sh;
      if ((still >= STILL_FRAMES && ready.current) || unmeasuredStill >= FALLBACK_STILL_FRAMES || performance.now() - t0 > HOLD_TIMEOUT_MS) {
        parent.classList.remove("mo-hold");
        parent.dispatchEvent(new Event("scroll"));
        return;
      }
      id = requestAnimationFrame(tick);
    });
    return () => {
      cancelAnimationFrame(id);
      parent.classList.remove("mo-hold");
    };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  useLayoutEffect(() => {
    if (!loaded || !focusKey || focused.current === focusKey) return;
    const index = items.findIndex(it => it.key === focusKey);
    if (index >= 0) { list.current?.scrollToIndex({ index: index + 1, align: "start" }); focused.current = focusKey; }
  }, [focusKey, items, loaded]);
  const saveNow = useCallback(() => {
    if (!parent.isConnected) return;
    list.current?.getState((state) => {
      if (!state.ranges.length || !parent.isConnected) return;
      const map = positions.get(remote) ?? new Map<string, Position>();
      positions.set(remote, map);
      map.delete(sid);
      const edge = parent.getBoundingClientRect().top;
      const row = [...parent.querySelectorAll<HTMLElement>("[data-item-index]")].find((el) => el.getBoundingClientRect().bottom > edge);
      const index = Number(row?.dataset.itemIndex) - firstNow.current;
      const item = currentItems.current[index - 1];
      map.set(sid, {
        state,
        count: count.current,
        width: parent.clientWidth,
        first: firstNow.current,
        version: contentVersionRef.current?.(),
        anchor: row && item ? { key: item.key, offset: edge - row.getBoundingClientRect().top } : undefined,
      });
      while (map.size > 8) map.delete(map.keys().next().value!);
    });
  }, [remote, sid, parent]);
  // Where the list stands is only kept for coming back to a place that was
  // left in the middle: nothing is kept for a list that follows its end, and
  // for the rest it is debounced so active scrolling does no layout queries.
  const pending = useRef<ReturnType<typeof setTimeout> | 0>(0);
  const pendingRaf = useRef(0);
  const following = useRef(follow);
  following.current = follow;
  const save = useCallback(() => {
    if (following.current()) return;
    if (pending.current) clearTimeout(pending.current);
    pending.current = setTimeout(() => {
      pending.current = 0;
      if (following.current()) return;
      if (pendingRaf.current) cancelAnimationFrame(pendingRaf.current);
      pendingRaf.current = requestAnimationFrame(() => {
        pendingRaf.current = 0;
        if (!following.current()) saveNow();
      });
    }, SAVE_DEBOUNCE_MS);
  }, [saveNow]);
  useLayoutEffect(() => {
    parent.addEventListener("scroll", save, { passive: true });
    return () => {
      parent.removeEventListener("scroll", save);
      // Leaving: what was left to keep is kept now.
      const hadPending = !!pending.current || !!pendingRaf.current;
      if (pending.current) {
        clearTimeout(pending.current);
        pending.current = 0;
      }
      if (pendingRaf.current) {
        cancelAnimationFrame(pendingRaf.current);
        pendingRaf.current = 0;
      }
      if (hadPending) saveNow();
    };
  }, [parent, save, saveNow]);
  // The rows between the header and the footer, handed to the list with the
  // first index so that both change together.
  const entries = useMemo<Entry<T>[]>(() => [{ at: "header" }, ...items.map((item) => ({ at: "row" as const, item })), { at: "footer" }], [items]);
  const focusIndex = loaded && focusKey ? items.findIndex((it) => { return it.key === focusKey; }) : -1;
  const itemContent = useCallback(
    (_: number, entry: Entry<T>) => {
      if (entry.at === "header") { return <div className="history-boundary">{header}</div>; }
      if (entry.at === "footer") { return <div className="history-boundary">{footer}</div>; }
      return <div className={rowClass?.(entry.item)}>{render(entry.item)}</div>;
    },
    [header, footer, rowClass, render],
  );
  const followOutput = useCallback(() => {
    return following.current() ? ("auto" as const) : false;
  }, []);
  return <Virtuoso
    ref={list}
    className="virtual-history"
    customScrollParent={parent}
    data={entries}
    firstItemIndex={first}
    computeItemKey={computeEntryKey}
    itemContent={itemContent}
    increaseViewportBy={400}
    {...(focusIndex >= 0 ? { initialTopMostItemIndex: { index: focusIndex + 1, align: "start" as const } } : restore ? { restoreStateFrom: restore } : anchor ? { initialTopMostItemIndex: anchor }
      : top.stick ? { initialTopMostItemIndex: { index: "LAST" as const, align: "end" as const } }
      : { initialScrollTop: top.top })}
    rangeChanged={save}
    totalListHeightChanged={save}
    followOutput={followOutput}
  />;
}
