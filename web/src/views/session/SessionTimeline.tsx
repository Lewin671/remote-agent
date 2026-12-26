import { equals, type DescMessage, type MessageShape } from "@bufbuild/protobuf";
import * as i18n from "../../i18n";
import { compatWebBase, isArchivedWeb, openCompatWeb, openLatestWeb } from "../../compat-web";
import { renderText } from "../../core/text";
import {
  SessionPendingTrayViewSchema,
  SessionTimelineRevealState,
  SessionTimelineViewSchema,
  type SessionTimelineItem,
  type SessionViewModel,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { TextSchema } from "../../gen/remoteagent/core/v1/text_pb";
import { ArrowDown } from "../../icons";
import { canAnimate, useExit, useVacated } from "../../motion";
import { type Remote } from "../../remote";
import { Banner } from "../../ui";
import { HistoryOpening } from "../HistoryOpening";
import { HistoryRows } from "../HistoryRows";
import { RowState } from "../RowState";
import { FAR_FROM_END, followsEnd, type Scrolled } from "../scroll-follow";
import {
  countUnseenRows,
  flattenTimelineItems,
  itemEndSeq,
  recordRowSeen,
  timelineContentVersion,
  TimelineRow,
  type TimelineRowEntry,
} from "./SessionTimelineRow";
import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";

export const EMPTY_ITEMS: SessionTimelineItem[] = [];
const LOCAL_SCROLL = new WeakMap<object, Map<string, { top: number; stick: boolean }>>();

interface RetainedReasonItem {
  id: string;
  reason: string;
}

interface ChatBodyProps {
  vm: SessionViewModel;
  remote?: Remote;
  sent: number;
  retainedReasons?: RetainedReasonItem[];
  pendingFooter?: ReactNode;
  pendingVersion?: string;
  onRestoreText?: (requestId: string) => void;
  onTerminal?: () => void;
  onLoadEarlier: (auto?: boolean, windowFirstSeq?: bigint) => void;
  onRetrySession?: () => void;
  onExpandGroup: (groupId: string) => void;
  onScheduleRevealed?: () => void;
}

type AnyProtoMessage = MessageShape<DescMessage>;

function sameOptionalProto(
  schema: DescMessage,
  a: unknown,
  b: unknown,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return equals(schema, a as AnyProtoMessage, b as AnyProtoMessage);
}

function retainedReasonsEqual(
  a?: RetainedReasonItem[],
  b?: RetainedReasonItem[],
): boolean {
  if (a === b) return true;
  const la = a?.length ?? 0;
  const lb = b?.length ?? 0;
  if (la !== lb) return false;
  for (let i = 0; i < la; i++) {
    if (a![i]!.id !== b![i]!.id || a![i]!.reason !== b![i]!.reason) return false;
  }
  return true;
}

function areChatBodyPropsEqual(prev: ChatBodyProps, next: ChatBodyProps): boolean {
  if (
    prev.remote !== next.remote ||
    prev.sent !== next.sent ||
    prev.pendingVersion !== next.pendingVersion ||
    prev.onRestoreText !== next.onRestoreText ||
    prev.onTerminal !== next.onTerminal ||
    prev.onLoadEarlier !== next.onLoadEarlier ||
    prev.onRetrySession !== next.onRetrySession ||
    prev.onExpandGroup !== next.onExpandGroup ||
    prev.onScheduleRevealed !== next.onScheduleRevealed ||
    !retainedReasonsEqual(prev.retainedReasons, next.retainedReasons)
  ) {
    return false;
  }
  if (prev.vm === next.vm) {
    return prev.pendingFooter === next.pendingFooter;
  }
  if (prev.vm.sessionId !== next.vm.sessionId) return false;
  if (
    prev.vm.header?.status !== next.vm.header?.status ||
    prev.vm.header?.protocolMismatch !== next.vm.header?.protocolMismatch ||
    !sameOptionalProto(TextSchema, prev.vm.header?.protocolMismatchText, next.vm.header?.protocolMismatchText)
  ) {
    return false;
  }
  if (!sameOptionalProto(SessionPendingTrayViewSchema, prev.vm.composer?.pendingTray, next.vm.composer?.pendingTray)) {
    return false;
  }
  if (Boolean(prev.pendingFooter) !== Boolean(next.pendingFooter)) return false;
  if (
    prev.pendingFooter !== next.pendingFooter &&
    !prev.vm.composer?.pendingTray &&
    !next.vm.composer?.pendingTray
  ) {
    return false;
  }
  return sameOptionalProto(SessionTimelineViewSchema, prev.vm.timeline, next.vm.timeline);
}

export const ChatBody = memo(function ChatBody({
  vm,
  remote,
  sent,
  retainedReasons = [],
  pendingFooter,
  pendingVersion = "",
  onRestoreText,
  onTerminal,
  onLoadEarlier,
  onRetrySession,
  onExpandGroup,
  onScheduleRevealed,
}: ChatBodyProps) {
  const sid = vm.sessionId;
  const header = vm.header;
  const timeline = vm.timeline;
  const locale = i18n.useLocale();

  const scroller = useRef<HTMLDivElement>(null);
  const getScrollStore = () => {
    if (remote?.scroll) return remote.scroll;
    const key = remote ?? LOCAL_SCROLL;
    let m = LOCAL_SCROLL.get(key);
    if (!m) {
      m = new Map();
      LOCAL_SCROLL.set(key, m);
    }
    return m;
  };
  const saved = useMemo(() => getScrollStore().get(sid), [sid]); // eslint-disable-line react-hooks/exhaustive-deps
  const needFullCache = !!(saved && !saved.stick);
  const stick = useRef(saved ? saved.stick : true);
  const lastScroll = useRef<Scrolled>(undefined);
  const userScrollAt = useRef(0);
  const [away, setAway] = useState(false);
  const awayRef = useRef(false);
  const [unseen, setUnseen] = useState(0);
  const unseenRef = useRef(0);
  const updateAway = useCallback((next: boolean) => {
    if (awayRef.current === next) return;
    awayRef.current = next;
    setAway(next);
  }, []);
  const updateUnseen = useCallback((next: number) => {
    if (unseenRef.current === next) return;
    unseenRef.current = next;
    setUnseen(next);
  }, []);
  const rowStates = useRef(new Map<string, boolean>());
  const loadedTopAt = useRef(-1);

  const rawItems = timeline?.items ?? EMPTY_ITEMS;
  const rows = useMemo(() => flattenTimelineItems(rawItems), [rawItems]);
  const count = rows.length;
  const tailSeq = timeline?.windowLastSeq
    ? timeline.windowLastSeq
    : count > 0
      ? itemEndSeq(rows[count - 1].item)
      : 0n;
  const focusKey = timeline?.anchorItemId || undefined;

  const protocolNotice = header?.protocolMismatch ? renderText(header.protocolMismatchText) : "";
  const protocolKey = header?.protocolMismatch ? header.protocolMismatchText?.key : undefined;
  const protocolCompat = protocolKey === "session.update_computer" && !!compatWebBase();
  const protocolLatest = protocolKey === "common.android_this_app_version_is_old_update_and_retry" && isArchivedWeb();
  const protocolAction = protocolCompat
    ? i18n.t("common.web_open_compat")
    : protocolLatest
      ? i18n.t("common.web_open_latest")
      : undefined;
  const onProtocolAction = protocolCompat ? () => openCompatWeb() : protocolLatest ? openLatestWeb : undefined;
  const historyNotice = renderText(timeline?.historyNotice);
  const topBanner = timeline?.topBanner;
  const bottomBanner = timeline?.bottomBanner;

  const readyRef = useRef({ sid, ready: false });
  const seenWaterSeq = useRef<bigint | undefined>(undefined);
  const seenKeys = useRef<Set<string>>(new Set());
  if (readyRef.current.sid !== sid) {
    readyRef.current = { sid, ready: false };
    seenWaterSeq.current = undefined;
    seenKeys.current.clear();
  }
  const reveal = timeline?.revealState ?? SessionTimelineRevealState.UNSPECIFIED;
  if (reveal === SessionTimelineRevealState.RESET) readyRef.current.ready = false;
  else if (reveal === SessionTimelineRevealState.FULL || (reveal === SessionTimelineRevealState.TAIL && !needFullCache)) {
    readyRef.current.ready = true;
  }
  const ready = readyRef.current.ready;

  const markTailSeen = useCallback(() => {
    if (seenWaterSeq.current === tailSeq && unseenRef.current === 0) return;
    seenWaterSeq.current = tailSeq;
    seenKeys.current.clear();
    for (const r of rows) recordRowSeen(seenKeys.current, r);
  }, [tailSeq, rows]);

  useEffect(() => {
    if (focusKey && onScheduleRevealed) onScheduleRevealed();
  }, [focusKey, onScheduleRevealed]);

  // A message that takes the place of its waiting bubble is not new to the reader, nor is one just typed in the terminal.
  const vacated = useVacated((vm.composer?.pendingTray?.orderedItems ?? []).map((it) => it.requestId));
  const arrives = ({ item: { kind } }: TimelineRowEntry) => kind.case !== "userMessage" || (!kind.value.typedLocally && !vacated());
  const knownRowKeys = useRef<Set<string> | undefined>(undefined);
  const newRowKeys = useRef(new Set<string>());
  if (ready) {
    if (knownRowKeys.current === undefined) {
      knownRowKeys.current = new Set(rows.map((r) => r.key));
    } else {
      newRowKeys.current.clear();
      const added: TimelineRowEntry[] = [];
      for (const r of rows) {
        if (!knownRowKeys.current.has(r.key)) added.push(r);
        knownRowKeys.current.add(r.key);
      }
      if (added.length <= 2) {
        for (const r of added) if (arrives(r)) newRowKeys.current.add(r.key);
      }
    }
  }
  const freshRow = (k: string) => !!canAnimate() && newRowKeys.current.has(k);
  // Receipts in a row sit 4 apart (design-system §7): the wrapper of one
  // followed by another says so, since each row has its own wrapper.
  const receiptRun = useMemo(
    () => new Set(rows.filter((r, i) => r.item.kind.case === "notifyReceipt" && rows[i + 1]?.item.kind.case === "notifyReceipt").map((r) => r.key)),
    [rows],
  );
  const rowClass = useCallback(
    (it: TimelineRowEntry) => {
      const run = receiptRun.has(it.key) ? "nt-run" : "";
      if (!freshRow(it.key)) return run || undefined;
      const k = it.item.kind.case;
      if (k === "userMessage") return "mo-rise";
      if (k === "toolCall" || k === "toolGroup") return run ? "mo-fade " + run : "mo-fade";
      return run || undefined;
    },
    [receiptRun],
  );
  const getFollow = useCallback(() => {
    return stick.current;
  }, []);

  const pressedAt = useRef(0);
  const stateSyncRef = useRef<{ id: number; pendingLast?: Scrolled; pendingAway?: boolean }>({ id: 0 });
  const cancelStateSync = useCallback(() => {
    const state = stateSyncRef.current;
    if (state.id) {
      cancelAnimationFrame(state.id);
      state.id = 0;
    }
    state.pendingLast = undefined;
    state.pendingAway = undefined;
  }, []);
  const scheduleStateSync = useCallback(
    (el: HTMLDivElement, snapshot?: Scrolled, nextAway?: boolean) => {
      const state = stateSyncRef.current;
      if (snapshot) state.pendingLast = snapshot;
      if (nextAway !== undefined) state.pendingAway = nextAway;
      if (state.id) return;
      state.id = requestAnimationFrame(() => {
        const pendingLast = state.pendingLast;
        const pendingAway = state.pendingAway;
        state.id = 0;
        state.pendingLast = undefined;
        state.pendingAway = undefined;
        if (!el.isConnected || el.classList.contains("mo-hold")) return;
        if (pendingLast) {
          lastScroll.current = pendingLast;
          updateAway(pendingAway ?? (!stick.current && pendingLast.height - pendingLast.top - pendingLast.client >= FAR_FROM_END));
          return;
        }
        const top = el.scrollTop;
        const height = el.scrollHeight;
        const client = el.clientHeight;
        lastScroll.current = { top, height, client };
        updateAway(!stick.current && height - top - client >= FAR_FROM_END);
      });
    },
    [updateAway],
  );

  useEffect(() => {
    const el = scroller.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let h = -1;
    const ro = new ResizeObserver((entries) => {
      if (el.classList.contains("mo-hold")) return;
      let shrank = false;
      for (const e of entries) {
        if (e.target !== el) continue;
        const now = e.contentRect.height;
        if (h >= 0 && now < h) shrank = true;
        h = now;
      }
      if (stick.current && (shrank || Date.now() - pressedAt.current > 800)) {
        const height = el.scrollHeight;
        const client = el.clientHeight;
        if (height - el.scrollTop - client > 0) {
          el.scrollTop = height;
        }
        scheduleStateSync(el, { top: el.scrollTop, height, client }, false);
      } else {
        scheduleStateSync(el);
      }
    });
    ro.observe(el);
    const watched = new Set<Element>();
    const sync = () => {
      for (const c of el.children) if (!watched.has(c)) (watched.add(c), ro.observe(c));
      for (const c of watched) if (c.parentElement !== el) (watched.delete(c), ro.unobserve?.(c));
    };
    const mo = new MutationObserver(sync);
    mo.observe(el, { childList: true });
    sync();
    return () => {
      cancelStateSync();
      mo.disconnect();
      ro.disconnect();
    };
  }, [cancelStateSync, scheduleStateSync]);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (ready && rows.length <= 100 && el && saved && !saved.stick) {
      el.scrollTop = saved.top;
    }
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!sent || !el) return;
    updateAway(false);
    stick.current = true;
    el.scrollTop = el.scrollHeight;
    if (!focusKey) {
      markTailSeen();
      updateUnseen(0);
    }
  }, [sent]); // eslint-disable-line react-hooks/exhaustive-deps

  const showTopEarlier = !!(timeline?.loadingEarlier || topBanner || timeline?.canLoadEarlier);
  // Hashing every row is costly while output streams, so the fingerprint is
  // computed only when HistoryRows saves or compares a scroll snapshot.
  const contentVersion = useMemo(() => () => {
    const chromeTag = [
      locale,
      showTopEarlier ? 1 : 0,
      timeline?.loadingEarlier ? 1 : 0,
      topBanner ? 1 : 0,
      bottomBanner ? 1 : 0,
      historyNotice ? 1 : 0,
      protocolNotice ? 1 : 0,
      header?.status ?? 0,
      retainedReasons.length,
      pendingVersion,
    ].join("|");
    return timelineContentVersion(rows, chromeTag);
  }, [
    rows,
    locale,
    showTopEarlier,
    timeline?.loadingEarlier,
    topBanner,
    bottomBanner,
    historyNotice,
    protocolNotice,
    header?.status,
    retainedReasons.length,
    pendingVersion,
  ]);
  const canAutoLoad = !!timeline?.canAutoLoadEarlier;
  useEffect(() => {
    const el = scroller.current;
    if (!el || el.classList.contains("mo-hold") || stick.current) return;
    if (el.scrollTop <= 40 && canAutoLoad && loadedTopAt.current !== count) {
      loadedTopAt.current = count;
      onLoadEarlier(true, timeline?.windowFirstSeq ?? 0n);
    }
  }, [canAutoLoad, count, timeline?.windowFirstSeq, onLoadEarlier]);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (focusKey) return;
    if (seenWaterSeq.current === undefined) {
      if (ready) markTailSeen();
      return;
    }
    if (stick.current) {
      if (rows.length <= 100) el.scrollTop = el.scrollHeight;
      markTailSeen();
      updateUnseen(0);
      return;
    }
    updateUnseen(countUnseenRows(rows, seenWaterSeq.current, seenKeys.current));
  }, [count, tailSeq, ready, focusKey, rawItems, pendingVersion]); // eslint-disable-line react-hooks/exhaustive-deps

  const listHeader = useMemo(
    () => (
      <>
        {showTopEarlier && (
          <div className="load-earlier">
            {timeline?.loadingEarlier && <div className="muted small">{renderText(timeline.loadingEarlierLabel)}</div>}
            {!timeline?.loadingEarlier && topBanner && (
              <Banner kind="err" action={topBanner.canRetry && onRetrySession ? renderText(topBanner.retryLabel) : undefined} onAction={onRetrySession}>
                {renderText(topBanner.text)}
              </Banner>
            )}
            {!timeline?.loadingEarlier && !topBanner && timeline?.canLoadEarlier && (
              <button className="more-row" onClick={() => onLoadEarlier(false)}>
                {renderText(timeline.loadEarlierLabel)}
              </button>
            )}
          </div>
        )}
        {historyNotice && <div className="sysline">{historyNotice}</div>}
        {protocolNotice && <Banner kind="warn" action={protocolAction} onAction={onProtocolAction}>{protocolNotice}</Banner>}
      </>
    ),
    [showTopEarlier, timeline?.loadingEarlier, timeline?.loadingEarlierLabel, timeline?.canLoadEarlier, timeline?.loadEarlierLabel, topBanner, onRetrySession, onLoadEarlier, historyNotice, protocolNotice, protocolAction, onProtocolAction],
  );

  const listFooter = useMemo(
    () => (
      <>
        {bottomBanner && (
          <Banner kind="err" action={bottomBanner.canRetry && onRetrySession ? renderText(bottomBanner.retryLabel) : undefined} onAction={onRetrySession}>
            {renderText(bottomBanner.text)}
          </Banner>
        )}
        {retainedReasons.map(({ id, reason }) => (
          <div className="record" key={"reason:" + id}>
            <span className="muted">{i18n.t("session.approval_resolved")}</span>
            <pre>{reason}</pre>
            <button
              className="link"
              onClick={() => void navigator.clipboard.writeText(reason).catch(() => undefined)}
            >
              {i18n.t("common.copy")}
            </button>
          </div>
        ))}
        {pendingFooter}
      </>
    ),
    [bottomBanner, onRetrySession, retainedReasons, pendingFooter, locale],
  );

  const renderEntry = useCallback(
    (entry: TimelineRowEntry) => {
      return (
        <RowState id={entry.key} states={rowStates.current}>
          <TimelineRow
            item={entry.item}
            sessionId={sid}
            remote={remote}
            locale={locale}
            onTerminal={onTerminal}
            onRestoreText={onRestoreText}
            onExpandGroup={onExpandGroup}
          />
        </RowState>
      );
    },
    [sid, remote, locale, onTerminal, onRestoreText, onExpandGroup],
  );

  return (
    <div className="chat-stage">
      <div className="chatwrap">
        <div
          className="body chat"
          ref={scroller}
        onPointerDownCapture={() => {
          pressedAt.current = Date.now();
        }}
        onKeyDownCapture={() => {
          pressedAt.current = Date.now();
        }}
        onWheel={() => {
          userScrollAt.current = Date.now();
        }}
        onTouchMove={() => {
          userScrollAt.current = Date.now();
        }}
        onKeyDown={() => {
          userScrollAt.current = Date.now();
        }}
        onPointerDown={(e) => {
          if (e.target === e.currentTarget) userScrollAt.current = Date.now();
        }}
        onPointerMove={(e) => {
          if (e.buttons) userScrollAt.current = Date.now();
        }}
        onScroll={(e) => {
          const el = e.currentTarget;
          if (el.classList.contains("mo-hold")) return;
          if (stateSyncRef.current.pendingLast) {
            lastScroll.current = stateSyncRef.current.pendingLast;
          }
          cancelStateSync();
          let top = el.scrollTop;
          const height = el.scrollHeight;
          const client = el.clientHeight;
          const gap = height - top - client;
          const now = { top, height, client };
          const nowMs = Date.now();
          stick.current = followsEnd(stick.current, lastScroll.current, now, userScrollAt.current, nowMs);
          if (stick.current && gap > 0 && gap < 40 && nowMs - userScrollAt.current >= 1000) {
            el.scrollTop = height;
            top = el.scrollTop;
          }
          lastScroll.current = { top, height, client };
          updateAway(!stick.current && height - top - client >= FAR_FROM_END);
          getScrollStore().set(sid, { top, stick: stick.current });
          if (stick.current && !focusKey) {
            markTailSeen();
            updateUnseen(0);
          }
          if (top <= 40 && canAutoLoad && loadedTopAt.current !== rows.length) {
            loadedTopAt.current = rows.length;
            onLoadEarlier(true, timeline?.windowFirstSeq ?? 0n);
          }
        }}
      >
        {remote ? (
          <HistoryRows
            items={rows}
            contentVersion={contentVersion}
            focusKey={focusKey}
            scroller={scroller}
            remote={remote}
            sid={sid}
            follow={getFollow}
            rowClass={rowClass}
            long={showTopEarlier || rows.length > 100}
            loaded={ready}
            ready={ready}
            header={listHeader}
            footer={listFooter}
            render={renderEntry}
          />
        ) : (
          <>
            {listHeader}
            {rows.map((entry, index) => (
              <div key={entry.key} className={"history-row" + (rowClass(entry) ? " " + rowClass(entry) : "")} data-history-index={index + 1}>
                {renderEntry(entry)}
              </div>
            ))}
            {listFooter}
          </>
        )}
      </div>
      {remote && (
        <HistoryOpening
          stage={timeline?.openingStage}
          slowText={timeline?.openingSlowText}
          onRetry={onRetrySession}
        />
      )}
      </div>
      {(away || unseen > 0) && (
        <NewMessages
          n={unseen}
          onClick={() => {
            const el = scroller.current;
            userScrollAt.current = 0;
            updateAway(false);
            if (el) el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
            stick.current = true;
            markTailSeen();
            updateUnseen(0);
          }}
        />
      )}
    </div>
  );
}, areChatBodyPropsEqual);

function NewMessages({ n, onClick }: { n: number; onClick: () => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  useExit(ref);
  return (
    <button ref={ref} className="newmsg glass" aria-label={n > 0 ? undefined : i18n.t("session.latest")} onClick={onClick}>
      <ArrowDown />
      {n > 0 && i18n.t("session.new_messages", { count: n })}
    </button>
  );
}
