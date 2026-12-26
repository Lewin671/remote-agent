import { useEffect, useRef, useState } from "react";
import { routeForTask, useCoreHost, useScheduleFormView, useSchedulesView, type Go } from "../../core/host";
import { ConnState } from "../../gen/remoteagent/core/v1/home_view_pb";
import {
  ScheduleDisplayGroup,
  ScheduleFormMode,
  ScheduleMenuItemKind,
  ScheduleOperationKind,
  ScheduleTileKind,
  ScheduleTileSpan,
  type ScheduleEndedGroupView,
  type ScheduleEndedRowView,
  type SchedulesViewModel,
  type ScheduleTaskItemView,
  type ScheduleTileView,
} from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { useLongPress } from "../../hooks";
import { t } from "../../i18n";
import { CloudOff, LoaderCircle, Repeat, Settings as SettingsIcon } from "../../icons";
import type { Remote } from "../../remote";
import { Alert, Banner, GlassButton, WIDE_MEDIA_QUERY } from "../../ui";
import { ConnCheck } from "../ConnCheck";
import { TilePopoverMenu, type TilePopoverMenuItem, type TilePopoverMenuRect } from "../TilePopoverMenu";
import { MENU_OPS, ScheduleCliIcon, ScheduleMenu, scheduleMenuItemIcon, str } from "./shared";
import { TimingSheetForm } from "./TimingSheet";

export interface ScheduleListActions {
  onSelectTask(machineId: string, taskId: string): void;
  onOpenRun(machineId: string, taskId: string, runId: string, sessionId: string): void;
  onMarkAllRead(): void;
  onMarkRead(machineId: string, taskId: string): void;
  onMarkUnread(machineId: string, taskId: string, leaving?: boolean): void;
  onOperate(machineId: string, taskId: string, op: ScheduleOperationKind): void;
  onRetryMachine(machineId: string): void;
}

/** How each group's row looks: its class, and the state in its leading column. */
const ROW: Partial<Record<ScheduleDisplayGroup, { cls: string; mark?: string; a11y?: () => string }>> = {
  [ScheduleDisplayGroup.ATTENTION]: { cls: "attention", mark: "wait", a11y: () => t("schedule.needs_your_attention") },
  [ScheduleDisplayGroup.RUNNING]: { cls: "running", mark: "run", a11y: () => t("schedule.running") },
  [ScheduleDisplayGroup.FRESH]: { cls: "fresh", mark: "unread", a11y: () => t("home.new_results") },
  [ScheduleDisplayGroup.UPCOMING]: { cls: "upcoming" },
  [ScheduleDisplayGroup.ENDED]: { cls: "ended" },
};

const TILE_LONG_PRESS_MS = 420;
const ROW1_CLS = "row1";
const PV_CLS = "pv";
const SM_CLS = "sm";
const WARN_KIND = "warn" as const;

export function ScheduleItemRow({ item, last = false, selected = false, actions }: {
  item: ScheduleTaskItemView; last?: boolean; selected?: boolean; actions: ScheduleListActions;
}) {
  const wrap = useRef<HTMLDivElement>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const isSelected = item.selected || selected;
  const time = str(item.timeText), lead = str(item.lead), preview = str(item.preview);
  const run = item.activeRun, look = ROW[item.group];
  const canMark = !!item.actions?.canMarkRead || !!item.actions?.canMarkUnread;
  const hasMenu = Boolean(item.actions?.menuItems.length);
  const icTone = item.disconnected
    ? " is-disc"
    : item.group === ScheduleDisplayGroup.ATTENTION
      ? " is-wt"
      : item.group === ScheduleDisplayGroup.RUNNING
        ? " is-on"
        : "";
  const rowCls = ["sess", "schedule-line", look?.cls ?? "", item.disconnected ? "is-disc" : "", item.paused ? "paused" : "", isSelected ? "sel" : "", menuOpen && hasMenu ? "menu-open" : "", last ? "last" : ""].filter(Boolean).join(" ");
  const iconLabel = item.disconnected ? t("list_state.unlinked") : look?.a11y?.();
  return (
    <div className={isSelected ? "schedule-row-wrap schedule-selected" : "schedule-row-wrap"} ref={wrap}>
      <button className={rowCls}
        onContextMenu={(e) => { if (hasMenu && matchMedia(WIDE_MEDIA_QUERY).matches) { e.preventDefault(); setMenuOpen(true); } }}
        onClick={() => (run?.canOpenSession ? actions.onOpenRun(item.machineId, item.taskId, run.runId, run.sessionId) : actions.onSelectTask(item.machineId, item.taskId))}>
        <span className={"sr-ic" + icTone} aria-label={iconLabel}>
          <ScheduleCliIcon cli={item.cli} />
        </span>
        <span className={SM_CLS}>
          <span className={ROW1_CLS}><b>{item.title}</b>{item.repeats && <i className="sched-rep" role="img" aria-label={t("schedule.repeats")}><Repeat /></i>}{time && <span>{time}</span>}</span>
          {(lead || preview) && <span className={PV_CLS}>{lead && <strong>{lead}</strong>}{lead && preview && " · "}{preview}</span>}
        </span>
      </button>
      {canMark && (
        <button className="schedule-read-action" aria-label={item.hasUnread ? t("schedule.mark_as_read") : t("schedule.mark_as_unread")}
          onClick={() => (item.hasUnread ? actions.onMarkRead(item.machineId, item.taskId) : actions.onMarkUnread(item.machineId, item.taskId, isSelected))}>
          {item.hasUnread ? t("schedule.mark_as_read") : t("schedule.mark_as_unread")}
        </button>
      )}
      {menuOpen && hasMenu && (
        <ScheduleMenu title={item.title} subtitle={str(item.menuSubtitle)} actions={item.actions} anchor={wrap} onClose={() => { setMenuOpen(false); }}
          onOperate={(op) => { actions.onOperate(item.machineId, item.taskId, op); }}
          onMarkRead={() => { actions.onMarkRead(item.machineId, item.taskId); }}
          onMarkUnread={() => { actions.onMarkUnread(item.machineId, item.taskId, isSelected); }} />
      )}
    </div>
  );
}

function ScheduleTileCard({ tile, selected = false, actions }: {
  tile: ScheduleTileView; selected?: boolean; actions: ScheduleListActions;
}) {
  const btnRef = useRef<HTMLButtonElement>(null);
  const [menuRect, setMenuRect] = useState<TilePopoverMenuRect | null>(null);
  const [deleting, setDeleting] = useState(false);

  const openTileMenu = (el: HTMLElement | null) => {
    if (!el) return;
    const r = el.getBoundingClientRect();
    setMenuRect({ left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height });
  };

  const longPress = useLongPress({
    delayMs: TILE_LONG_PRESS_MS,
    moveThresholdPx: 10,
    onLongPress: (target: HTMLElement) => {
      openTileMenu(target);
    },
  });
  const clearPress = longPress.cancel;

  const isSelected = tile.selected || selected;
  const isFull = tile.span === ScheduleTileSpan.FULL;
  const isStopped = tile.kind === ScheduleTileKind.STOPPED;
  const isRunning = tile.kind === ScheduleTileKind.RUNNING;
  const isDisconnected = tile.kind === ScheduleTileKind.DISCONNECTED;
  const isNewResult = tile.kind === ScheduleTileKind.NEW_RESULT;
  const statusStr = str(tile.statusText);
  const timeStr = str(tile.timeText);
  const bodyStr = str(tile.bodyText);
  const a11yStr = str(tile.a11yLabel) || tile.title;
  const run = tile.activeRun;
  const canMark = !!tile.actions?.canMarkRead || !!tile.actions?.canMarkUnread;
  const hasUnread = !!tile.actions?.canMarkRead || tile.showUnreadDot;
  const hasMenu = Boolean(tile.actions?.menuItems.length);
  const menuOpen = menuRect !== null && hasMenu;

  const buildCls = (lifted: boolean, sourceHidden: boolean) => [
    "home-tile",
    "sched-tile",
    isFull ? "span-full" : "span-half",
    isStopped ? "is-wt" : "",
    isRunning ? "is-on" : "",
    isDisconnected ? "is-disc" : "",
    lifted ? "is-lifted" : "",
    sourceHidden ? "is-source-hidden" : "",
  ].filter(Boolean).join(" ");

  const repeatMark = tile.repeats && <i className="sched-rep" role="img" aria-label={t("schedule.repeats")}><Repeat /></i>;
  const tileContent = (
    <>
      <span className="tile-st">
        <span className="tile-ic">
          <ScheduleCliIcon cli={tile.cli} />
        </span>
        {tile.showUnreadDot && <i className="tab-dot unread" aria-hidden="true" />}
        <span className={isStopped ? "sched-st-txt warn" : "sched-st-txt"}>{statusStr || (!isFull ? timeStr : "")}</span>
        {!isFull && repeatMark}
        {isFull && timeStr && <time className="sched-time">{timeStr}</time>}
      </span>
      {isFull ? (
        <>
          <span className="sched-ttl">
            <span className="tile-title">{tile.title}</span>
            {repeatMark}
          </span>
          {bodyStr && <span className={isNewResult ? "sched-body clamp3" : "sched-body"}>{bodyStr}</span>}
        </>
      ) : (
        <span className="tile-title">{tile.title}</span>
      )}
    </>
  );

  const popoverItems: TilePopoverMenuItem[] = (tile.actions?.menuItems ?? []).map((item, idx) => ({
    key: `${item.kind}-${idx}`,
    group: item.group,
    label: str(item.label),
    note: str(item.noteText) || undefined,
    danger: item.kind === ScheduleMenuItemKind.DELETE,
    disabled: !item.enabled,
    icon: scheduleMenuItemIcon(item.kind),
    onClick: () => {
      if (!item.enabled) return;
      setMenuRect(null);
      if (item.kind === ScheduleMenuItemKind.DELETE) {
        setDeleting(true);
      } else if (item.kind === ScheduleMenuItemKind.MARK_READ) {
        actions.onMarkRead(tile.machineId, tile.taskId);
      } else if (item.kind === ScheduleMenuItemKind.MARK_UNREAD) {
        actions.onMarkUnread(tile.machineId, tile.taskId, isSelected);
      } else if (MENU_OPS[item.kind] !== undefined) {
        actions.onOperate(tile.machineId, tile.taskId, MENU_OPS[item.kind]!);
      }
    },
  }));

  const btnType = "button" as const;

  return (
    <div className={isFull ? "sched-tile-wrap span-full" : "sched-tile-wrap"}>
      <button
        ref={btnRef}
        type={btnType}
        className={buildCls(false, menuOpen)}
        aria-label={a11yStr}
        onPointerDown={(e) => {
          if (e.pointerType === "mouse" && e.button !== 0) return;
          longPress.resetSuppressed();
          if (!hasMenu || e.pointerType === "mouse") return;
          longPress.start(e.clientX, e.clientY, e.currentTarget);
        }}
        onPointerMove={(e) => {
          longPress.move(e.clientX, e.clientY);
        }}
        onPointerUp={clearPress}
        onPointerCancel={clearPress}
        onContextMenu={(e) => {
          if (!hasMenu) return;
          e.preventDefault();
          clearPress();
          openTileMenu(e.currentTarget);
        }}
        onClick={() => {
          if (longPress.consumeSuppressed()) return;
          if (run?.canOpenSession) {
            actions.onOpenRun(tile.machineId, tile.taskId, run.runId, run.sessionId);
          } else {
            actions.onSelectTask(tile.machineId, tile.taskId);
          }
        }}
      >
        {tileContent}
      </button>
      {canMark && (
        <button className="schedule-read-action" aria-label={hasUnread ? t("schedule.mark_as_read") : t("schedule.mark_as_unread")}
          onClick={() => (hasUnread ? actions.onMarkRead(tile.machineId, tile.taskId) : actions.onMarkUnread(tile.machineId, tile.taskId, isSelected))}>
          {hasUnread ? t("schedule.mark_as_read") : t("schedule.mark_as_unread")}
        </button>
      )}
      {menuOpen && menuRect && (
        <TilePopoverMenu
          rect={menuRect}
          isTile
          liftSlot={
            <button type={btnType} tabIndex={-1} className={buildCls(true, false)} aria-label={a11yStr}>
              {tileContent}
            </button>
          }
          items={popoverItems}
          onClose={() => setMenuRect(null)}
        />
      )}
      {deleting && (
        <Alert
          title={t("schedule.delete_task_schedules")}
          text={t("schedule.stops_automatic_runs_existing_conversations_remain")}
          ok={t("schedule.delete")}
          danger
          onCancel={() => setDeleting(false)}
          onOk={() => {
            setDeleting(false);
            actions.onOperate(tile.machineId, tile.taskId, ScheduleOperationKind.CANCEL);
          }}
        />
      )}
    </div>
  );
}

function SchedulePlainEndedRow({ row, selected = false, actions }: {
  row: ScheduleEndedRowView; selected?: boolean; actions: ScheduleListActions;
}) {
  const wrap = useRef<HTMLDivElement>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const isSelected = row.selected || selected;
  const time = str(row.timeText);
  const cls = "old sched-ended-row" + (isSelected ? " sel" : "") + (menuOpen ? " menu-open" : "");
  return (
    <div className="schedule-row-wrap" ref={wrap}>
      <button
        type="button"
        className={cls}
        onContextMenu={(e) => {
          if (row.actions?.menuItems.length) {
            e.preventDefault();
            setMenuOpen(true);
          }
        }}
        onClick={() => { actions.onSelectTask(row.machineId, row.taskId); }}
      >
        <span className={SM_CLS}>
          <span>{row.title}</span>
          {time && <span>{time}</span>}
        </span>
      </button>
      {menuOpen && (
        <ScheduleMenu title={row.title} subtitle={str(row.menuSubtitle)} actions={row.actions} anchor={wrap} onClose={() => { setMenuOpen(false); }}
          onOperate={(op) => { actions.onOperate(row.machineId, row.taskId, op); }}
          onMarkRead={() => { actions.onMarkRead(row.machineId, row.taskId); }}
          onMarkUnread={() => { actions.onMarkUnread(row.machineId, row.taskId, isSelected); }} />
      )}
    </div>
  );
}

export function SchedulesListView({ vm, sidebar = false, selected, actions, onOpenSettings, onOpenConnCheck }: {
  vm: SchedulesViewModel;
  sidebar?: boolean;
  selected?: string;
  actions: ScheduleListActions;
  onOpenSettings?: () => void;
  onOpenConnCheck?: () => void;
}) {
  const rows = (items: ScheduleTaskItemView[]) =>
    items.map((item, i) => (
      <ScheduleItemRow
        key={`${item.machineId}/${item.taskId}`}
        item={item}
        last={i === items.length - 1}
        selected={selected === routeForTask(item.machineId, item.taskId)}
        actions={actions}
      />
    ));

  const unsupportedStr = str(vm.unsupportedNotice);
  const offlineStr = str(vm.offlineNotice);
  const emptyHintStr = str(vm.emptyHint);
  const hasBanners = vm.machineErrors.length > 0 || (!vm.anyMachineSupported && Boolean(unsupportedStr)) || Boolean(offlineStr);
  const now = [...vm.attention, ...vm.running];

  const bannersNode = (
    <>
      {vm.machineErrors.map((err) => {
        const errStr = str(err.error);
        return (
          <Banner key={err.machineId} kind="err" action={err.canRetry ? t("common.retry") : undefined} onAction={err.canRetry ? () => { actions.onRetryMachine(err.machineId); } : undefined}>
            {errStr}
          </Banner>
        );
      })}
      {!vm.anyMachineSupported && unsupportedStr && <Banner kind={WARN_KIND}>{unsupportedStr}</Banner>}
      {offlineStr && <Banner>{offlineStr}</Banner>}
    </>
  );

  const renderEndedGroups = (groups: ScheduleEndedGroupView[]) =>
    groups.map((g) => {
      const lbl = str(g.label);
      return (
        <section className="schedule-ended-group" key={g.groupKey}>
          {lbl && <div className="sec d">{lbl}</div>}
          {g.items.map((row) => (
            <SchedulePlainEndedRow
              key={`${row.machineId}/${row.taskId}`}
              row={row}
              selected={selected === routeForTask(row.machineId, row.taskId)}
              actions={actions}
            />
          ))}
        </section>
      );
    });

  if (sidebar) {
    return (
      <div className="scroll schedule-sidebar">
        <div className="schedule-list">
          {hasBanners && <div className="home-banners">{bannersNode}</div>}
          {vm.loading && <p className="home-note" data-late="1"><LoaderCircle className="spin" />{t("schedule.reading_tasks")}</p>}
          {now.length > 0 && <section className="schedule-group now">{rows(now)}</section>}
          {vm.fresh.length > 0 && (
            <section className="schedule-group">
              <div className="sec">
                {t("schedule.new_results_schedules")}
                {vm.canMarkAllRead && <button className="sec-act" onClick={actions.onMarkAllRead}>{t("schedule.mark_all_as_read")}</button>}
              </div>
              {rows(vm.fresh)}
            </section>
          )}
          {vm.upcoming.length > 0 && (
            <section className="schedule-group">
              <div className="sec">{t("schedule.up_next")}</div>
              {rows(vm.upcoming)}
            </section>
          )}
          {vm.endedGroups.length > 0 && renderEndedGroups(vm.endedGroups)}
        </div>
      </div>
    );
  }

  const tiles = vm.tiles;
  const subVal = str(vm.subtitle);
  const isOfflineSub = Boolean(vm.connection && vm.connection.state !== ConnState.CONNECTED && !vm.subtitleIsConnecting);
  const hasEndedGroups = vm.endedGroups.length > 0;
  const hasAnyItems = tiles.length > 0 || hasEndedGroups;

  return (
    <div className="page schedules-page">
      <header className="home-top">
        <div className="home-head">
          <div className="home-scope">
            <h1>{t("home.schedules_tab")}</h1>
          </div>
          {(subVal || vm.canMarkAllRead) && (
            <div className="home-sub">
              {isOfflineSub && <CloudOff />}
              {vm.subtitleIsConnecting && <LoaderCircle className="spin" />}
              {subVal && <span>{subVal}</span>}
              {vm.subtitleDetailsAction && onOpenConnCheck && (
                <button type="button" className="home-sub-act" onClick={onOpenConnCheck}>
                  {t("common.details")}
                </button>
              )}
              {vm.canMarkAllRead && (
                <button type="button" className="home-sub-act sec-act" onClick={actions.onMarkAllRead}>
                  {t("schedule.mark_all_as_read")}
                </button>
              )}
            </div>
          )}
        </div>
        {onOpenSettings && (
          <GlassButton label={t("common.settings")} onClick={onOpenSettings}>
            <SettingsIcon />
          </GlassButton>
        )}
      </header>
      <div className="home-flow">
        {hasBanners && <div className="home-banners">{bannersNode}</div>}
        {!vm.loading && !hasAnyItems && vm.showEmptyHint && (
          <div className="home-empty">
            <b>{t("schedule.no_scheduled_tasks_yet")}</b>
            {emptyHintStr && <p>{emptyHintStr}</p>}
          </div>
        )}
        {tiles.length > 0 && (
          <div className="tile-grid">
            {tiles.map((tile) => (
              <ScheduleTileCard
                key={`${tile.machineId}/${tile.taskId}`}
                tile={tile}
                selected={selected === routeForTask(tile.machineId, tile.taskId)}
                actions={actions}
              />
            ))}
          </div>
        )}
        {hasEndedGroups && renderEndedGroups(vm.endedGroups)}
      </div>
    </div>
  );
}

export function SchedulesPage({ remote, go, sidebar = false, selected }: { remote: Remote; go: Go; sidebar?: boolean; selected?: string }) {
  const host = useCoreHost(remote, go);
  const vm = useSchedulesView(host);
  const [rearmKey, setRearmKey] = useState("");
  const [connCheckOpen, setConnCheckOpen] = useState(false);
  const rearmForm = useScheduleFormView(host, rearmKey);

  useEffect(() => {
    if (sidebar) return;
    host.scheduleListOpen(true);
    return () => host.scheduleListOpen(false);
  }, [host, sidebar]);
  useEffect(() => host.onScheduleFormOpenTiming("", (formKey) => setRearmKey(formKey)), [host]);
  useEffect(() => (rearmKey ? host.onScheduleFormClose(rearmKey, () => setRearmKey("")) : undefined), [host, rearmKey]);

  const actions: ScheduleListActions = {
    onSelectTask: (mid, tid) => go(routeForTask(mid, tid)),
    onOpenRun: (mid, tid, runId, sessionId) => { host.markScheduleRunOpenedFromList(sessionId); host.scheduleDetailOpenRun(mid, tid, runId); },
    onMarkAllRead: () => host.scheduleMarkRead([], true),
    onMarkRead: (mid, tid) => host.scheduleMarkRead([{ machineId: mid, taskId: tid }], false),
    onMarkUnread: (mid, tid, leaving = false) => { host.scheduleMarkUnread(mid, tid, leaving); if (leaving) go("tasks"); },
    onOperate: (mid, tid, op) => host.scheduleOperate(mid, tid, op),
    onRetryMachine: (mid) => host.scheduleRefresh(mid),
  };
  return (
    <>
      <SchedulesListView
        vm={vm}
        sidebar={sidebar}
        selected={selected}
        actions={actions}
        onOpenSettings={!sidebar ? () => { go("settings"); } : undefined}
        onOpenConnCheck={() => { setConnCheckOpen(true); }}
      />
      {connCheckOpen && <ConnCheck remote={remote} onClose={() => { setConnCheckOpen(false); }} />}
      {rearmKey && rearmForm.open && rearmForm.mode === ScheduleFormMode.EDIT_TIMING && rearmForm.timing && (
        <TimingSheetForm host={host} form={rearmForm} onClose={() => { host.scheduleFormClose(rearmForm.formKey, true); setRearmKey(""); }} />
      )}
    </>
  );
}
