import * as i18n from "../../i18n";
import { renderText } from "../../core/text";
import {
  SessionCommandStatus,
  SessionDisplayStatus,
  SessionTone,
  type SessionCommandState,
} from "../../gen/remoteagent/core/v1/home_view_pb";
import { type SessionHeaderView } from "../../gen/remoteagent/core/v1/session_view_pb";
import { ApprovalMode } from "../../gen/remoteagent/v1/event_pb";
import { ChevronLeft, Ellipsis, Zap } from "../../icons";
import { useKnob } from "../../motion";
import { NavBar, StateMark, type Mark } from "../../ui";
import { type View } from "../../view";
import { useRef, type ReactNode, type RefObject } from "react";

export type Tab = View;

export const SESSION_MARKS: Partial<Record<SessionDisplayStatus, Mark>> = {
  [SessionDisplayStatus.STARTING]: "run",
  [SessionDisplayStatus.RUNNING]: "run",
  [SessionDisplayStatus.APPROVAL]: "wait",
  [SessionDisplayStatus.QUESTION]: "wait",
  [SessionDisplayStatus.PLAN]: "wait",
  [SessionDisplayStatus.POPUP]: "wait",
  [SessionDisplayStatus.ENDED]: "off",
  [SessionDisplayStatus.OFFLINE]: "off",
  [SessionDisplayStatus.UNLINKED]: "off",
  [SessionDisplayStatus.IDLE]: "idle",
};

const TONE_MARKS: Partial<Record<SessionTone, Mark>> = {
  [SessionTone.LIVE]: "run",
  [SessionTone.WARN]: "wait",
  [SessionTone.BAD]: "off",
};

function sessionMark(header?: SessionHeaderView): Mark {
  if (!header) return "off";
  return SESSION_MARKS[header.status] ?? TONE_MARKS[header.tone] ?? "idle";
}

export function commandErrorText(cmd?: SessionCommandState): string {
  if (!cmd) return "";
  if (cmd.status !== SessionCommandStatus.FAILED && cmd.status !== SessionCommandStatus.UNKNOWN) return "";
  return renderText(cmd.errorText) || renderText(cmd.statusText);
}

export function ViewSwitch({
  className,
  tabs,
  tab,
  inactive,
  popup,
  onPick,
}: {
  className: string;
  tabs: [Tab, string][];
  tab: Tab;
  inactive: boolean;
  popup: boolean;
  onPick: (t: Tab) => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useKnob(ref, tab);
  return (
    <div className={className} role="tablist" aria-label={i18n.t("session.view")} ref={ref}>
      <i className="mo-knob" aria-hidden />
      {tabs.map(([t, name]) => (
        <button
          key={t}
          role="tab"
          aria-selected={t === tab}
          className={t === tab ? "on" : ""}
          disabled={t !== "chat" && inactive}
          onClick={() => onPick(t)}
        >
          {name}
          {t === "term" && popup && <span className="n" />}
        </button>
      ))}
    </div>
  );
}

export function SessionHeader({
  header,
  title,
  wide,
  tab,
  pending,
  exited,
  directOpen,
  directBtnRef,
  onToggleDirect,
  seg,
  menuOpen = false,
  onBack,
  onOpenMenu,
}: {
  header?: SessionHeaderView;
  title: string;
  wide: boolean;
  tab: Tab;
  pending: boolean;
  exited: boolean;
  directOpen: boolean;
  directBtnRef: RefObject<HTMLButtonElement | null>;
  onToggleDirect: () => void;
  seg: ReactNode;
  menuOpen?: boolean;
  onBack: () => void;
  onOpenMenu: () => void;
}) {
  const chip = header?.directChip;
  const showDirectChip = tab !== "term" && (!!chip?.visible || directOpen);
  const modeLabel = renderText(header?.approvalModeLabel);
  const statusText = pending ? i18n.t("common.loading") : renderText(header?.statusText);
  const renderModeTail = () => {
    if (exited || !modeLabel) return null;
    return (
      <>
        {" "}
        · <span className={header?.approvalMode === ApprovalMode.FULL_ACCESS ? "red" : ""}>{modeLabel}</span>
      </>
    );
  };
  const renderDirectChip = () => {
    if (!showDirectChip) return null;
    return (
      <span className="dchip-wrap">
        {!wide && " · "}
        <button
          ref={directBtnRef}
          type="button"
          className="dchip"
          aria-expanded={directOpen}
          aria-label={i18n.t("transport.popover_a11y")}
          onClick={onToggleDirect}
        >
          <Zap />
          <span>{renderText(chip?.labelText)}</span>
        </button>
      </span>
    );
  };
  const sub = (
    <>
      {pending ? <span data-late="1">{statusText}</span> : statusText}
      {renderModeTail()}
      {renderDirectChip()}
    </>
  );

  const pct = header?.hasContext ? header.contextPercent : undefined;
  const high = !!header?.highContextWarning;
  const moreLabel = high && pct !== undefined ? i18n.t("session.more_context", { percent: pct }) : i18n.t("common.android_more");

  if (wide) {
    return (
      <header className="dh">
        {header?.taskOwned && (
          <button className="schedule-run-back" aria-label={i18n.t("common.back")} title={i18n.t("session.back_task")} onClick={onBack}>
            <ChevronLeft />
          </button>
        )}
        <b>{title}</b>
        <span className="st">
          <StateMark kind={sessionMark(header)} />
          <span>
            {statusText}
            {renderModeTail()}
          </span>
          {renderDirectChip()}
        </span>
        <span className="sp" />
        {seg}
        <button
          className={"ib mr" + (high ? " context-high" : "") + (menuOpen ? " open" : "")}
          onClick={onOpenMenu}
          disabled={pending}
          aria-expanded={menuOpen}
          aria-label={moreLabel}
        >
          <Ellipsis />
        </button>
      </header>
    );
  }

  return (
    <NavBar
      onBack={onBack}
      title={title}
      sub={sub}
      right={
        <button
          className={"more" + (high ? " context-high" : "") + (menuOpen ? " open" : "")}
          onClick={onOpenMenu}
          disabled={pending}
          aria-expanded={menuOpen}
          aria-label={moreLabel}
        >
          <Ellipsis />
        </button>
      }
    />
  );
}
