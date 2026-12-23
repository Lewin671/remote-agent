// The home screen: scope, one-sentence status subtitle, two-column equal-size
// session tiles, plain-text ended groups, floating glass sidebar, and wide main area —
// all rendered straight from HomeViewModel.

import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent, type ReactNode, type TouchEvent } from "react";
import { AgentMark } from "../agent-mark";
import { isArchivedWeb, openLatestWeb } from "../compat-web";
import { getCoreHost, useCoreHost, useHomeView, useNewSessionView, useProjectView, useSchedulesView, type Go } from "../core/host";
import { renderText } from "../core/text";
import { Agent } from "../gen/remoteagent/v1/event_pb";
import {
  BannerAction,
  ConnState,
  HeadlineKind,
  HomeEmptyKind,
  HomeTileState,
  SessionDisplayStatus,
  SessionMenuItemKind,
  TabDotKind,
  TailKind,
  type AttentionRowView,
  type ConnectionStatusView,
  type EndedGroupView,
  type HomeEmptyView,
  type HomeTileView,
  type HomeViewModel,
  type ScopeRowView,
  type SessionMenuItemView,
  type SessionRowView,
  type TailRowView,
} from "../gen/remoteagent/core/v1/home_view_pb";
import { SessionSimpleCommandKind } from "../gen/remoteagent/core/v1/session_view_pb";
import { t } from "../i18n";
import { Box, Check, ChevronDown, ChevronRight, Clock, CloudOff, GitForkIcon, MessageCircle, Plus, Search, Settings, SquarePen, TerminalIcon, TrashIcon, X } from "../icons";
import { useFresh } from "../motion";
import { type Remote } from "../remote";
import { RenameDialog } from "../sheets";
import { Alert, Avatar, Banner, GlassButton, OverlayPortal, Segmented, Sheet, Skeleton, StateMark, useDialogFocus, useEscape, useOverlayExit, useRemote, type Mark } from "../ui";
import { applyUpdate, useUpdate } from "../update";
import { ConnCheck } from "./ConnCheck";
import { DiskReminders } from "./DiskReminders";
import { NewBox, NewFlow } from "./NewSession";
import { CoreBanners, RemovedNotice } from "./Projects";
import { SchedulesPage } from "./Schedules";
import { SESSION_MARKS } from "./session/SessionHeader";

export type { Go } from "../core/host";

function connMark(c?: ConnectionStatusView): Mark {
  if (!c || c.state === ConnState.CONNECTED) return "online";
  return c.state === ConnState.RECONNECTING || c.state === ConnState.CONNECTING ? "run" : "off";
}

function UpdateBanner() {
  const ready = useUpdate() === "ready";
  if (isArchivedWeb()) {
    return <Banner action={t("common.web_open_latest")} onAction={openLatestWeb}>{t("home.compat_web_notice")}</Banner>;
  }
  return ready ? <Banner action={t("common.reload")} onAction={applyUpdate}>{t("home.update_ready")}</Banner> : null;
}

export function HomeBanners({ vm, remote, go, quiet }: { vm: HomeViewModel; remote: Remote; go: Go; quiet?: boolean }) {
  const host = useCoreHost(remote);
  const banners = quiet ? vm.banners.filter((b) => b.showInSidebar || b.action === BannerAction.RETRY_LOAD) : vm.banners;
  const onBannerAction = (act: BannerAction) => {
    if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    else if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
  };
  return (
    <div className="home-banners">
      <UpdateBanner />
      <CoreBanners banners={banners} onAction={onBannerAction} />
      <DiskReminders remote={remote} go={go} />
    </div>
  );
}

function HomeEmpty({
  headingText,
  subText,
  empty,
  onAddDevice,
  onRetry,
}: {
  headingText?: string;
  subText?: string;
  empty?: HomeEmptyView;
  onAddDevice: () => void;
  onRetry: () => void;
}) {
  if (!empty || empty.kind === HomeEmptyKind.UNSPECIFIED || empty.kind === HomeEmptyKind.NONE || empty.kind === HomeEmptyKind.LOADING) return null;
  const rawMsg = renderText(empty.message);
  const body = empty.kind === HomeEmptyKind.LIST_FAILED && subText ? subText : rawMsg;
  const heading = headingText || body;
  const detail = heading && body && body !== heading ? body : "";
  return (
    <div className="home-empty">
      {heading && <b>{heading}</b>}
      {detail && <p>{detail}</p>}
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
  last,
  fresh,
}: {
  row: SessionRowView;
  onSelect: () => void;
  onOpenMenu?: (sessionId: string, el: HTMLElement) => void;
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
    (fresh ? " fresh" : "");
  const icCls = "sr-ic" + (isRunning ? " is-on" : isWaiting ? " is-wt" : isDisconnected ? " is-disc" : "");
  const timeVal = renderText(row.time);
  const second = renderText(row.secondLine) || renderText(row.preview);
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
        <div className="row1"><b>{renderText(row.title)}</b>{timeVal && <span>{timeVal}</span>}</div>
        {second && <div className="pv">{second}</div>}
      </div>
    </button>
  );
}

function AttentionSidebarRow({
  row,
  selected,
  onSelect,
  onOpenMenu,
}: {
  row: AttentionRowView;
  selected: boolean;
  onSelect: () => void;
  onOpenMenu?: (sessionId: string, el: HTMLElement) => void;
}) {
  const waitingTone = !row.disconnected;
  const cls = "sess" + (waitingTone ? " is-wt" : " is-disc") + (selected ? " sel" : "");
  const icCls = "sr-ic" + (waitingTone ? " is-wt" : " is-disc");
  const timeVal = renderText(row.time);
  const second = renderText(row.secondLine) || renderText(row.summary);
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
      <div className={icCls}>
        {row.cli !== Agent.UNSPECIFIED ? <AgentMark agent={row.cli} named /> : <StateMark kind={waitingTone ? "wait" : "off"} />}
      </div>
      <div className="sm">
        <div className="row1"><b>{renderText(row.title)}</b>{timeVal && <span>{timeVal}</span>}</div>
        {second && <div className="pv">{second}</div>}
      </div>
    </button>
  );
}

function EndedGroups({ groups, onOpenSession }: { groups: readonly EndedGroupView[]; onOpenSession: (sessionId: string) => void }) {
  return (
    <>
      {groups.map((g) => (
        <div key={g.groupKey} className="ended-group">
          <div className="sec d">{renderText(g.label)}</div>
          {g.items.map((row) => (
            <button key={row.sessionId} type="button" className={"old" + (row.selected ? " sel" : "")} onClick={() => onOpenSession(row.sessionId)}>
              <div className="sm"><span>{renderText(row.title)}</span><span>{renderText(row.right)}</span></div>
            </button>
          ))}
        </div>
      ))}
    </>
  );
}

function TailRow({ tail, onLoadMore, onRetry }: { tail?: TailRowView; onLoadMore?: () => void; onRetry: () => void }) {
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
  const summary = renderText(tail.summaryText);
  const body = renderText(tail.text);
  if (!summary && !body) return null;
  let content: ReactNode = null;
  if (body) {
    if (tail.canLoadMore && onLoadMore) {
      content = <button type="button" className="tail" onClick={onLoadMore}>{body}</button>;
    } else if (tail.retry) {
      content = <div className="tail">{body} <button type="button" onClick={onRetry}>{t("common.retry")}</button></div>;
    } else {
      content = <div className="tail">{body}</div>;
    }
  }
  return (
    <div ref={ref}>
      {summary && <div className="tail">{summary}</div>}
      {content}
    </div>
  );
}

function ScopeMenuSheet({ rows, anchor, onSelectScope, onManageProjects, onClose }: { rows: readonly ScopeRowView[]; anchor?: { current: HTMLElement | null }; onSelectScope: (scopeKey: string) => void; onManageProjects: () => void; onClose: () => void }) {
  const allRows = rows.filter((r) => r.allProjects);
  const projRows = rows.filter((r) => !r.allProjects);
  const renderScopeRow = (r: ScopeRowView) => {
    const name = renderText(r.name);
    const sub = renderText(r.subtitle);
    const line2 = r.allProjects ? sub : [r.shortPath, sub].filter(Boolean).join(" · ");
    return (
      <button key={r.allProjects ? "__all__" : r.key} type="button" className="pi" onClick={() => { onSelectScope(r.allProjects ? "" : r.key); onClose(); }}>
        <Avatar name={name} all={r.allProjects} />
        <div className="pn"><b>{name}</b>{line2 && <small className={r.allOffline ? "off" : undefined}>{line2}</small>}</div>
        {r.checked && <span className="ck"><Check /></span>}
      </button>
    );
  };
  const sheetTitle = t("home.choose_scope");
  return (
    <Sheet title={sheetTitle} onClose={onClose} anchor={anchor} className={anchor ? "with-head" : undefined}>
      <div className="plist">
        {Boolean(allRows.length) && <div className="grp">{allRows.map(renderScopeRow)}</div>}
        {Boolean(projRows.length) && <div className="grp">{projRows.map(renderScopeRow)}</div>}
        <div className="grp">
          <button type="button" className="pi add" onClick={() => { onClose(); onManageProjects(); }}>{t("home.manage_projects")}<ChevronRight className="chev" /></button>
        </div>
      </div>
    </Sheet>
  );
}

function FilterBar({ query, autoFocus, onChange, onClose }: { query: string; autoFocus?: boolean; onChange: (q: string) => void; onClose?: () => void }) {
  const inputRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (autoFocus) inputRef.current?.focus();
  }, [autoFocus]);
  const showClear = Boolean(query || onClose);
  const handleClear = () => {
    onChange("");
    onClose?.();
  };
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
        placeholder={t("home.filter_title")}
        aria-label={t("home.filter_title")}
      />
      {showClear && (
        <button type="button" className="x" aria-label={t("home.clear_filter")} onClick={handleClear}>
          <X />
        </button>
      )}
    </div>
  );
}

function TabDot({ kind, count, isSchedules }: { kind: TabDotKind; count?: number; isSchedules?: boolean }) {
  if (kind === TabDotKind.WAIT) {
    const badgeLabel = isSchedules ? t("home.ios_badge_tasks", { count: Math.max(1, count ?? 1) }) : t("home.pending_label", { count: Math.max(1, count ?? 1) });
    return <span className="tab-dot wait" aria-label={badgeLabel} />;
  }
  if (kind === TabDotKind.LINK) {
    return <span className="tab-dot unread" aria-label={t("home.ios_new_results")} />;
  }
  return null;
}

interface ActiveSessionListMenu {
  sessionId: string;
  kind: "tile" | "row";
  rect: { left: number; top: number; bottom: number; width: number; height: number };
}

interface ResolvedSessionListMenu {
  sessionId: string;
  menuItems: readonly SessionMenuItemView[];
  tile?: HomeTileView;
  rect: { left: number; top: number; bottom: number; width: number; height: number };
}

function resolveSessionListMenu(
  vm: HomeViewModel,
  active: ActiveSessionListMenu | undefined,
): ResolvedSessionListMenu | undefined {
  if (!active) return undefined;
  if (active.kind === "tile") {
    const tile = vm.tiles.find((t) => t.sessionId === active.sessionId);
    if (!tile || tile.menuItems.length === 0) return undefined;
    return { sessionId: active.sessionId, menuItems: tile.menuItems, tile, rect: active.rect };
  }
  const att = vm.attention.find((r) => r.sessionId === active.sessionId);
  if (att) {
    if (att.menuItems.length === 0) return undefined;
    return { sessionId: active.sessionId, menuItems: att.menuItems, rect: active.rect };
  }
  const run = vm.running.find((r) => r.sessionId === active.sessionId);
  if (run && run.menuItems.length > 0) {
    return { sessionId: active.sessionId, menuItems: run.menuItems, rect: active.rect };
  }
  return undefined;
}

function listMenuItemIcon(kind: SessionMenuItemKind): ReactNode {
  switch (kind) {
    case SessionMenuItemKind.GO_TERMINAL:
      return <TerminalIcon />;
    case SessionMenuItemKind.RENAME:
      return <SquarePen />;
    case SessionMenuItemKind.FORK:
      return <GitForkIcon />;
    case SessionMenuItemKind.ABANDON_FORK:
      return <X />;
    case SessionMenuItemKind.INTERRUPT:
      return <Box />;
    case SessionMenuItemKind.END_SESSION:
      return <TrashIcon />;
    default:
      return null;
  }
}

function HomeTile({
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
  const timerRef = useRef(undefined as ReturnType<typeof setTimeout> | undefined);
  const startPt = useRef(undefined as { x: number; y: number } | undefined);
  const firedLongPress = useRef(false);

  const cancelPress = () => {
    if (timerRef.current !== undefined) {
      clearTimeout(timerRef.current);
      timerRef.current = undefined;
    }
  };

  useEffect(() => {
    return cancelPress;
  }, []);

  const handleTouchStart = (e: TouchEvent<HTMLButtonElement>) => {
    if (e.touches.length !== 1 || tile.menuItems.length === 0) return;
    const touch = e.touches[0];
    const target = e.currentTarget;
    startPt.current = { x: touch.clientX, y: touch.clientY };
    firedLongPress.current = false;
    cancelPress();
    timerRef.current = setTimeout(() => {
      timerRef.current = undefined;
      firedLongPress.current = true;
      onOpenMenu(tile, target);
    }, 480);
  };

  const handleTouchMove = (e: TouchEvent<HTMLButtonElement>) => {
    const pt = startPt.current;
    if (!pt || e.touches.length !== 1) return;
    const dx = e.touches[0].clientX - pt.x;
    const dy = e.touches[0].clientY - pt.y;
    if (dx * dx + dy * dy >= 100) cancelPress();
  };

  const handleContextMenu = (e: MouseEvent<HTMLButtonElement>) => {
    if (tile.menuItems.length === 0) return;
    e.preventDefault();
    cancelPress();
    onOpenMenu(tile, e.currentTarget);
  };

  const handleClick = () => {
    if (firedLongPress.current) {
      firedLongPress.current = false;
      return;
    }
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
  const statusStr = renderText(tile.statusText);
  const titleStr = renderText(tile.title);
  const a11y = renderText(tile.a11yLabel) || titleStr;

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

function TileMenuPopover({
  active,
  remote,
  onOpenTerminal,
  onRequestRename,
  onRequestEnd,
  onClose,
}: {
  active: ResolvedSessionListMenu;
  remote?: Remote;
  onOpenTerminal: (sessionId: string) => void;
  onRequestRename: (sessionId: string) => void;
  onRequestEnd: (sessionId: string) => void;
  onClose: () => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
  const popRef = useRef<HTMLDivElement>(null);
  const gap = active.tile ? 12 : 6;
  const [pos, setPos] = useState({
    left: Math.max(16, active.rect.left),
    top: active.rect.bottom + gap,
  });

  useEscape(onClose);
  useOverlayExit(rootRef);
  useDialogFocus(rootRef);

  useLayoutEffect(() => {
    if (typeof window === "undefined") return;
    const popW = popRef.current?.offsetWidth || 236;
    const popH = popRef.current?.offsetHeight || 196;
    const margin = active.tile ? 16 : 8;
    const left = Math.max(margin, Math.min(active.rect.left, window.innerWidth - popW - margin));
    const roomBelow = window.innerHeight - active.rect.bottom - 24;
    const rawTop = roomBelow < popH && active.rect.top > popH + 24 ? active.rect.top - popH - gap : active.rect.bottom + gap;
    const top = Math.max(margin, Math.min(rawTop, window.innerHeight - popH - margin));
    setPos({ left, top });
  }, [active, gap]);

  const host = remote ? getCoreHost(remote) : undefined;
  const items = active.menuItems;

  const triggerItem = (item: SessionMenuItemView) => {
    if (!item.enabled || item.busy) return;
    if (!item.keepMenuOpen) onClose();
    switch (item.kind) {
      case SessionMenuItemKind.GO_TERMINAL:
        onOpenTerminal(active.sessionId);
        break;
      case SessionMenuItemKind.RENAME:
        onRequestRename(active.sessionId);
        break;
      case SessionMenuItemKind.FORK:
        host?.sessionSimpleCommand(active.sessionId, SessionSimpleCommandKind.FORK);
        break;
      case SessionMenuItemKind.ABANDON_FORK:
        if (item.slotKey) host?.sessionAbandonCommand(active.sessionId, item.slotKey);
        break;
      case SessionMenuItemKind.INTERRUPT:
        host?.sessionSimpleCommand(active.sessionId, SessionSimpleCommandKind.INTERRUPT);
        break;
      case SessionMenuItemKind.END_SESSION:
        onRequestEnd(active.sessionId);
        break;
    }
  };

  return (
    <OverlayPortal>
      <div ref={rootRef} className={active.tile ? "overlay tile-menu-overlay" : "overlay tile-menu-overlay anchored-menu"}>
        <div className="dim" onClick={onClose} />
        {active.tile && (
          <div
            className="tile-lift-slot"
            style={{
              left: `${active.rect.left}px`,
              top: `${active.rect.top}px`,
              width: `${active.rect.width}px`,
              height: `${active.rect.height}px`,
            }}
            aria-hidden="true"
            inert
          >
            <HomeTile tile={active.tile} lifted onOpen={onClose} onOpenMenu={() => undefined} />
          </div>
        )}
        <div
          ref={popRef}
          className="tile-pop"
          style={{ left: `${pos.left}px`, top: `${pos.top}px` }}
          role="dialog"
          aria-modal="true"
        >
          {items.map((item, idx) => {
            const showSep = idx > 0 && item.group !== items[idx - 1].group;
            const rowKey = `${item.kind}-${idx}`;
            const wrapCls = "tile-pop-item-wrap";
            const noteCls = item.noteError ? "red" : undefined;
            const label = renderText(item.label);
            const note = renderText(item.noteText);
            return (
              <div key={rowKey} className={wrapCls}>
                {showSep && <div className="tile-pop-sep" />}
                <button
                  type="button"
                  className={item.danger ? "tile-pop-mi danger" : "tile-pop-mi"}
                  disabled={!item.enabled || item.busy}
                  onClick={() => triggerItem(item)}
                >
                  <span className="tile-pop-lbl">
                    <span>{label}</span>
                    {note && <small className={noteCls}>{note}</small>}
                  </span>
                  {listMenuItemIcon(item.kind)}
                </button>
              </div>
            );
          })}
        </div>
      </div>
    </OverlayPortal>
  );
}

/** Pure phone Home screen rendered directly from HomeViewModel. */
export function HomeView(p: {
  vm: HomeViewModel;
  remote?: Remote;
  onSelectScope: (scopeKey: string) => void;
  onSetFilter: (query: string) => void;
  onOpenSession: (sessionId: string) => void;
  onOpenSessionTerminal?: (sessionId: string) => void;
  onOpenSettings: () => void;
  onManageProjects: () => void;
  onAddDevice: () => void;
  onStart: (machineId?: string) => void;
  onLoadMoreEnded: () => void;
  onRetryLoad: () => void;
  onOpenDetails: () => void;
  banners?: ReactNode;
  bottomBar?: ReactNode;
}) {
  const { vm, remote } = p;
  const [scopeOpen, setScopeOpen] = useState(false);
  const [tileMenu, setTileMenu] = useState<ActiveSessionListMenu | undefined>(undefined);
  const [renamingSid, setRenamingSid] = useState("");
  const [endingSid, setEndingSid] = useState("");
  const resolvedTileMenu = resolveSessionListMenu(vm, tileMenu);

  useEffect(() => {
    if (tileMenu && !resolvedTileMenu) setTileMenu(undefined);
  }, [tileMenu, resolvedTileMenu]);

  const scopeTitle = renderText(vm.scopeTitle);
  const subVal = renderText(vm.subtitle);
  const showDetails = vm.subtitleDetailsAction;
  const isOfflineSub = Boolean(vm.connection && vm.connection.state !== ConnState.CONNECTED && !vm.subtitleIsConnecting);
  const hasTiles = Boolean(vm.tiles.length);
  const showEmpty = !hasTiles && vm.endedGroups.length === 0;

  const host = remote ? getCoreHost(remote) : undefined;
  const renamingVm = host && renamingSid ? host.viewSession(renamingSid) : undefined;
  const endingVm = host && endingSid ? host.viewSession(endingSid) : undefined;
  const endConfirmBody = endingVm ? renderText(endingVm.actions?.endConfirmNote) : "";

  const openTileMenu = (tile: HomeTileView, el: HTMLElement) => {
    if (tile.menuItems.length === 0) return;
    const r = el.getBoundingClientRect();
    setTileMenu({
      sessionId: tile.sessionId,
      kind: "tile",
      rect: { left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height },
    });
  };

  return (
    <div className="page home-page">
      <header className="tbar home-top">
        <div className="home-head">
          {vm.scopeSelectable ? (
            <button
              type="button"
              className="home-scope scope"
              aria-label={t("home.scope_label", { name: scopeTitle })}
              onClick={() => { setScopeOpen(true); }}
            >
              <h1>{scopeTitle}</h1>
              <ChevronDown />
            </button>
          ) : (
            <div className="home-scope scope">
              <h1>{scopeTitle}</h1>
            </div>
          )}
          {(subVal || showDetails) && (
            <div className="home-sub">
              {isOfflineSub && <CloudOff />}
              {subVal && <span>{subVal}</span>}
              {showDetails && (
                <button type="button" className="home-sub-act" onClick={p.onOpenDetails}>
                  {t("common.details")}
                </button>
              )}
            </div>
          )}
        </div>
        <GlassButton label={t("common.settings")} onClick={p.onOpenSettings}>
          <Settings />
        </GlassButton>
      </header>
      <div className="body home-flow under-bar">
        {p.banners}
        {vm.canFilter && <FilterBar query={vm.filterQuery} onChange={p.onSetFilter} />}
        {hasTiles && (
          <div className="tile-grid">
            {vm.tiles.map((tile) => (
              <HomeTile
                key={tile.sessionId}
                tile={tile}
                lifted={false}
                sourceHidden={resolvedTileMenu?.tile?.sessionId === tile.sessionId}
                onOpen={() => { p.onOpenSession(tile.sessionId); }}
                onOpenMenu={openTileMenu}
              />
            ))}
          </div>
        )}
        {showEmpty && (
          <HomeEmpty
            headingText={renderText(vm.headline?.title)}
            subText={renderText(vm.headline?.sub)}
            empty={vm.empty}
            onAddDevice={p.onAddDevice}
            onRetry={p.onRetryLoad}
          />
        )}
        <EndedGroups groups={vm.endedGroups} onOpenSession={p.onOpenSession} />
        <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
      </div>
      {p.bottomBar}
      {scopeOpen && (
        <ScopeMenuSheet
          rows={vm.scopeMenu}
          onSelectScope={p.onSelectScope}
          onManageProjects={p.onManageProjects}
          onClose={() => { setScopeOpen(false); }}
        />
      )}
      {resolvedTileMenu && (
        <TileMenuPopover
          active={resolvedTileMenu}
          remote={remote}
          onOpenTerminal={p.onOpenSessionTerminal ?? p.onOpenSession}
          onRequestRename={(sid) => { setRenamingSid(sid); }}
          onRequestEnd={(sid) => { setEndingSid(sid); }}
          onClose={() => { setTileMenu(undefined); }}
        />
      )}
      {renamingSid && host && (
        <RenameDialog
          header={renamingVm?.header}
          actions={renamingVm?.actions}
          onClose={() => { setRenamingSid(""); }}
          onRename={(newTitle) => { host.sessionRename(renamingSid, newTitle); }}
        />
      )}
      {endingSid && host && (
        <Alert
          title={t("session.end_title")}
          text={endConfirmBody}
          ok={t("session.end")}
          danger
          onCancel={() => { setEndingSid(""); }}
          onOk={() => {
            const sid = endingSid;
            setEndingSid("");
            host.sessionSimpleCommand(sid, SessionSimpleCommandKind.STOP);
          }}
        />
      )}
    </div>
  );
}

/** Connected phone Home screen wired to CoreHost. */
export function Home({ remote, go }: { remote: Remote; go: Go }) {
  const host = useCoreHost(remote, go);
  const vm = useHomeView(host);
  const [connOpen, setConnOpen] = useState(false);
  const [picking, setPicking] = useState(false);

  const startTask = () => {
    if (vm.scopeKey) { remote.focusProject = vm.scopeKey; go("p/" + encodeURIComponent(vm.scopeKey)); }
    else setPicking(true);
  };

  return (
    <>
      <HomeView
        vm={vm}
        remote={remote}
        onSelectScope={host.homeSetScope}
        onSetFilter={host.homeSetFilter}
        onOpenSession={(sid) => { go("s/" + encodeURIComponent(sid)); }}
        onOpenSessionTerminal={(sid) => {
          remote.termFirst.add(sid);
          go("s/" + encodeURIComponent(sid));
        }}
        onOpenSettings={() => { go("settings"); }}
        onManageProjects={() => { go("projects"); }}
        onAddDevice={() => { go("devices"); }}
        onStart={startTask}
        onLoadMoreEnded={() => { host.homeLoadMoreEnded(); }}
        onRetryLoad={() => { host.homeRetryLoad(); }}
        onOpenDetails={() => { setConnOpen(true); }}
        banners={<HomeBanners vm={vm} remote={remote} go={go} />}
        bottomBar={
          <BottomBar
            remote={remote}
            active="sessions"
            waiting={vm.waitingTotal}
            primary={vm.newTaskPrimary}
            canStart={vm.canStart && vm.connection?.state === ConnState.CONNECTED}
            onStart={startTask}
            go={go}
          />
        }
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => { setPicking(false); }} />}
      {connOpen && <ConnCheck remote={remote} onClose={() => { setConnOpen(false); }} />}
    </>
  );
}

/** Pure desktop Sidebar view driven by HomeViewModel. */
export function SidebarView(p: {
  vm: HomeViewModel;
  remote?: Remote;
  selected?: string;
  tasks?: boolean;
  scheduleSidebar?: ReactNode;
  scheduleAttention?: number;
  scheduleNew?: boolean;
  canCreateSchedule?: boolean;
  settingsActive?: boolean;
  onSelectScope: (scopeKey: string) => void;
  onSetFilter: (query: string) => void;
  onSelectSession: (sessionId: string) => void;
  onOpenSessionTerminal?: (sessionId: string) => void;
  onNewTask: () => void;
  onNewSchedule?: () => void;
  onToggleTasks: (showTasks: boolean) => void;
  onOpenSettings: () => void;
  onManageProjects: () => void;
  onOpenConnCheck: () => void;
  onLoadMoreEnded: () => void;
  onRetryLoad: () => void;
  banners?: ReactNode;
}) {
  const { vm, remote, selected, tasks = false } = p;
  const [scopeOpen, setScopeOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [rowMenu, setRowMenu] = useState<ActiveSessionListMenu | undefined>(undefined);
  const [renamingSid, setRenamingSid] = useState("");
  const [endingSid, setEndingSid] = useState("");
  const resolvedRowMenu = resolveSessionListMenu(vm, rowMenu);

  useEffect(() => {
    if (rowMenu && !resolvedRowMenu) setRowMenu(undefined);
  }, [rowMenu, resolvedRowMenu]);
  const scopeBtn = useRef<HTMLButtonElement>(null);
  const scopeTitle = renderText(vm.scopeTitle);
  const connText = renderText(vm.connection?.sidebarBadgeText);
  const fresh = useFresh(vm.running.map((r) => r.sessionId), vm.headline?.kind !== HeadlineKind.UNSPECIFIED);

  const showInlineFilter = !tasks && (searchOpen || Boolean(vm.filterQuery));
  const canShowSearchBtn = Boolean(vm.canFilter || vm.attention.length || vm.running.length || vm.endedGroups.length);
  const canStartTask = vm.canStart && (!vm.connection || vm.connection.state === ConnState.CONNECTED);

  const sessionsDot = vm.sessionsTabDot;
  const schedulesDot = vm.schedulesTabDot;
  const waitingHeading = renderText(vm.waitingSectionTitle);

  const host = remote ? getCoreHost(remote) : undefined;
  const renamingVm = host && renamingSid ? host.viewSession(renamingSid) : undefined;
  const endingVm = host && endingSid ? host.viewSession(endingSid) : undefined;
  const endConfirmBody = endingVm ? renderText(endingVm.actions?.endConfirmNote) : "";

  const openRowMenu = (sessionId: string, el: HTMLElement) => {
    const r = el.getBoundingClientRect();
    const candidate: ActiveSessionListMenu = {
      sessionId,
      kind: "row",
      rect: { left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height },
    };
    if (!resolveSessionListMenu(vm, candidate)) return;
    setRowMenu(candidate);
  };

  let topContent: ReactNode;
  if (tasks) {
    topContent = (
      <>
        <span className="side-title">{t("home.schedules_tab")}</span>
        <div className="sp" />
        <button type="button" className="mini" disabled={p.canCreateSchedule === false} onClick={p.onNewSchedule ?? p.onNewTask}>
          <Plus />{t("home.new_schedule")}
        </button>
      </>
    );
  } else if (showInlineFilter) {
    topContent = (
      <FilterBar
        query={vm.filterQuery}
        autoFocus={searchOpen}
        onChange={p.onSetFilter}
        onClose={() => { setSearchOpen(false); }}
      />
    );
  } else {
    topContent = (
      <>
        {vm.scopeSelectable ? (
          <button
            ref={scopeBtn}
            type="button"
            className={"scp" + (scopeOpen ? " open" : "")}
            aria-label={t("home.scope_label", { name: scopeTitle })}
            onClick={() => { setScopeOpen((o) => !o); }}
          >
            <b>{scopeTitle}</b>
            <ChevronDown />
          </button>
        ) : (
          <div className="scp static">
            <b>{scopeTitle}</b>
          </div>
        )}
        <div className="sp" />
        {canShowSearchBtn && (
          <button
            type="button"
            className="ib side-seek"
            aria-label={t("home.filter_title")}
            title={t("home.filter_title")}
            onClick={() => { setSearchOpen(true); }}
          >
            <Search />
          </button>
        )}
        <button type="button" className="mini" disabled={!canStartTask} onClick={p.onNewTask}>
          <SquarePen />{t("home.new_task")}
        </button>
      </>
    );
  }

  return (
    <aside className="side">
      <div className={showInlineFilter ? "side-top searching" : "side-top"}>{topContent}</div>
      {tasks && p.scheduleSidebar ? p.scheduleSidebar : (
        <div className="scroll">
          {p.banners}
          {Boolean(vm.attention.length) && (
            <>
              {Boolean(waitingHeading) && <div className="sec">{waitingHeading}</div>}
              {vm.attention.map((row) => (
                <AttentionSidebarRow
                  key={row.sessionId}
                  row={row}
                  selected={selected ? selected === row.sessionId : row.selected}
                  onSelect={() => { p.onSelectSession(row.sessionId); }}
                  onOpenMenu={openRowMenu}
                />
              ))}
            </>
          )}
          {Boolean(vm.running.length) && (
            <>
              <div className="sec">{t("home.live")}</div>
              {vm.running.map((row, idx) => (
                <SessionRow
                  key={row.sessionId}
                  row={selected ? { ...row, selected: row.sessionId === selected } : row}
                  last={idx === vm.running.length - 1}
                  fresh={fresh(row.sessionId)}
                  onSelect={() => { p.onSelectSession(row.sessionId); }}
                  onOpenMenu={openRowMenu}
                />
              ))}
            </>
          )}
          {!vm.filterQuery && vm.attention.length === 0 && vm.running.length === 0 && vm.endedGroups.length === 0 && vm.empty?.message && (
            <div className={vm.empty.kind === HomeEmptyKind.LOADING ? "home-note late" : "home-note"}>{renderText(vm.empty.message)}</div>
          )}
          <EndedGroups groups={vm.endedGroups} onOpenSession={p.onSelectSession} />
          <TailRow tail={vm.endedTail} onLoadMore={p.onLoadMoreEnded} onRetry={p.onRetryLoad} />
        </div>
      )}
      {connText && (
        <button type="button" className="conn" aria-label={t("home.connection_label", { state: connText })} title={t("home.connection_check")} onClick={p.onOpenConnCheck}>
          <StateMark kind={connMark(vm.connection)} /><span>{connText}</span>
        </button>
      )}
      <div className="sfoot">
        <Segmented
          value={tasks ? "tasks" : "sessions"}
          onChange={(v) => { p.onToggleTasks(v === "tasks"); }}
          options={[
            { value: "sessions", label: <>{t("home.sessions_tab")}{tasks && <TabDot kind={sessionsDot} count={vm.waitingTotal || vm.attention.length} />}</> },
            { value: "tasks", label: <>{t("home.schedules_tab")}{!tasks && <TabDot kind={schedulesDot} count={p.scheduleAttention} isSchedules />}</> },
          ]}
          label={t("home.sessions_or_schedules")}
        />
        <button type="button" className={"ib" + (p.settingsActive ? " on" : "")} aria-label={t("common.settings")} onClick={p.onOpenSettings}><Settings /></button>
      </div>
      {scopeOpen && <ScopeMenuSheet rows={vm.scopeMenu} anchor={scopeBtn} onSelectScope={p.onSelectScope} onManageProjects={p.onManageProjects} onClose={() => { setScopeOpen(false); }} />}
      {resolvedRowMenu && (
        <TileMenuPopover
          active={resolvedRowMenu}
          remote={remote}
          onOpenTerminal={p.onOpenSessionTerminal ?? p.onSelectSession}
          onRequestRename={(sid) => { setRenamingSid(sid); }}
          onRequestEnd={(sid) => { setEndingSid(sid); }}
          onClose={() => { setRowMenu(undefined); }}
        />
      )}
      {renamingSid && host && (
        <RenameDialog
          header={renamingVm?.header}
          actions={renamingVm?.actions}
          onClose={() => { setRenamingSid(""); }}
          onRename={(newTitle) => { host.sessionRename(renamingSid, newTitle); }}
        />
      )}
      {endingSid && host && (
        <Alert
          title={t("session.end_title")}
          text={endConfirmBody}
          ok={t("session.end")}
          danger
          onCancel={() => { setEndingSid(""); }}
          onOk={() => {
            const sid = endingSid;
            setEndingSid("");
            host.sessionSimpleCommand(sid, SessionSimpleCommandKind.STOP);
          }}
        />
      )}
    </aside>
  );
}

/** Connected wide sidebar backed by CoreHost. */
export function Sidebar({ remote, selected, project, active = "sessions", selectedTask, go }: { remote: Remote; selected?: string; project?: string; active?: "sessions" | "tasks" | "settings"; selectedTask?: string; go: Go }) {
  useRemote(remote);
  const host = useCoreHost(remote, go);
  const vm = useHomeView(host);
  const schedVm = useSchedulesView(host, 1);
  const [connOpen, setConnOpen] = useState(false);
  const showTasks = active === "tasks";

  useEffect(() => { host.homeSelectSession(selected ?? ""); }, [host, selected]);

  const activeScope = project ?? vm.scopeKey;

  return (
    <>
      <SidebarView
        vm={vm}
        remote={remote}
        selected={selected}
        tasks={showTasks}
        scheduleSidebar={showTasks ? <SchedulesPage remote={remote} go={go} sidebar selected={selectedTask} /> : undefined}
        scheduleAttention={schedVm.attentionCount}
        scheduleNew={schedVm.hasNewResults}
        canCreateSchedule={schedVm.canCreate}
        settingsActive={active === "settings"}
        onSelectScope={(scopeKey) => { host.homeSetScope(scopeKey); if (project !== undefined) go(""); }}
        onSetFilter={host.homeSetFilter}
        onSelectSession={(sid) => { go("s/" + encodeURIComponent(sid)); }}
        onOpenSessionTerminal={(sid) => {
          remote.termFirst.add(sid);
          go("s/" + encodeURIComponent(sid));
        }}
        onNewTask={() => { go(activeScope ? "p/" + encodeURIComponent(activeScope) : ""); }}
        onNewSchedule={() => { go("tasks/new"); }}
        onToggleTasks={(on) => { go(on ? "tasks" : ""); }}
        onOpenSettings={() => { go("settings"); }}
        onManageProjects={() => { go("projects"); }}
        onOpenConnCheck={() => { setConnOpen(true); }}
        onLoadMoreEnded={() => { host.homeLoadMoreEnded(); }}
        onRetryLoad={() => { host.homeRetryLoad(); }}
        banners={<HomeBanners vm={vm} remote={remote} go={go} quiet />}
      />
      {connOpen && <ConnCheck remote={remote} onClose={() => { setConnOpen(false); }} />}
    </>
  );
}

/** Wide main area: start a new session directly (for all projects or a picked project). */
export function WideHome({ remote, go, project }: { remote: Remote; go: Go; project?: string }) {
  const host = useCoreHost(remote, go);
  const homeVm = useHomeView(host, 1);
  const scopedProject = project || homeVm.scopeKey;
  const [draftKey, setDraftKey] = useState("");
  const projectKey = scopedProject || draftKey;
  const newVm = useNewSessionView(host, projectKey);
  const hiddenNotice = useProjectView(host, projectKey, false).detail?.hiddenNotice;
  const [picking, setPicking] = useState(false);

  useEffect(() => {
    if (draftKey && (scopedProject || (!newVm.drafting && !hiddenNotice?.active))) setDraftKey("");
  }, [draftKey, scopedProject, newVm.drafting, hiddenNotice?.active]);

  if (!homeVm.canStart) {
    const blocking = homeVm.banners.filter((b) => b.blocksLoadingSkeleton);
    const loadBanners = homeVm.banners.filter((b) => b.showInEmpty);
    const onEmptyBannerAction = (act: BannerAction) => {
      if (act === BannerAction.RETRY_LOAD) host.homeRetryLoad();
      else if (act === BannerAction.OPEN_SECURITY) go("settings/security");
    };
    if (homeVm.empty?.kind === HomeEmptyKind.LOADING || homeVm.empty?.kind === HomeEmptyKind.NONE) {
      return <div className="page wnew"><div className="wstart">{Boolean(blocking.length) ? <CoreBanners banners={blocking} onAction={onEmptyBannerAction} /> : <div data-late="1"><Skeleton /></div>}</div></div>;
    }
    const openDevices = () => { go("devices"); };
    const retryHome = () => { host.homeRetryLoad(); };
    return (
      <div className="page wnew">
        <div className="wstart">
          <div className="home-banners"><CoreBanners banners={loadBanners} onAction={onEmptyBannerAction} /></div>
          <HomeEmpty
            headingText={renderText(homeVm.headline?.title)}
            subText={renderText(homeVm.headline?.sub)}
            empty={homeVm.empty}
            onAddDevice={openDevices}
            onRetry={retryHome}
          />
        </div>
      </div>
    );
  }
  return (
    <div className="page wnew">
      <NewBox
        remote={remote}
        projectKey={projectKey}
        go={go}
        variant="start"
        fixed={Boolean(scopedProject)}
        onPickProject={scopedProject ? undefined : () => { setPicking(true); }}
        notice={hiddenNotice?.active ? <RemovedNotice notice={hiddenNotice} onReadd={() => { host.projectToggleHide(projectKey); }} /> : undefined}
        onDraft={() => { if (!scopedProject && newVm.projectKey) setDraftKey(newVm.projectKey); }}
      />
      {picking && <NewFlow remote={remote} go={go} onClose={() => { setPicking(false); }} onPicked={(key) => { setPicking(false); host.homeSetScope(key); }} />}
    </div>
  );
}

interface BottomBarAction { label: string; icon: ReactNode; onClick: () => void; disabled?: boolean; }

/** Floating bottom tabs + primary/glass pill on phone. */
export function BottomBar(p: { remote: Remote; active: "sessions" | "tasks"; action?: BottomBarAction; waiting?: number; canStart?: boolean; primary?: boolean; onStart?: () => void; go: Go }) {
  const host = useCoreHost(p.remote, p.go);
  const vm = useHomeView(host, 1);
  const schedVm = useSchedulesView(host, 1);
  const waiting = p.waiting ?? vm.waitingTotal;
  const canStart = p.canStart ?? (vm.canStart && vm.connection?.state === ConnState.CONNECTED);
  const sessionsDot = vm.sessionsTabDot;
  const schedulesDot = vm.schedulesTabDot;
  const isPrimary = p.primary ?? (p.active === "sessions" ? vm.newTaskPrimary : schedVm.newSchedulePrimary);
  const fabClass = isPrimary ? "fab pri" : "fab glass";

  return (
    <div className="bbar">
      <div className="tabs glass">
        <button type="button" className={p.active === "sessions" ? "on" : undefined} onClick={() => { p.go(""); }}>
          <MessageCircle />{t("home.sessions_tab")}{p.active !== "sessions" && <TabDot kind={sessionsDot} count={waiting} />}
        </button>
        <button type="button" className={p.active === "tasks" ? "on" : undefined} onClick={() => { p.go("tasks"); }}>
          <Clock />{t("home.schedules_tab")}{p.active !== "tasks" && <TabDot kind={schedulesDot} count={schedVm.attentionCount} isSchedules />}
        </button>
      </div>
      <button type="button" className={fabClass} disabled={p.action ? p.action.disabled : !canStart} onClick={p.action ? p.action.onClick : p.onStart}>
        {p.action ? p.action.icon : <SquarePen />}{p.action ? p.action.label : t("home.new_task")}
      </button>
    </div>
  );
}
