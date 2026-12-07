import * as i18n from "../i18n";
import { memo, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import {
  TerminalHistoryPhase,
  TerminalRunWidth,
  TerminalSgrColorKind,
  type TerminalHistoryParsedPage,
  type TerminalHistoryRun,
  type TerminalHistoryUpdatedEffect,
} from "../core/host";
import { renderText } from "../core/text";
import type { Text as CoreText } from "../gen/remoteagent/core/v1/text_pb";
import { DEFAULT_BG, DEFAULT_FG, ansiColor } from "../ansi";
import { ArrowDown } from "../icons";
import { wheelAxis } from "../wheel";

/** The monospace stack the live xterm is opened with; the reader uses it
 * too, so the two show the same picture. */
export const TERM_FONT = 'ui-monospace, Menlo, "SF Mono", monospace';

export const enum TermUiPhase { CONNECTING = 0, LIVE = 1, CONFIRM = 2, CLOSED = 3 }
export const TERM_UI_OP = { ATTACH: 1, CONNECTING: 2, RECOVERING: 18, CONFIRM_INPUT: 3, CONFIRM_RESTART: 19, PAUSED: 4, SNAPSHOT_DIMS: 5, FIT: 6, DRAFTS: 7, TOGGLE_DETAILS: 8 } as const;
export function packTermUiDims(op: number, cols: number, rows: number): number {
  return (((cols & 0xfff) << 16) | ((rows & 0xfff) << 4) | (op & 0xf)) >>> 0;
}

export interface TerminalUiState {
  hasUi: boolean; phase: TermUiPhase; online: boolean; waiting: boolean;
  fitted: boolean; fitConfirmed: boolean; resizedElsewhere: boolean;
  cardActionEnabled: boolean; detailsOpen: boolean;
  toolbarText?: CoreText; fitButtonLabel?: CoreText; cardTitle?: CoreText; cardBody?: CoreText;
  detailsText?: CoreText; detailsToggleLabel?: CoreText; unsentDraftNotice?: CoreText;
  unsentDraftText: string;
}

export const EMPTY_TERMINAL_UI: TerminalUiState = {
  hasUi: false, phase: TermUiPhase.CONNECTING, online: false, waiting: false,
  fitted: false, fitConfirmed: false, resizedElsewhere: false, cardActionEnabled: false, detailsOpen: false,
  unsentDraftText: "",
};

export interface TerminalHistoryViewState {
  phase: TerminalHistoryPhase; statusText?: CoreText; canRetry: boolean; canLoadEarlier: boolean;
  pending: boolean; maxCells: number; pages: TerminalHistoryParsedPage[]; ui: TerminalUiState;
}

export const EMPTY_TERMINAL_HISTORY: TerminalHistoryViewState = {
  phase: TerminalHistoryPhase.IDLE, canRetry: false, canLoadEarlier: false, pending: false, maxCells: 0, pages: [], ui: EMPTY_TERMINAL_UI,
};

export function applyTerminalHistoryUpdate(
  prev: TerminalHistoryViewState,
  upd: TerminalHistoryUpdatedEffect,
): TerminalHistoryViewState {
  let pages = upd.resetPages ? [] : prev.pages;
  if (upd.addedPage) pages = [upd.addedPage, ...pages];
  const f = upd.uiFlags, t = upd.uiTexts;
  const ui: TerminalUiState = (f & 4) === 0 ? prev.ui : {
    hasUi: true, phase: (f & 3) as TermUiPhase, online: (f & 8) !== 0, waiting: (f & 16) !== 0,
    fitted: (f & 32) !== 0, fitConfirmed: (f & 64) !== 0, resizedElsewhere: (f & 128) !== 0,
    cardActionEnabled: (f & 256) !== 0, detailsOpen: (f & 512) !== 0,
    toolbarText: t[0], fitButtonLabel: t[1], cardTitle: t[2], cardBody: t[3],
    detailsText: t[4], detailsToggleLabel: t[5], unsentDraftNotice: t[6], unsentDraftText: t[7]?.literal ?? "",
  };
  return { phase: upd.phase, statusText: upd.statusText, canRetry: upd.canRetry, canLoadEarlier: upd.canLoadEarlier, pending: upd.pending, maxCells: upd.maxCells, pages, ui };
}

function cssColor(kind: TerminalSgrColorKind, value: number, bold = false): string | undefined {
  if (kind === TerminalSgrColorKind.PALETTE) return ansiColor(value, bold);
  if (kind === TerminalSgrColorKind.RGB) return "#" + (value & 0xffffff).toString(16).padStart(6, "0");
  return undefined;
}

/** One run of a history line, in the live terminal's colours and attributes. */
function RunSpan({ run }: { run: TerminalHistoryRun }) {
  const style: CSSProperties = {};
  let fg = cssColor(run.fgKind, run.fgValue, run.bold);
  let bg = cssColor(run.bgKind, run.bgValue);
  if (run.inverse) [fg, bg] = [bg ?? DEFAULT_BG, fg ?? DEFAULT_FG];
  if (fg) style.color = fg;
  if (bg) style.background = bg;
  if (run.bold) style.fontWeight = 700;
  if (run.italic) style.fontStyle = "italic";
  if (run.underline) style.textDecoration = "underline";
  if (run.dim) style.opacity = 0.55;
  if (run.width === TerminalRunWidth.WIDE) {
    // Each wide character sits centred in its two cells, as xterm draws it.
    return (
      <span style={style}>
        {[...run.text].map((c, j) => <span key={j} className="wide">{c}</span>)}
      </span>
    );
  }
  if (run.width === TerminalRunWidth.CLUSTER_WIDE) {
    // Multi-codepoint wide cluster (VS16/ZWJ emoji, flag, keycap) stays indivisible in two cells.
    return (
      <span style={style}>
        <span className="wide">{run.text}</span>
      </span>
    );
  }
  return <span style={style}>{run.text}</span>;
}

/** Immutable pages keep Core's pre-parsed runs even when a line leaves the viewport. */
const Line = memo(function Line({ runs, height }: { runs: readonly TerminalHistoryRun[]; height: number }) {
  return (
    <div className="thline" style={{ height, lineHeight: `${height}px` }}>
      {runs.map((run, i) => <RunSpan key={i} run={run} />)}
    </div>
  );
});

function status(history: TerminalHistoryViewState, online: boolean, onRetry: () => void) {
  const label = renderText(history.statusText);
  if (!label) return null;
  if (history.canRetry) {
    return <>{label}<button disabled={!online} onClick={onRetry}>{i18n.t("common.retry")}</button></>;
  }
  return <>{label}</>;
}

/** The read-only reader over the live terminal: a fresh capture, scrolled
 * natively, coloured like the live screen and never focused (so a tap does
 * not open the keyboard). */
export function TerminalReader({ history, load, retry, online, font, height, offset, left, grid, onLeave }: {
  history: TerminalHistoryViewState;
  load: () => void;
  retry?: () => void;
  online: boolean;
  font: number;
  height: number;
  offset: number;
  /** The live screen's sideways position, where a wide reader opens. */
  left: number;
  /** The live screen's width: the reader is at least this wide, so its sideways position holds even over short lines. */
  grid: number;
  onLeave: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const stat = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState({ top: 0, height: 0, status: height });
  const lines = useMemo(() => {
    const out: { key: string; runs: readonly TerminalHistoryRun[] }[] = [];
    for (const page of history.pages) {
      for (let i = 0; i < page.lines.length; i++) {
        out.push({ key: page.id + ":" + i, runs: page.lines[i].runs });
      }
    }
    return out;
  }, [history.pages]);
  const first = Math.max(0, Math.floor((viewport.top - viewport.status - 6) / height) - 8);
  const end = Math.min(lines.length, first + Math.ceil(viewport.height / height) + 18);
  const measure = () => {
    const el = box.current;
    if (!el) return;
    const next = { top: el.scrollTop, height: el.clientHeight, status: stat.current?.offsetHeight ?? height };
    setViewport(old => old.top === next.top && old.height === next.height && old.status === next.status ? old : next);
  };
  useLayoutEffect(() => {
    const observer = new ResizeObserver(measure);
    observer.observe(box.current!);
    observer.observe(stat.current!);
    return () => observer.disconnect();
  }, []);
  const seen = useRef({ pages: 0, height: 0 });
  const wheel = useRef(wheelAxis()).current;
  const touch = useRef<{ x: number; y: number; axis: "" | "x" | "y" }>({ x: 0, y: 0, axis: "" });
  const readEarlier = () => {
    const el = box.current!;
    if (el.scrollTop < 80 && online && history.canLoadEarlier) load();
  };
  useLayoutEffect(() => {
    const el = box.current!;
    if (seen.current.pages === 0 && history.pages.length) {
      // Opens at the newest line, then up by the gesture, so it looks like
      // the live screen kept moving and there is room to scroll down.
      el.scrollTop = Math.max(0, el.scrollHeight - el.clientHeight - offset);
      el.scrollLeft = left;
    } else if (seen.current.height && el.scrollHeight !== seen.current.height) {
      // Prepended pages and a taller status line keep the visible text still.
      el.scrollTop += el.scrollHeight - seen.current.height;
    }
    seen.current = { pages: history.pages.length, height: el.scrollHeight };
    measure();
    readEarlier();
  });
  const atBottom = () => {
    const el = box.current!;
    return el.scrollHeight - el.clientHeight - el.scrollTop <= 1;
  };
  return (
    <div
      className="terminal-history"
      ref={box}
      role="region"
      aria-label={i18n.t("terminal.history")}
      style={{ fontFamily: TERM_FONT, fontSize: font, lineHeight: `${height}px`, color: DEFAULT_FG }}
      onScroll={() => { measure(); readEarlier(); }}
      onWheel={(e) => wheel(e) === "y" && e.deltaY > 0 && atBottom() && onLeave()}
      onTouchStart={(e) => (touch.current = { x: e.touches[0].clientX, y: e.touches[0].clientY, axis: "" })}
      onTouchMove={(e) => {
        // The first clear direction holds for the whole gesture: a sideways
        // one only pans, and only an upward one at the bottom leaves.
        const t = touch.current;
        const dx = e.touches[0].clientX - t.x, dy = e.touches[0].clientY - t.y;
        if (!t.axis && Math.max(Math.abs(dx), Math.abs(dy)) > 12) t.axis = Math.abs(dx) > Math.abs(dy) ? "x" : "y";
        if (t.axis === "y" && dy < -12 && atBottom()) onLeave();
      }}
    >
      <div style={{ minWidth: grid }}>
        <div ref={stat} className="thstat" style={{ minHeight: height }}>{status(history, online, retry ?? load)}</div>
        <div className="thlines" style={{ position: "relative", height: lines.length * height, width: `${history.maxCells}ch`, minWidth: "100%" }}>
          <div style={{ position: "absolute", top: first * height, width: "100%" }}>
            {lines.slice(first, end).map(line => <Line key={line.key} runs={line.runs} height={height} />)}
          </div>
        </div>
      </div>
    </div>
  );
}

/** The floating pill that leaves the reader. */
export function BackToLive({ fresh, onLeave }: { fresh: boolean; onLeave: () => void }) {
  return (
    <button className="tpill" onClick={onLeave} aria-label={fresh ? i18n.t("terminal.fresh_live") : i18n.t("terminal.live")}>
      {fresh ? <><i />{i18n.t("terminal.fresh")}<ArrowDown /></> : <><ArrowDown />{i18n.t("terminal.live")}</>}
    </button>
  );
}
