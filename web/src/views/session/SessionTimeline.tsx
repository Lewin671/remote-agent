import * as i18n from "../../i18n";
import { t } from "../../i18n";
import type { AttachmentExecutor } from "../../attachment-executor";
import { renderText } from "../../core/text";
import type { OutboxAttachmentSummary } from "../../gen/remoteagent/core/v1/attachments_pb";
import { ConnState, SessionDisplayStatus } from "../../gen/remoteagent/core/v1/home_view_pb";
import {
  SessionDockKind,
  type SessionTimelineItem,
  type SessionViewModel,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { ArrowDown } from "../../icons";
import { canAnimate, useExit } from "../../motion";
import { type Remote } from "../../remote";
import { Banner } from "../../ui";
import { HistoryOpening } from "../HistoryOpening";
import { HistoryRows } from "../HistoryRows";
import { RowState } from "../RowState";
import { followsEnd, NEAR_END, type Scrolled } from "../scroll-follow";
import {
  countUnseenRows,
  flattenTimelineItems,
  itemEndSeq,
  recordRowSeen,
  TimelineRow,
  type TimelineRowEntry,
} from "./SessionTimelineRow";
import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";

export const EMPTY_ITEMS: SessionTimelineItem[] = [];
const LOCAL_SCROLL = new WeakMap<object, Map<string, { top: number; stick: boolean }>>();

export const ChatBody = memo(function ChatBody({
  vm,
  remote,
  sent,
  attachments,
  outboxAttachments,
  retainedReasons = [],
  onRestoreText,
  onTerminal,
  onLoadEarlier,
  onRetryEvents,
  onExpandGroup,
  onScheduleRevealed,
}: {
  vm: SessionViewModel;
  remote?: Remote;
  sent: number;
  attachments?: AttachmentExecutor;
  outboxAttachments?: Map<string, readonly OutboxAttachmentSummary[]>;
  retainedReasons?: Array<{ id: string; reason: string }>;
  onRestoreText?: (text: string, requestId?: string) => void;
  onTerminal?: () => void;
  onLoadEarlier: () => void;
  onRetryEvents?: () => void;
  onExpandGroup: (groupId: string) => void;
  onScheduleRevealed?: () => void;
}) {
  const sid = vm.sessionId;
  const header = vm.header;
  const timeline = vm.timeline;
  const dock = vm.dock;
  const locale = i18n.useLocale();
  const lostAt = header && header.frozenAtMs !== 0n ? Number(header.frozenAtMs) : undefined;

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
  const [unseen, setUnseen] = useState(0);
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
  const historyNotice = renderText(timeline?.historyNotice);
  const fetchError = renderText(timeline?.fetchError);
  const historyError = renderText(timeline?.error);
  const awaitingApprovalTool = !!(dock?.hasItem && dock.kind === SessionDockKind.APPROVAL);

  const readyRef = useRef<{ sid: string; ready: boolean }>({ sid, ready: false });
  const seenWaterSeq = useRef<bigint | undefined>(undefined);
  const seenKeys = useRef<Set<string>>(new Set());
  if (readyRef.current.sid !== sid) {
    readyRef.current = { sid, ready: false };
    seenWaterSeq.current = undefined;
    seenKeys.current.clear();
  }
  if (
    timeline?.retryingCorruptCache &&
    count === 0 &&
    !timeline?.loaded &&
    !historyError &&
    !timeline?.retired
  ) {
    readyRef.current.ready = false;
  }
  const canRevealTail =
    (!timeline?.awaitingCache || !!timeline?.backfilling) &&
    count > 0 &&
    (!needFullCache ||
      (!timeline?.backfilling &&
        !timeline?.fetching &&
        (!timeline?.hasGap || !!fetchError || !!timeline?.offline)));
  if (!!timeline?.loaded || !!historyError || !!timeline?.retired || canRevealTail) {
    readyRef.current.ready = true;
  }
  const ready = readyRef.current.ready;

  const markTailSeen = () => {
    seenWaterSeq.current = tailSeq;
    seenKeys.current.clear();
    for (const r of rows) recordRowSeen(seenKeys.current, r);
  };

  useEffect(() => {
    if (focusKey && onScheduleRevealed) onScheduleRevealed();
  }, [focusKey, onScheduleRevealed]);

  const knownRowKeys = useRef<Set<string> | undefined>(undefined);
  const newRowKeys = useRef(new Set<string>());
  if (ready) {
    if (knownRowKeys.current === undefined) {
      knownRowKeys.current = new Set(rows.map((r) => r.key));
    } else {
      newRowKeys.current.clear();
      const added: string[] = [];
      for (const r of rows) {
        if (!knownRowKeys.current.has(r.key)) added.push(r.key);
        knownRowKeys.current.add(r.key);
      }
      if (added.length <= 2) {
        for (const k of added) newRowKeys.current.add(k);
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
  const rowClass = (it: TimelineRowEntry) => {
    const run = receiptRun.has(it.key) ? "nt-run" : "";
    if (!freshRow(it.key)) return run || undefined;
    const k = it.item.kind.case;
    if (k === "userMessage") return "mo-rise";
    if (k === "toolCall" || k === "toolGroup") return run ? "mo-fade " + run : "mo-fade";
    return run || undefined;
  };

  const pressedAt = useRef(0);
  useEffect(() => {
    const el = scroller.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let h = -1;
    const ro = new ResizeObserver((entries) => {
      let shrank = false;
      for (const e of entries) {
        if (e.target !== el) continue;
        const now = e.contentRect.height;
        if (h >= 0 && now < h) shrank = true;
        h = now;
      }
      lastScroll.current = { top: el.scrollTop, height: el.scrollHeight, client: el.clientHeight };
      setAway(!stick.current && el.scrollHeight - el.scrollTop - el.clientHeight >= NEAR_END);
      if (!stick.current) return;
      if (shrank || Date.now() - pressedAt.current > 800) el.scrollTop = el.scrollHeight;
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
      mo.disconnect();
      ro.disconnect();
    };
  }, []);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (ready && rows.length <= 100 && el && saved && !saved.stick) {
      el.scrollTop = saved.top;
    }
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!sent || !el) return;
    setAway(false);
    stick.current = true;
    el.scrollTop = el.scrollHeight;
    if (!focusKey) {
      markTailSeen();
      setUnseen(0);
    }
  }, [sent]); // eslint-disable-line react-hooks/exhaustive-deps

  const loadingEarlier = !!(vm.loadingEarlierMessages || timeline?.backfilling || (timeline?.tailRequested && timeline?.fetching));
  const loadEarlierFailed = !!(fetchError && timeline?.fetchErrorIsEarlier && !loadingEarlier);
  const hasEarlierTrigger = !!(vm.hasEarlierMessages || vm.loadingEarlierMessages || timeline?.hasEarlier || timeline?.canLoadEarlier || timeline?.backfilling || timeline?.tailRequested);
  useEffect(() => {
    const el = scroller.current;
    if (!el || el.classList.contains("mo-hold") || stick.current) return;
    if (
      el.scrollTop <= 40 &&
      !loadingEarlier &&
      !fetchError &&
      !historyError &&
      (vm.hasEarlierMessages || timeline?.hasEarlier || timeline?.canLoadEarlier) &&
      loadedTopAt.current !== count
    ) {
      loadedTopAt.current = count;
      onLoadEarlier();
    }
  }, [loadingEarlier, fetchError, historyError, vm.hasEarlierMessages, timeline?.hasEarlier, timeline?.canLoadEarlier, count, onLoadEarlier]);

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
      setUnseen(0);
      return;
    }
    setUnseen(countUnseenRows(rows, seenWaterSeq.current, seenKeys.current));
  }, [count, tailSeq, ready, focusKey, rawItems]); // eslint-disable-line react-hooks/exhaustive-deps

  const listHeader = (
    <>
      {(hasEarlierTrigger || loadEarlierFailed) && (
        <div className="load-earlier">
          {loadingEarlier && (
            <div className="muted small">{i18n.t("session.loading_earlier")}</div>
          )}
          {!loadingEarlier && loadEarlierFailed && (
            <Banner kind="err" action={onRetryEvents ? t("common.retry") : undefined} onAction={onRetryEvents}>
              {fetchError}
            </Banner>
          )}
          {!loadingEarlier && !loadEarlierFailed && (
            <button className="more-row" onClick={onLoadEarlier}>
              {i18n.t("session.load_earlier_messages")}
            </button>
          )}
        </div>
      )}
      {historyNotice && <div className="sysline">{historyNotice}</div>}
      {protocolNotice && <Banner kind="warn">{protocolNotice}</Banner>}
    </>
  );

  const listFooter = (
    <>
      {fetchError && !timeline?.fetchErrorIsEarlier && (
        <Banner kind="err" action={onRetryEvents ? t("common.retry") : undefined} onAction={onRetryEvents}>
          {fetchError}
        </Banner>
      )}
      {header?.status === SessionDisplayStatus.STARTING && (
        <div className="sysline">
          {i18n.t("session.starting_agent", { name: renderText(header.computerName), agent: header.agentName })}
        </div>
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
    </>
  );

  const online = header?.computerOnline ?? true;
  const hasSharedFiles = header?.capabilities?.supportsSharedFiles ?? false;

  const renderEntry = useCallback(
    (entry: TimelineRowEntry) => {
      return (
        <RowState id={entry.key} states={rowStates.current}>
          <TimelineRow
            item={entry.item}
            sessionId={sid}
            online={online}
            lostAt={lostAt}
            awaitingApproval={awaitingApprovalTool}
            remote={remote}
            hasSharedFiles={hasSharedFiles}
            locale={locale}
            onTerminal={onTerminal}
            attachments={attachments}
            outboxAttachments={outboxAttachments}
            onRestoreText={onRestoreText}
            onExpandGroup={onExpandGroup}
          />
        </RowState>
      );
    },
    [sid, online, remote, lostAt, awaitingApprovalTool, hasSharedFiles, locale, onTerminal, attachments, outboxAttachments, onRestoreText, onExpandGroup],
  );

  return (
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
          const gap = el.scrollHeight - el.scrollTop - el.clientHeight;
          const now = { top: el.scrollTop, height: el.scrollHeight, client: el.clientHeight };
          stick.current = followsEnd(stick.current, lastScroll.current, now, userScrollAt.current, Date.now());
          lastScroll.current = now;
          setAway(!stick.current && gap >= NEAR_END);
          if (stick.current && gap > 0 && gap < 40 && Date.now() - userScrollAt.current >= 1000) {
            el.scrollTop = el.scrollHeight;
          }
          getScrollStore().set(sid, { top: el.scrollTop, stick: stick.current });
          if (stick.current && !focusKey) {
            markTailSeen();
            setUnseen(0);
          }
          if (el.scrollTop <= 40 && !loadingEarlier && !fetchError && !historyError && (vm.hasEarlierMessages || timeline?.hasEarlier || timeline?.canLoadEarlier) && loadedTopAt.current !== rows.length) {
            loadedTopAt.current = rows.length;
            onLoadEarlier();
          }
        }}
      >
        {remote ? (
          <HistoryRows
            items={rows}
            focusKey={focusKey}
            scroller={scroller}
            remote={remote}
            sid={sid}
            follow={() => stick.current}
            rowClass={rowClass}
            long={!!vm.hasEarlierMessages || !!timeline?.hasEarlier || !!timeline?.backfilling || !!timeline?.tailRequested || rows.length > 100}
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
          waiting={!ready && rows.length === 0}
          connected={header?.connState === ConnState.CONNECTED}
          scroller={scroller}
          error={historyError || undefined}
          onRetry={onRetryEvents}
        />
      )}
      {(away || unseen > 0) && (
        <NewMessages
          n={unseen}
          onClick={() => {
            const el = scroller.current;
            userScrollAt.current = 0;
            setAway(false);
            if (el) el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
            stick.current = true;
            markTailSeen();
            setUnseen(0);
          }}
        />
      )}
    </div>
  );
});

function NewMessages({ n, onClick }: { n: number; onClick: () => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  useExit(ref);
  return (
    <button ref={ref} className="newmsg" onClick={onClick}>
      <ArrowDown /> {n > 0 ? i18n.t("session.new_messages", { count: n }) : i18n.t("session.latest")}
    </button>
  );
}
