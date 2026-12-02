import * as i18n from "../../i18n";
import type { AttachmentExecutor } from "../../attachment-executor";
import { renderText } from "../../core/text";
import type { AttachmentDraftView, OutboxAttachmentSummary } from "../../gen/remoteagent/core/v1/attachments_pb";
import {
  ComputerReachability,
  SessionSimpleCommandKind,
  type SessionActionsView,
  type SessionHeaderView,
  type SessionViewModel,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { SendMode } from "../../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../../gen/remoteagent/v1/local_pb";
import { canAnimate, easeBetween } from "../../motion";
import { type Remote } from "../../remote";
import { StateMark } from "../../ui";
import { TrayView } from "../Attach";
import { Composer } from "../Composer";
import { Dock } from "../Dock";
import { PendingTray } from "../Queue";
import { commandErrorText } from "./SessionHeader";
import { ChatBody } from "./SessionTimeline";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";

function useHeight(): [(el: HTMLElement | null) => void, number] {
  const [h, setH] = useState(0);
  const ro = useRef<ResizeObserver>(undefined);
  const ref = useCallback((el: HTMLElement | null) => {
    ro.current?.disconnect();
    if (!el) return;
    const o = new ResizeObserver(() => setH(el.clientHeight));
    o.observe(el);
    ro.current = o;
    setH(el.clientHeight);
  }, []);
  return [ref, h];
}

type OutboxMap = Map<string, readonly OutboxAttachmentSummary[]>;
interface RetainedReason { id: string; reason: string; }
type CardProps = React.HTMLAttributes<HTMLDivElement>;
interface ComposerRefHolder { ref: RefObject<HTMLTextAreaElement | null>; }
type StringSet = Set<string>;

interface SessionChatColumnProps {
  vm: SessionViewModel;
  remote?: Remote;
  wide: boolean;
  exited: boolean;
  showEndCard: boolean;
  sentCount: number;
  draft: string;
  draftView?: AttachmentDraftView;
  attachments?: AttachmentExecutor;
  outboxAttachments: OutboxMap;
  retainedReasons: RetainedReason[];
  trayView?: ReactNode;
  attach?: ReactNode;
  dropping: boolean;
  cardProps?: CardProps;
  composerElRef: ComposerRefHolder["ref"];
  composerKey: number;
  approvalReason?: string;
  toast: string;
  dockSeen: StringSet;
  dockClosed: StringSet;
  defaultDenying: boolean;
  dockDenying: boolean;
  dockOpen: boolean;
  defaultExpandedQueueAll: boolean;
  defaultKeyboardCollapsed: boolean;
  onDraft: (v: string) => void;
  onApprovalReasonChange?: (approvalId: string, v: string) => void;
  onClearToast?: () => void;
  onDockDenyingChange: (v: boolean) => void;
  onDockOpenChange: (v: boolean) => void;
  onSend: (text: string, mode: SendMode) => void;
  onSimpleCommand: (kind: SessionSimpleCommandKind) => void;
  onOpenPage: (page: "" | "plan" | "question" | { approval: string }) => void;
  onToTerminal: () => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string) => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
  onCancelTrayItem: (requestId: string) => void;
  onIgnoreTrayItem: (requestId: string) => void;
  onPromoteTrayItem: (requestId: string) => void;
  onRestoreTrayItem: (requestId: string) => void;
  onRetryTrayItem: (requestId: string) => void;
  onResumeTrayItem: (requestId: string) => void;
  onCancelAllPaused: () => void;
  onUndoCancel: () => void;
  onRestoreText?: (text: string, requestId?: string) => void;
  onLoadEarlier: () => void;
  onRetryEvents?: () => void;
  onExpandGroup: (groupId: string) => void;
  onScheduleRevealed?: () => void;
}

export function SessionChatColumn({
  vm,
  remote,
  wide,
  exited,
  showEndCard,
  sentCount,
  draft,
  onDraft,
  draftView,
  attachments,
  outboxAttachments,
  retainedReasons,
  trayView,
  attach,
  dropping,
  cardProps,
  composerElRef,
  composerKey,
  approvalReason,
  onApprovalReasonChange,
  toast,
  onClearToast,
  dockSeen,
  dockClosed,
  defaultDenying,
  dockDenying,
  onDockDenyingChange,
  dockOpen,
  onDockOpenChange,
  defaultExpandedQueueAll,
  defaultKeyboardCollapsed,
  onSend,
  onSimpleCommand,
  onOpenPage,
  onToTerminal,
  onEditApprovalDeny,
  onResolveApproval,
  onToggleQuestionOption,
  onAnswerQuestion,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
  onCancelTrayItem,
  onIgnoreTrayItem,
  onPromoteTrayItem,
  onRestoreTrayItem,
  onRetryTrayItem,
  onResumeTrayItem,
  onCancelAllPaused,
  onUndoCancel,
  onRestoreText,
  onLoadEarlier,
  onRetryEvents,
  onExpandGroup,
  onScheduleRevealed,
}: SessionChatColumnProps) {
  const sid = vm.sessionId;
  const header = vm.header;
  const actions = vm.actions;
  const dock = vm.dock;
  const composer = vm.composer;
  const timeline = vm.timeline;

  const [colRef, colHeight] = useHeight();
  const colNodeRef = useRef<HTMLDivElement | null>(null);
  const setColRef = useCallback(
    (el: HTMLDivElement | null) => {
      colNodeRef.current = el;
      colRef(el);
    },
    [colRef],
  );
  const room = colHeight > 0 ? colHeight - 230 : Infinity;

  // Mobile soft-keyboard tray collapse and 200ms FLIP row-to-bubble transition.
  const [composerFocused, setComposerFocused] = useState(false);
  const [kbCollapsed, setKbCollapsed] = useState(false);
  useEffect(() => {
    if (wide) {
      setKbCollapsed(false);
      return;
    }
    const vv = typeof window !== "undefined" ? window.visualViewport : null;
    if (!vv) return;
    const syncKb = () => {
      const drop = window.innerHeight - vv.height;
      setKbCollapsed(composerFocused && drop > 120);
    };
    syncKb();
    vv.addEventListener("resize", syncKb);
    return () => vv.removeEventListener("resize", syncKb);
  }, [wide, composerFocused]);

  const trayRowRefs = useRef(new Map<string, HTMLDivElement>());
  const prevTraySnapRef = useRef<Array<{ id: string; text: string; top: number; left: number }>>([]);
  const prevUserIDsRef = useRef<{ sid: string; ids: Set<string> }>({ sid: "", ids: new Set() });
  const prevTrayHeightRef = useRef<{ sid: string; h: number }>({ sid: "", h: 0 });
  const pendingTray = composer?.pendingTray;

  useLayoutEffect(() => {
    const items = timeline?.items ?? [];
    const curUserIDs = new Set<string>();
    const newUserMsgs: Array<{ id: string; reqId: string; text: string }> = [];
    const prevSet = prevUserIDsRef.current.sid === sid ? prevUserIDsRef.current.ids : null;
    for (const it of items) {
      if (it.kind.case === "userMessage") {
        curUserIDs.add(it.id);
        if (prevSet && !prevSet.has(it.id)) {
          newUserMsgs.push({
            id: it.id,
            reqId: it.kind.value.originRequestId,
            text: it.kind.value.text.trim(),
          });
        }
      }
    }

    const activeTrayIDs = new Set((pendingTray?.orderedItems ?? []).map((x) => x.requestId));
    const colEl = colNodeRef.current;
    const reduceMotion =
      !canAnimate() ||
      (typeof window !== "undefined" && !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches);

    if (prevSet && colEl && !reduceMotion && newUserMsgs.length > 0 && prevTraySnapRef.current.length > 0) {
      for (const msg of newUserMsgs) {
        const snap = prevTraySnapRef.current.find(
          (s) =>
            !activeTrayIDs.has(s.id) &&
            ((msg.reqId && s.id === msg.reqId) || (!msg.reqId && msg.text && s.text === msg.text)),
        );
        if (!snap) continue;
        const msgEl =
          colEl.querySelector<HTMLElement>(`[data-msg-id="${CSS.escape(msg.id)}"] .mo-text`) ??
          colEl.querySelector<HTMLElement>(`[data-msg-id="${CSS.escape(msg.id)}"]`);
        if (!msgEl || typeof msgEl.animate !== "function") continue;
        const to = msgEl.getBoundingClientRect();
        if (to.height <= 0 && to.width <= 0) continue;
        const dx = snap.left - to.left;
        const dy = snap.top - to.top;
        if (Math.abs(dx) > 1 || Math.abs(dy) > 1) {
          msgEl.animate(
            [
              { transform: `translate(${dx}px, ${dy}px) scale(.96)`, opacity: 0.72 },
              { transform: "none", opacity: 1 },
            ],
            { duration: 200, easing: "cubic-bezier(.2, .8, .2, 1)" },
          );
        }
      }
    }

    const ptrayEl = colEl?.querySelector<HTMLElement>(".ptray");
    const curTrayH = ptrayEl ? ptrayEl.getBoundingClientRect().height : 0;
    if (ptrayEl && prevTrayHeightRef.current.sid === sid && prevTrayHeightRef.current.h > 0 && curTrayH > 0 && !reduceMotion) {
      easeBetween(ptrayEl, prevTrayHeightRef.current.h, curTrayH);
    }
    prevTrayHeightRef.current = { sid, h: curTrayH };

    prevUserIDsRef.current = { sid, ids: curUserIDs };
    const nextSnap: Array<{ id: string; text: string; top: number; left: number }> = [];
    for (const it of pendingTray?.orderedItems ?? []) {
      const el = trayRowRefs.current.get(it.requestId);
      if (!el) continue;
      const r = el.getBoundingClientRect();
      nextSnap.push({ id: it.requestId, text: it.text.trim(), top: r.top, left: r.left });
    }
    prevTraySnapRef.current = nextSnap;
  }, [sid, timeline?.items, pendingTray?.orderedItems, colRef]);

  const interruptCmd = actions?.interrupt;
  const activeDraft = draftView ?? composer?.draft;
  let resolvedTrayView: ReactNode = trayView;
  if (resolvedTrayView === undefined && activeDraft) {
    resolvedTrayView = <TrayView draft={activeDraft} attachments={attachments} />;
  }

  return (
    <div className="ccol" ref={setColRef}>
      <ChatBody
        vm={vm}
        remote={remote}
        sent={sentCount}
        attachments={attachments}
        outboxAttachments={outboxAttachments}
        retainedReasons={retainedReasons}
        onRestoreText={onRestoreText}
        onTerminal={exited ? undefined : onToTerminal}
        onLoadEarlier={onLoadEarlier}
        onRetryEvents={onRetryEvents}
        onExpandGroup={onExpandGroup}
        onScheduleRevealed={onScheduleRevealed}
      />
      {toast && (
        <div className="toast" onClick={onClearToast}>
          {toast}
        </div>
      )}
      {!showEndCard && (
        <Dock
          sessionId={sid}
          dock={dock}
          header={header}
          drafting={!!draft.trim() || (activeDraft?.items.length ?? 0) > 0}
          room={room}
          height={colHeight}
          seenKeys={dockSeen}
          closedKeys={dockClosed}
          defaultDenying={defaultDenying}
          reason={approvalReason}
          onReasonChange={onApprovalReasonChange}
          onDenyingChange={onDockDenyingChange}
          onOpenChange={onDockOpenChange}
          onExpand={() => composerElRef.current?.blur()}
          onDetail={(id) => onOpenPage({ approval: id })}
          onPlan={() => onOpenPage("plan")}
          onQuestion={() => onOpenPage("question")}
          onTerminal={onToTerminal}
          onEditApprovalDeny={onEditApprovalDeny}
          onResolveApproval={onResolveApproval}
          onToggleQuestionOption={onToggleQuestionOption}
          onAnswerQuestion={onAnswerQuestion}
          onAnswerPlan={onAnswerPlan}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      )}
      {header?.taskOwned && <div className="schedule-reply-hint">{i18n.t("session.reply_moves")}</div>}
      {showEndCard ? (
        <EndCard
          header={header}
          actions={actions}
          composer={composer}
          onResume={() => onSimpleCommand(SessionSimpleCommandKind.RESUME)}
        />
      ) : null}
      {!showEndCard && !dockDenying && (
        <Composer
          key={composerKey}
          ref={composerElRef}
          composer={composer}
          onSend={onSend}
          onInterrupt={() => onSimpleCommand(SessionSimpleCommandKind.INTERRUPT)}
          draft={draft}
          onDraft={onDraft}
          draftView={activeDraft}
          trayView={resolvedTrayView}
          pendingTray={
            <PendingTray
              tray={composer?.pendingTray}
              keyboardCollapsed={defaultKeyboardCollapsed || kbCollapsed}
              onTerminal={exited ? undefined : onToTerminal}
              onCancelItem={onCancelTrayItem}
              onIgnoreItem={onIgnoreTrayItem}
              onPromoteItem={onPromoteTrayItem}
              onRestoreItem={onRestoreTrayItem}
              onRetryItem={onRetryTrayItem}
              onResumeItem={onResumeTrayItem}
              onCancelAllPaused={onCancelAllPaused}
              onUndo={onUndoCancel}
              rowRefs={trayRowRefs}
              defaultExpandedAll={defaultExpandedQueueAll}
            />
          }
          attach={attach}
          cardProps={cardProps}
          dropping={dropping}
          interruptDisabled={!!interruptCmd?.busy}
          demoted={dockOpen}
          wide={wide}
          onFocusChange={setComposerFocused}
        />
      )}
    </div>
  );
}

function EndCard({
  header,
  actions,
  composer,
  onResume,
}: {
  header?: SessionHeaderView;
  actions?: SessionActionsView;
  composer?: SessionViewModel["composer"];
  onResume: () => void;
}) {
  const ended = !!header?.exited;
  const mname = renderText(header?.computerName);
  const resumeCmd = actions?.resume;
  const resumeError = commandErrorText(resumeCmd);

  if (!ended) {
    return (
      <div className="endcard">
        <div className="h">
          <StateMark kind="off" />
          {renderText(composer?.disabledReason) || i18n.t("new_session.machine_offline", { name: mname })}
        </div>
        {header?.offlineText && <div className="d">{renderText(header.offlineText)}</div>}
      </div>
    );
  }

  const doResume = onResume;

  if (resumeCmd?.busy) {
    return (
      <div className="endcard">
        <div className="h">
          <StateMark kind="run" />
          {i18n.t("session.resuming")}
        </div>
        <div className="d">{i18n.t("session.reopen_agent", { name: mname, agent: header?.agentName ?? "" })}</div>
      </div>
    );
  }

  if (resumeError) {
    return (
      <div className="endcard">
        <div className="h">
          <StateMark kind="off" />
          {i18n.t("session.resume_failed")}
        </div>
        <div className="d">{resumeError}</div>
        <div className="btns">
          <button className="btn" onClick={doResume} disabled={!actions?.canResume}>
            {i18n.t("session.try_again")}
          </button>
        </div>
      </div>
    );
  }

  let resumeBody: ReactNode;
  if (header?.computerUnlinked) {
    resumeBody = <div className="d">{i18n.t("session.connect_resume")}</div>;
  } else if (header?.computerOnline || header?.computerReachability === ComputerReachability.UNKNOWN) {
    resumeBody = (
      <>
        <div className="d">
          {renderText(header.endedText) || renderText(actions?.resumeNote) || i18n.t("session.resume_note", { name: mname })}
        </div>
        {header?.computerOnline && (
          <div className="btns">
            <button className="btn pri" onClick={doResume} disabled={!actions?.canResume}>
              {i18n.t("session.resume")}
            </button>
          </div>
        )}
      </>
    );
  } else {
    resumeBody = <div className="d">{renderText(actions?.resumeNote) || i18n.t("session.offline_resume", { name: mname })}</div>;
  }

  return (
    <div className="endcard">
      <div className="h">
        <StateMark kind="off" />
        {i18n.t("session.ended")}
      </div>
      {resumeBody}
    </div>
  );
}
