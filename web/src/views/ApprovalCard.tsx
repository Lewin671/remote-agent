import * as i18n from "../i18n";
// The dark card (design-system §6 终端卡): a command waiting to be allowed,
// dark in both themes, the same on the home, in a session's dock and on the
// approval page. What would run comes first, then why, then the buttons. On
// the home a command not shown whole cannot be allowed: the card offers
// 不允许 and 看完整命令 until it is opened in full. Docked (in a session, or
// on its own page) the command is whole and scrolls with the content above
// the buttons, which stay in view.

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { renderText } from "../core/text";
import { type SessionCommandState } from "../gen/remoteagent/core/v1/home_view_pb";
import { ChevronRight, LoaderCircle } from "../icons";
import { isApprovalAtBottom, isShortApprovalViewport } from "./approval-scroll";

/** Whole lines a card's command shows before 看完整命令. */
export const CARD_LINES = 5;

const latchedBottomIds = new Set<string>();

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
  kind: string;
  body: string;
  description?: string;
  truncated?: boolean;
  isSkeleton?: boolean;
  canAlwaysAllow?: boolean;
  alwaysLabel?: string;
  denyReasonPlaceholder?: string;
  timeText?: string;
  hot?: boolean;
  locked?: boolean;
  denySubmitDisabled?: boolean;
  command?: SessionCommandState;
  reason?: string;
  onReasonChange?: (v: string) => void;
  /** Core-driven deny-form open state when connected to Core; falls back to local state in previews/tests. */
  denyingOpen?: boolean;
  /** Core-driven flag to keep the full deny card open during delivery/failure. */
  holdOpenCard?: boolean;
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
  /** Writing a reason, which keeps a docked card open whatever the room. */
  onDenying?: (open: boolean) => void;
  onResolve: (allow: boolean, reason: string, always: boolean) => void;
  onRetry?: () => void;
  onAbandon?: () => void;
}

export function ApprovalCard({
  approvalId = "",
  kind,
  body,
  description = "",
  truncated = false,
  isSkeleton = false,
  canAlwaysAllow = false,
  alwaysLabel = "",
  denyReasonPlaceholder = "",
  timeText = "",
  hot = false,
  locked = false,
  denySubmitDisabled = false,
  command,
  reason: controlledReason,
  onReasonChange,
  denyingOpen,
  holdOpenCard,
  title,
  where,
  onOpen,
  docked = false,
  head: dockHead,
  onDenying,
  onResolve,
  onRetry,
  onAbandon,
}: ApprovalCardProps) {
  const [full, setFull] = useState(false);
  const [localDenying, setLocalDenying] = useState(false);
  const [localReason, setLocalReason] = useState("");
  const [reachedBottom, setReachedBottom] = useState(() => !docked || (!!approvalId && latchedBottomIds.has(approvalId)));
  const [shortViewport, setShortViewport] = useState(false);
  const scrollRef = useRef(null as HTMLDivElement | null);
  const denying = denyingOpen ?? localDenying;
  const setDenying = (v: boolean) => {
    if (denyingOpen === undefined) setLocalDenying(v);
    onDenying?.(v);
  };
  const cmd = useRef(null as HTMLPreElement | null);
  const [lines, setLines] = useState(() => linesOf(null, "❯ " + body));

  const checkScrollBottom = useCallback(() => {
    if (!docked) {
      setReachedBottom(true);
      return;
    }
    if (approvalId && latchedBottomIds.has(approvalId)) {
      setReachedBottom(true);
      return;
    }
    const el = scrollRef.current;
    if (!el) return;
    if (isApprovalAtBottom(el)) {
      if (approvalId && el.clientHeight > 0) latchedBottomIds.add(approvalId);
      setReachedBottom(true);
    } else {
      setReachedBottom(false);
    }
  }, [approvalId, docked]);

  useLayoutEffect(() => {
    // Measured open, or with no clamp: a clamped box's scroll height is
    // still the whole text's, so either way it counts every line.
    const measure = () => setLines(linesOf(cmd.current, "❯ " + body));
    measure();
    if (typeof ResizeObserver === "undefined" || !cmd.current) return;
    const ro = new ResizeObserver(measure);
    ro.observe(cmd.current);
    return () => ro.disconnect();
  }, [body]);

  useLayoutEffect(() => {
    checkScrollBottom();
    const el = scrollRef.current;
    if (!docked || !el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(checkScrollBottom);
    ro.observe(el);
    return () => ro.disconnect();
  }, [docked, body, denying, checkScrollBottom]);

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
  const resultMsg = renderText(command?.resultText);

  const head = (right: ReactNode, isHot = false) => (
    <div className="k">
      <i />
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

  // While denying with reason, keep the full card open during delivery & failure so the draft and command remain visible.
  const holdDenyCard = holdOpenCard !== undefined ? holdOpenCard : denying && (cmdBusy || cmdFailed);

  // Submitted or failed: one line of where it stands (unless holding the open deny card).
  if ((cmdBusy || cmdFailed) && !holdDenyCard) {
    return (
      <div className="tc line" role="status">
        <div className="k">
          <i />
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
    onResolve(allow, why, always);
  };

  const submitDeny = () => {
    submit(false, reason.trim(), false);
  };

  const scrollToBottom = () => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    if (isApprovalAtBottom(el)) {
      if (approvalId) latchedBottomIds.add(approvalId);
      setReachedBottom(true);
    }
  };

  const more = docked ? 0 : lines - CARD_LINES;
  const cut = more > 0 && !full;
  const clamp = docked ? 0 : cut ? CARD_LINES : 0;

  const commandBody = (
    <>
      <pre ref={cmd} className={"cmd" + (clamp ? " clamp" : "")} style={clamp ? ({ "--lines": clamp } as CSSProperties) : undefined}>
        <b>❯ </b>
        {body}
      </pre>
      {cut ? (
        <div className="ml">{i18n.t("markdown.ios_hidden_lines", { count: more })}</div>
      ) : full && more > 0 ? (
        <div className="ml">
          {i18n.t("markdown.line_count", { count: lines })}
          <button aria-expanded onClick={() => setFull(false)}>{i18n.t("markdown.collapse")}</button>
        </div>
      ) : null}
      {truncated && <div className="ml red">{i18n.t("approval.truncated")}</div>}
      {!denying && description && <div className="y">{description}</div>}
    </>
  );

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
                if (!cmdBusy) setDenying(false);
              } else if (e.key === "Enter" && !e.nativeEvent.isComposing && (!e.shiftKey || e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                if (!denySubmitDisabled) submitDeny();
              }
            }}
          />
          {cmdFailed && resultMsg && <div className="deny-err" role="alert">{resultMsg}</div>}
          <div className="btns decide">
            <button className="btn" disabled={cmdBusy} onClick={() => setDenying(false)}>
              {i18n.t("common.cancel")}
            </button>
            <button className={"btn pri" + (cmdBusy ? " spin-btn" : "")} disabled={denySubmitDisabled} onClick={submitDeny}>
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
          <button className="btn" disabled={locked} onClick={() => setDenying(true)}>
            {i18n.t("approval.deny")}
          </button>
          {cut && (
            <button className="btn pri" aria-expanded={false} onClick={() => setFull(true)}>
              {i18n.t("approval.full_command")}
            </button>
          )}
          {!cut && docked && !reachedBottom && !truncated && (
            <button className="btn pri" disabled={locked} onClick={scrollToBottom}>
              {i18n.t("approval.scroll_to_view")}
            </button>
          )}
          {!cut && !(docked && !reachedBottom && !truncated) && (
            <button className="btn pri" disabled={locked || truncated} onClick={() => submit(true, "", false)}>
              {i18n.t("approval.allow")}
            </button>
          )}
        </div>
      )}
      {canAlwaysAllow && !denying && !cut && reachedBottom && (
        <div className="ml">
          <button disabled={locked || truncated} onClick={() => submit(true, "", true)}>
            {alwaysLabel}
          </button>
        </div>
      )}
      {denying && !docked && cut && (
        <div className="ml">
          <button onClick={() => setFull(true)}>{i18n.t("approval.full_command")}</button>
        </div>
      )}
    </>
  );

  if (docked) {
    return (
      <div className={"tc" + (denying ? " docked-deny" : "") + (shortViewport ? " short-vp" : "")}>
        {dockHead ?? head(timeText, hot)}
        <div className="pending-content">
          <div ref={scrollRef} className="pending-scroll" onScroll={checkScrollBottom}>{commandBody}</div>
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
