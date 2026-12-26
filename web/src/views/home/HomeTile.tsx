import { useEffect, useRef, type MouseEvent, type ReactNode, type TouchEvent } from "react";
import { AgentMark } from "../../agent-mark";
import { renderText as fmt } from "../../core/text";
import { Agent } from "../../gen/remoteagent/v1/event_pb";
import {
  ConnState,
  HomeEmptyKind,
  HomeTileState,
  SessionDisplayStatus,
  TabDotKind,
  TailKind,
  type AttentionRowView,
  type ConnectionStatusView,
  type EndedGroupView,
  type HomeEmptyView,
  type HomeTileView,
  type SessionRowView,
  type TailRowView,
} from "../../gen/remoteagent/core/v1/home_view_pb";
import { t } from "../../i18n";
import { useLongPress } from "../../hooks";
import { Search, X } from "../../icons";
import { Skeleton, StateMark, type Mark } from "../../ui";
import { SESSION_MARKS } from "../session/SessionHeader";

export function connMark(c?: ConnectionStatusView): Mark {
  if (!c || c.state === ConnState.CONNECTED) return "online";
  return c.state === ConnState.RECONNECTING || c.state === ConnState.CONNECTING ? "run" : "off";
}

export function HomeEmpty({
  headingText,
  empty,
  onAddDevice,
  onRetry,
}: {
  headingText?: string;
  empty?: HomeEmptyView;
  onAddDevice: () => void;
  onRetry: () => void;
}) {
  const body = fmt(empty?.message);
  if (!empty || empty.kind === HomeEmptyKind.UNSPECIFIED || empty.kind === HomeEmptyKind.NONE) return null;
  if (empty.kind === HomeEmptyKind.LOADING) return <div data-late="1"><Skeleton /></div>;
  return (
    <div className="home-empty">
      {headingText && <b>{headingText}</b>}
      {body && <p>{body}</p>}
      {empty.canAddDevice && <button type="button" className="btn pri" onClick={onAddDevice}>{t("home.add_device")}</button>}
      {empty.canRetry && <button type="button" className="btn pri" onClick={onRetry}>{t("common.retry")}</button>}
    </div>
  );
}

/** One session row in the wide sidebar running/idle list, driven by SessionRowView. */
export function SessionRow({
  row,
  onSelect,
  onOpenMenu,
  menuOpen,
  last,
  fresh,
}: {
  row: SessionRowView;
  onSelect: () => void;
  onOpenMenu?: (sessionId: string, el: HTMLElement) => void;
  menuOpen?: boolean;
  last?: boolean;
  fresh?: boolean;
}) {
  const isRunning = row.status === SessionDisplayStatus.STARTING || row.status === SessionDisplayStatus.RUNNING;
  const isWaiting =
    row.status === SessionDisplayStatus.APPROVAL ||
    row.status === SessionDisplayStatus.QUESTION ||
    row.status === SessionDisplayStatus.PLAN ||
    row.status === SessionDisplayStatus.POPUP;
  const isDisconnected = row.status === SessionDisplayStatus.OFFLINE || row.status === SessionDisplayStatus.UNLINKED;
  const rowCls =
    "sess" +
    (isRunning ? " is-on" : isWaiting ? " is-wt" : isDisconnected ? " is-disc" : "") +
    (last ? " last" : "") +
    (row.selected ? " sel" : "") +
    (menuOpen ? " menu-open" : "") +
    (fresh ? " fresh" : "");
  const icCls = "sr-ic" + (isRunning ? " is-on" : isWaiting ? " is-wt" : isDisconnected ? " is-disc" : "");
  const timeVal = fmt(row.time);
  const second = fmt(row.secondLine) || fmt(row.preview);
  const titleVal = fmt(row.title);
  return (
    <button
      type="button"
      className={rowCls}
      onClick={onSelect}
      onContextMenu={
        onOpenMenu && row.menuItems.length > 0
          ? (e) => {
              e.preventDefault();
              onOpenMenu(row.sessionId, e.currentTarget);
            }
          : undefined
      }
    >
      <div className={icCls}>
        {row.agent !== Agent.UNSPECIFIED ? <AgentMark agent={row.agent} named /> : <StateMark kind={SESSION_MARKS[row.status] ?? "off"} />}
      </div>
      <div className="sm">
        <div className="row1"><b>{titleVal}</b>{timeVal && <span>{timeVal}</span>}</div>
        {second && <div className="pv">{second}</div>}
      </div>
    </button>
  );
}

export function AttentionSidebarRow({
  row,
  selected,
  onSelect,
  onOpenMenu,
  menuOpen,
}: {
  row: AttentionRowView;
  selected: boolean;
  onSelect: () => void;
  onOpenMenu?: (sessionId: string, el: HTMLElement) => void;
  menuOpen?: boolean;
}) {
  const cls = "sess is-wt" + (selected ? " sel" : "") + (menuOpen ? " menu-open" : "");
  const timeVal = fmt(row.time);
  const second = fmt(row.secondLine) || fmt(row.summary);
  const titleVal = fmt(row.title);
  return (
    <button
      type="button"
      className={cls}
      onClick={onSelect}
      onContextMenu={
        onOpenMenu && row.menuItems.length > 0
          ? (e) => {
              e.preventDefault();
              onOpenMenu(row.sessionId, e.currentTarget);
            }
          : undefined
      }
    >
      <div className="sr-ic is-wt">
        {row.cli !== Agent.UNSPECIFIED ? <AgentMark agent={row.cli} named /> : <StateMark kind="wait" />}
      </div>
      <div className="sm">
        <div className="row1"><b>{titleVal}</b>{timeVal && <span>{timeVal}</span>}</div>
        {second && <div className="pv">{second}</div>}
      </div>
    </button>
  );
}

export function EndedGroups({ groups, onOpenSession }: { groups: readonly EndedGroupView[]; onOpenSession: (sessionId: string) => void }) {
  return (
    <>
      {groups.map((g) => (
        <div key={g.groupKey} className="ended-group">
          <div className="sec d">{fmt(g.label)}</div>
          {g.items.map((row) => (
            <button key={row.sessionId} type="button" className={"old" + (row.selected ? " sel" : "")} onClick={() => onOpenSession(row.sessionId)}>
              <div className="sm"><span>{fmt(row.title)}</span><span>{fmt(row.right)}</span></div>
            </button>
          ))}
        </div>
      ))}
    </>
  );
}

export function TailRow({ tail, onLoadMore, onRetry }: { tail?: TailRowView; onLoadMore?: () => void; onRetry: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  const lastToken = useRef("");
  const onLoadMoreRef = useRef(onLoadMore);
  onLoadMoreRef.current = onLoadMore;
  const token = tail?.autoLoadToken ?? "";

  useEffect(() => {
    if (!token || !onLoadMoreRef.current || typeof IntersectionObserver === "undefined") return;
    const el = ref.current;
    if (!el) return;
    const obs = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting) && lastToken.current !== token) {
        lastToken.current = token;
        onLoadMoreRef.current?.();
      }
    });
    obs.observe(el);
    return () => { obs.disconnect(); };
  }, [token]);

  if (!tail || tail.kind === TailKind.UNSPECIFIED) return null;
  const summary = fmt(tail.summaryText);
  const body = fmt(tail.text);
  if (!summary && !body) return null;
  let content: ReactNode = null;
  if (body) {
    const press = tail.canLoadMore ? onLoadMore : tail.retry ? onRetry : undefined;
    content = press ? <button type="button" className="tail" onClick={press}>{body}</button> : <div className="tail">{body}</div>;
  }
  return (
    <div ref={ref}>
      {summary && <div className="tail">{summary}</div>}
      {content}
    </div>
  );
}

export function FilterBar({ query, autoFocus, onChange, onClose }: { query: string; autoFocus?: boolean; onChange: (q: string) => void; onClose?: () => void }) {
  const inputRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (autoFocus) inputRef.current?.focus();
  }, [autoFocus]);
  const showClear = Boolean(query || onClose);
  const handleClear = () => {
    onChange("");
    onClose?.();
  };
  const filterTitle = t("home.filter_title");
  const clearLabel = t("home.clear_filter");
  const clearBtnType = "button" as const;
  return (
    <div className="find">
      <Search />
      <input
        ref={inputRef}
        value={query}
        onChange={(e) => { onChange(e.target.value); }}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.stopPropagation();
            handleClear();
          }
        }}
        placeholder={filterTitle}
        aria-label={filterTitle}
      />
      {showClear && (
        <button type={clearBtnType} className="x" onClick={handleClear} aria-label={clearLabel}>
          <X />
        </button>
      )}
    </div>
  );
}

export function TabDot({ kind, count, isSchedules }: { kind: TabDotKind; count?: number; isSchedules?: boolean }) {
  if (kind === TabDotKind.WAIT) {
    const badgeLabel = isSchedules ? t("home.ios_badge_tasks", { count: Math.max(1, count ?? 1) }) : t("home.pending_label", { count: Math.max(1, count ?? 1) });
    return <span className="tab-dot wait" aria-label={badgeLabel} />;
  }
  if (kind === TabDotKind.LINK) {
    return <span className="tab-dot unread" aria-label={t("home.new_results")} />;
  }
  return null;
}

export function HomeTile({
  tile,
  lifted,
  sourceHidden = false,
  onOpen,
  onOpenMenu,
}: {
  tile: HomeTileView;
  lifted: boolean;
  sourceHidden?: boolean;
  onOpen: () => void;
  onOpenMenu: (tile: HomeTileView, el: HTMLElement) => void;
}) {
  const longPress = useLongPress({
    delayMs: 480,
    moveThresholdPx: 10,
    onLongPress: (target: HTMLElement) => {
      onOpenMenu(tile, target);
    },
  });

  const cancelPress = longPress.cancel;

  const handleTouchStart = (e: TouchEvent<HTMLButtonElement>) => {
    if (e.touches.length !== 1 || tile.menuItems.length === 0) return;
    const touch = e.touches[0];
    longPress.start(touch.clientX, touch.clientY, e.currentTarget);
  };

  const handleTouchMove = (e: TouchEvent<HTMLButtonElement>) => {
    if (e.touches.length !== 1) return;
    longPress.move(e.touches[0].clientX, e.touches[0].clientY);
  };

  const handleContextMenu = (e: MouseEvent<HTMLButtonElement>) => {
    if (tile.menuItems.length === 0) return;
    e.preventDefault();
    longPress.cancel();
    onOpenMenu(tile, e.currentTarget);
  };

  const handleClick = () => {
    if (longPress.consumeSuppressed()) return;
    onOpen();
  };

  const stateCls =
    tile.state === HomeTileState.WAITING
      ? " is-wt"
      : tile.state === HomeTileState.RUNNING
        ? " is-on"
        : tile.state === HomeTileState.DISCONNECTED
          ? " is-disc"
          : "";
  const cls = "home-tile" + stateCls + (lifted ? " is-lifted" : "") + (sourceHidden ? " is-source-hidden" : "");
  const statusStr = fmt(tile.statusText);
  const titleStr = fmt(tile.title);
  const a11y = fmt(tile.a11yLabel) || titleStr;

  return (
    <button
      type="button"
      className={cls}
      aria-label={a11y}
      tabIndex={lifted ? -1 : undefined}
      onClick={handleClick}
      onContextMenu={handleContextMenu}
      onTouchStart={handleTouchStart}
      onTouchMove={handleTouchMove}
      onTouchEnd={cancelPress}
      onTouchCancel={cancelPress}
    >
      <div className="tile-st">
        <span className="tile-ic">
          <AgentMark agent={tile.cli} named />
        </span>
        <span>{statusStr}</span>
      </div>
      <b className="tile-title">{titleStr}</b>
    </button>
  );
}
