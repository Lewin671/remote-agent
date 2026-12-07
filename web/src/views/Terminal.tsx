import * as i18n from "../i18n";
import { wheelAxis } from "../wheel";
import {
  applyTerminalHistoryUpdate,
  BackToLive,
  EMPTY_TERMINAL_HISTORY,
  TerminalReader,
  TERM_FONT,
} from "./TerminalHistory";
import { usePointerFine } from "../ui";
import { Terminal as XTerm } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  TerminalHistoryEventKind,
  TerminalHistoryPhase,
  TerminalStreamEventKind,
  useConnectionView,
  useCoreHost,
  useSessionHeader,
} from "../core/host";
import { renderText } from "../core/text";
import { errorText, TermConfirmKind, type Remote, type TermConn } from "../remote";
import { ArrowDown, ArrowLeft, ArrowRight, ArrowUp, CornerDownLeft, Keyboard, Maximize2 } from "../icons";

let nextTerminalStreamId = 0;

const enc = new TextEncoder();
const dec = new TextDecoder();

function decodeUnsentDrafts(drafts: Uint8Array[]): { text: string; bytes: number } | null {
  let total = 0;
  for (const chunk of drafts) total += chunk.byteLength;
  if (total === 0) return null;
  const joined = new Uint8Array(total);
  let off = 0;
  for (const chunk of drafts) {
    joined.set(chunk, off);
    off += chunk.byteLength;
  }
  return { text: dec.decode(joined), bytes: total };
}

/** Width of a monospace character as a fraction of the font size. */
function charRatio(): number {
  const ctx = document.createElement("canvas").getContext("2d");
  if (!ctx) return 0.6;
  ctx.font = `100px ${TERM_FONT}`;
  return ctx.measureText("M").width / 100;
}

/** The height of one terminal row, as the live terminal lays it out. */
function cellHeight(t: XTerm): number {
  const screen = t.element?.querySelector<HTMLElement>(".xterm-screen");
  if (screen && screen.clientHeight > 0 && t.rows > 0) return screen.clientHeight / t.rows;
  return (t.options.fontSize ?? 12) * 1.2;
}

type TermKey =
  | { label: ReactNode; seq: string; name: string }
  | { label: ReactNode; arrow: string; name: string };

function keySequence(k: TermKey, appCursor: boolean): string {
  return "arrow" in k ? (appCursor ? "\x1bO" : "\x1b[") + k.arrow : k.seq;
}

// Special keys for phones, in two rows as in the mockup: the arrows and
// Enter first, then Tab, Ctrl+C and the keyboard. None hides in a scroll.
function keys(): TermKey[] { return [
  { label: "Esc", seq: "\x1b", name: "Esc" },
  { label: <ArrowLeft />, arrow: "D", name: i18n.t("terminal.left") },
  { label: <ArrowUp />, arrow: "A", name: i18n.t("terminal.up") },
  { label: <ArrowDown />, arrow: "B", name: i18n.t("terminal.down") },
  { label: <ArrowRight />, arrow: "C", name: i18n.t("terminal.right") },
  { label: <CornerDownLeft />, seq: "\r", name: i18n.t("terminal.enter") },
]; }
const keys2: TermKey[] = [
  { label: "Tab", seq: "\t", name: "Tab" },
  { label: "Ctrl+C", seq: "\x03", name: "Ctrl+C" },
];

/** The session's terminal, streamed live. Typing goes to the session like
 * the local keyboard. Opening it fits the tmux window to this screen.
 * Scrolling up opens the read-only reader over the same area. */
export function TerminalView({
  remote,
  session,
  header: headerProp,
  compact,
  wide,
  running,
}: {
  remote: Remote;
  session: { id: string };
  header?: import("../gen/remoteagent/core/v1/session_view_pb").SessionHeaderView;
  compact?: boolean;
  wide?: boolean;
  running: boolean;
}) {
  const coreHost = useCoreHost(remote);
  const connView = useConnectionView(coreHost);
  useEffect(() => {
    if (!session.id) return;
    coreHost.watchSession(session.id);
    return () => coreHost.unwatchSession(session.id);
  }, [coreHost, session.id]);
  const fallbackHeader = useSessionHeader(coreHost, headerProp ? "" : session.id);
  const sessionHeader = headerProp ?? fallbackHeader;
  const online = sessionHeader?.found ? sessionHeader.terminalReady : connView.connected;
  const waitingPeer = sessionHeader?.found ? sessionHeader.terminalWaiting : !online && (connView.reachabilityUnknown || connView.displayGrace);
  const onlineRef = useRef(online);
  onlineRef.current = online;
  const waitingPeerRef = useRef(waitingPeer);
  waitingPeerRef.current = waitingPeer;
  const heldForWaitingRef = useRef(false);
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
  const dimsSeen = useRef(false);
  const [dims, setDims] = useState<{ cols: number; rows: number }>();
  const [state, setState] = useState<"connecting" | "live" | "confirm" | "closed">("connecting");
  const stateRef = useRef<"connecting" | "live" | "confirm" | "closed">("connecting");
  stateRef.current = state;
  const setTerminalState = (next: "connecting" | "live" | "confirm" | "closed") => {
    stateRef.current = next;
    setState(next);
  };
  const [reason, setReason] = useState("");
  const [confirmKind, setConfirmKind] = useState(TermConfirmKind.Input as TermConfirmKind);
  const [unsentDraft, setUnsentDraft] = useState<{ text: string; bytes: number } | null>(null);
  const [draftCopied, setDraftCopied] = useState(false);
  const [details, setDetails] = useState(false);
  const terminalIdRef = useRef("");
  if (!terminalIdRef.current) terminalIdRef.current = `term-${++nextTerminalStreamId}`;
  const terminalId = terminalIdRef.current;
  const [history, setHistory] = useState(EMPTY_TERMINAL_HISTORY);
  const historyRef = useRef(EMPTY_TERMINAL_HISTORY);
  const loadEarlierHistory = () => {
    if (stateRef.current !== "live") return;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.LOAD_EARLIER);
  };
  const retryHistory = () => {
    if (stateRef.current !== "live") return;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.RETRY);
  };
  // How the reader shows text, and how far up the first page opens: taken
  // from the live terminal at the moment the gesture opened it.
  const [reader, setReader] = useState<{ font: number; height: number; offset: number; left: number; grid: number }>();
  const [newOutput, setNewOutput] = useState(false);
  const beginReading = (distance: number) => {
    const t = term.current;
    const h = historyRef.current;
    if (stateRef.current !== "live" || h.phase === TerminalHistoryPhase.OPEN || h.pending || !conn.current || !t) return;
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
  const [fitted, setFitted] = useState(false);
  // The first screen is drawn at the size the computer has and then fitted to
  // this pane, the font scaled to it: seen, the text would jump about. It
  // shows once the fitted screen is in, or after a moment if it never is.
  const [shown, setShown] = useState(false);
  // The window is shared: the size this screen was fitted to, as the first
  // snapshot after fitting showed it. A later snapshot of another size
  // means the computer or another client changed it, and "fitted" is no
  // longer true.
  const fittedTo = useRef<{ cols: number; rows: number } | "pending">(undefined);
  // After "还原" the next size change is this screen's own doing.
  const releasing = useRef(false);
  const [changed, setChanged] = useState(false);
  const [attempt, setAttempt] = useState(0);
  // Each connection fits once on its own, unless "还原" was chosen here.
  const [linked, setLinked] = useState(false);
  const autoFitted = useRef(false);
  /** This connection's first snapshot is on the screen. */
  const pictured = useRef(false);
  const released = useRef(false);

  // Scale the font so the whole width of the tmux window fits.
  const scale = () => {
    if (document.hidden) return;
    const t = term.current;
    const el = box.current;
    if (!t || !el) return;
    const width = (viewport.current?.width ?? el.clientWidth) - 12;
    const fs = Math.max(6, Math.min(fittedTo.current ? 12 : 14, Math.floor((10 * width) / (size.current.cols * charRatio())) / 10));
    if (t.options.fontSize !== fs) t.options.fontSize = fs;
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
      theme: { background: "rgba(0,0,0,0)", foreground: "#c9d1d9", cursor: "#c9d1d9" },
      allowProposedApi: false,
    });
    term.current = t;
    t.attachCustomWheelEventHandler(() => false);
    // Read the pane once before xterm writes its DOM. Subsequent dimensions
    // come from layout notifications, not reads after changing font size.
    viewport.current = { width: box.current!.clientWidth, height: box.current!.clientHeight };
    t.open(host.current!);
    const typed = t.onData((d) => {
      if (historyRef.current.phase !== TerminalHistoryPhase.OPEN && stateRef.current === "live") {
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
      if (pictured.current && conn.current && !autoFitted.current) {
        autoFitted.current = true;
        if (!released.current) fitNow.current();
      }
      scale();
      // A screen taller than the pane (a shorter pane than the window, or
      // an open keyboard) shows its bottom rows, where the prompt is.
      const screen = host.current;
      if (screen) {
        const margin = `${Math.min(0, paneHeight - screenHeight)}px`;
        if (screen.style.marginTop !== margin) screen.style.marginTop = margin;
      }
      const now = viewport.current?.width ?? width;
      if (now === width) return;
      width = now;
      clearTimeout(refit);
      refit = setTimeout(() => fittedTo.current && fitNow.current(), 200);
    };
    const sized = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const border = entry.borderBoxSize[0];
        if (entry.target === box.current) viewport.current = { width: Math.round(border.inlineSize), height: Math.round(border.blockSize) };
        if (entry.target === pan.current) paneHeight = Math.round(entry.contentRect.height);
        if (entry.target === host.current) screenHeight = Math.round(border.blockSize);
      }
      // A font change resizes the screen and produces another notification
      // before paint; do not force that layout synchronously to align it.
      resize();
    });
    document.addEventListener("visibilitychange", resize);
    sized.observe(box.current!);
    sized.observe(host.current!);
    sized.observe(pan.current!);
    return () => {
      typed.dispose();
      sized.disconnect();
      document.removeEventListener("visibilitychange", resize);
      clearTimeout(refit);
      t.dispose();
      term.current = null;
    };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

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

  useEffect(() => {
    setUnsentDraft(null);
    setDraftCopied(false);
  }, [session.id]);

  const nextAttemptRef = useRef(0);
  const allowedAttemptRef = useRef(0);
  useEffect(() => {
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
    };
  }, [coreHost, terminalId, session.id]);
  useEffect(() => {
    if (heldForWaitingRef.current) {
      if (online) {
        heldForWaitingRef.current = false;
        setAttempt(++nextAttemptRef.current);
        return;
      }
      if (!waitingPeer) {
        heldForWaitingRef.current = false;
        coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, false);
        setTerminalState("closed");
        setReason("");
        setLinked(false);
        return;
      }
    }
    if (!online && !waitingPeer) {
      endDisconnectedRef.current();
    }
  }, [online, waitingPeer, coreHost, terminalId, session.id]);
  useEffect(() => {
    reconnectingRef.current = false;
    endDisconnectedRef.current = () => undefined;
    const allowOpen = attempt !== 0 && allowedAttemptRef.current >= attempt;
    if (attempt === allowedAttemptRef.current) allowedAttemptRef.current = 0;
    if (!onlineRef.current && !allowOpen) {
      if (waitingPeerRef.current) {
        heldForWaitingRef.current = true;
        setTerminalState("connecting");
        setReason("");
        setLinked(false);
        return;
      }
      heldForWaitingRef.current = false;
      coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, false);
      setTerminalState("closed");
      setReason("");
      setLinked(false);
      return;
    }
    heldForWaitingRef.current = false;
    let alive = true, opened = false, ended = false;
    const opening = new AbortController();
    const closeDisconnected = () => {
      if (!alive || ended || stateRef.current === "confirm") return;
      ended = true;
      reconnectingRef.current = false;
      const active = conn.current;
      conn.current = null;
      active?.close();
      coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
      setTerminalState("closed");
      setLinked(false);
      coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened);
    };
    endDisconnectedRef.current = closeDisconnected;
    coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.CLOSE);
    setTerminalState("connecting");
    setReason("");
    setConfirmKind(TermConfirmKind.Input);
    setDetails(false);
    setFitted(false);
    setShown(false);
    fittedTo.current = undefined;
    dimsSeen.current = false;
    releasing.current = false;
    autoFitted.current = false;
    pictured.current = false;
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
              const next = { cols: f.kind.value.cols, rows: f.kind.value.rows };
              const was = size.current;
              const target = fittedTo.current;
              if (target === "pending") fittedTo.current = next;
              else if (!dimsSeen.current || (next.cols === was.cols && next.rows === was.rows)) {
                // The first snapshot, or the same size again: nothing changed.
              } else if (releasing.current) releasing.current = false;
              else {
                // Resized elsewhere: whatever this screen fitted no longer holds.
                fittedTo.current = undefined;
                setFitted(false);
                setChanged(true);
              }
              dimsSeen.current = true;
              size.current = next;
              setDims(size.current);
              t.resize(f.kind.value.cols, f.kind.value.rows);
              t.reset();
              const data = f.kind.value.data;
              const written = new Promise<void>((resolve) => t.write(data, resolve));
              scale();
              pictured.current = true;
              if (conn.current) {
                setTerminalState("live");
                coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.LIVE, true);
              }
              return written;
            }
            case "output": {
              if (historyRef.current.phase === TerminalHistoryPhase.OPEN) setNewOutput(true);
              const data = f.kind.value;
              return new Promise<void>((resolve) => t.write(data, resolve));
            }
            case "closed":
              setReason(f.kind.value);
              break;
          }
        },
        (why) => {
          if (!alive || ended) return;
          ended = true;
          reconnectingRef.current = false;
          conn.current = null;
          coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
          setTerminalState("closed");
          setReason((r) => r || why);
          coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened);
        },
        opening.signal,
        (ev) => {
          if (!alive || ended) return;
          if (ev.kind === "unsentDrafts") {
            const next = decodeUnsentDrafts(ev.drafts);
            if (next) {
              setUnsentDraft(next);
              setDraftCopied(false);
            }
          } else if (ev.kind === "confirm") {
            reconnectingRef.current = false;
            setConfirmKind(ev.confirmKind);
            setTerminalState("confirm");
          } else if (ev.kind === "rebuild") {
            ended = true;
            reconnectingRef.current = false;
            conn.current = null;
            const next = ++nextAttemptRef.current;
            allowedAttemptRef.current = next;
            setAttempt(next);
          } else if (ev.kind === "reconnecting") {
            reconnectingRef.current = true;
            if (!onlineRef.current && !waitingPeerRef.current) {
              closeDisconnected();
            } else if (stateRef.current === "live") {
              setTerminalState("connecting");
            }
          } else if (ev.kind === "live") {
            reconnectingRef.current = false;
            if (pictured.current && conn.current && stateRef.current === "connecting") {
              setTerminalState("live");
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
          if (pictured.current && !reconnectingRef.current && stateRef.current === "connecting") {
            setTerminalState("live");
            coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.LIVE, true);
          }
        },
        (e) => {
          if (!alive || ended) return;
          ended = true;
          reconnectingRef.current = false;
          conn.current = null;
          coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.DISCONNECTED);
          setTerminalState("closed");
          setReason(errorText(e));
          coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, opened);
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
    if (state !== "live" || shown) return;
    // Fitted: the computer has answered with the screen of the size asked for.
    if ((fitted && fittedTo.current && fittedTo.current !== "pending") || changed) return setShown(true);
    const timer = setTimeout(() => setShown(true), 900);
    return () => clearTimeout(timer);
  }, [state, fitted, dims, changed, shown]);

  const send = (s: string) => conn.current?.sendInput(enc.encode(s));
  // Any key leaves the reader first, then goes to the session as before.
  const press = (k: TermKey) => {
    if (historyRef.current.phase !== TerminalHistoryPhase.IDLE) leaveReading();
    send(keySequence(k, term.current?.modes.applicationCursorKeysMode === true));
  };
  const openKeyboard = () => {
    if (historyRef.current.phase !== TerminalHistoryPhase.IDLE) leaveReading();
    term.current?.focus();
  };

  const fit = () => {
    if (document.hidden) return;
    const el = box.current;
    if (!el) return;
    // At a readable size, how much fits here.
    const fs = 12;
    const cols = Math.floor(((viewport.current?.width ?? el.clientWidth) - 12) / (fs * charRatio()));
    const rows = Math.floor(((viewport.current?.height ?? el.clientHeight) - 12) / (fs * 1.2));
    if (cols < 20 || rows < 5) return;
    setChanged(false);
    // A window already this size sends no new snapshot to confirm it.
    const same = cols === size.current.cols && rows === size.current.rows;
    if (same && fittedTo.current) return;
    fittedTo.current = same ? { cols, rows } : "pending";
    releasing.current = false;
    conn.current?.sendResize(cols, rows, true);
    setFitted(true);
  };
  const fitNow = useRef(fit);
  fitNow.current = fit;

  const toggleFit = () => {
    released.current = fitted;
    if (!fitted) return fit();
    setChanged(false);
    conn.current?.sendResize(0, 0, false);
    fittedTo.current = undefined;
    releasing.current = true;
    setFitted(false);
  };

  useEffect(() => {
    if (document.hidden || state !== "live" || !linked || autoFitted.current) return;
    autoFitted.current = true;
    if (!released.current) fit();
  }, [state, linked]); // eslint-disable-line react-hooks/exhaustive-deps

  const live = state === "live";
  const reading = history.phase === TerminalHistoryPhase.OPEN;
  const openingHistory = history.phase === TerminalHistoryPhase.OPENING || history.phase === TerminalHistoryPhase.OPENING_FAILED;
  const confirmBody = confirmKind === TermConfirmKind.Restart
    ? i18n.t("terminal.confirm_rebuild_restart_body")
    : i18n.t("terminal.confirm_rebuild_input_body");
  const copyUnsentDraft = () => {
    if (!unsentDraft || typeof navigator === "undefined" || !navigator.clipboard) return;
    void navigator.clipboard.writeText(unsentDraft.text).then(() => setDraftCopied(true)).catch(() => undefined);
  };
  const dismissUnsentDraft = () => {
    setUnsentDraft(null);
    setDraftCopied(false);
  };
  return (
    <div className={"termview" + (compact ? " compact" : "")}>
      {/* The size capsule, dark glass over the terminal in either theme. */}
      <div className="ttool">
        <div className="tchip glass">
          <span>
            {reading ? i18n.t("terminal.readonly") : !live ? (state === "connecting" ? i18n.t("terminal.connecting") : i18n.t("terminal.disconnected")) : fitted ? i18n.t("terminal.fitted_size", { cols: dims!.cols, rows: dims!.rows }) : changed ? i18n.t("terminal.remote_dimensions", { cols: dims!.cols, rows: dims!.rows }) : i18n.t("terminal.computer_dimensions", { cols: dims!.cols, rows: dims!.rows })}
          </span>
          {live && !reading && <button onClick={toggleFit}>{fitted ? i18n.t("terminal.restore") : <><Maximize2 /> {wide ? i18n.t("terminal.fit_short") : i18n.t("terminal.fit")}</>}</button>}
        </div>
      </div>
      {unsentDraft && (
        <div className="tdraft glass" role="status">
          <span>{i18n.t("terminal.unsent_input_notice", { count: unsentDraft.bytes })}</span>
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
        <div className={"tpan" + (shown || state === "closed" || state === "confirm" ? "" : " unfit")} ref={pan}>
          <div ref={host} className={state === "closed" || state === "confirm" ? "stale" : ""} />
        </div>
        {openingHistory && <div className="thint">{renderText(history.statusText)}{history.canRetry && <button disabled={!live} onClick={retryHistory}>{i18n.t("common.retry")}</button>}</div>}
        {reading && reader && <TerminalReader history={history} load={loadEarlierHistory} retry={retryHistory} online={live} font={reader.font} height={reader.height} offset={Math.max(reader.offset, reader.height * 3)} left={reader.left} grid={reader.grid} onLeave={leaveReading} />}
        {reading && <BackToLive fresh={newOutput} onLeave={leaveReading} />}
        {changed && state === "live" && !reading && (
          <div className="tstate glass">
            <b>{i18n.t("terminal.size_changed")}</b>
            <p>{i18n.t("terminal.size_note")}</p>
            <div className="btns">
              <button className="btn" onClick={() => setChanged(false)}>
                {i18n.t("common.got_it")}</button>
            </div>
          </div>
        )}
        {state === "confirm" && (
          <div className="tstate glass">
            <b>{i18n.t("terminal.confirm_rebuild_title")}</b>
            <p>{confirmBody}</p>
            <div className="btns">
              <button className="btn" onClick={() => {
                dismissUnsentDraft();
                conn.current?.close();
                conn.current = null;
                setTerminalState("closed");
                setReason("");
                coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.CLOSED, true);
              }}>
                {i18n.t("terminal.confirm_close_action")}</button>
              <button className="btn pri" onClick={() => {
                dismissUnsentDraft();
                conn.current?.confirmRebuild?.();
              }}>
                {i18n.t("terminal.confirm_rebuild_action")}</button>
            </div>
          </div>
        )}
        {state === "closed" && (
          <div className="tstate glass">
            <b>{i18n.t("terminal.closed")}</b>
            <p>{running ? i18n.t("terminal.closed_running_note") : i18n.t("terminal.closed_ended_note")}</p>
            <div className="btns">
              <button className="btn pri" onClick={() => {
                dismissUnsentDraft();
                coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.MANUAL_RECONNECT, false);
              }}>
                {i18n.t("terminal.reconnect")}</button>
            </div>
            {reason &&
              (details ? (
                <span className="det mono">{reason}</span>
              ) : (
                <button className="det" onClick={() => setDetails(true)}>
                  {i18n.t("terminal.view_details")}</button>
              ))}
          </div>
        )}
      </div>
      {/* A wide window with a mouse has a keyboard: the bar is for touch. */}
      {!compact && !(wide && fine) && (
        <div className={"keys glass" + (live ? "" : " off")}>
          <div className="keyrow">
            {keys().map((k) => (
              <button key={k.name} onClick={() => press(k)} disabled={!live} aria-label={k.name}>
                {k.label}
              </button>
            ))}
          </div>
          <div className="keyrow">
            {keys2.map((k) => (
              <button key={k.name} onClick={() => press(k)} disabled={!live} aria-label={k.name}>
                {k.label}
              </button>
            ))}
            <button className="kb" onClick={openKeyboard} disabled={!live} aria-label={i18n.t("terminal.keyboard")}>
              <Keyboard /> {i18n.t("terminal.keyboard")}</button>
          </div>
        </div>
      )}
    </div>
  );
}
