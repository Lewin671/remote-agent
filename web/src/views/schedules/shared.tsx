import { useState, type ReactNode, type RefObject } from "react";
import { AgentMark } from "../../agent-mark";
import { renderText as str } from "../../core/text";
import { Agent } from "../../gen/remoteagent/v1/event_pb";
import {
  ScheduleFormNoticeSeverity,
  ScheduleMenuItemKind,
  ScheduleOperationKind,
  ScheduleRunStatus,
  type ScheduleMutationView,
  type ScheduleTaskActionsView,
} from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { t } from "../../i18n";
import { Check, ChevronDown, ChevronRight, Clock, LoaderCircle, PauseIcon, PlayMenuIcon, TrashIcon, UnreadDotIcon, X } from "../../icons";
import { Alert, Sheet } from "../../ui";
import { ScheduleMutationBanner } from "../ScheduleText";

export { str };

export const noticeKind = (s: ScheduleFormNoticeSeverity): "" | "err" | "warn" =>
  s === ScheduleFormNoticeSeverity.ERROR ? "err" : s === ScheduleFormNoticeSeverity.WARN ? "warn" : "";

export function unreadDot(spoken: string) {
  return <i className="mark unread schedule-unread-dot" role="img" aria-label={spoken} />;
}

export function Field({ name, value, onClick, disabled }: { name: string; value: ReactNode; onClick?: () => void; disabled?: boolean }) {
  return onClick
    ? <button className="row schedule-field" disabled={disabled} onClick={onClick}><span>{name}</span><span className="v">{value}</span>{!disabled && <ChevronRight className="chev" />}</button>
    : <div className="row schedule-field"><span>{name}</span><span className="v">{value}</span></div>;
}

export function ChoiceRow({ label, sub, hint, selected, disabled, danger, onClick }: {
  label: string; sub?: string; hint?: string; selected?: boolean; disabled?: boolean; danger?: boolean; onClick: () => void;
}) {
  let trail: ReactNode = null;
  if (selected) trail = <span className="ck"><Check /></span>;
  else if (hint) trail = <span className="mi-hint">{hint}</span>;
  return (
    <button className={"mi" + (disabled ? " dis" : "") + (danger ? " danger" : "")} disabled={disabled} onClick={onClick}>
      <div className="mt">{label}{sub && <div className="md">{sub}</div>}</div>
      {trail}
    </button>
  );
}

/** A row whose value is set in it: its name, then the control at its end. A tap anywhere on it goes to the control. */
export function InputRow({ name, children }: { name: string; children: ReactNode }) {
  return <label className="row input-row"><span className="row-name">{name}</span>{children}</label>;
}

/** One of a few at the end of a row: what is chosen, in the system's own menu. */
export function PickValue({ label, value, disabled, options, onPick }: { label: string; value: string; disabled: boolean; options: [string, string][]; onPick: (value: string) => void }) {
  return (
    <span className="pick-value">
      <select aria-label={label} disabled={disabled} value={value} onChange={(e) => onPick(e.target.value)}>
        {options.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select>
      <ChevronDown />
    </span>
  );
}

export function runStatusIcon(status: ScheduleRunStatus, manual: boolean) {
  if (status === ScheduleRunStatus.RUNNING || status === ScheduleRunStatus.DISPATCHING || status === ScheduleRunStatus.QUEUED) {
    return <LoaderCircle className="spin" />;
  }
  if (status === ScheduleRunStatus.FAILED || status === ScheduleRunStatus.CANCELLED || status === ScheduleRunStatus.INTERRUPTED) {
    return <X />;
  }
  if (status === ScheduleRunStatus.COMPLETED) {
    return manual ? <Check /> : null;
  }
  return null;
}

export function ScheduleCliIcon({ cli }: { cli: Agent }) {
  if (cli !== Agent.UNSPECIFIED) {
    return <AgentMark agent={cli} named />;
  }
  return <Clock />;
}

export const MENU_OPS: Partial<Record<ScheduleMenuItemKind, ScheduleOperationKind>> = {
  [ScheduleMenuItemKind.RUN_NOW]: ScheduleOperationKind.RUN,
  [ScheduleMenuItemKind.PAUSE]: ScheduleOperationKind.PAUSE,
  [ScheduleMenuItemKind.RESUME]: ScheduleOperationKind.RECOVER,
};

export function scheduleMenuItemIcon(kind: ScheduleMenuItemKind): ReactNode {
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

interface ScheduleMenuRow {
  kind: ScheduleMenuItemKind;
  group: number;
  cls: string;
  enabled: boolean;
  heading: string;
  sub: string;
}

export function ScheduleMenu({
  title, subtitle, actions, mutation, anchor, onClose,
  onOperate, onMarkRead, onMarkUnread, onRetryMutation, onAbandonMutation,
}: {
  title: string; subtitle: string; actions?: ScheduleTaskActionsView;
  mutation?: ScheduleMutationView; anchor?: RefObject<HTMLElement | null>; onClose: () => void;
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
  const groups: ScheduleMenuRow[][] = [];
  for (const item of actions?.menuItems ?? []) {
    const cls = "mi" + (item.kind === ScheduleMenuItemKind.DELETE ? " danger" : "") + (!item.enabled ? " dis" : "");
    const row: ScheduleMenuRow = { kind: item.kind, group: item.group, cls, enabled: item.enabled, heading: str(item.label), sub: str(item.noteText) };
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
              <div className="mt">{row.heading}{row.sub && <div className="md">{row.sub}</div>}</div>
              {scheduleMenuItemIcon(row.kind)}
            </button>
          ))}
        </div>
      ))}
      {mutation?.frozen && <ScheduleMutationBanner mutation={mutation} onRetry={onRetryMutation} onAbandon={onAbandonMutation} />}
    </Sheet>
  );
}
