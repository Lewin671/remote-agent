import * as l10n from "../i18n";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { AgentMark } from "../agent-mark";
import { Agent, ApprovalMode } from "../gen/remoteagent/v1/event_pb";
import {
  ScheduleDisplayGroup, ScheduleFormMode, ScheduleFormNoticeSeverity,
  ScheduleIntervalUnit, ScheduleMenuItemKind, ScheduleOperationKind, ScheduleRunStatus,
  ScheduleTargetType, ScheduleTileKind, ScheduleTileSpan, ScheduleTimingEnd, ScheduleTimingKind,
  type ScheduleEndedGroupView, type ScheduleEndedRowView,
  type ScheduleFormViewModel, type ScheduleMutationView, type ScheduleResultCardView,
  type ScheduleDetailViewModel, type ScheduleSessionStripViewModel, type SchedulesViewModel,
  type ScheduleTaskActionsView, type ScheduleTaskItemView, type ScheduleTileView, type ScheduleTimingDraftView,
} from "../gen/remoteagent/core/v1/schedules_view_pb";
import { ConnState } from "../gen/remoteagent/core/v1/home_view_pb";
import { NewSessionModelPanelState, OrchestratorPanelMode } from "../gen/remoteagent/core/v1/new_session_view_pb";
import type { Text } from "../gen/remoteagent/core/v1/text_pb";
import {
  routeForMachineCli, routeForMachineSettings, routeForSession, routeForTask, useCoreHost, useScheduleDetailView,
  useScheduleFormView, useScheduleSessionStripView, useSchedulesView, type CoreHost, type Go,
} from "../core/host";
import { renderText } from "../core/text";
import { Markdown } from "../markdown";
import { type Remote } from "../remote";
import { Alert, Banner, DiscardAlert, Exp, GlassButton, InputDialog, LoadingRow, NavBar, Segmented, Sheet, Switch } from "../ui";
import { Check, ChevronDown, ChevronRight, Clock, CloudOff, Ellipsis, ExclamationMark, LoaderCircle, PauseIcon, PlayMenuIcon, Repeat, Settings as SettingsIcon, TrashIcon, UnreadDotIcon, X } from "../icons";
import { TilePopoverMenu, type TilePopoverMenuItem, type TilePopoverMenuRect } from "./TilePopoverMenu";
import { ConnCheck } from "./ConnCheck";
import { OrchestratorControls, OrchestratorRoleEditor, type ModelSelectionPatch, type OrchestratorRole } from "./NewTaskModels";
import { ProjectPicker } from "./NewSession";
import { ScheduleMessageEditor, ScheduleMutationBanner, ScheduleText, ScheduleTextarea } from "./ScheduleText";

const { t } = l10n;
const str = renderText;
const KEY_FREQ_IN_ZONE = "schedule.frequency_in_zone";
const KEY_NEXT = "schedule.next";
const KEY_ONCE_AT = "schedule.once_at";
const KEY_STOPPED = "schedule.stopped";
const noticeKind = (s: ScheduleFormNoticeSeverity): "" | "err" | "warn" =>
  s === ScheduleFormNoticeSeverity.ERROR ? "err" : s === ScheduleFormNoticeSeverity.WARN ? "warn" : "";
const unreadDot = (label: string) => <i className="mark unread schedule-unread-dot" role="img" aria-label={label} />;

function Field({ name, value, onClick, disabled }: { name: string; value: ReactNode; onClick?: () => void; disabled?: boolean }) {
  return onClick
    ? <button className="row schedule-field" disabled={disabled} onClick={onClick}><span>{name}</span><span className="v">{value}</span>{!disabled && <ChevronRight className="chev" />}</button>
    : <div className="row schedule-field"><span>{name}</span><span className="v">{value}</span></div>;
}

function ChoiceRow({ label, sub, hint, selected, disabled, danger, onClick }: {
  label: string; sub?: string; hint?: string; selected?: boolean; disabled?: boolean; danger?: boolean; onClick: () => void;
}) {
  return (
    <button className={"mi" + (disabled ? " dis" : "") + (danger ? " danger" : "")} disabled={disabled} onClick={onClick}>
      <div className="mt">{label}{sub && <div className="md">{sub}</div>}</div>
      {selected ? <span className="ck"><Check /></span> : hint ? <span className="mi-hint">{hint}</span> : null}
    </button>
  );
}

/** A row whose value is set in it: its name, then the control at its end. A tap anywhere on it goes to the control. */
function InputRow({ name, children }: { name: string; children: ReactNode }) {
  return <label className="row input-row"><span className="row-name">{name}</span>{children}</label>;
}

/** One of a few at the end of a row: what is chosen, in the system's own menu. */
function PickValue({ label, value, disabled, options, onPick }: { label: string; value: string; disabled: boolean; options: [string, string][]; onPick: (value: string) => void }) {
  return (
    <span className="pick-value">
      <select aria-label={label} disabled={disabled} value={value} onChange={(e) => onPick(e.target.value)}>
        {options.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select>
      <ChevronDown />
    </span>
  );
}

function FullAccessAlert({ vm, onCancel, onConfirm }: { vm: ScheduleFormViewModel; onCancel: () => void; onConfirm: () => void }) {
  return <Alert title={renderText(vm.fullAccessConfirmTitle)} text={renderText(vm.fullAccessConfirmBody)} ok={renderText(vm.fullAccessConfirmAction)} danger onCancel={onCancel} onOk={onConfirm} />;
}

// --- Browser WASM Intl timezone & DST resolution (WASM builds lack tzdata) ---

const zoneFormatters = new Map<string, Intl.DateTimeFormat>();
function zonePartsFormatter(zone: string): Intl.DateTimeFormat {
  let fmt = zoneFormatters.get(zone);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat("en-CA", {
      timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit",
      hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
    });
    zoneFormatters.set(zone, fmt);
  }
  return fmt;
}

export function isValidZone(zone: string): boolean {
  const z = zone.trim();
  if (!z) return false;
  try { zonePartsFormatter(z); return true; } catch { return false; }
}

function zoneWallParts(ms: number, zone: string) {
  const out: Record<string, number> = {};
  for (const part of zonePartsFormatter(zone).formatToParts(new Date(ms))) {
    if (part.type !== "literal") out[part.type] = Number(part.value);
  }
  return { year: out.year, month: out.month, day: out.day, hour: out.hour === 24 ? 0 : out.hour, minute: out.minute, second: out.second };
}

const pad2 = (n: number) => String(n).padStart(2, "0");

export function formatZonedDate(ms: bigint | number, zone: string): string {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0 || !isValidZone(zone)) return "";
  const p = zoneWallParts(n, zone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}`;
}

export function formatZonedDatetimeLocal(ms: bigint | number, zone: string): string {
  const n = Number(ms);
  if (!Number.isFinite(n) || n <= 0 || !isValidZone(zone)) return "";
  const p = zoneWallParts(n, zone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}T${pad2(p.hour)}:${pad2(p.minute)}`;
}

export function resolveZonedWall(dateStr: string, timeStr: string, zone: string, second = 0): { valid: boolean; ms?: bigint; gap?: boolean } {
  const dm = /^(\d{4})-(\d{2})-(\d{2})$/.exec(dateStr.trim()), tm = /^(\d{2}):(\d{2})$/.exec(timeStr.trim()), z = zone.trim();
  if (!dm || !tm || !isValidZone(z) || !Number.isInteger(second) || second < 0 || second > 59) return { valid: false };
  const year = Number(dm[1]), month = Number(dm[2]), day = Number(dm[3]), hour = Number(tm[1]), minute = Number(tm[2]);
  const check = new Date(Date.UTC(year, month - 1, day));
  if (check.getUTCFullYear() !== year || check.getUTCMonth() + 1 !== month || check.getUTCDate() !== day || hour < 0 || hour > 23 || minute < 0 || minute > 59) {
    return { valid: false };
  }
  const utcWall = Date.UTC(year, month - 1, day, hour, minute, second);
  const offsetAt = (probeMs: number) => {
    const p = zoneWallParts(probeMs, z);
    return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - probeMs;
  };
  const cand = utcWall - offsetAt(utcWall - offsetAt(utcWall));
  const matchesWall = (ms: number) => {
    const p = zoneWallParts(ms, z);
    return p.year === year && p.month === month && p.day === day && p.hour === hour && p.minute === minute && p.second === second;
  };
  if (!matchesWall(cand)) return { valid: true, gap: true };
  // Prefer the earlier instant when a DST fall-back repeats the same wall time.
  let best = cand;
  for (const offset of [3600_000, 1800_000]) {
    const earlier = cand - offset;
    if (matchesWall(earlier) && earlier < best) best = earlier;
  }
  return { valid: true, ms: BigInt(best), gap: false };
}

const weekdayFormatters = new Map<string, Intl.DateTimeFormat>();

function weekdayShortLabel(day: number): string {
  const loc = l10n.localeStore.snapshot();
  let fmt = weekdayFormatters.get(loc);
  if (!fmt) {
    if (weekdayFormatters.size >= 16) weekdayFormatters.clear();
    fmt = new Intl.DateTimeFormat(loc, { weekday: "short", timeZone: "UTC" });
    weekdayFormatters.set(loc, fmt);
  }
  return fmt.format(new Date(Date.UTC(2024, 0, 7 + (day % 7))));
}

function runStatusIcon(status: ScheduleRunStatus, manual: boolean) {
  if (status === ScheduleRunStatus.RUNNING || status === ScheduleRunStatus.DISPATCHING || status === ScheduleRunStatus.QUEUED) return <LoaderCircle className="spin" />;
  if (status === ScheduleRunStatus.FAILED || status === ScheduleRunStatus.CANCELLED || status === ScheduleRunStatus.INTERRUPTED) return <X />;
  if (status === ScheduleRunStatus.COMPLETED) return manual ? <Check /> : null;
  return null;
}

// --- List & Menu ---

export interface ScheduleListActions {
  onSelectTask(machineId: string, taskId: string): void;
  onOpenRun(machineId: string, taskId: string, runId: string, sessionId: string): void;
  onMarkAllRead(): void;
  onMarkRead(machineId: string, taskId: string): void;
  onMarkUnread(machineId: string, taskId: string, leaving?: boolean): void;
  onOperate(machineId: string, taskId: string, op: ScheduleOperationKind): void;
  onRetryMachine(machineId: string): void;
}

const MENU_OPS: Partial<Record<ScheduleMenuItemKind, ScheduleOperationKind>> = {
  [ScheduleMenuItemKind.RUN_NOW]: ScheduleOperationKind.RUN,
  [ScheduleMenuItemKind.PAUSE]: ScheduleOperationKind.PAUSE,
  [ScheduleMenuItemKind.RESUME]: ScheduleOperationKind.RECOVER,
};

function scheduleMenuItemIcon(kind: ScheduleMenuItemKind): ReactNode {
  switch (kind) {
    case ScheduleMenuItemKind.RUN_NOW:
    case ScheduleMenuItemKind.RESUME:
      return <PlayMenuIcon />;
    case ScheduleMenuItemKind.PAUSE:
      return <PauseIcon />;
    case ScheduleMenuItemKind.MARK_READ:
      return <Check />;
    case ScheduleMenuItemKind.MARK_UNREAD:
      return <UnreadDotIcon />;
    case ScheduleMenuItemKind.DELETE:
      return <TrashIcon />;
    default:
      return null;
  }
}

export function ScheduleMenu({
  title, subtitle, actions, mutation, anchor, onClose,
  onOperate, onMarkRead, onMarkUnread, onRetryMutation, onAbandonMutation,
}: {
  title: string; subtitle: string; actions?: ScheduleTaskActionsView;
  mutation?: ScheduleMutationView; anchor?: React.RefObject<HTMLElement | null>; onClose: () => void;
  onOperate: (op: ScheduleOperationKind) => void; onMarkRead: () => void; onMarkUnread: () => void;
  onRetryMutation?: () => void; onAbandonMutation?: () => void;
}) {
  const [deleting, setDeleting] = useState(false);
  const busy = !!mutation?.busy;
  if (deleting) {
    return (
      <Alert title={t("schedule.delete_task_schedules")} text={t("schedule.stops_automatic_runs_existing_conversations_remain")} ok={t("schedule.delete")} danger
        onCancel={() => !busy && setDeleting(false)} onOk={() => { setDeleting(false); onOperate(ScheduleOperationKind.CANCEL); onClose(); }} />
    );
  }
  const groups: Array<Array<{ kind: ScheduleMenuItemKind; group: number; cls: string; enabled: boolean; text: string; sub: string }>> = [];
  for (const item of actions?.menuItems ?? []) {
    const cls = "mi" + (item.kind === ScheduleMenuItemKind.DELETE ? " danger" : "") + (!item.enabled ? " dis" : "");
    const row = { kind: item.kind, group: item.group, cls, enabled: item.enabled, text: renderText(item.label), sub: renderText(item.noteText) };
    if (!groups.length || groups.at(-1)![0].group !== item.group) groups.push([row]);
    else groups.at(-1)!.push(row);
  }
  const trigger = (kind: ScheduleMenuItemKind) => {
    if (kind === ScheduleMenuItemKind.DELETE) { setDeleting(true); return; }
    onClose();
    if (kind === ScheduleMenuItemKind.MARK_READ) onMarkRead();
    else if (kind === ScheduleMenuItemKind.MARK_UNREAD) onMarkUnread();
    else if (MENU_OPS[kind] !== undefined) onOperate(MENU_OPS[kind]!);
  };
  return (
    <Sheet onClose={() => !busy && onClose()} className="menu schedule-menu" anchor={anchor}>
      <div className="menu-info"><b>{title}</b>{subtitle}</div>
      {groups.map((group, gi) => (
        <div className="list" role="menu" key={gi}>
          {group.map((row) => (
            <button key={row.kind} className={row.cls} role="menuitem" disabled={!row.enabled} onClick={() => trigger(row.kind)}>
              <div className="mt">{row.text}{row.sub && <div className="md">{row.sub}</div>}</div>
              {scheduleMenuItemIcon(row.kind)}
            </button>
          ))}
        </div>
      ))}
      {mutation?.frozen && <ScheduleMutationBanner mutation={mutation} onRetry={onRetryMutation} onAbandon={onAbandonMutation} />}
    </Sheet>
  );
}

function findArgNode(node: Text | undefined, name: string): Text | undefined {
  const hit = node?.args.find((a) => a.name === name);
  return hit?.value.case === "textValue" ? hit.value.value : undefined;
}

function unwrapFrequency(node?: Text): Text | undefined {
  if (node?.key === KEY_FREQ_IN_ZONE) {
    return findArgNode(node, "frequency") ?? node;
  }
  return node;
}

/** How each group's row looks: its class, and the state in its leading column. */
const ROW: Partial<Record<ScheduleDisplayGroup, { cls: string; mark?: string; label?: () => string }>> = {
  [ScheduleDisplayGroup.ATTENTION]: { cls: "attention", mark: "wait", label: () => t("schedule.needs_your_attention") },
  [ScheduleDisplayGroup.RUNNING]: { cls: "running", mark: "run", label: () => t("schedule.running") },
  [ScheduleDisplayGroup.FRESH]: { cls: "fresh", mark: "unread", label: () => t("home.new_results") },
  [ScheduleDisplayGroup.UPCOMING]: { cls: "upcoming" },
  [ScheduleDisplayGroup.ENDED]: { cls: "ended" },
};

const TILE_LONG_PRESS_MS = 420;

function ScheduleCliIcon({ cli }: { cli: Agent }) {
  if (cli !== Agent.UNSPECIFIED) {
    return <AgentMark agent={cli} named />;
  }
  return <Clock />;
}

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
  return (
    <div className={isSelected ? "schedule-row-wrap schedule-selected" : "schedule-row-wrap"} ref={wrap}>
      <button className={rowCls}
        onContextMenu={(e) => { if (hasMenu && matchMedia("(min-width: 900px)").matches) { e.preventDefault(); setMenuOpen(true); } }}
        onClick={() => (run?.canOpenSession ? actions.onOpenRun(item.machineId, item.taskId, run.runId, run.sessionId) : actions.onSelectTask(item.machineId, item.taskId))}>
        <span className={"sr-ic" + icTone} aria-label={item.disconnected ? t("list_state.unlinked") : look?.label?.()}>
          <ScheduleCliIcon cli={item.cli} />
        </span>
        <span className="sm">
          <span className="row1"><b>{item.title}</b>{item.repeats && <i className="sched-rep" role="img" aria-label={t("schedule.repeats")}><Repeat /></i>}{time && <span>{time}</span>}</span>
          {(lead || preview) && <span className="pv">{lead && <strong>{lead}</strong>}{lead && preview && " · "}{preview}</span>}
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
  const timerRef = useRef(undefined as ReturnType<typeof setTimeout> | undefined);
  const startRef = useRef<{ x: number; y: number } | null>(null);
  const consumedRef = useRef(false);
  const [menuRect, setMenuRect] = useState<TilePopoverMenuRect | null>(null);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const clearPress = () => {
    if (timerRef.current) {
      clearTimeout(timerRef.current);
      timerRef.current = undefined;
    }
    startRef.current = null;
  };

  const openTileMenu = (el: HTMLElement | null) => {
    if (!el) return;
    const r = el.getBoundingClientRect();
    setMenuRect({ left: r.left, top: r.top, bottom: r.bottom, width: r.width, height: r.height });
  };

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
    label: renderText(item.label),
    note: renderText(item.noteText) || undefined,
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

  return (
    <div className={isFull ? "sched-tile-wrap span-full" : "sched-tile-wrap"}>
      <button
        ref={btnRef}
        aria-label={a11yStr}
        type="button"
        className={buildCls(false, menuOpen)}
        onPointerDown={(e) => {
          if (e.pointerType === "mouse" && e.button !== 0) return;
          consumedRef.current = false;
          if (!hasMenu || e.pointerType === "mouse") return;
          const target = e.currentTarget;
          startRef.current = { x: e.clientX, y: e.clientY };
          clearTimeout(timerRef.current);
          timerRef.current = setTimeout(() => {
            timerRef.current = undefined;
            consumedRef.current = true;
            openTileMenu(target);
          }, TILE_LONG_PRESS_MS);
        }}
        onPointerMove={(e) => {
          const s = startRef.current;
          if (!s || !timerRef.current) return;
          if (Math.hypot(e.clientX - s.x, e.clientY - s.y) > 10) clearPress();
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
          if (consumedRef.current) {
            consumedRef.current = false;
            return;
          }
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
            <button type="button" tabIndex={-1} aria-label={a11yStr} className={buildCls(true, false)}>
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
        <span className="sm">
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
      {!vm.anyMachineSupported && unsupportedStr && <Banner kind="warn">{unsupportedStr}</Banner>}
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
    onOpenRun: (mid, tid, runId, sessionId) => { host.scheduleRunOpenedFromList = sessionId; host.scheduleDetailOpenRun(mid, tid, runId); },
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

// --- Timing Sheet ---

export type TimingUpdatePatch = Omit<Parameters<CoreHost["scheduleFormUpdateTiming"]>[0], "formKey">;

export function TimingSheetView({ draft, mutation, editable = true, onUpdate, onRetryMutation, onAbandonMutation, onApplied, onClose }: {
  draft: ScheduleTimingDraftView; mutation?: ScheduleMutationView; editable?: boolean; onUpdate: (patch: TimingUpdatePatch) => void;
  onRetryMutation?: () => void; onAbandonMutation?: () => void; onApplied?: () => void; onClose: () => void;
}) {
  const [zoneValid, setZoneValid] = useState(() => isValidZone(draft.zone));
  const [onceLocal, setOnceLocal] = useState(() =>
    draft.atMs > 0n && isValidZone(draft.zone)
      ? formatZonedDatetimeLocal(draft.atMs, draft.zone)
      : draft.date && draft.time
        ? `${draft.date}T${draft.time}`
        : draft.date || "",
  );
  const [atDirty, setAtDirty] = useState(false);
  const [untilLocal, setUntilLocal] = useState(() =>
    draft.untilMs > 0n
      ? formatZonedDatetimeLocal(draft.untilMs, draft.zone)
      : draft.untilDate && draft.untilDefaultTime
        ? `${draft.untilDate}T${draft.untilDefaultTime}`
        : "",
  );
  const [untilDirty, setUntilDirty] = useState(false);
  const openSeq = useRef(draft.appliedSeq);

  useEffect(() => { setZoneValid(isValidZone(draft.zone)); }, [draft.zone]);
  useEffect(() => {
    if (draft.atMs > 0n && isValidZone(draft.zone)) {
      setOnceLocal(formatZonedDatetimeLocal(draft.atMs, draft.zone));
      setAtDirty(false);
    } else if (draft.date || draft.time) {
      setOnceLocal(draft.date && draft.time ? `${draft.date}T${draft.time}` : draft.date || "");
    }
  }, [draft.atMs, draft.date, draft.time, draft.zone]);
  useEffect(() => {
    if (draft.untilMs > 0n && isValidZone(draft.zone)) {
      setUntilLocal(formatZonedDatetimeLocal(draft.untilMs, draft.zone));
      setUntilDirty(false);
    }
  }, [draft.untilMs, draft.zone]);
  useEffect(() => {
    if (draft.untilMs === 0n && !draft.untilDate) {
      setUntilLocal("");
      setUntilDirty(false);
    } else if (draft.untilMs === 0n && !untilDirty && draft.untilDate && draft.untilDefaultTime) {
      setUntilLocal(`${draft.untilDate}T${draft.untilDefaultTime}`);
    }
  }, [draft.untilMs, draft.untilDate, draft.untilDefaultTime, untilDirty]);
  useEffect(() => {
    if (draft.appliedSeq > openSeq.current) {
      openSeq.current = draft.appliedSeq;
      onApplied?.();
    }
  }, [draft.appliedSeq, onApplied]);

  const kind = draft.kind || ScheduleTimingKind.DAILY;
  const errText = renderText(draft.timingError);
  const busy = !!mutation?.busy;
  const controlsDisabled = !editable || busy || !!mutation?.frozen;
  const changeZone = (nextZone: string) => {
    const ok = isValidZone(nextZone);
    setZoneValid(ok);
    if (ok && draft.atMs > 0n && !atDirty) { setOnceLocal(formatZonedDatetimeLocal(draft.atMs, nextZone)); }
    const anchorMs = draft.untilMs > 0n
      ? draft.untilMs
      : !untilDirty && draft.end === ScheduleTimingEnd.DATE && draft.untilDate && draft.untilDefaultTime
        ? resolveZonedWall(draft.untilDate, draft.untilDefaultTime, draft.zone, draft.untilDefaultSecond).ms
        : undefined;
    const resolvedDate = ok && !untilDirty && draft.end === ScheduleTimingEnd.DATE && anchorMs !== undefined ? formatZonedDate(anchorMs, nextZone) : undefined;
    if (resolvedDate && anchorMs !== undefined) { setUntilLocal(formatZonedDatetimeLocal(anchorMs, nextZone)); setUntilDirty(false); }
    onUpdate({ zone: nextZone, ...(resolvedDate && anchorMs !== undefined ? { untilDate: resolvedDate, untilMs: anchorMs } : {}) });
  };
  const apply = () => {
    const validZone = isValidZone(draft.zone);
    setZoneValid(validZone);
    let atMs: bigint | undefined;
    let atDstGap = false;
    if (kind === ScheduleTimingKind.ONCE) {
      if (!atDirty && draft.atMs > 0n) {
        atMs = draft.atMs;
      } else {
        const [oDate = "", oTime = ""] = onceLocal.split("T");
        const atRes = resolveZonedWall(oDate, oTime, draft.zone);
        atMs = atRes.ms;
        atDstGap = !!atRes.gap;
      }
    }
    let untilMs: bigint | undefined = draft.untilMs > 0n ? draft.untilMs : undefined;
    let untilDstGap = false;
    if (kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.DATE && (untilDirty || !untilMs)) {
      const [uDate = "", rawTime = ""] = untilLocal.split("T");
      const uTime = rawTime || draft.untilDefaultTime;
      const uSec = !rawTime || (!untilDirty && !untilMs) ? draft.untilDefaultSecond : 0;
      const res = resolveZonedWall(uDate, uTime, draft.zone, uSec);
      untilDstGap = !!res.gap;
      untilMs = res.ms;
    }
    onUpdate({
      expectedRevision: draft.timingRevision,
      ...(draft.showTimezone ? { zoneValid: validZone } : {}),
      ...(atMs !== undefined ? { atMs } : {}),
      atDstGap,
      ...(untilMs !== undefined ? { untilMs } : {}),
      untilDstGap,
      apply: true,
    });
  };
  const selectedJitter = draft.jitterOptions.find((o) => o.selected) ?? draft.jitterOptions[0];
  const doneLabel = renderText(draft.doneLabel);
  const jitterLabel = renderText(draft.jitterLabel);
  const kindOptions = [
    { value: String(ScheduleTimingKind.ONCE), label: t("schedule.once_schedules"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.DAILY), label: t("schedule.daily"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.WEEKLY), label: t("schedule.weekly_on"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.INTERVAL), label: t("schedule.every"), disabled: controlsDisabled },
  ];
  const unitOptions: [string, string][] = [
    [String(ScheduleIntervalUnit.MINUTES), t("schedule.minutes")], [String(ScheduleIntervalUnit.HOURS), t("schedule.hours")],
    [String(ScheduleIntervalUnit.DAYS), t("schedule.days")], [String(ScheduleIntervalUnit.SECONDS), t("schedule.seconds")],
  ];
  const endOptions: [string, string][] = [
    [String(ScheduleTimingEnd.NEVER), t("schedule.never")], [String(ScheduleTimingEnd.COUNT), t("schedule.after_a_run_count")], [String(ScheduleTimingEnd.DATE), t("schedule.end_date")],
  ];
  // What the time asked for means: how much later a run may start, how short an interval may be.
  const timeNote = renderText(draft.showJitter ? draft.jitterHint : draft.showIntervalHint ? draft.intervalHint : undefined);

  return (
    <Sheet onClose={() => !busy && onClose()} dirty={draft.dirty} title={t("schedule.when")}
      action={{ label: doneLabel, onClick: apply, disabled: !draft.timingDoneEnabled }}>
      {draft.showMutation && <ScheduleMutationBanner mutation={mutation} onRetry={onRetryMutation} onAbandon={onAbandonMutation} />}
      {errText && <Banner kind="err">{errText}</Banner>}
      <Segmented className="full even" label={t("schedule.frequency")} value={String(kind)} onChange={(v) => onUpdate({ kind: Number(v) as ScheduleTimingKind })} options={kindOptions} />
      {kind === ScheduleTimingKind.WEEKLY && (
        <div className="weekdays">
          {[1, 2, 3, 4, 5, 6, 7].map((d) => {
            const pressed = draft.weekdays.includes(d);
            return (
              <button key={d} disabled={controlsDisabled} aria-pressed={pressed} className={pressed ? "on" : ""}
                onClick={() => onUpdate({ replaceWeekdays: true, weekdays: pressed ? draft.weekdays.filter((x) => x !== d) : [...draft.weekdays, d] })}>
                {weekdayShortLabel(d)}
              </button>
            );
          })}
        </div>
      )}
      <div className="grp">
        {kind === ScheduleTimingKind.ONCE && (
          <InputRow name={t("schedule.date_and_time")}>
            <input type="datetime-local" disabled={controlsDisabled} value={onceLocal} onChange={(e) => {
              const v = e.target.value;
              setOnceLocal(v);
              setAtDirty(true);
              const [d = "", tm = ""] = v.split("T");
              onUpdate({ date: d, time: tm });
            }} />
          </InputRow>
        )}
        {(kind === ScheduleTimingKind.DAILY || kind === ScheduleTimingKind.WEEKLY) && (
          <InputRow name={t("schedule.time")}><input type="time" disabled={controlsDisabled} value={draft.time} onChange={(e) => onUpdate({ time: e.target.value })} /></InputRow>
        )}
        {kind === ScheduleTimingKind.INTERVAL && (
          <InputRow name={t("schedule.every")}>
            <input type="number" inputMode="numeric" min="1" step="1" disabled={controlsDisabled} value={draft.interval} onChange={(e) => onUpdate({ interval: e.target.value })} />
            <PickValue label={t("schedule.unit")} disabled={controlsDisabled} value={String(draft.unit || ScheduleIntervalUnit.HOURS)} options={unitOptions} onPick={(v) => onUpdate({ unit: Number(v) as ScheduleIntervalUnit })} />
          </InputRow>
        )}
        {draft.showJitter && draft.jitterOptions.length > 0 && (
          <InputRow name={jitterLabel}>
            <PickValue label={jitterLabel} disabled={controlsDisabled} value={String(selectedJitter.minutes)} options={draft.jitterOptions.map((o) => [String(o.minutes), renderText(o.label)])} onPick={(v) => onUpdate({ jitterMinutes: BigInt(v) })} />
          </InputRow>
        )}
        {kind === ScheduleTimingKind.DAILY && (
          <div className="row"><span className="row-name">{t("schedule.weekdays_only")}</span><Switch on={draft.workdays} disabled={controlsDisabled} label={t("schedule.weekdays_only")} onChange={(workdays) => onUpdate({ workdays })} /></div>
        )}
      </div>
      {timeNote && <p className="hint">{timeNote}</p>}
      {(kind !== ScheduleTimingKind.ONCE || draft.showTimezone) && (
        <div className="grp">
          {kind !== ScheduleTimingKind.ONCE && (
            <InputRow name={t("session.end")}>
              <PickValue label={t("session.end")} disabled={controlsDisabled} value={String(draft.end || ScheduleTimingEnd.NEVER)} options={endOptions} onPick={(v) => onUpdate({ end: Number(v) as ScheduleTimingEnd })} />
            </InputRow>
          )}
          {kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.COUNT && (
            <InputRow name={t("schedule.count")}><input type="number" inputMode="numeric" min="1" disabled={controlsDisabled} value={draft.count} onChange={(e) => onUpdate({ count: e.target.value })} /></InputRow>
          )}
          {kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.DATE && (
            <InputRow name={t("schedule.end_time")}>
              <input type="datetime-local" disabled={controlsDisabled} value={untilLocal} onChange={(e) => {
                const v = e.target.value;
                setUntilLocal(v); setUntilDirty(true);
                const [d = "", rawTime = ""] = v.split("T");
                const tm = rawTime || draft.untilDefaultTime;
                const sec = !rawTime ? draft.untilDefaultSecond : 0;
                const res = resolveZonedWall(d, tm, draft.zone, sec);
                onUpdate({ untilDate: d, ...(res.ms !== undefined ? { untilMs: res.ms } : {}) });
              }} />
            </InputRow>
          )}
          {draft.showTimezone && (
            <InputRow name={t("schedule.time_zone")}><input className="zone" aria-label={t("schedule.time_zone")} aria-invalid={!zoneValid} disabled={controlsDisabled} value={draft.zone} onChange={(e) => changeZone(e.target.value)} placeholder="Asia/Shanghai" /></InputRow>
          )}
        </div>
      )}
      <p className="hint">{t("schedule.tasks_do_not_run_while_the_computer_sleeps_or")}</p>
    </Sheet>
  );
}

function TimingSheetForm({ host, form, onApplied, onClose }: {
  host: CoreHost; form: ScheduleFormViewModel; onApplied?: () => void; onClose: () => void;
}) {
  if (!form.timing) return null;
  return (
    <TimingSheetView draft={form.timing} mutation={form.mutation} editable={form.editable}
      onUpdate={(patch) => host.scheduleFormUpdateTiming({ formKey: form.formKey, ...patch })}
      onRetryMutation={() => host.scheduleRetryMutation(form.machineId, form.taskId, form.formKey)}
      onAbandonMutation={() => host.scheduleAbandonMutation(form.machineId, form.taskId, form.formKey)}
      onApplied={onApplied} onClose={onClose} />
  );
}

// --- What a task runs with ---

const SCHEDULE_FORM_PICKER_KEY = "schedule-form";

function ScheduleProjectSheet({ host, vm, onBack, onClose }: { host: CoreHost; vm: ScheduleFormViewModel; onBack?: () => void; onClose: () => void }) {
  return (
    <ProjectPicker host={host} pickerKey={SCHEDULE_FORM_PICKER_KEY} machineId={vm.lockMachine ? vm.machineId : ""} onBack={onBack} onClose={onClose}
      onPick={(key) => { host.scheduleFormSelectProject(vm.formKey, key, ""); onClose(); }}
      onFolder={(machineId, path) => {
        const mid = machineId || vm.machineId;
        if (mid && host.remote) host.remote.draftMachines.set(path, mid);
        host.projectAdd(path, SCHEDULE_FORM_PICKER_KEY);
        host.scheduleFormSelectProject(vm.formKey, path, mid);
        onClose();
      }} />
  );
}

/** The project a task runs in, and the CLI that runs it. */
function WhereRows({ vm, onOpenProject, onSelectAgent }: { vm: ScheduleFormViewModel; onOpenProject: () => void; onSelectAgent?: (agent: Agent) => void }) {
  return (
    <>
      <Field name={t("schedule.project")} value={str(vm.projectName)} disabled={!vm.editable} onClick={onOpenProject} />
      {vm.hasProject && (
        <Field name="CLI" value={vm.availableAgents.length > 1 && onSelectAgent
          ? <Segmented label="CLI" value={String(vm.agent)} onChange={(v) => onSelectAgent(Number(v) as Agent)} options={vm.availableAgents.map((a) => ({ value: String(a.agent), label: a.displayName, disabled: !vm.editable }))} />
          : vm.agentName} />
      )}
    </>
  );
}

/** Which of a task's settings a sheet is about: the permissions, the model, where it runs, or a computer and all that depends on it. */
export type ScheduleConfigFocus = "mode" | "model" | "target" | "all";

/** Where the form is what gets saved the sheet only closes; where a task that exists is changed (`saves`) it asks for 保存. */
function ScheduleConfigSheet({ host, vm, focus, saves = false, onClose }: { host: CoreHost; vm: ScheduleFormViewModel; focus: ScheduleConfigFocus; saves?: boolean; onClose: () => void }) {
  const [picking, setPicking] = useState(false), [confirmFull, setConfirmFull] = useState(false), [all, setAll] = useState(false);
  const [role, setRole] = useState<OrchestratorRole | undefined>();
  const busy = !!vm.mutation?.busy, enabled = vm.editable && !busy && !vm.mutation?.frozen;
  const panel = vm.modelPanel, panelEnabled = enabled && !!panel?.panelEnabled, orch = panel?.orchestrator;
  const select = (patch: ModelSelectionPatch & { mode?: ApprovalMode }) => host.scheduleFormSelectModel(vm.formKey, patch);
  const submit = (fullAccess: boolean) => host.scheduleFormSubmit(vm.formKey, fullAccess);
  const close = () => { if (!busy) onClose(); };
  if (picking) return <ScheduleProjectSheet host={host} vm={vm} onBack={() => setPicking(false)} onClose={() => setPicking(false)} />;
  if (role && orch?.mode === OrchestratorPanelMode.DUAL_ROLE) {
    return (
      <Sheet onClose={close} dirty={saves && vm.hasUnsavedChanges} title="Orchestrator" back={() => setRole(undefined)}>
        <OrchestratorRoleEditor inSheet orch={orch} role={role} onRoleChange={setRole} enabled={panelEnabled} onSelect={select} />
      </Sheet>
    );
  }
  const models = panel?.models ?? [], shown = all ? models : models.filter((x) => !x.hiddenWhenFolded);
  const state = panel?.panelState, modelsErr = renderText(panel?.modelsError);
  const note = renderText(orch ? orch.fixedNote : panel?.effortNote);
  const retry = modelsErr && <Banner kind="err" action={t("common.retry")} onAction={() => host.scheduleFormRetryModels(vm.formKey)}>{modelsErr}</Banner>;
  const efforts = orch ? [] : panel?.effortChoices ?? [];
  return (
    <Sheet onClose={close} dirty={saves && vm.hasUnsavedChanges}
      title={focus === "mode" ? t("new_session.permissions") : focus === "target" ? t("schedule.run_in") : focus === "all" ? t("schedule.computer_and_model") : t("models.title")}
      action={saves
        ? { label: renderText(vm.submitLabel), disabled: !vm.canSubmit, onClick: () => (vm.requiresFullAccessConfirm ? setConfirmFull(true) : submit(false)) }
        : { label: t("common.done"), onClick: onClose }}>
      {saves && (
        <ScheduleMutationBanner mutation={vm.mutation} onRetry={() => host.scheduleRetryMutation(vm.machineId, vm.taskId, vm.formKey)} onAbandon={() => host.scheduleAbandonMutation(vm.machineId, vm.taskId, vm.formKey)} />
      )}
      {focus === "target" && <div className="grp"><WhereRows vm={vm} onOpenProject={() => setPicking(true)} onSelectAgent={(a) => host.scheduleFormSelectAgent(vm.formKey, a)} /></div>}
      {focus === "all" && !vm.lockMachine && vm.machineSelectable && vm.machineChoices.length > 1 && (
        <>
          <div className="fl">{t("common.machine")}</div>
          <div className="list">
            {vm.machineChoices.map((x) => (
              <ChoiceRow key={x.machineId} label={x.name} sub={renderText(x.note)} selected={x.selected} disabled={!enabled || !x.supported} onClick={() => host.scheduleFormSelectMachine(vm.formKey, x.machineId)} />
            ))}
          </div>
        </>
      )}
      {focus === "mode" && (
        <div className="list">
          {vm.modeChoices.map((x) => (
            <ChoiceRow key={x.mode} label={renderText(x.label)} sub={x.enabled ? "" : renderText(x.disabledReason)} selected={x.selected} disabled={!enabled || !x.enabled} danger={x.isDanger} onClick={() => select({ mode: x.mode })} />
          ))}
        </div>
      )}
      {focus !== "mode" && state === NewSessionModelPanelState.ERROR && retry}
      {focus !== "mode" && state === NewSessionModelPanelState.LOADING && <LoadingRow text={renderText(panel?.loadingText)} />}
      {focus !== "mode" && panel && state !== NewSessionModelPanelState.ERROR && state !== NewSessionModelPanelState.LOADING && (
        <>
          {orch && <OrchestratorControls orch={orch} enabled={panelEnabled} onOpenRole={setRole} onSelectModel={select} />}
          {efforts.length > 0 && (
            <>
              <div className="fl">{renderText(panel.effortTitle)}</div>
              <Segmented className="full even" label={t("models.effort")} value={panel.selectedEffort} onChange={(effort) => select({ effort })} options={efforts.map((v) => ({ value: v, label: v, disabled: !panelEnabled }))} />
            </>
          )}
          {/* The sheet's own title is 模型: the list says it again only to stand apart from what is over it. */}
          {(focus !== "model" || orch || efforts.length > 0) && <div className="fl">{t("models.title")}</div>}
          <div className="list">
            <ChoiceRow label={renderText(panel.defaultModelLabel)} selected={panel.defaultModelChecked} disabled={!panelEnabled} onClick={() => select({ model: "" })} />
            {shown.map((x) => <ChoiceRow key={x.slug} label={x.displayName || x.slug} hint={x.trailingHint} selected={x.checked} disabled={!panelEnabled} onClick={() => select({ model: x.slug })} />)}
            {shown.length < models.length && <button className="mi link-row" onClick={() => setAll(true)}><div className="mt">{t("models.all")}</div><ChevronDown className="chev" /></button>}
          </div>
          {note && <p className="hint">{note}</p>}
          {retry}
        </>
      )}
      {confirmFull && <FullAccessAlert vm={vm} onCancel={() => setConfirmFull(false)} onConfirm={() => { setConfirmFull(false); submit(true); }} />}
    </Sheet>
  );
}

// --- Detail View ---

function TaskNameDialog({ vm, onSetTitle, onSave, onClose }: { vm: ScheduleFormViewModel; onSetTitle: (title: string) => void; onSave: () => void; onClose: () => void }) {
  const why = renderText(vm.mutation?.error);
  return (
    <InputDialog
      title={t("schedule.rename_task")}
      label={t("schedule.task_name")}
      value={vm.title}
      note={t("schedule.saving_blank_uses_the_message_s_first_sentence")}
      error={why && t("settings.save_error", { reason: why })}
      busy={!!vm.mutation?.busy}
      editable={vm.editable}
      canSave={vm.canSubmit}
      save={renderText(vm.submitLabel)}
      onChange={onSetTitle}
      onSave={onSave}
      onClose={onClose}
    />
  );
}

export function ScheduleResultCard({ card, onOpenSession }: {
  card: ScheduleResultCardView; onOpenSession: (sessionId: string, runId: string, firstSeq: bigint) => void;
}) {
  const [expanded, setExpanded] = useState(false), [long, setLong] = useState(false), body = useRef<HTMLDivElement>(null);
  const fallback = !card.markdownBody ? renderText(card.fallbackReasonText) : "";
  const text = card.markdownBody || fallback;
  useEffect(() => {
    const el = body.current;
    if (!el) return;
    const measure = () => {
      const children = [...el.children] as HTMLElement[];
      children.forEach((c) => { c.hidden = false; c.classList.remove("schedule-first-block-clipped"); });
      if (expanded || matchMedia("(min-width: 900px)").matches) { setLong(false); return; }
      const limit = (parseFloat(getComputedStyle(el).lineHeight) || 24) * 8;
      el.style.setProperty("--schedule-result-limit", `${limit}px`);
      let height = 0, cut = false;
      for (const [index, child] of children.entries()) {
        height += child.getBoundingClientRect().height + (parseFloat(getComputedStyle(child).marginTop) || 0);
        if (height > limit) cut = true;
        child.hidden = cut && index > 0;
        if (cut && index === 0) child.classList.add("schedule-first-block-clipped");
      }
      setLong(cut);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text, expanded]);

  return (
    <section className="schedule-result">
      <div className="schedule-result-head">
        {card.unreadOnEntry && unreadDot(t("schedule.unread_on_entry"))}
        <span>{renderText(card.timeText)}</span>
        {card.showConversationAction && (
          <button onClick={() => onOpenSession(card.sessionId, card.runId, card.firstSeq)}>{t("schedule.conversation")}<ChevronRight /></button>
        )}
      </div>
      {card.resultTitle && <h4>{card.resultTitle}</h4>}
      {text && (
        <>
          <div className="ai" ref={body}>
            {!card.markdownBody ? <p className="preline">{fallback}</p> : <Markdown doc={card.markdownDocument} text={card.markdownBody} />}
          </div>
          {long && !expanded && <button className="schedule-expand" onClick={() => setExpanded(true)}>{t("markdown.expand")}<ChevronDown /></button>}
        </>
      )}
      {!text && card.resultLoading && <LoadingRow text={t("projects.reading_directory")} />}
    </section>
  );
}

export interface ScheduleDetailActions {
  onBack(): void;
  onOperate(op: ScheduleOperationKind): void;
  onMarkRead(): void;
  onMarkUnread(): void;
  onOpenSession(sessionId: string, runId?: string, firstSeq?: bigint): void;
  onShowLatestResult(): void;
  onToggleQuietGroup(groupKey: string): void;
  onShowAllRuns(): void;
  onOpenRun(runId: string): void;
  onSetNotify(value: boolean): void;
  onRetryMachine(): void;
  onOpenEdit(mode: ScheduleFormMode): void;
  onRetryMutation(): void;
  onAbandonMutation(): void;
  onOpenMachineSettings?(agent?: Agent): void;
}

export function ScheduleDetailView({ vm, actions }: { vm: ScheduleDetailViewModel; actions: ScheduleDetailActions }) {
  const [menuOpen, setMenuOpen] = useState(false), moreRef = useRef<HTMLButtonElement>(null);
  if (vm.loading && !vm.found) {
    return (
      <div className="page schedules-page schedule-detail">
        <NavBar title={t("queue.android_scheduled")} onBack={actions.onBack} />
        <div className="body schedule-body"><p className="home-note" data-late="1"><LoaderCircle className="spin" />{t("schedule.reading_tasks")}</p></div>
      </div>
    );
  }
  if (!vm.found) {
    const notFoundStr = str(vm.notFoundText);
    return (
      <div className="page schedules-page schedule-detail">
        <NavBar title={t("queue.android_scheduled")} onBack={actions.onBack} />
        <div className="body schedule-body">
          <p className="home-note">
            {notFoundStr}
            {vm.canRetryMachineList && <> <button className="link" onClick={actions.onRetryMachine}>{t("common.retry")}</button></>}
          </p>
        </div>
      </div>
    );
  }
  const machineErr = str(vm.machineError), takeover = vm.takeover;
  const isRedundantOnceSub = unwrapFrequency(vm.timingText)?.key === KEY_ONCE_AT && vm.subtitle?.join[1]?.key === KEY_NEXT;
  const headerSub = str((vm.attention?.show && vm.subtitle?.key === KEY_STOPPED) || isRedundantOnceSub ? vm.timingText : vm.subtitle);
  const readOnlyStr = str(vm.readOnlyNotice);
  const attnMsgStr = str(vm.attention?.message);
  const attnActStr = str(vm.attention?.primaryActionLabel);
  const activeStatusStr = str(vm.activeRun?.statusText);
  const earlierCountStr = str(vm.earlierCountText);
  const viewAllStr = str(vm.viewAllText);
  const timingValStr = str(vm.timingText);
  const limitsValStr = str(vm.limitsText);
  const targetLblStr = str(vm.targetLabel);
  const targetValStr = str(vm.targetValue);
  const permValStr = str(vm.permissionsText);
  const creationFootStr = str(vm.creationFooter);
  const sepIdx = creationFootStr.lastIndexOf(" · ");
  const takeoverStr = str(takeover?.label);
  const menuSubStr = str(vm.menuSubtitle);
  const canEditDef = !!vm.actions?.canEditDefinition;
  const canRename = !!vm.actions?.canRename;
  const canToggleNotify = !!vm.actions?.canToggleNotify;
  const showEnableCli = !!vm.attention?.showEnableCliAction && !!actions.onOpenMachineSettings;
  const showRecover = !!vm.attention?.showPrimaryAction;
  const stoppedLeadStr = vm.stopped ? str(vm.stoppedLead) : "";
  const subtitleRestStr = stoppedLeadStr ? str(vm.detailSubtitleRest) : headerSub;
  const runNowItem = vm.actions?.menuItems.find((m) => m.kind === ScheduleMenuItemKind.RUN_NOW);
  const runNowLabelStr = str(runNowItem?.label);
  const repeatBadge = vm.repeats ? <i className="sched-rep inline" role="img" aria-label={t("schedule.repeats")}><Repeat /></i> : null;
  const moreCls = menuOpen ? "more open" : "more";

  return (
    <div className="page schedules-page schedule-detail">
      <NavBar
        title={<>{vm.title}{repeatBadge}</>}
        sub={(stoppedLeadStr || subtitleRestStr) ? (
          <>
            {stoppedLeadStr && <span className="warn-txt">{stoppedLeadStr}</span>}
            {stoppedLeadStr && subtitleRestStr ? " · " : ""}
            {subtitleRestStr}
          </>
        ) : undefined}
        onBack={actions.onBack}
        right={
          <span className="sd-nav-right">
            {runNowItem && (
              <button
                type="button"
                className="mini sd-run-mini"
                disabled={!runNowItem.enabled}
                onClick={() => { actions.onOperate(ScheduleOperationKind.RUN); }}
              >
                {runNowLabelStr}
              </button>
            )}
            <button ref={moreRef} className={moreCls} aria-expanded={menuOpen} onClick={() => { setMenuOpen(true); }} aria-label={t("common.ios_more")}><Ellipsis /></button>
          </span>
        }
      />
      <div className="body schedule-body schedule-detail-body">
        <div className="schedule-detail-content">
          <div className="sd-head">
            <h3>{vm.title}{repeatBadge}</h3>
            {(stoppedLeadStr || subtitleRestStr) && (
              <div className="sd-sub">
                {stoppedLeadStr && <span className="warn-txt">{stoppedLeadStr}</span>}
                {stoppedLeadStr && subtitleRestStr ? " · " : ""}
                {subtitleRestStr}
              </div>
            )}
          </div>
          {machineErr && <Banner kind="err" action={vm.canRetryMachineList ? t("common.retry") : undefined} onAction={actions.onRetryMachine}>{machineErr}</Banner>}
          {vm.readOnly && readOnlyStr && <Banner>{readOnlyStr}</Banner>}
          <ScheduleMutationBanner mutation={vm.mutation} onRetry={actions.onRetryMutation} onAbandon={actions.onAbandonMutation} />
          {vm.attention?.show && (
            <div className="schedule-attention" role="status">
              <span className="schedule-attention-msg">
                <span className="ban-ic is-wt" aria-hidden="true">
                  <ExclamationMark />
                </span>
                <span>{attnMsgStr}</span>
              </span>
              {(showEnableCli || showRecover) && (
                <div className="schedule-attention-acts">
                  {showRecover && (
                    <button type="button" className="btn pri sm schedule-recover-btn" disabled={!vm.attention.primaryActionEnabled} onClick={() => actions.onOperate(ScheduleOperationKind.RECOVER)}>
                      {attnActStr}
                    </button>
                  )}
                  {showEnableCli && (
                    <button type="button" className={showRecover ? "link" : "btn pri sm schedule-recover-btn"} onClick={() => actions.onOpenMachineSettings!(vm.attention?.disabledAgent || undefined)}>
                      {t("schedule.enable_cli")}
                    </button>
                  )}
                </div>
              )}
            </div>
          )}
          {vm.activeRun?.hasActive && (
            <div className="schedule-result schedule-running">
              <div className="schedule-result-head">
                {vm.activeRun.waiting ? <i className="tab-dot wait" aria-hidden="true" /> : <LoaderCircle className="spin" />}
                <span>{activeStatusStr}</span>
                {vm.activeRun.canOpenSession && vm.activeRun.sessionId && (
                  <button onClick={() => actions.onOpenSession(vm.activeRun!.sessionId, vm.activeRun!.runId, vm.activeRun!.firstSeq)}>{t("schedule.conversation")}<ChevronRight /></button>
                )}
              </div>
            </div>
          )}
          {vm.resultCard?.hasResult && (
            <>
              <div className="label">
                <span>{str(vm.latestResultTitle)}</span>
                {vm.resultCard.hasNewerResult && <button type="button" className="sec-act" onClick={actions.onShowLatestResult}>{t("home.new_results")}</button>}
              </div>
              <ScheduleResultCard card={vm.resultCard} onOpenSession={actions.onOpenSession} />
            </>
          )}

          {(vm.earlierGroups.length > 0 || vm.emptyHistory) && (
            <section className="schedule-history">
              <div className="label"><span>{str(vm.earlierTitle)}</span><span>{earlierCountStr}</span></div>
              <div className="schedule-runs">
                {vm.emptyHistory && <p className="schedule-none">{str(vm.emptyHistoryText)}</p>}
                {vm.earlierGroups.map((g) => {
                  if (g.foldedQuiet && !g.expanded) {
                    const foldedTitleStr = str(g.foldedTitle);
                    const foldedSumStr = str(g.foldedSummary);
                    return (
                      <button key={g.groupKey} className="schedule-run" onClick={() => actions.onToggleQuietGroup(g.groupKey)}>
                        <span className="schedule-run-text"><span className="quiet">{foldedTitleStr}</span><small>{foldedSumStr}</small></span>
                        <Exp up={g.expanded} />
                      </button>
                    );
                  }
                  return g.runs.map((r) => {
                    const runTimeStr = str(r.timeText);
                    const runSumStr = str(r.summaryText);
                    const isFailed = r.status === ScheduleRunStatus.FAILED || r.status === ScheduleRunStatus.CANCELLED || r.status === ScheduleRunStatus.INTERRUPTED;
                    const runCls = isFailed ? "schedule-run failed" : "schedule-run";
                    return (
                      <button key={r.runId} className={runCls} disabled={!r.canOpenSession} onClick={() => r.canOpenSession && actions.onOpenRun(r.runId)}>
                        <span className="schedule-run-head">
                          {r.unreadOnEntry ? unreadDot(t("schedule.unread_on_entry")) : isFailed ? runStatusIcon(r.status, r.manual) : null}
                          <time>{runTimeStr}</time>
                        </span>
                        <small className={r.notified ? "" : "quiet"}>{runSumStr}</small>
                      </button>
                    );
                  });
                })}
                {vm.hasMoreEarlierRuns && !vm.showAllRuns && <button className="schedule-more" onClick={actions.onShowAllRuns}>{viewAllStr}</button>}
              </div>
            </section>
          )}

          <div className="label">
            <span>{t("schedule.what_should_the_agent_do")}</span>
            <button type="button" className="link sec-act" disabled={!canEditDef} onClick={() => { actions.onOpenEdit(ScheduleFormMode.EDIT_MESSAGE); }}>{t("tools.android_edit")}</button>
          </div>
          <div className="grp schedule-prompt-card">
            <ScheduleText text={vm.message} key={vm.message} />
          </div>

          <div className="label"><span>{t("common.settings")}</span></div>
          <section className="grp schedule-spec">
            <Field name={t("schedule.when")} value={timingValStr} disabled={!canEditDef} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_TIMING)} />
            <Field name={t("schedule.notify_on_completion")} value={<Switch on={vm.notifyOnFinish} disabled={!canToggleNotify} onChange={actions.onSetNotify} label={t("schedule.notify_on_completion")} />} />
            {vm.hasLimits && <Field name={t("session.end")} value={limitsValStr} disabled={!canEditDef} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_TIMING)} />}
            <Field name={targetLblStr} value={targetValStr}
              disabled={vm.targetType === ScheduleTargetType.NEW_SESSION ? !canEditDef : !vm.canOpenTargetSession}
              onClick={() => (vm.targetType === ScheduleTargetType.NEW_SESSION ? actions.onOpenEdit(ScheduleFormMode.EDIT_TARGET) : vm.canOpenTargetSession && actions.onOpenSession(vm.targetSessionId))} />
            <Field name={t("new_session.permissions")} value={<span className={vm.permissionsIsDanger ? "red" : ""}>{permValStr}</span>}
              disabled={!vm.canEditPermissions} onClick={vm.canEditPermissions ? () => actions.onOpenEdit(ScheduleFormMode.EDIT_MODE) : undefined} />
            <Field name={t("schedule.task_name")} value={<span className="task-title">{vm.taskName}</span>} disabled={!canRename} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_RENAME)} />
          </section>

          {creationFootStr && (
            <p className="foot">
              {0 <= sepIdx ? (
                <>
                  {creationFootStr.slice(0, sepIdx + 3)}
                  <span className="nowrap">{creationFootStr.slice(sepIdx + 3)}</span>
                </>
              ) : creationFootStr}
            </p>
          )}
          {takeover?.hasTakeover && (
            <p className="foot">{takeover.sessionId ? <button className="link" onClick={() => actions.onOpenSession(takeover.sessionId)}>{takeoverStr}</button> : takeoverStr}</p>
          )}
        </div>
      </div>
      {menuOpen && (
        <ScheduleMenu title={vm.title} subtitle={menuSubStr} actions={vm.actions} mutation={vm.mutation} anchor={moreRef} onClose={() => setMenuOpen(false)}
          onOperate={actions.onOperate} onMarkRead={actions.onMarkRead} onMarkUnread={actions.onMarkUnread}
          onRetryMutation={actions.onRetryMutation} onAbandonMutation={actions.onAbandonMutation} />
      )}
    </div>
  );
}

export function ScheduleDetail({ remote, machineId, id, go, onBack }: { remote: Remote; machineId: string; id: string; go: Go; onBack: () => void }) {
  const host = useCoreHost(remote, go);
  const [earlierLimit, setEarlierLimit] = useState(5);
  const baseVm = useScheduleDetailView(host, machineId, id, earlierLimit);
  const vm = !baseVm.showAllRuns && baseVm.hasMoreEarlierRuns && baseVm.totalEarlierRuns === earlierLimit + 1
    ? host.viewScheduleDetail(machineId, id, baseVm.totalEarlierRuns)
    : baseVm;
  const [editMode, setEditMode] = useState<ScheduleFormMode | 0>(0);
  const [editFormKey, setEditFormKey] = useState("");
  const editForm = useScheduleFormView(host, editFormKey);

  useEffect(() => {
    setEarlierLimit(5);
    host.scheduleDetailOpen(machineId, id);
    return () => host.scheduleDetailClose(machineId, id);
  }, [host, machineId, id]);
  useEffect(() => host.onScheduleFormOpenTiming("", (formKey) => {
    if (formKey.startsWith(`edit:${machineId}/${id}`)) { setEditFormKey(formKey); setEditMode(ScheduleFormMode.EDIT_TIMING); }
  }), [host, machineId, id]);
  useEffect(() => (editFormKey ? host.onScheduleFormClose(editFormKey, () => { setEditMode(0); setEditFormKey(""); }) : undefined), [host, editFormKey]);

  const closeEdit = () => { if (editFormKey) host.scheduleFormClose(editFormKey, true); setEditMode(0); setEditFormKey(""); };
  const detailActions: ScheduleDetailActions = {
    onBack,
    onOperate: (op) => host.scheduleOperate(machineId, id, op),
    onMarkRead: () => host.scheduleMarkRead([{ machineId, taskId: id }]),
    onMarkUnread: () => host.scheduleMarkUnread(machineId, id, true),
    onOpenSession: (sid, runId = "") => { if (sid) { if (runId && (vm.resultCard?.runId === runId || vm.activeRun?.runId === runId)) host.scheduleDetailOpenRun(machineId, id, runId); else go(routeForSession(sid)); } },
    onShowLatestResult: () => host.scheduleDetailShowLatestResult(machineId, id),
    onToggleQuietGroup: (gk) => host.scheduleDetailToggleQuietGroup(machineId, id, gk),
    onShowAllRuns: () => { host.scheduleDetailShowAllRuns(machineId, id, true); setEarlierLimit(Math.max(100, vm.totalEarlierRuns)); },
    onOpenRun: (runId) => host.scheduleDetailOpenRun(machineId, id, runId),
    onSetNotify: (on) => host.scheduleSetNotify(machineId, id, on),
    onRetryMachine: () => host.scheduleRefresh(machineId),
    onOpenEdit: (mode) => { setEditFormKey(host.scheduleFormOpen(mode, { machineId, taskId: id })); setEditMode(mode); },
    onRetryMutation: () => host.scheduleRetryMutation(machineId, id, ""),
    onAbandonMutation: () => host.scheduleAbandonMutation(machineId, id, ""),
    onOpenMachineSettings: (agent) => go(agent ? routeForMachineCli(machineId, agent) : routeForMachineSettings(machineId)),
  };
  return (
    <>
      <ScheduleDetailView vm={vm} actions={detailActions} />
      {editMode === ScheduleFormMode.EDIT_RENAME && editForm.open && <TaskNameDialog vm={editForm} onSetTitle={(v) => host.scheduleFormSetTitle(editForm.formKey, v)} onSave={() => host.scheduleFormSubmit(editForm.formKey, false)} onClose={closeEdit} />}
      {editMode === ScheduleFormMode.EDIT_MESSAGE && editForm.open && (
        <ScheduleMessageEditor
          vm={editForm}
          onSetMessage={(v) => host.scheduleFormSetMessage(editForm.formKey, v)}
          onSave={() => host.scheduleFormSubmit(editForm.formKey, false)}
          onRetryMutation={() => host.scheduleRetryMutation(editForm.machineId, editForm.taskId, editForm.formKey)}
          onAbandonMutation={() => host.scheduleAbandonMutation(editForm.machineId, editForm.taskId, editForm.formKey)}
          onClose={closeEdit}
        />
      )}
      {editMode === ScheduleFormMode.EDIT_TIMING && editForm.open && <TimingSheetForm host={host} form={editForm} onClose={closeEdit} />}
      {(editMode === ScheduleFormMode.EDIT_TARGET || editMode === ScheduleFormMode.EDIT_MODE) && editForm.open && (
        <ScheduleConfigSheet host={host} vm={editForm} focus={editMode === ScheduleFormMode.EDIT_MODE ? "mode" : "target"} saves onClose={closeEdit} />
      )}
    </>
  );
}

// --- Create Form ---

export interface ScheduleFormActions {
  onSetMessage(value: string): void;
  onSetTitle(value: string): void;
  onSetNotify(value: boolean): void;
  onOpenTiming(): void;
  onOpenProjectPicker?(): void;
  onSelectAgent?(agent: Agent): void;
  onOpenConfig?(focus: ScheduleConfigFocus): void;
  onSubmit(allowFullAccess?: boolean): void;
  onRetryMutation(): void;
  onAbandonMutation(): void;
}

/** What a new task does, when, and where: a page of its own, or a sheet over the conversation its messages go to. */
export function ScheduleFormView({ vm, sessionScoped = false, actions, onClose = () => {} }: {
  vm: ScheduleFormViewModel; sessionScoped?: boolean; actions: ScheduleFormActions; onClose?: () => void;
}) {
  const [confirmFull, setConfirmFull] = useState(false), [discard, setDiscard] = useState(false);
  const titleHint = renderText(vm.titlePlaceholder);
  const submit = () => {
    if (vm.requiresFullAccessConfirm) { setConfirmFull(true); }
    else { actions.onSubmit(false); }
  };
  const timingSumStr = str(vm.timingSummary);
  const msgErrStr = str(vm.messageError);
  const manyMachines = vm.machineChoices.length > 1;
  const model = [str(vm.modelLabel), vm.orchestratorSummary || vm.effortLabel].filter(Boolean).join(" · ");
  const openConfig = actions.onOpenConfig;
  const said = vm.notices.filter((n) => n.severity === ScheduleFormNoticeSeverity.INFO);
  // A page names its groups; the sheet in a conversation has few enough rows to go without.
  const group = (title: string) => !sessionScoped && <div className="label"><span>{title}</span></div>;
  const body = (
    <>
      <ScheduleMutationBanner mutation={vm.mutation} onRetry={actions.onRetryMutation} onAbandon={actions.onAbandonMutation} />
      {vm.notices.filter((n) => !said.includes(n)).map((n, i) => <Banner key={i} kind={noticeKind(n.severity)}>{renderText(n.text)}</Banner>)}
      {group(t("schedule.what_should_the_agent_do"))}
      <div className="grp schedule-what">
        <ScheduleTextarea aria-label={t("schedule.what_should_the_agent_do")} placeholder={t("schedule.prompt_example")}
          value={vm.message} onChange={(e) => actions.onSetMessage(e.target.value)} />
        <label className="row schedule-name" data-name-hint={titleHint}>
          <span>{t("schedule.task_name")}</span>
          <input placeholder={titleHint} value={vm.title} onChange={(e) => actions.onSetTitle(e.target.value)} />
        </label>
      </div>
      {vm.messageTooLong && <p className="gf red">{msgErrStr || t("schedule.too_long_maximum_32_kb")}</p>}
      {group(t("schedule.time_and_notification"))}
      <div className="grp">
        <Field name={t("schedule.when")} value={timingSumStr} disabled={!vm.editable} onClick={actions.onOpenTiming} />
        <Field name={t("schedule.notify_on_completion")} value={<Switch on={vm.notifyOnFinish} disabled={!vm.editable} onChange={actions.onSetNotify} label={t("schedule.notify_on_completion")} />} />
      </div>
      {!sessionScoped && actions.onOpenProjectPicker && openConfig && (
        <>
          {group(t("schedule.how_it_runs"))}
          <div className="grp">
            <WhereRows vm={vm} onOpenProject={actions.onOpenProjectPicker} onSelectAgent={actions.onSelectAgent} />
            {vm.hasProject && (
              <>
                <Field name={t("new_session.permissions")} value={<span className={vm.approvalModeIsDanger ? "red" : ""}>{str(vm.approvalModeLabel)}</span>}
                  disabled={!vm.editable} onClick={() => openConfig("mode")} />
                <Field name={manyMachines ? t("schedule.computer_and_model") : t("models.title")} disabled={!vm.editable} onClick={() => openConfig(manyMachines ? "all" : "model")}
                  value={manyMachines ? <span className="one-line-or-two"><span>{vm.machineName}</span><span>{model}</span></span> : model} />
              </>
            )}
          </div>
        </>
      )}
      {said.length > 0 && <div className="gf">{said.map((n, i) => <p key={i}>{renderText(n.text)}</p>)}</div>}
      {confirmFull && <FullAccessAlert vm={vm} onCancel={() => setConfirmFull(false)} onConfirm={() => { setConfirmFull(false); actions.onSubmit(true); }} />}
    </>
  );
  if (sessionScoped) {
    return (
      <Sheet onClose={onClose} dirty={vm.hasUnsavedChanges} title={t("schedule.schedule_messages_to_this_conversation")}
        action={{ label: renderText(vm.submitLabel), disabled: !vm.canSubmit, onClick: submit }}>
        <div className="schedule-body">{body}</div>
      </Sheet>
    );
  }
  return (
    <div className="page rise schedules-page schedule-create">
      <header className="nt-hd">
        <button className="fbtn" aria-label={t("common.close")} onClick={() => (vm.hasUnsavedChanges ? setDiscard(true) : onClose())}><X /></button>
        <b>{t("home.new_schedule")}</b>
        <button className="btn pri sm" disabled={!vm.canSubmit} onClick={submit}>{renderText(vm.submitLabel)}</button>
      </header>
      <div className="body schedule-body">{body}</div>
      {discard && <DiscardAlert onCancel={() => setDiscard(false)} onOk={onClose} />}
    </div>
  );
}

export function ScheduleCreate({ remote, go, onBack, sessionId }: { remote: Remote; go: Go; onBack: () => void; sessionId?: string }) {
  const host = useCoreHost(remote, go);
  const [formKey, setFormKey] = useState("");
  const vm = useScheduleFormView(host, formKey);
  const [timingOpen, setTimingOpen] = useState(false), [choosingProject, setChoosingProject] = useState(false);
  const [config, setConfig] = useState<ScheduleConfigFocus | undefined>();

  useEffect(() => {
    setFormKey(host.scheduleFormOpen(sessionId ? ScheduleFormMode.CREATE_FOR_SESSION : ScheduleFormMode.CREATE_NEW, { sessionId }));
  }, [host, sessionId]);
  useEffect(() => {
    if (!formKey) return;
    const offClose = host.onScheduleFormClose(formKey, onBack), offTiming = host.onScheduleFormOpenTiming(formKey, () => setTimingOpen(true));
    return () => { offClose(); offTiming(); };
  }, [host, formKey, onBack]);

  const actions: ScheduleFormActions = {
    onSetMessage: (v) => host.scheduleFormSetMessage(vm.formKey, v),
    onSetTitle: (v) => host.scheduleFormSetTitle(vm.formKey, v),
    onSetNotify: (v) => host.scheduleFormSetNotify(vm.formKey, v),
    onOpenTiming: () => setTimingOpen(true),
    onOpenProjectPicker: () => setChoosingProject(true),
    onSelectAgent: (a) => host.scheduleFormSelectAgent(vm.formKey, a),
    onOpenConfig: setConfig,
    onSubmit: (allowFull = false) => host.scheduleFormSubmit(vm.formKey, allowFull),
    onRetryMutation: () => host.scheduleRetryMutation(vm.machineId, "", vm.formKey),
    onAbandonMutation: () => host.scheduleAbandonMutation(vm.machineId, "", vm.formKey),
  };
  const handleDiscardClose = () => {
    if (formKey) host.scheduleFormClose(formKey, true);
    onBack();
  };
  return (
    <>
      <ScheduleFormView vm={vm} sessionScoped={!!sessionId} actions={actions} onClose={handleDiscardClose} />
      {timingOpen && <TimingSheetForm host={host} form={vm} onApplied={() => setTimingOpen(false)} onClose={() => { host.scheduleFormUpdateTiming({ formKey: vm.formKey, resetDraft: true }); setTimingOpen(false); }} />}
      {choosingProject && <ScheduleProjectSheet host={host} vm={vm} onClose={() => setChoosingProject(false)} />}
      {config && <ScheduleConfigSheet host={host} vm={vm} focus={config} onClose={() => setConfig(undefined)} />}
    </>
  );
}

// --- Session Strip ---

export function ScheduleStripView({ vm, onSelectTask }: { vm: ScheduleSessionStripViewModel; onSelectTask: (machineId: string, taskId: string) => void }) {
  const [choosing, setChoosing] = useState(false);
  if (!vm.visible || vm.tasks.length === 0) return null;
  return (
    <>
      <button className="schedule-strip" onClick={() => (vm.tasks.length === 1 ? onSelectTask(vm.tasks[0].machineId, vm.tasks[0].taskId) : setChoosing(true))}>
        <Clock /><span>{renderText(vm.summaryText)}</span><span className="act">{t("schedule.manage")}<ChevronRight /></span>
      </button>
      {choosing && (
        <Sheet onClose={() => setChoosing(false)} title={t("schedule.this_conversation_s_scheduled_tasks")} action={{ label: t("common.cancel"), onClick: () => setChoosing(false) }}>
          <div className="list">
            {vm.tasks.map((task) => (
              <button key={`${task.machineId}/${task.taskId}`} className="mi" onClick={() => { setChoosing(false); onSelectTask(task.machineId, task.taskId); }}>
                <div className="mt">{task.title}<div className="md">{[renderText(task.timingText), renderText(task.nextRunText)].filter(Boolean).join(" · ")}</div></div>
                {task.hasUnread && unreadDot(t("home.new_results"))}
                <ChevronRight className="chev" />
              </button>
            ))}
          </div>
        </Sheet>
      )}
    </>
  );
}

export function ScheduleStrip({ remote, sessionId, go }: { remote: Remote; sessionId: string; go: Go }) {
  const vm = useScheduleSessionStripView(useCoreHost(remote, go), sessionId);
  return <ScheduleStripView vm={vm} onSelectTask={(mid, tid) => go(routeForTask(mid, tid))} />;
}
