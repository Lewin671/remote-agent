import * as i18n from "../i18n";
import { XTERM_THEME } from "../ansi";
import { wheelAxis } from "../wheel";
import {
  applyTerminalHistoryUpdate,
  BackToLive,
  EMPTY_TERMINAL_HISTORY,
  TERM_FONT,
  TerminalReader,
} from "./TerminalHistory";
import { usePointerFine } from "../ui";
import { Terminal as XTerm } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  TerminalHistoryEventKind,
  TerminalHistoryPhase,
  TerminalStateReason,
  TerminalStreamEventKind,
  TerminalUiOp,
  TerminalUiPhase,
  useCoreHost,
} from "../core/host";
import { renderText as fmt } from "../core/text";
import { errorText, TermConfirmKind, TerminalOpenError, type Remote, type TermConn } from "../remote";
import { ArrowLeft as LArrowLeft, ArrowRight as LArrowRight, CornerDownLeft as LCornerDownLeft, Keyboard as LKeyboard, Maximize2 as LMaximize2, SquareTerminal as LSquareTerminal } from "lucide-react";
import { ArrowDown, ArrowUp, CloudOff, icon, LoaderCircle } from "../icons";

const ArrowLeft = icon(LArrowLeft);
const ArrowRight = icon(LArrowRight);
const CornerDownLeft = icon(LCornerDownLeft);
const Keyboard = icon(LKeyboard);
const Maximize2 = icon(LMaximize2);
const TerminalIcon = icon(LSquareTerminal);

let nextTerminalStreamId = 0;

const enc = new TextEncoder();

const CHAR_MEASURE_SAMPLE = "W".repeat(80);

/** Character cell width (in CSS px) measured at the actual target fontSize over
 *  an 80-char sample and snapped up to device-pixel precision so macOS SF Mono
 *  12px optical tracking never overflows .tpan across 70–160 columns. */
export function measureCanvasCharWidth(
  fontSize: number,
  measure?: (fontCss: string, sample: string) => number,
  dpr = typeof window !== "undefined" && window.devicePixelRatio > 0 ? window.devicePixelRatio : 1,
): number {
  const targetFs = fontSize > 0 ? fontSize : 12;
  const fontSpec = `${targetFs}px ${TERM_FONT}`;
  const fn =
    measure ??
    ((fontCss: string, sample: string) => {
      const ctx = document.createElement("canvas").getContext("2d");
      if (!ctx) return 0;
      ctx.font = fontCss;
      return ctx.measureText(sample).width;
    });
  const total = fn(fontSpec, CHAR_MEASURE_SAMPLE);
  if (!(total > 0)) return targetFs * 0.6;
  const raw = total / CHAR_MEASURE_SAMPLE.length;
  return dpr > 0 ? Math.ceil(raw * dpr) / dpr : raw;
}

/** Effective character cell width at `fontSize`, taking the conservative maximum
 *  of xterm's live `.xterm-screen` rendered cell width and actual-size canvas measurement. */
export function measureTerminalCellWidth(
  fontSize: number,
  t?: Pick<XTerm, "element" | "cols" | "options"> | null,
  measure?: (fontCss: string, sample: string) => number,
  dpr?: number,
): number {
  const targetFs = fontSize > 0 ? fontSize : 12;
  const canvasWidth = measureCanvasCharWidth(targetFs, measure, dpr);
  const screen = t?.element?.querySelector<HTMLElement>(".xterm-screen");
  const screenW = screen ? screen.getBoundingClientRect().width || screen.offsetWidth || screen.clientWidth : 0;
  const curFs = t?.options.fontSize ?? targetFs;
  if (screenW > 0 && t && t.cols > 0 && curFs > 0) {
    const liveCell = (screenW / t.cols) * (targetFs / curFs);
    return Math.max(canvasWidth, liveCell);
  }
  return canvasWidth;
}

function effectiveCharRatio(fontSize: number, t?: Pick<XTerm, "element" | "cols" | "options"> | null): number {
  const targetFs = fontSize > 0 ? fontSize : 12;
  return measureTerminalCellWidth(targetFs, t) / targetFs;
}

/** The height of one terminal row, as the live terminal lays it out. */
function cellHeight(t: XTerm): number {
  const screen = t.element?.querySelector<HTMLElement>(".xterm-screen");
  if (screen && screen.clientHeight > 0 && t.rows > 0) return screen.clientHeight / t.rows;
  return (t.options.fontSize ?? 12) * 1.2;
}

/** Columns that fit inside the inner terminal pane (.tpan) without clipping at the right edge. */
export function fitTerminalCols(paneWidth: number, charWidth: number): number {
  if (paneWidth <= 0 || charWidth <= 0) return 0;
  return Math.floor(paneWidth / charWidth);
}

/** Font size (in 0.1px steps) that fits `cols` columns inside `paneWidth`. */
export function scaleTerminalFontSize(paneWidth: number, cols: number, ratio: number, fitted: boolean): number {
  if (paneWidth <= 0 || cols <= 0 || ratio <= 0) return 12;
  return Math.max(6, Math.min(fitted ? 12 : 14, Math.floor((10 * paneWidth) / (cols * ratio)) / 10));
}

// Special keys for touch screens, in two rows: Esc, arrows and Enter first,
// then Tab, Ctrl+C and the keyboard toggle. None hides in a scroll.
function keys(): [ReactNode, string, string][] { return [
  ["Esc", "\x1b", "Esc"],
  [<ArrowLeft />, "\x1b[D", i18n.t("terminal.left")],
  [<ArrowUp />, "\x1b[A", i18n.t("terminal.up")],
  [<ArrowDown />, "\x1b[B", i18n.t("terminal.down")],
  [<ArrowRight />, "\x1b[C", i18n.t("terminal.right")],
  [<CornerDownLeft />, "\r", i18n.t("terminal.enter")],
]; }
const keys2: [ReactNode, string, string][] = [
  ["Tab", "\t", "Tab"],
  ["Ctrl+C", "\x03", "Ctrl+C"],
];

/** The session's terminal, streamed live. Typing goes to the session like
 * the local keyboard. Opening it fits the tmux window to this screen.
 * Scrolling up opens the read-only reader over the same area. */
export function TerminalView({
  remote,
  session,
  compact,
  wide,
}: {
  remote: Remote;
  session: { id: string };
  compact?: boolean;
  wide?: boolean;
}) {
  const coreHost = useCoreHost(remote);
  const reconnectingRef = useRef(false);
  const endDisconnectedRef = useRef(() => {});
  const fine = usePointerFine();
  const box = useRef<HTMLDivElement>(null);
  const host = useRef<HTMLDivElement>(null);
  // Scrolls the live screen sideways when it is wider than the pane even at the smallest size.
  const pan = useRef<HTMLDivElement>(null);
  const term = useRef<XTerm>(null);
  const conn = useRef<TermConn | null>(null);
  const size = useRef({ cols: 80, rows: 24 });
  const viewport = useRef<{ width: number; height: number }>(undefined);
  const resizeRef = useRef(() => {});
  const [draftCopied, setDraftCopied] = useState(false);
  const [kbOpen, setKbOpen] = useState(false);
  const isSoftKeyboardOpenRef = useRef<() => boolean>(() => false);
  const terminalIdRef = useRef("");
  if (!terminalIdRef.current) terminalIdRef.current = `term-${++nextTerminalStreamId}`;
  const terminalId = terminalIdRef.current;
  const [history, setHistory] = useState(EMPTY_TERMINAL_HISTORY);
  const historyRef = useRef(EMPTY_TERMINAL_HISTORY);
  const ui = history.ui;
  const phase = ui?.phase ?? TerminalUiPhase.CONNECTING;
  const uiOp = (
    op: TerminalUiOp,
    extra?: { sessionId?: string; cols?: number; rows?: number; unsentDrafts?: Uint8Array[] },
  ) =>
    coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.UNSPECIFIED, false, {
      uiOp: op,
      sessionId: extra?.sessionId,
      cols: extra?.cols,
      rows: extra?.rows,
      unsentDrafts: extra?.unsentDrafts as Uint8Array<ArrayBuffer>[] | undefined,
    });
  const loadEarlierHistory = () => {
    if (historyRef.current.ui?.phase !== TerminalUiPhase.LIVE) return;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.LOAD_EARLIER);
  };
  const retryHistory = () => {
    if (historyRef.current.ui?.phase !== TerminalUiPhase.LIVE) return;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.RETRY);
  };
  // How the reader shows text, and how far up the first page opens: taken
  // from the live terminal at the moment the gesture opened it.
  const [reader, setReader] = useState<{ font: number; height: number; offset: number; left: number; grid: number }>();
  const [newOutput, setNewOutput] = useState(false);
  const beginReading = (distance: number) => {
    const t = term.current;
    const h = historyRef.current;
    if (h.ui?.phase !== TerminalUiPhase.LIVE || h.phase === TerminalHistoryPhase.OPEN || h.pending || !conn.current || !t) return;
    setNewOutput(false);
    setReader({ font: t.options.fontSize ?? 12, height: cellHeight(t), offset: distance, left: pan.current?.scrollLeft ?? 0, grid: host.current?.offsetWidth ?? 0 });
    // Reading is passive: any open keyboard goes away.
    t.blur();
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.OPEN);
  };
  const beginRef = useRef(beginReading);
  beginRef.current = beginReading;
  const leaveReading = () => {
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.CLOSE);
    setNewOutput(false);
  };
  // The first screen is drawn at the size the computer has and then fitted to
  // this pane, the font scaled to it: seen, the text would jump about. It
  // shows once the fitted screen is in, or after a moment if it never is.
  const [shown, setShown] = useState(false);
  const [attempt, setAttempt] = useState(0);
  // Each connection fits once on its own, unless "还原" was chosen here.
  const [linked, setLinked] = useState(false);
  const autoFitted = useRef(false);
  // Whether the page on screen is the live one, not only the state behind it.
  const shownLive = useRef(false);
  /** This connection's first snapshot is on the screen. */
  const pictured = useRef(false);
  const released = useRef(false);

  // Scale the font so the whole width of the tmux window fits inside .tpan.
  const scale = () => {
    if (document.hidden) return;
    const t = term.current;
    const paneEl = pan.current;
    if (!t || !paneEl) return;
    const width = paneEl.clientWidth || viewport.current?.width || 0;
    const curFs = t.options.fontSize ?? 12;
    let fs = scaleTerminalFontSize(width, size.current.cols, effectiveCharRatio(curFs, t), !!historyRef.current.ui?.fitted);
    if (t.options.fontSize !== fs) t.options.fontSize = fs;
    const screen = t.element?.querySelector<HTMLElement>(".xterm-screen");
    const screenW = screen ? screen.getBoundingClientRect().width || screen.offsetWidth : 0;
    if (width > 0 && screenW > width && fs > 6) {
      fs = Math.max(6, Math.floor((10 * fs * width) / screenW) / 10);
      if (t.options.fontSize !== fs) t.options.fontSize = fs;
    }
  };

  useEffect(() => {
    const t = new XTerm({
      fontFamily: TERM_FONT,
      fontSize: 12,
      cursorBlink: true,
      // The reader owns scrolling; the live screen keeps no local scrollback
      // that a wheel could turn into arrow keys.
      scrollback: 0,
      // No background of its own: the view's terminal surface shows through,
      // so no seam shows around the screen and nothing here follows the theme.
      allowTransparency: true,
      theme: XTERM_THEME,
      allowProposedApi: false,
    });
    term.current = t;
    t.attachCustomWheelEventHandler(() => false);
    // Read the inner pane width (.tpan) and outer box height (.term) once before xterm writes its DOM.
    viewport.current = { width: pan.current!.clientWidth, height: box.current!.clientHeight };
    const hostEl = host.current!;
    t.open(hostEl);
    let lastVpWidth = window.visualViewport?.width ?? window.innerWidth;
    let restingVpHeight = Math.max(window.innerHeight, window.visualViewport?.height ?? 0);
    const computeSoftKeyboardOpen = () => {
      const ta = hostEl.querySelector("textarea");
      const focused = ta ? document.activeElement === ta : hostEl.contains(document.activeElement);
      const vv = window.visualViewport;
      if (!vv || (vv.scale ?? 1) !== 1) return focused;
      const w = vv.width || window.innerWidth;
      if (Math.abs(w - lastVpWidth) > 24) {
        lastVpWidth = w;
        restingVpHeight = Math.max(window.innerHeight, vv.height);
      } else if (vv.height > restingVpHeight) {
        restingVpHeight = vv.height;
      }
      const baseline = Math.max(window.innerHeight, restingVpHeight);
      return focused && baseline - vv.height > 80;
    };
    const syncKbOpen = () => { setKbOpen(computeSoftKeyboardOpen()); };
    isSoftKeyboardOpenRef.current = computeSoftKeyboardOpen;
    hostEl.addEventListener("focusin", syncKbOpen);
    hostEl.addEventListener("focusout", syncKbOpen);
    window.addEventListener("resize", syncKbOpen);
    window.visualViewport?.addEventListener("resize", syncKbOpen);
    const typed = t.onData((d) => {
      if (historyRef.current.phase !== TerminalHistoryPhase.OPEN && historyRef.current.ui?.phase === TerminalUiPhase.LIVE) {
        conn.current?.sendInput(enc.encode(d));
      }
    });
    // A fitted window follows the width of its pane: the browser window, or
    // the switch between the terminal alone and side by side. Height is left
    // alone, so a phone's keyboard never resizes the remote window.
    let width = viewport.current.width;
    let paneHeight = 0, screenHeight = 0;
    let refit: ReturnType<typeof setTimeout> | undefined;
    const resize = () => {
      if (document.hidden) return;
      // Not before the terminal is live: the strip above it mounts then, and a fit measured without it hides the top rows.
      if (pictured.current && conn.current && !autoFitted.current && shownLive.current) {
        autoFitted.current = true;
        if (!released.current) fitNow.current();
      }
      scale();
      // A screen taller than the pane (a shorter pane than the window, or
      // an open keyboard) shows its bottom rows, where the prompt is.
      // When not live, keep row 1 anchored at the top so a taller status
      // strip or expanded details panel never clips top rows under .tpan.
      const screen = host.current;
      if (screen) {
        const isLive = historyRef.current.ui?.phase === TerminalUiPhase.LIVE;
        const margin = isLive ? `${Math.min(0, paneHeight - screenHeight)}px` : "0px";
        if (screen.style.marginTop !== margin) screen.style.marginTop = margin;
      }
      const now = pan.current?.clientWidth || viewport.current?.width || width;
      if (now === width) return;
      width = now;
      clearTimeout(refit);
      refit = setTimeout(() => historyRef.current.ui?.fitted && fitNow.current(), 200);
    };
    const sized = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const border = entry.borderBoxSize?.[0];
        const blockSize = border?.blockSize ?? entry.contentRect.height;
        if (entry.target === box.current) {
          viewport.current = {
            width: pan.current?.clientWidth || viewport.current?.width || Math.round(entry.contentRect.width),
            height: Math.round(blockSize),
          };
        }
        if (entry.target === pan.current) {
          paneHeight = Math.round(entry.contentRect.height);
          const panWidth = pan.current?.clientWidth || Math.round(entry.contentRect.width);
          viewport.current = {
            width: panWidth,
            height: viewport.current?.height ?? box.current?.clientHeight ?? 0,
          };
        }
        if (entry.target === host.current) screenHeight = Math.round(blockSize);
      }
      // A font change resizes the screen and produces another notification
      // before paint; do not force that layout synchronously to align it.
      resize();
    });
    resizeRef.current = resize;
    document.addEventListener("visibilitychange", resize);
    sized.observe(box.current!);
    sized.observe(host.current!);
    sized.observe(pan.current!);
    return () => {
      hostEl.removeEventListener("focusin", syncKbOpen);
      hostEl.removeEventListener("focusout", syncKbOpen);
      window.removeEventListener("resize", syncKbOpen);
      window.visualViewport?.removeEventListener("resize", syncKbOpen);
      isSoftKeyboardOpenRef.current = () => false;
      resizeRef.current = () => {};
      typed.dispose();
      sized.disconnect();
      document.removeEventListener("visibilitychange", resize);
      clearTimeout(refit);
      t.dispose();
      term.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    shownLive.current = phase === TerminalUiPhase.LIVE;
    resizeRef.current();
  }, [phase]);

  // A scroll-up gesture on the live terminal opens the reader. It never
  // reaches the CLI: the wheel handler above already stops xterm, and a
  // touch that turns into a scroll is swallowed here.
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    let startX = 0;
    let startY = 0;
    let tracking = false;
    const axisOf = wheelAxis();
    const onWheel = (e: WheelEvent) => {
      // A sideways scroll pans a wide screen natively; only an upward one reads.
      const axis = axisOf(e);
      // xterm cancels every wheel event while the program reports the mouse, which
      // would stop the native sideways scroll: a sideways one never reaches it.
      if (axis === "x") {
        e.stopPropagation();
        return;
      }
      if (historyRef.current.phase === TerminalHistoryPhase.OPEN) return;
      if (axis === "y" && e.deltaY < 0) {
        e.preventDefault();
        beginRef.current(-e.deltaY);
      }
    };
    const onStart = (e: TouchEvent) => {
      if (historyRef.current.phase === TerminalHistoryPhase.OPEN || e.touches.length !== 1) return;
      tracking = true;
      startX = e.touches[0].clientX;
      startY = e.touches[0].clientY;
    };
    const onMove = (e: TouchEvent) => {
      if (!tracking) return;
      const dx = e.touches[0].clientX - startX;
      const dy = e.touches[0].clientY - startY;
      // The first clear direction decides: sideways is left to the pan.
      if (Math.abs(dx) > 12 && Math.abs(dx) > Math.abs(dy)) {
        tracking = false;
      } else if (dy > 12) {
        e.preventDefault();
        tracking = false;
        beginRef.current(dy);
      } else if (dy < -12) {
        tracking = false;
      }
    };
    const onEnd = () => { tracking = false; };
    el.addEventListener("wheel", onWheel, { capture: true, passive: false });
    el.addEventListener("touchstart", onStart, { passive: true });
    el.addEventListener("touchmove", onMove, { passive: false });
    el.addEventListener("touchend", onEnd, { passive: true });
    return () => {
      el.removeEventListener("wheel", onWheel, { capture: true });
      el.removeEventListener("touchstart", onStart);
      el.removeEventListener("touchmove", onMove);
      el.removeEventListener("touchend", onEnd);
    };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const nextAttemptRef = useRef(0);
  const allowedAttemptRef = useRef(0);
  useEffect(() => {
    setDraftCopied(false);
    const offReopen = coreHost.onTerminalReopen(terminalId, () => {
      const next = ++nextAttemptRef.current;
      allowedAttemptRef.current = next;
      setAttempt(next);
    });
    const offHistReq = coreHost.onTerminalHistorySendRequest(terminalId, (req) => {
      conn.current?.sendHistory(req.requestId, req.cursor);
    });
    const offHistUpd = coreHost.onTerminalHistoryUpdated(terminalId, (upd) => {
      const next = applyTerminalHistoryUpdate(historyRef.current, upd);
      historyRef.current = next;
      setHistory(next);
      if (next.phase === TerminalHistoryPhase.IDLE) setNewOutput(false);
    });
    uiOp(TerminalUiOp.ATTACH, { sessionId: session.id });
    return () => {
      // Dispatch DISPOSED while listeners are still attached so a session prop
      // switch on the same TerminalView instance synchronously receives Core's
      // IDLE reset update and clears stale reader pages/newOutput.
      coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISPOSED);
      offReopen();
      offHistReq();
      offHistUpd();
      allowedAttemptRef.current = 0;
      coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.DISPOSED, false);
      historyRef.current = EMPTY_TERMINAL_HISTORY;
      setHistory(EMPTY_TERMINAL_HISTORY);
    };
  }, [coreHost, terminalId, session.id]);
  const hasUi = ui !== undefined;
  const uiOnline = ui?.online ?? false;
  const uiWaiting = ui?.waiting ?? false;
  useEffect(() => {
    if (!hasUi) return;
    if (!uiOnline && !uiWaiting) {
      endDisconnectedRef.current();
    }
  }, [hasUi, uiOnline, uiWaiting, coreHost, terminalId, session.id]);
  useEffect(() => {
    reconnectingRef.current = false;
    endDisconnectedRef.current = () => undefined;
    const allowOpen = attempt !== 0 && allowedAttemptRef.current >= attempt;
    if (attempt === allowedAttemptRef.current) allowedAttemptRef.current = 0;
    const curUi = historyRef.current.ui;
    if (!allowOpen || curUi?.phase === TerminalUiPhase.ENDED) {
      setLinked(false);
      return;
    }
    let alive = true, opened = false, ended = false, closedReason = "";
    const isConnectingPhase = () => {
      const p = historyRef.current.ui?.phase;
      return p === TerminalUiPhase.CONNECTING || p === TerminalUiPhase.RECONNECTING;
    };
    const opening = new AbortController();
    const closeDisconnected = () => {
      if (!alive || ended || historyRef.current.ui?.phase === TerminalUiPhase.CONFIRM_REBUILD) return;
      ended = true;
      reconnectingRef.current = false;
      const active = conn.current;
      conn.current = null;
      active?.close();
      coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
      setLinked(false);
      coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened, {
        ...(closedReason ? { reason: closedReason } : {}),
        closeReason: TerminalStateReason.DROPPED,
        frameReceived: pictured.current,
      });
    };
    endDisconnectedRef.current = closeDisconnected;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.CLOSE);
    uiOp(TerminalUiOp.CONNECTING);
    if (!curUi?.frameReceived) setShown(false);
    autoFitted.current = false;
    pictured.current = !!curUi?.frameReceived;
    setLinked(false);
    remote
      .openTerminal(
        session.id,
        (f) => {
          if (!alive || ended) return;
          const t = term.current;
          if (!t) return;
          switch (f.kind.case) {
            case "snapshot": {
              reconnectingRef.current = false;
              if (historyRef.current.phase === TerminalHistoryPhase.OPEN) setNewOutput(true);
              const cols = f.kind.value.cols, rows = f.kind.value.rows;
              size.current = { cols, rows };
              uiOp(TerminalUiOp.SNAPSHOT_DIMS, { cols, rows });
              t.resize(cols, rows);
              t.reset();
              const data = f.kind.value.data;
              const written = new Promise<void>((resolve) => t.write(data, resolve));
              scale();
              pictured.current = true;
              if (conn.current) {
                coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.LIVE, true, { frameReceived: true });
              }
              return written;
            }
            case "output": {
              if (historyRef.current.phase === TerminalHistoryPhase.OPEN) setNewOutput(true);
              const data = f.kind.value;
              return new Promise<void>((resolve) => t.write(data, resolve));
            }
            case "closed":
              closedReason = f.kind.value;
              break;
          }
        },
        (why, closeReason) => {
          if (!alive || ended) return;
          ended = true;
          reconnectingRef.current = false;
          conn.current = null;
          coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
          coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened, {
            reason: closedReason || why,
            closeReason,
            frameReceived: pictured.current,
          });
        },
        opening.signal,
        (ev) => {
          if (!alive || ended) return;
          if (ev.kind === "unsentDrafts") {
            if (ev.drafts.some((d) => d.byteLength > 0)) {
              setDraftCopied(false);
              uiOp(TerminalUiOp.DRAFTS, { unsentDrafts: ev.drafts });
            }
          } else if (ev.kind === "confirm") {
            reconnectingRef.current = false;
            uiOp(ev.confirmKind === TermConfirmKind.Restart ? TerminalUiOp.CONFIRM_RESTART : TerminalUiOp.CONFIRM_INPUT);
          } else if (ev.kind === "rebuild") {
            ended = true;
            reconnectingRef.current = false;
            conn.current = null;
            const next = ++nextAttemptRef.current;
            allowedAttemptRef.current = next;
            setAttempt(next);
          } else if (ev.kind === "reconnecting") {
            reconnectingRef.current = true;
            if (!historyRef.current.ui?.online && !historyRef.current.ui?.waiting) {
              closeDisconnected();
            } else if (historyRef.current.ui?.phase === TerminalUiPhase.LIVE) {
              uiOp(TerminalUiOp.RECOVERING);
            }
          } else if (ev.kind === "live") {
            reconnectingRef.current = false;
            if (pictured.current && conn.current && isConnectingPhase()) {
              coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.LIVE, true, { frameReceived: true });
            }
          }
        },
        terminalId,
      )
      .then(
        (c) => {
          if (!alive || ended) return c.close();
          opened = true;
          conn.current = c;
          setLinked(true);
          // The snapshot can be here before the opening command has answered: live once both are.
          if (pictured.current && !reconnectingRef.current && isConnectingPhase()) {
            coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.LIVE, true, { frameReceived: true });
          }
        },
        (e) => {
          if (!alive || ended) return;
          ended = true;
          reconnectingRef.current = false;
          conn.current = null;
          coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
          coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened, {
            reason: errorText(e),
            closeReason: e instanceof TerminalOpenError ? e.closeReason : undefined,
            frameReceived: pictured.current,
          });
        },
      );
    return () => {
      alive = false;
      reconnectingRef.current = false;
      endDisconnectedRef.current = () => undefined;
      opening.abort();
      conn.current?.close();
      conn.current = null;
      coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.CLOSE);
    };
  }, [remote, session.id, attempt]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (phase !== TerminalUiPhase.LIVE || shown) return;
    // Fitted: the computer has answered with the screen of the size asked for.
    if ((ui?.fitted && ui?.fitConfirmed) || ui?.resizedElsewhere) return setShown(true);
    const timer = setTimeout(() => setShown(true), 900);
    return () => clearTimeout(timer);
  }, [phase, ui?.fitted, ui?.fitConfirmed, ui?.resizedElsewhere, shown]);

  const send = (s: string) => conn.current?.sendInput(enc.encode(s));
  // Any key leaves the reader first, then goes to the session as before.
  const press = (seq: string) => {
    if (historyRef.current.phase !== TerminalHistoryPhase.IDLE) leaveReading();
    const out = seq.length === 3 && seq.startsWith("\x1b[") && term.current?.modes.applicationCursorKeysMode === true
      ? "\x1bO" + seq[2]
      : seq;
    send(out);
  };
  const openKeyboard = () => {
    if (historyRef.current.phase !== TerminalHistoryPhase.IDLE) leaveReading();
    if (host.current?.contains(document.activeElement)) {
      term.current?.blur();
    }
    term.current?.focus();
  };
  const toggleKeyboard = () => {
    if (isSoftKeyboardOpenRef.current()) {
      term.current?.blur();
      setKbOpen(false);
      return;
    }
    openKeyboard();
  };

  const fit = () => {
    if (document.hidden) return;
    const el = box.current;
    const paneEl = pan.current;
    if (!el || !paneEl) return;
    // At a readable size, how much fits here. Read live .tpan clientWidth directly
    // so horizontal padding on .term never clips columns on the right, and use
    // the live xterm cell height so fitted rows never exceed the pane.
    const fs = 12;
    const t = term.current;
    const measured = t ? cellHeight(t) * (fs / (t.options.fontSize ?? fs)) : fs * 1.2;
    const rowH = Math.max(fs * 1.2, measured);
    const w = paneEl.clientWidth || viewport.current?.width || 0;
    const h = el.clientHeight || viewport.current?.height || 0;
    const cols = fitTerminalCols(w, measureTerminalCellWidth(fs, t));
    const rows = Math.floor((h - 12) / rowH);
    if (cols < 20 || rows < 5) return;
    if (cols === size.current.cols && rows === size.current.rows && historyRef.current.ui?.fitted) return;
    conn.current?.sendResize(cols, rows, true);
    uiOp(TerminalUiOp.FIT, { cols, rows });
  };
  const fitNow = useRef(fit);
  fitNow.current = fit;

  const toggleFit = () => {
    const fitted = !!historyRef.current.ui?.fitted;
    released.current = fitted;
    if (!fitted) return fit();
    conn.current?.sendResize(0, 0, false);
    uiOp(TerminalUiOp.FIT);
  };

  useEffect(() => {
    if (document.hidden || phase !== TerminalUiPhase.LIVE || !linked || autoFitted.current) return;
    autoFitted.current = true;
    if (!released.current) fit();
  }, [phase, linked]); // eslint-disable-line react-hooks/exhaustive-deps

  const live = phase === TerminalUiPhase.LIVE;
  const frameReceived = !!ui?.frameReceived;
  const showStaleFrame = frameReceived && phase !== TerminalUiPhase.LIVE && phase !== TerminalUiPhase.CONNECTING;
  const dimmed = frameReceived && (
    phase === TerminalUiPhase.WAITING_MACHINE ||
    phase === TerminalUiPhase.RECONNECTING ||
    phase === TerminalUiPhase.FAILED ||
    phase === TerminalUiPhase.CONFIRM_REBUILD
  );
  const reading = history.phase === TerminalHistoryPhase.OPEN;
  const openingHistory = history.phase === TerminalHistoryPhase.OPENING || history.phase === TerminalHistoryPhase.OPENING_FAILED;
  const toolbarText = fmt(ui?.toolbarText);
  const fitLabel = fmt(ui?.fitButtonLabel);
  const detailsToggle = fmt(ui?.detailsToggleLabel);
  const unsentDraftText = ui?.unsentDraftText ?? "";
  const actionEnabled = !!ui?.actionEnabled;
  const retryConnection = () => {
    if (!actionEnabled) return;
    setDraftCopied(false);
    coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.MANUAL_RECONNECT, false);
  };
  const copyUnsentDraft = () => {
    if (!unsentDraftText || typeof navigator === "undefined" || !navigator.clipboard) return;
    void navigator.clipboard.writeText(unsentDraftText).then(() => setDraftCopied(true)).catch(() => undefined);
  };
  const dismissUnsentDraft = () => {
    setDraftCopied(false);
    uiOp(TerminalUiOp.DRAFTS);
  };
  const showTopCapsule = !reading && (
    phase === TerminalUiPhase.RECONNECTING ||
    (frameReceived && (phase === TerminalUiPhase.WAITING_MACHINE || phase === TerminalUiPhase.ENDED))
  );
  const showTopFailedBar = !reading && phase === TerminalUiPhase.FAILED && frameReceived;
  return (
    <div className={"termview on-dark" + (compact ? " compact" : "")}>
      {/* Top toolbar strip outside the terminal viewport: LIVE/history size bar, or non-blocking status capsule / failed bar. */}
      {(toolbarText || fitLabel) && (
        <div className="ttool">
          <div className="tchip">
            <span>{toolbarText}</span>
            {fitLabel && <button onClick={toggleFit}>{ui?.fitted ? fitLabel : <><Maximize2 /> {fitLabel}</>}</button>}
          </div>
        </div>
      )}
      {!toolbarText && !fitLabel && showTopCapsule && (
        <div className="ttool tstrip">
          <div className="tcap glass" role="status">
            {phase === TerminalUiPhase.RECONNECTING ? <LoaderCircle /> : <i className="tdot" aria-hidden />}
            <span>{fmt(ui?.statusMessage)}</span>
          </div>
        </div>
      )}
      {!toolbarText && !fitLabel && showTopFailedBar && (
        <div className="ttool tstrip-bar">
          <div className="tfbar-wrap glass" role="status">
            <div className="tfbar">
              <span className="tfbar-msg">{fmt(ui?.statusMessage)}</span>
              {detailsToggle && (
                <button className="tfbar-det-btn" onClick={() => uiOp(TerminalUiOp.TOGGLE_DETAILS)}>
                  {detailsToggle}
                </button>
              )}
              <button className="btn pri sm" disabled={!actionEnabled} onClick={retryConnection}>
                {i18n.t("common.retry")}
              </button>
            </div>
            {ui?.detailsOpen && ui?.detailsText && (
              <div className="tfbar-det mono">{fmt(ui.detailsText)}</div>
            )}
          </div>
        </div>
      )}
      {unsentDraftText && (
        <div className="tdraft glass" role="status">
          <span>{fmt(ui?.unsentDraftNotice)}</span>
          <div className="tdraft-acts">
            <button type="button" className="btn pri" onClick={copyUnsentDraft}>
              {draftCopied ? i18n.t("common.copied") : i18n.t("common.copy")}
            </button>
            <button type="button" className="btn" onClick={dismissUnsentDraft}>
              {i18n.t("common.close")}
            </button>
          </div>
        </div>
      )}
      <div className={"term" + (reading ? " reading" : "")} ref={box} onClick={() => !reading && live && term.current?.focus()}>
        <div className={"tpan" + (shown || showStaleFrame ? "" : " unfit")} ref={pan}>
          <div ref={host} className={dimmed ? "stale" : ""} />
        </div>
        {openingHistory && <div className="thint">{fmt(history.statusText)}{history.canRetry && <button disabled={!live} onClick={retryHistory}>{i18n.t("common.retry")}</button>}</div>}
        {reading && reader && <TerminalReader history={history} load={loadEarlierHistory} retry={retryHistory} online={live} font={reader.font} height={reader.height} offset={Math.max(reader.offset, reader.height * 3)} left={reader.left} grid={reader.grid} onLeave={leaveReading} />}
        {reading && <BackToLive fresh={newOutput} onLeave={leaveReading} />}
        {!reading && phase === TerminalUiPhase.CONNECTING && (
          <div className="tcenter" role="status">
            <LoaderCircle className="tspin" />
            <span>{fmt(ui?.statusMessage)}</span>
          </div>
        )}
        {!reading && phase === TerminalUiPhase.WAITING_MACHINE && !frameReceived && (
          <div className="tcenter" role="status">
            <CloudOff className="tempty-ic" />
            <span>{fmt(ui?.statusMessage)}</span>
          </div>
        )}
        {!reading && phase === TerminalUiPhase.ENDED && !frameReceived && (
          <div className="tcenter" role="status">
            <span>{fmt(ui?.statusMessage)}</span>
          </div>
        )}
        {!reading && phase === TerminalUiPhase.CONFIRM_REBUILD && (
          <div className="tstate glass">
            <b>{fmt(ui?.statusTitle)}</b>
            <p>{fmt(ui?.statusMessage)}</p>
            <div className="btns">
              <button className="btn" onClick={() => {
                dismissUnsentDraft();
                conn.current?.close();
                conn.current = null;
                coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, true, {
                  closeReason: TerminalStateReason.CANCELED,
                  frameReceived: pictured.current,
                });
              }}>
                {i18n.t("terminal.confirm_close_action")}</button>
              <button className="btn pri" disabled={!actionEnabled} onClick={() => {
                if (!actionEnabled) return;
                dismissUnsentDraft();
                conn.current?.confirmRebuild?.();
              }}>
                {i18n.t("terminal.confirm_rebuild_action")}</button>
            </div>
          </div>
        )}
        {!reading && phase === TerminalUiPhase.FAILED && !frameReceived && (
          <div className="tempty" role="status">
            <TerminalIcon className="tempty-ic" />
            <b>{fmt(ui?.statusTitle)}</b>
            <p>{fmt(ui?.statusMessage)}</p>
            <button className="btn pri tretry" disabled={!actionEnabled} onClick={retryConnection}>
              {i18n.t("common.retry")}
            </button>
            {detailsToggle && (
              <>
                <button className="tdet-btn" onClick={() => uiOp(TerminalUiOp.TOGGLE_DETAILS)}>
                  {detailsToggle}
                </button>
                {ui?.detailsOpen && <div className="tdet-box mono">{fmt(ui?.detailsText)}</div>}
              </>
            )}
          </div>
        )}
      </div>
      {/* A wide window with a mouse has a keyboard: the bar is for touch.
          Prevent default on pointerdown/mousedown so tapping keys or the
          keyboard toggle on Android Chrome never blurs xterm before click. */}
      {!compact && !(wide && fine) && (
        <div
          className={"keys glass" + (live ? "" : " off")}
          onPointerDown={(e) => { e.preventDefault(); }}
          onMouseDown={(e) => { e.preventDefault(); }}
        >
          <div className="keyrow">
            {keys().map(([label, seq, name]) => (
              <button key={name} onClick={() => press(seq)} disabled={!live} aria-label={name}>
                {label}
              </button>
            ))}
          </div>
          <div className="keyrow">
            {keys2.map(([label, seq, name]) => (
              <button key={name} onClick={() => press(seq)} disabled={!live} aria-label={name}>
                {label}
              </button>
            ))}
            <button
              className={kbOpen ? "kb on" : "kb"}
              onClick={toggleKeyboard}
              disabled={!live}
              aria-pressed={kbOpen}
              aria-label={i18n.t("terminal.keyboard")}
              title={i18n.t("terminal.keyboard")}
            >
              <Keyboard />
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
