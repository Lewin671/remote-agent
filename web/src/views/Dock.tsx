import * as i18n from "../i18n";
// What a session waits for, docked above the input (design-system §6 停靠区):
// approvals, questions, plans and terminal popups, each in the dark card's
// shell. Only the first item is docked, open or folded to one dark line;
// what has no room opens as a page, and the buttons stay in view.

import { useCallback, useEffect, useLayoutEffect, useRef, type CSSProperties, type ReactNode } from "react";
import { AgentMark } from "../agent-mark";
import { renderText } from "../core/text";
import {
  PlanRecoveryLayout,
  SessionDockKind,
  type SessionApprovalDockView,
  type SessionDockView,
  type SessionPlanDockView,
  type SessionQuestionDockView,
  type SessionTerminalPopupDockView,
} from "../gen/remoteagent/core/v1/session_view_pb";
import { type Agent } from "../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../gen/remoteagent/v1/local_pb";
import { Check, ChevronRight } from "../icons";
import { Markdown } from "../markdown";
import { useGrow, useHeightFlip } from "../motion";
import { Banner, Exp, NavBar, useScrollEdgeFade } from "../ui";
import { ApprovalCard } from "./ApprovalCard";

type Frame = { open: boolean; onToggle: () => void; more: number };

function DockLead({ agent }: { agent?: Agent }) {
  if (agent) {
    return (
      <i className="dock-ic">
        <AgentMark agent={agent} named />
      </i>
    );
  }
  return <i />;
}

/** An open card's head; without a frame it is on a page of its own, where nothing folds. */
function OpenHead({ frame, agent, label, meta, extra, busy }: { frame?: Frame; agent?: Agent; label: string; meta?: ReactNode; extra?: ReactNode; busy?: boolean }) {
  const keep = (e: { preventDefault(): void }) => e.preventDefault();
  const name = <span className="pending-label">{label}</span>;
  return (
    <div className="k pending-head">
      <DockLead agent={agent} />
      <div className="pending-words">
        {frame ? (
          <button className="pending-sum" aria-expanded onMouseDown={keep} onClick={frame.onToggle}>
            {name}
          </button>
        ) : (
          <div className="pending-sum">{name}</div>
        )}
        <span className="pending-brief">{meta}</span>
      </div>
      {extra}
      {/* The same toggle as the label; the label is the one read aloud. */}
      {frame && (
        <button className="pending-action" tabIndex={-1} aria-hidden onMouseDown={keep} onClick={frame.onToggle}>
          {busy ? i18n.t("dock.waiting_confirmation") : i18n.t("markdown.collapse")}
        </button>
      )}
    </div>
  );
}

/** 展开全文 ›, before the head's own toggle: the same thing on a page of its own. */
function ExpandFull({ onClick }: { onClick: () => void }) {
  return (
    <button className="lk pending-full" onClick={onClick}>
      {i18n.t("markdown.expand")}
      <ChevronRight />
    </button>
  );
}

function FoldedLine({ frame, agent, label, brief, busy }: { frame: Frame; agent?: Agent; label: string; brief: string; busy?: boolean }) {
  const info = [brief, frame.more > 0 ? i18n.t("dock.more", { count: frame.more }) : ""].filter(Boolean).join(" · ");
  return (
    <div className={"dock pending" + (busy ? " submitting" : "")}>
      <div className="tc line">
        <button className="k pending-sum" aria-expanded={false} onMouseDown={(e) => e.preventDefault()} onClick={frame.onToggle}>
          <DockLead agent={agent} />
          <span className="pending-label">{label}</span>
          <span className="pending-brief">{info}</span>
          <span className="pending-action">{busy ? i18n.t("dock.waiting_confirmation") : <>{i18n.t("dock.handle")} <Exp /></>}</span>
        </button>
      </div>
    </div>
  );
}

/** The words of a card, from their top for each step. */
function useCardScroll(step: number, deps: readonly unknown[]) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const fade = useScrollEdgeFade(scrollRef, deps);
  useLayoutEffect(() => {
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
  }, [step]);
  return { scrollRef, fade };
}

function Pending({
  frame,
  agent,
  label,
  brief,
  meta,
  step = 0,
  long,
  onFull,
  busy,
  body,
  actions,
}: {
  frame: Frame;
  agent?: Agent;
  label: string;
  brief: string;
  meta?: ReactNode;
  step?: number;
  long?: boolean;
  /** To its own page: offered when it is `long`, or when the card shows only part of it. */
  onFull?: () => void;
  busy?: boolean;
  body: ReactNode;
  actions: ReactNode;
}) {
  const { scrollRef, fade } = useCardScroll(step, [frame.open, body]);
  const extra = onFull && (long || fade.edges.up || fade.edges.down) ? <ExpandFull onClick={onFull} /> : undefined;
  if (!frame.open) return <FoldedLine frame={frame} agent={agent} label={label} brief={brief} busy={busy} />;
  return (
    <div className={"dock pending open" + (busy ? " submitting" : "")}>
      <div className="tc">
        <OpenHead frame={frame} agent={agent} label={label} meta={meta} extra={extra} busy={busy} />
        <div className="pending-content">
          <div ref={scrollRef} className={"pending-scroll" + fade.fadeClass} onScroll={fade.onScroll}>{body}</div>
          <div className="pending-actions">{actions}</div>
        </div>
      </div>
    </div>
  );
}

function metaOf(...parts: ReactNode[]): ReactNode {
  const shown = parts.filter((p) => p !== "" && p !== false && p != null);
  return shown.map((p, i) => (
    <span key={i}>
      {i > 0 && " · "}
      {p}
    </span>
  ));
}

function timeLeft(dock: SessionDockView): ReactNode {
  const text = renderText(dock.timeLeftPlain);
  return text && dock.urgent ? <span className="hot">{text}</span> : text;
}

function ApprovalDock({
  dock,
  agent,
  approval,
  frame,
  reason,
  onFull,
  onReasonChange,
  onEditApprovalDeny,
  onReportApprovalLayout,
  onResolveApproval,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  agent?: Agent;
  approval: SessionApprovalDockView;
  frame: Frame;
  reason?: string;
  onFull: () => void;
  onReasonChange?: (v: string) => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onReportApprovalLayout?: (
    approvalId: string,
    isPage: boolean,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
  ) => void;
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string, fromPage?: boolean) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const handleDockLayout = useCallback(
    (aid: string, ver: string, measured: boolean, overflows: boolean, atBottom: boolean) => {
      onReportApprovalLayout?.(aid, false, ver, measured, overflows, atBottom);
    },
    [onReportApprovalLayout],
  );
  if (dock.isSkeleton) {
    return (
      <div className="dock pending">
        <div className="tc line">
          <div className="k"><span className="said">{i18n.t("session.skeleton")}</span></div>
        </div>
      </div>
    );
  }
  const title = renderText(dock.title);
  const cmd = dock.command;
  const slotKey = cmd?.slotKey ?? "";
  if (!frame.open) {
    return <FoldedLine frame={frame} agent={agent} label={title} brief={renderText(dock.summary).replace(/\s+/g, " ")} busy={!!cmd?.busy} />;
  }
  const reasoning = !!approval.dockActions?.showDenyForm;
  const body = approval.body;
  return (
    <div className={"dock pending open" + (reasoning ? " reasoning" : "") + (cmd?.busy ? " submitting" : "")}>
      <ApprovalCard
        approvalId={approval.approvalId}
        agent={agent}
        kind={title}
        body={body}
        description={approval.description}
        truncated={approval.bodyTruncated}
        alwaysLabel={renderText(approval.alwaysLabel)}
        denyReasonPlaceholder={renderText(approval.denyReasonPlaceholder)}
        locked={dock.locked}
        actions={approval.dockActions}
        command={cmd}
        reason={reason}
        onReasonChange={onReasonChange}
        onReportLayout={onReportApprovalLayout ? handleDockLayout : undefined}
        onDenying={onEditApprovalDeny ? (open) => onEditApprovalDeny(approval.approvalId, open) : undefined}
        onResolve={(allow, why, always) => onResolveApproval(approval.approvalId, allow, always, why)}
        onRetry={slotKey && onRetryCommand ? () => onRetryCommand(slotKey) : undefined}
        onAbandon={slotKey ? () => onAbandonCommand(slotKey) : undefined}
        head={
          <OpenHead
            frame={frame}
            agent={agent}
            label={title}
            meta={metaOf(renderText(dock.meta), frame.more > 0 && i18n.t("dock.more", { count: frame.more }), timeLeft(dock))}
            extra={approval.dockActions?.showExpand ? <ExpandFull onClick={onFull} /> : undefined}
            busy={!!cmd?.busy}
          />
        }
      />
    </div>
  );
}

function useQuestionState(
  dock: SessionDockView,
  q: SessionQuestionDockView,
  onTerminal: () => void,
  onToggleQuestionOption: ((questionId: string, optionNum: number) => void) | undefined,
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void,
  onRetryCommand: ((slotKey: string) => void) | undefined,
  onAbandonCommand: (slotKey: string) => void,
) {
  const label = renderText(dock.title);
  const cmd = dock.command;
  const slotKey = cmd?.slotKey ?? "";
  const busy = !!cmd?.busy;
  const failed = !!cmd?.failed;
  const resultMsg = renderText(cmd?.resultText);

  const step = q.question;
  if (dock.isSkeleton || !step) {
    return { label, text: i18n.t("session.skeleton"), busy: false, progress: "", answers: null, actions: null };
  }

  const multi = step.multiSelect;
  const submits = multi && !(failed && cmd?.frozen);
  const retries = failed && !!slotKey && !!cmd?.canRetry && !!onRetryCommand;

  const answers = (
    <>
      <div className="answers">
        {step.options.map((o, idx) => {
          const num = o.optionNum || idx + 1;
          const on = q.selectedOptionNums.includes(num);
          return (
            <button
              key={num}
              className={"opt" + (on ? " on" : "") + (multi ? " multi" : "")}
              role={multi ? "checkbox" : undefined}
              aria-checked={multi ? on : undefined}
              disabled={dock.locked}
              onClick={() =>
                multi
                  ? onToggleQuestionOption?.(q.questionId, num)
                  : onAnswerQuestion(q.questionId, num, [])
              }
            >
              {multi && <span className={"box" + (on ? " on" : "")}>{on && <Check />}</span>}
              <div>
                {o.label}
                {o.description && <small>{o.description}</small>}
                {on && !multi && busy && resultMsg && <small>{resultMsg}</small>}
              </div>
              {o.recommended && <span className="tag">{i18n.t("dock.recommended")}</span>}
              {!multi && on && <Check className="ck" />}
            </button>
          );
        })}
      </div>
      {q.answered && <div className="ml" role="status">{renderText(q.answeredText)}</div>}
    </>
  );

  // What went wrong is with the buttons, not after the options: a long list scrolls it out of sight.
  const actions = (
    <>
      {failed && !q.answered && resultMsg && (
        <div className="ml red" role="alert">
          <span>{resultMsg}</span>
          {slotKey && cmd?.canAbandon && (
            <button onClick={() => onAbandonCommand(slotKey)}>{i18n.t("new_session.android_abandon")}</button>
          )}
        </div>
      )}
      {(submits || retries) && (
        <div className="btns">
          {submits && (
            <button
              className={"btn" + (retries ? "" : " pri")}
              disabled={!q.canSubmitMulti}
              onClick={() => onAnswerQuestion(q.questionId, 0, [...q.draftedOptionNums])}
            >
              {renderText(q.submitButtonLabel)}
            </button>
          )}
          {retries && (
            <button className="btn pri" onClick={() => onRetryCommand?.(slotKey)}>
              {i18n.t("common.retry")}
            </button>
          )}
        </div>
      )}
      <div className="st">
        <span>{i18n.t("dock.none_fit")}</span>
        <button className="lk" onClick={onTerminal}>
          {i18n.t("dock.other_terminal")}
          <ChevronRight />
        </button>
      </div>
    </>
  );

  return { label, text: step.questionText, busy, progress: renderText(q.progressText), answers, actions };
}

function QuestionDock({
  dock,
  agent,
  q,
  frame,
  onFull,
  onTerminal,
  onToggleQuestionOption,
  onAnswerQuestion,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  agent?: Agent;
  q: SessionQuestionDockView;
  frame: Frame;
  onFull: () => void;
  onTerminal: () => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const p = useQuestionState(dock, q, onTerminal, onToggleQuestionOption, onAnswerQuestion, onRetryCommand, onAbandonCommand);
  return (
    <Pending
      frame={frame}
      agent={agent}
      label={p.label}
      brief={p.text}
      busy={p.busy}
      meta={metaOf(frame.more > 0 && i18n.t("dock.more", { count: frame.more }), p.progress)}
      step={q.activeIndex}
      onFull={onFull}
      body={
        <>
          <div className="q">{p.text}</div>
          {p.answers}
        </>
      }
      actions={p.actions}
    />
  );
}

function PlanButtons({
  dock,
  plan,
  full,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  plan: SessionPlanDockView;
  full?: boolean;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const cmd = dock.command;
  const slotKey = cmd?.slotKey ?? "";
  const resultMsg = renderText(cmd?.resultText);

  if (dock.isSkeleton || plan.choices.length === 0) return <div className="muted">{i18n.t("session.skeleton")}</div>;

  const recovery = plan.recoveryLayout;
  // An answer of which nobody knows whether it arrived: until it is sent again or given up, there is no other choice.
  const choices = dock.locked && recovery === PlanRecoveryLayout.ACTION_ROW ? [] : plan.choices;
  const fullChoices = full ? choices.filter((c) => { return c.fullOnly; }) : [];
  const mainChoices = choices.filter((c) => { return !c.fullOnly; });
  // Red words on the card itself; the page has no card under them, so they bring their own.
  const failure = (action?: string, onAction?: () => void) => {
    if (full) return <Banner kind="err" action={action} onAction={onAction}>{resultMsg}</Banner>;
    return (
      <div className="ml red" role="alert">
        <span>{resultMsg}</span>
        {action && <button disabled={!onAction} onClick={onAction}>{action}</button>}
      </div>
    );
  };

  return (
    <>
      {fullChoices.length > 0 && (
        <div className="btns decide">
          {fullChoices.map((c) => (
            <button key={c.choice} className="btn" disabled={dock.locked} onClick={() => onAnswerPlan(c.choice)}>
              {renderText(c.label)}
            </button>
          ))}
        </div>
      )}
      {mainChoices.length > 0 && (
        <div className="btns decide">
          {mainChoices.map((c) => (
            <button
              key={c.choice}
              className={"btn" + (c.recommended ? " pri" : "")}
              disabled={dock.locked}
              onClick={() => onAnswerPlan(c.choice)}
            >
              {renderText(c.label)}
            </button>
          ))}
        </div>
      )}
      {recovery === PlanRecoveryLayout.BANNER_ONLY && resultMsg && failure()}
      {recovery === PlanRecoveryLayout.INLINE_ACTION &&
        resultMsg &&
        (plan.showRetry
          ? failure(i18n.t("common.retry"), plan.retryEnabled && onRetryCommand ? () => onRetryCommand(slotKey) : undefined)
          : failure(i18n.t("new_session.android_abandon"), plan.abandonEnabled ? () => onAbandonCommand(slotKey) : undefined))}
      {recovery === PlanRecoveryLayout.ACTION_ROW && (
        <>
          {resultMsg && failure()}
          <div className="btns decide">
            {plan.showAbandon && (
              <button type="button" className="btn" disabled={!plan.abandonEnabled} onClick={() => onAbandonCommand(slotKey)}>
                {i18n.t("new_session.android_abandon")}
              </button>
            )}
            {plan.showRetry && (
              <button type="button" className="btn pri" disabled={!plan.retryEnabled || !onRetryCommand} onClick={() => onRetryCommand?.(slotKey)}>
                {i18n.t("common.retry")}
              </button>
            )}
          </div>
        </>
      )}
    </>
  );
}

function PlanDock({
  dock,
  agent,
  plan,
  frame,
  onFull,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  agent?: Agent;
  plan: SessionPlanDockView;
  frame: Frame;
  onFull: () => void;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const hasContent = !!plan.markdown || plan.choices.length > 0;
  if (dock.isSkeleton || !hasContent) {
    return <div className="dock muted">{i18n.t("session.skeleton")}</div>;
  }
  const note = renderText(plan.note);
  return (
    <Pending
      frame={frame}
      agent={agent}
      label={renderText(dock.title)}
      brief={renderText(dock.summary)}
      busy={!!dock.command?.busy}
      meta={metaOf(frame.more > 0 && i18n.t("dock.more", { count: frame.more }))}
      long
      onFull={plan.markdown ? onFull : undefined}
      body={plan.markdown ? <div className="ai"><Markdown doc={plan.document} text={plan.markdown} /></div> : <div className="y">{renderText(dock.summary)}</div>}
      actions={
        <>
          <PlanButtons
            dock={dock}
            plan={plan}
            onAnswerPlan={onAnswerPlan}
            onRetryCommand={onRetryCommand}
            onAbandonCommand={onAbandonCommand}
          />
          {note && <div className="ml">{note}</div>}
        </>
      }
    />
  );
}

function formatTrustHint(text: string) {
  const parts = text.split(/(No, exit|Yes, I trust this folder)/g);
  return parts.map((part, i) => (part === "No, exit" || part === "Yes, I trust this folder" ? <b key={i}>{part}</b> : part));
}

function PopupDock({
  dock,
  agent,
  popup,
  frame,
  onTerminal,
}: {
  dock: SessionDockView;
  agent?: Agent;
  popup: SessionTerminalPopupDockView;
  frame: Frame;
  onTerminal: () => void;
}) {
  const hint = renderText(popup.hint);
  return (
    <Pending
      frame={frame}
      agent={agent}
      label={renderText(dock.title)}
      brief=""
      meta={metaOf(frame.more > 0 && i18n.t("dock.more", { count: frame.more }), renderText(dock.meta))}
      body={hint ? <div className="y">{formatTrustHint(hint)}</div> : undefined}
      actions={
        <div className="btns">
          <button className="btn pri" disabled={!popup.canGoTerminal} onClick={onTerminal}>
            {i18n.t("dock.handle_terminal")}
          </button>
        </div>
      }
    />
  );
}

/** The least room, in pixels, an item needs to open in the dock: its line,
 * some of its content and its actions. With less it opens as a page. */
const DOCK_MIN_ROOM = 200;

/** What an open dock's content may take: about 60% of the chat column's
 * height, 240 at the least, and never more than the room under its line. */
export function dockContentMax(room: number, height: number): number | undefined {
  if (!Number.isFinite(room)) return undefined;
  return Math.max(0, Math.min(room - 44, Math.max(240, Math.round(height * 0.6))));
}

export interface DockProps {
  dock?: SessionDockView;
  agent?: Agent;
  room?: number;
  height?: number;
  reason?: string;
  onReasonChange?: (approvalId: string, v: string) => void;
  onExpand?: () => void;
  onDenyingChange?: (denying: boolean) => void;
  onOpenChange?: (open: boolean) => void;
  onDetail?: (approvalId: string) => void;
  onPlan?: () => void;
  onQuestion?: () => void;
  onTerminal: () => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onReportApprovalLayout?: (
    approvalId: string,
    isPage: boolean,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
  ) => void;
  onSetDockFold?: (foldKey: string, folded: boolean) => void;
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string, fromPage?: boolean) => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}

export function Dock({
  dock,
  agent,
  room = Infinity,
  height = 0,
  reason,
  onReasonChange,
  onExpand,
  onDenyingChange,
  onOpenChange,
  onDetail,
  onPlan,
  onQuestion,
  onTerminal,
  onEditApprovalDeny,
  onReportApprovalLayout,
  onSetDockFold,
  onResolveApproval,
  onToggleQuestionOption,
  onAnswerQuestion,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: DockProps) {
  const hasDock = !!dock?.hasItem;
  const key = hasDock ? dock!.foldKey : "";
  const open = hasDock && !dock!.folded;
  const activeApproval = hasDock && dock!.kind === SessionDockKind.APPROVAL && dock!.detail.case === "approval" ? dock!.detail.value : undefined;
  const reasoning = !!activeApproval && !!activeApproval.dockActions?.showDenyForm;
  const shown = open && (reasoning || room >= DOCK_MIN_ROOM);
  const isDenyingNow = shown && reasoning;
  const externalNotice = dock?.externalResolution ? renderText(dock.externalResolution.text) : "";
  const max = dockContentMax(room, height);
  const style = (max === undefined ? {} : { "--content-max": `${max}px` }) as CSSProperties;
  const noticeBanner = externalNotice && (
    <div className="dock pending">
      <div className="tc line" role="status">
        <div className="k"><DockLead agent={agent} /><span className="said">{externalNotice}</span></div>
      </div>
    </div>
  );

  useEffect(() => {
    onDenyingChange?.(isDenyingNow);
    return () => onDenyingChange?.(false);
  }, [isDenyingNow, onDenyingChange]);

  useEffect(() => {
    onOpenChange?.(shown);
    return () => onOpenChange?.(false);
  }, [shown, onOpenChange]);

  if (!hasDock) {
    return noticeBanner ? <DockBox style={style}>{noticeBanner}</DockBox> : null;
  }

  const openAsPage = () => {
    if (dock.kind === SessionDockKind.APPROVAL && dock.detail.case === "approval") onDetail?.(dock.detail.value.approvalId);
    else if (dock.kind === SessionDockKind.PLAN) onPlan?.();
    else if (dock.kind === SessionDockKind.QUESTION) onQuestion?.();
    else onTerminal();
  };

  const frame: Frame = {
    open: shown,
    more: dock.moreCount,
    onToggle: () => {
      if (shown) onSetDockFold?.(key, true);
      else if (room < DOCK_MIN_ROOM) return openAsPage();
      else {
        onSetDockFold?.(key, false);
        onExpand?.();
      }
    },
  };

  let card: ReactNode = null;
  switch (dock.detail.case) {
    case "approval": {
      const a = dock.detail.value;
      card = (
        <ApprovalDock
          key={dock.itemId}
          dock={dock}
          agent={agent}
          approval={a}
          frame={frame}
          reason={reason}
          onFull={() => onDetail?.(a.approvalId)}
          onReasonChange={onReasonChange ? (v) => onReasonChange(a.approvalId, v) : undefined}
          onEditApprovalDeny={onEditApprovalDeny}
          onReportApprovalLayout={onReportApprovalLayout}
          onResolveApproval={onResolveApproval}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      );
      break;
    }
    case "question":
      card = (
        <QuestionDock
          key={dock.itemId}
          dock={dock}
          agent={agent}
          q={dock.detail.value}
          frame={frame}
          onFull={() => onQuestion?.()}
          onTerminal={onTerminal}
          onToggleQuestionOption={onToggleQuestionOption}
          onAnswerQuestion={onAnswerQuestion}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      );
      break;
    case "plan":
      card = (
        <PlanDock
          key={dock.itemId}
          dock={dock}
          agent={agent}
          plan={dock.detail.value}
          frame={frame}
          onFull={() => onPlan?.()}
          onAnswerPlan={onAnswerPlan}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      );
      break;
    case "terminalPopup":
      card = (
        <PopupDock
          key={dock.itemId}
          dock={dock}
          agent={agent}
          popup={dock.detail.value}
          frame={frame}
          onTerminal={onTerminal}
        />
      );
      break;
  }

  if (!card) return null;
  return (
    <DockBox style={style}>
      {noticeBanner}
      {card}
    </DockBox>
  );
}

function DockBox({ style, children }: { style: CSSProperties; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  useHeightFlip(ref);
  useGrow(ref, { rise: true });
  return (
    <div className="mo-box" ref={ref} style={style}>
      {children}
    </div>
  );
}

export function QuestionPage({
  dock,
  agent,
  q,
  title,
  onBack,
  onTerminal,
  onToggleQuestionOption,
  onAnswerQuestion,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  agent?: Agent;
  q: SessionQuestionDockView;
  title: string;
  onBack: () => void;
  onTerminal: () => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const p = useQuestionState(dock, q, onTerminal, onToggleQuestionOption, onAnswerQuestion, onRetryCommand, onAbandonCommand);
  const { scrollRef, fade } = useCardScroll(q.activeIndex, [p.text, p.answers]);
  return (
    <div className="page dpage">
      <NavBar onBack={onBack} title={i18n.t("dock.answer_title")} sub={title} />
      <div className="tc">
        <OpenHead agent={agent} label={p.label} meta={p.progress} />
        <div className="pending-content">
          <div ref={scrollRef} className={"pending-scroll" + fade.fadeClass} onScroll={fade.onScroll}>
            <div className="q">{p.text}</div>
            {p.answers}
          </div>
          <div className="pending-actions">{p.actions}</div>
        </div>
      </div>
    </div>
  );
}

export function ApprovalPage({
  dock,
  agent,
  approval,
  title,
  reason,
  onReasonChange,
  onBack,
  onEditApprovalDeny,
  onReportApprovalLayout,
  onResolveApproval,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  agent?: Agent;
  approval: SessionApprovalDockView;
  title: string;
  reason?: string;
  onReasonChange?: (v: string) => void;
  onBack: () => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onReportApprovalLayout?: (
    approvalId: string,
    isPage: boolean,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
  ) => void;
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string, fromPage?: boolean) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  const handlePageLayout = useCallback(
    (aid: string, ver: string, measured: boolean, overflows: boolean, atBottom: boolean) => {
      onReportApprovalLayout?.(aid, true, ver, measured, overflows, atBottom);
    },
    [onReportApprovalLayout],
  );
  if (dock.isSkeleton) {
    return (
      <div className="page dpage">
        <NavBar onBack={onBack} title={i18n.t("approval.title")} sub={title} />
        <div className="tc">
          <div className="y">{i18n.t("session.skeleton")}</div>
        </div>
      </div>
    );
  }
  const slotKey = dock.command?.slotKey ?? "";
  const kind = renderText(dock.title);
  return (
    <div className="page dpage">
      <NavBar onBack={onBack} title={i18n.t("approval.details")} sub={title} />
      <ApprovalCard
        approvalId={approval.approvalId}
        agent={agent}
        kind={kind}
        body={approval.body}
        description={approval.description}
        truncated={approval.bodyTruncated}
        alwaysLabel={renderText(approval.alwaysLabel)}
        denyReasonPlaceholder={renderText(approval.denyReasonPlaceholder)}
        head={<OpenHead agent={agent} label={kind} meta={metaOf(renderText(dock.meta), timeLeft(dock))} />}
        locked={dock.locked}
        actions={approval.pageActions}
        command={dock.command}
        reason={reason}
        onReasonChange={onReasonChange}
        onReportLayout={onReportApprovalLayout ? handlePageLayout : undefined}
        onDenying={onEditApprovalDeny ? (open) => onEditApprovalDeny(approval.approvalId, open) : undefined}
        onResolve={(allow, why, always) => onResolveApproval(approval.approvalId, allow, always, why, true)}
        onRetry={slotKey && onRetryCommand ? () => onRetryCommand(slotKey) : undefined}
        onAbandon={slotKey ? () => onAbandonCommand(slotKey) : undefined}
      />
    </div>
  );
}

export function PlanPage({
  dock,
  plan,
  title,
  onBack,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: {
  dock: SessionDockView;
  plan: SessionPlanDockView;
  title: string;
  onBack: () => void;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}) {
  if (dock.isSkeleton || (!plan.markdown && plan.choices.length === 0)) {
    return (
      <div className="page ppage">
        <NavBar onBack={onBack} title={i18n.t("dock.plan_full")} sub={title} />
        <div className="body chat muted">{i18n.t("session.skeleton")}</div>
      </div>
    );
  }
  return (
    <div className="page ppage">
      <NavBar onBack={onBack} title={i18n.t("dock.plan_full")} sub={title} />
      <div className="body chat">
        <div className="ai">
          <Markdown doc={plan.document} text={plan.markdown} />
        </div>
      </div>
      <div className="pfoot">
        <PlanButtons
          dock={dock}
          plan={plan}
          full
          onAnswerPlan={onAnswerPlan}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      </div>
    </div>
  );
}
