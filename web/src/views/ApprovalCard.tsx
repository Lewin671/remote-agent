import * as i18n from "../i18n";
// The dark card (design-system §6 终端卡): a command waiting to be allowed,
// dark in both themes, the same on the home, in a session's dock and on the
// approval page. All action gating, latch, and mode transitions come from
// Core's ApprovalActionsView; this shell only measures pixel/line overflow,
// reports discrete layout facts, and drives smooth scrolling.

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { AgentMark } from "../agent-mark";
import { renderText as textOf } from "../core/text";
import {
  type ApprovalActionsView,
  type SessionCommandState,
} from "../gen/remoteagent/core/v1/home_view_pb";
import { type Agent } from "../gen/remoteagent/v1/event_pb";
import { ChevronRight, LoaderCircle } from "../icons";
import { approvalNeedsScroll, isApprovalAtBottom, isShortApprovalViewport } from "./approval-scroll";

/** Whole lines a card's command shows before 看完整命令. */
export const CARD_LINES = 5;

/** How many lines el's text takes as laid out, or, with no layout to
 * measure, how many lines the text has. */
function linesOf(el: HTMLElement | null, text: string): number {
  const own = text.split("\n").length;
  if (!el) return own;
  const cs = getComputedStyle(el);
  const line = parseFloat(cs.lineHeight);
  const content = el.scrollHeight - (parseFloat(cs.paddingTop) || 0) - (parseFloat(cs.paddingBottom) || 0);
  // A line height in pixels, not a bare ratio, is what laid-out text has.
  const shown = line > 4 && content > 0 ? Math.round(content / line) : 0;
  return Math.max(shown, own);
}

export interface ApprovalCardProps {
  approvalId?: string;
  agent?: Agent;
  kind: string;
  body: string;
  description?: string;
  truncated?: boolean;
  isSkeleton?: boolean;
  alwaysLabel?: string;
  denyReasonPlaceholder?: string;
  timeText?: string;
  hot?: boolean;
  locked?: boolean;
  actions?: ApprovalActionsView;
  command?: SessionCommandState;
  reason?: string;
  onReasonChange?: (v: string) => void;
  /** The session's title, which opens it; none inside the session. */
  title?: string;
  /** 「项目 · 机器」 under the title. */
  where?: string;
  onOpen?: () => void;
  /** Docked: the whole command in a scrolling content area, with the
   * buttons under it. */
  docked?: boolean;
  /** A docked card's head in place of the card's own: the dock's line,
   * which says what else waits and folds it. */
  head?: ReactNode;
  /** Report discrete layout measurements (and optional Home expand/collapse toggle) to Core. */
  onReportLayout?: (
    approvalId: string,
    bodyVersion: string,
    measured: boolean,
    overflows: boolean,
    atBottom: boolean,
    expanded?: boolean,
  ) => void;
  /** Writing a reason, which keeps a docked card open whatever the room. */
  onDenying?: (open: boolean) => void;
  onResolve: (allow: boolean, reason: string, always: boolean) => void;
  onRetry?: () => void;
  onAbandon?: () => void;
}

export function ApprovalCard({
  approvalId = "",
  agent,
  kind,
  body,
  description = "",
  truncated = false,
  isSkeleton = false,
  alwaysLabel = "",
  denyReasonPlaceholder = "",
  timeText = "",
  hot = false,
  locked = false,
  actions,
  command,
  reason: controlledReason,
  onReasonChange,
  title,
  where,
  onOpen,
  docked = false,
  head: dockHead,
  onReportLayout,
  onDenying,
  onResolve,
  onRetry,
  onAbandon,
}: ApprovalCardProps) {
  const [localReason, setLocalReason] = useState("");
  const [shortViewport, setShortViewport] = useState(false);
  const scrollRef = useRef(null as HTMLDivElement | null);
  const cmd = useRef(null as HTMLPreElement | null);
  const [lines, setLines] = useState(() => linesOf(null, "❯ " + body));
  const lastReport = useRef("");

  const bodyVersion = actions?.bodyVersion ?? "";
  const denying = !!actions?.showDenyForm;
  const submitted = !!actions?.showSubmitted;
  const showFullCommand = !!actions?.showFullCommand;
  const needScrollToView = !!actions?.needScrollToView;
  const clamped = !docked && !!actions?.showExpand;
  const showCollapse = !!actions?.showCollapse;

  const emitLayout = useCallback(
    (aid: string, ver: string, measured: boolean, overflows: boolean, atBottom: boolean, expanded?: boolean) => {
      if (!ver || !onReportLayout) return;
      const key = `${aid}|${ver}|${measured ? 1 : 0}|${overflows ? 1 : 0}|${atBottom ? 1 : 0}|${expanded === undefined ? "-" : expanded ? 1 : 0}`;
      if (expanded === undefined && lastReport.current === key) return;
      lastReport.current = key;
      onReportLayout(aid, ver, measured, overflows, atBottom, expanded);
    },
    [onReportLayout],
  );

  const measureScroll = useCallback(() => {
    if (!docked || isSkeleton || submitted || !bodyVersion) return;
    const el = scrollRef.current;
    if (!el) return;
    const overflows = approvalNeedsScroll(el);
    const atBottom = isApprovalAtBottom(el);
    emitLayout(approvalId, bodyVersion, true, overflows, atBottom);
  }, [docked, isSkeleton, submitted, approvalId, bodyVersion, emitLayout]);

  useLayoutEffect(() => {
    if (docked || isSkeleton || submitted) return;
    const capturedApprovalId = approvalId;
    const capturedVersion = bodyVersion;
    const capturedReport = onReportLayout;
    const measure = () => {
      const count = linesOf(cmd.current, "❯ " + body);
      setLines(count);
      if (capturedVersion) {
        const overflows = count > CARD_LINES;
        emitLayout(capturedApprovalId, capturedVersion, true, overflows, !overflows);
      }
    };
    measure();
    const ro = typeof ResizeObserver !== "undefined" && cmd.current ? new ResizeObserver(measure) : null;
    if (ro && cmd.current) ro.observe(cmd.current);
    return () => {
      ro?.disconnect();
      if (capturedVersion) {
        lastReport.current = "";
        capturedReport?.(capturedApprovalId, capturedVersion, false, false, false);
      }
    };
  }, [docked, isSkeleton, submitted, approvalId, body, bodyVersion, onReportLayout, emitLayout]);

  useLayoutEffect(() => {
    if (!docked || isSkeleton || submitted || !bodyVersion) return;
    const capturedApprovalId = approvalId;
    const capturedVersion = bodyVersion;
    const capturedReport = onReportLayout;
    measureScroll();
    const el = scrollRef.current;
    const ro = el && typeof ResizeObserver !== "undefined" ? new ResizeObserver(measureScroll) : null;
    if (ro && el) ro.observe(el);
    return () => {
      ro?.disconnect();
      lastReport.current = "";
      capturedReport?.(capturedApprovalId, capturedVersion, false, false, false);
    };
  }, [docked, isSkeleton, submitted, approvalId, bodyVersion, onReportLayout, measureScroll]);

  useEffect(() => {
    if (!docked || !denying || typeof window === "undefined") {
      setShortViewport(false);
      return;
    }
    const check = () => {
      setShortViewport(isShortApprovalViewport());
    };
    check();
    window.visualViewport?.addEventListener("resize", check);
    window.addEventListener("resize", check);
    return () => {
      window.visualViewport?.removeEventListener("resize", check);
      window.removeEventListener("resize", check);
    };
  }, [docked, denying]);

  const reason = controlledReason ?? localReason;
  const setReason = (v: string) => {
    if (onReasonChange) onReasonChange(v);
    else setLocalReason(v);
  };

  const cmdBusy = !!command?.busy;
  const cmdFailed = !!command?.failed;
  const resultMsg = textOf(command?.resultText);

  let leadIcon: ReactNode = <i />;
  if (agent) {
    leadIcon = (
      <i className="dock-ic">
        <AgentMark agent={agent} named />
      </i>
    );
  }

  const head = (right: ReactNode, isHot = false) => (
    <div className="k">
      {leadIcon}
      {kind}
      {right && <span className={isHot ? "hot" : ""}>{right}</span>}
    </div>
  );

  if (isSkeleton) {
    return (
      <div className="tc">
        {head("")}
        <div className="y">{i18n.t("session.skeleton")}</div>
      </div>
    );
  }

  if (submitted) {
    return (
      <div className="tc line" role="status">
        <div className="k">
          {leadIcon}
          {kind}
          <span className={cmdFailed ? "red" : ""}>{resultMsg}</span>
        </div>
        {cmdFailed && command?.canRetry && onRetry && (
          <button onClick={onRetry}>{i18n.t("common.retry")}</button>
        )}
        {cmdFailed && command?.canAbandon && onAbandon && (
          <button onClick={onAbandon}>{i18n.t("common.cancel")}</button>
        )}
      </div>
    );
  }

  const submit = (allow: boolean, why = "", always = false) => {
    if (allow && !actions?.allowEnabled) return;
    onResolve(allow, why, always);
  };

  const submitDeny = () => {
    submit(false, reason.trim(), false);
  };

  const scrollToBottom = () => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    measureScroll();
  };

  const setExpanded = (expanded: boolean) => {
    if (!bodyVersion) return;
    emitLayout(approvalId, bodyVersion, true, true, false, expanded);
  };

  const more = Math.max(0, lines - CARD_LINES);
  const clamp = clamped ? CARD_LINES : 0;

  const commandBody = (
    <>
      <pre ref={cmd} className={"cmd" + (clamp ? " clamp" : "")} style={clamp ? ({ "--lines": clamp } as CSSProperties) : undefined}>
        <b>❯ </b>
        {body}
      </pre>
      {clamped && more > 0 && (
        <div className="ml">{i18n.t("markdown.ios_hidden_lines", { count: more })}</div>
      )}
      {!clamped && showCollapse && (
        <div className="ml">
          {i18n.t("markdown.line_count", { count: lines })}
          <button aria-expanded onClick={() => setExpanded(false)}>{i18n.t("markdown.collapse")}</button>
        </div>
      )}
      {truncated && <div className="ml red">{i18n.t("approval.truncated")}</div>}
      {!denying && description && <div className="y">{description}</div>}
    </>
  );

  const denySubmitEnabled = !!actions?.denySubmitEnabled;
  const cancelDenyEnabled = !cmdBusy;

  const renderActions = () => (
    <>
      {denying ? (
        <>
          <textarea
            className="inp"
            autoFocus
            rows={1}
            readOnly={cmdBusy}
            aria-label={i18n.t("approval.denial_reason")}
            placeholder={denyReasonPlaceholder}
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                if (cancelDenyEnabled) onDenying?.(false);
              } else if (e.key === "Enter" && !e.nativeEvent.isComposing && (!e.shiftKey || e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                if (denySubmitEnabled) submitDeny();
              }
            }}
          />
          {cmdFailed && resultMsg && <div className="deny-err" role="alert">{resultMsg}</div>}
          <div className="btns decide">
            <button className="btn" disabled={!cancelDenyEnabled} onClick={() => onDenying?.(false)}>
              {i18n.t("common.cancel")}
            </button>
            <button className={"btn pri" + (cmdBusy ? " spin-btn" : "")} disabled={!denySubmitEnabled} onClick={submitDeny}>
              {cmdBusy ? (
                <>
                  <LoaderCircle />
                  {i18n.t("approval.denying")}
                </>
              ) : cmdFailed ? (
                i18n.t("approval.retry_deny")
              ) : (
                i18n.t("approval.deny")
              )}
            </button>
          </div>
        </>
      ) : (
        <div className="btns decide">
          <button className="btn" disabled={locked} onClick={() => onDenying?.(true)}>
            {i18n.t("approval.deny")}
          </button>
          {showFullCommand && (
            <button className="btn pri" aria-expanded={false} onClick={() => setExpanded(true)}>
              {i18n.t("approval.full_command")}
            </button>
          )}
          {needScrollToView && (
            <button className="btn pri" disabled={locked} onClick={scrollToBottom}>
              {i18n.t("approval.scroll_to_view")}
            </button>
          )}
          {!showFullCommand && !needScrollToView && (
            <button className="btn pri" disabled={!actions?.allowEnabled} onClick={() => submit(true, "", false)}>
              {i18n.t("approval.allow")}
            </button>
          )}
        </div>
      )}
      {actions?.showAlwaysAllow && (
        <div className="ml">
          <button onClick={() => submit(true, "", true)}>
            {alwaysLabel}
          </button>
        </div>
      )}
      {denying && clamped && (
        <div className="ml">
          <button onClick={() => setExpanded(true)}>{i18n.t("approval.full_command")}</button>
        </div>
      )}
    </>
  );

  if (docked) {
    return (
      <div className={"tc" + (denying ? " docked-deny" : "") + (shortViewport ? " short-vp" : "")}>
        {dockHead ?? head(timeText, hot)}
        <div className="pending-content">
          <div ref={scrollRef} className="pending-scroll" onScroll={measureScroll}>{commandBody}</div>
          <div className="pending-actions">{renderActions()}</div>
        </div>
      </div>
    );
  }

  return (
    <div className="tc">
      {head(timeText, hot)}
      {title !== undefined && (
        <h4>
          <button onClick={onOpen}>
            <span>{title}</span>
            <ChevronRight />
          </button>
        </h4>
      )}
      {where && <div className="m">{where}</div>}
      {commandBody}
      {renderActions()}
    </div>
  );
}
