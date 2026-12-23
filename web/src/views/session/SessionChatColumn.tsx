import * as i18n from "../../i18n";
import type { AttachmentExecutor } from "../../attachment-executor";
import {
  getCoreHost,
  sessionDraftScope,
  useAttachmentDraftView,
  type CoreHost,
  type DraftCandidateEntry,
} from "../../core/host";
import { renderText } from "../../core/text";
import type { AttachmentDraftView, OutboxAttachmentSummary } from "../../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionSimpleCommandKind,
  SessionTrayGroupKind,
  type SessionBottomCardView,
  type SessionComposerView,
  type SessionViewModel,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { SendMode } from "../../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../../gen/remoteagent/v1/local_pb";
import { canAnimate } from "../../motion";
import { type Remote } from "../../remote";
import { OverlayPortal, StateMark, useDialogFocus, useEscape, useOverlayExit } from "../../ui";
import { AttachButton, TrayView, useDropPaste } from "../Attach";
import { Composer } from "../Composer";
import { Dock } from "../Dock";
import { PendingTray } from "../Queue";
import { ChatBody } from "./SessionTimeline";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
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
  dockDenying: boolean;
  dockOpen: boolean;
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
  onCancelTrayItem: (requestId: string) => void;
  onIgnoreTrayItem: (requestId: string) => void;
  onPromoteTrayItem: (requestId: string) => void;
  onRestoreTrayItem: (requestId: string, replaceDraft?: boolean) => void;
  onRetryTrayItem: (requestId: string) => void;
  onResumeTrayItem: (requestId: string) => void;
  onCancelAllPaused: () => void;
  onUndoCancel: () => void;
  onRestoreText?: (text: string, requestId?: string) => void;
  onLoadEarlier: (auto?: boolean, windowFirstSeq?: bigint) => void;
  onRetrySession?: () => void;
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
  dockDenying,
  onDockDenyingChange,
  dockOpen,
  onDockOpenChange,
  onSend,
  onSimpleCommand,
  onOpenPage,
  onToTerminal,
  onEditApprovalDeny,
  onReportApprovalLayout,
  onSetDockFold,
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
  onRestoreText,
  onLoadEarlier,
  onRetrySession,
  onExpandGroup,
  onScheduleRevealed,
}: SessionChatColumnProps) {
  const sid = vm.sessionId;
  const header = vm.header;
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

  const [conflictEditId, setConflictEditId] = useState<string | null>(null);
  const trayRowRefs = useRef(new Map<string, HTMLDivElement>());
  const prevTraySnapRef = useRef<Array<{ id: string; text: string; top: number; left: number }>>([]);
  const prevUserIDsRef = useRef<{ sid: string; ids: Set<string> }>({ sid: "", ids: new Set() });
  const pendingTray = composer?.pendingTray;

  useEffect(() => {
    if (conflictEditId && !pendingTray?.orderedItems.some((it) => it.requestId === conflictEditId)) {
      setConflictEditId(null);
    }
  }, [conflictEditId, pendingTray?.orderedItems]);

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
              { transform: `translate(${dx}px, ${dy}px) scale(.98)`, opacity: 0.78 },
              { transform: "none", opacity: 1 },
            ],
            { duration: 200, easing: "cubic-bezier(.2, .8, .2, 1)" },
          );
        }
      }
    }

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

  const activeDraft = draftView ?? composer?.draft;
  let resolvedTrayView: ReactNode = trayView;
  if (resolvedTrayView === undefined && activeDraft) {
    resolvedTrayView = <TrayView draft={activeDraft} attachments={attachments} />;
  }
  const host = remote ? getCoreHost(remote) : undefined;
  const subscribeDraftLocally = !!host && draftView === undefined && trayView === undefined && attach === undefined;

  const hasUnsentDraftContent = useCallback((): boolean => {
    if (composerElRef.current?.value.trim()) return true;
    if (host) {
      const liveDraft = host.viewAttachmentDraft(sessionDraftScope(sid)).draft;
      if (liveDraft && (liveDraft.text.trim() || liveDraft.items.length > 0 || liveDraft.hasPendingPicks)) {
        return true;
      }
    }
    if (draft.trim()) return true;
    const dv = draftView ?? composer?.draft;
    return !!(dv && (dv.text.trim() || dv.items.length > 0 || dv.hasPendingPicks));
  }, [composerElRef, host, sid, draft, draftView, composer?.draft]);

  const performRestore = useCallback(
    (reqId: string, replaceDraft: boolean) => {
      if (host) host.draftFlush(sessionDraftScope(sid));
      onRestoreTrayItem(reqId, replaceDraft);
      composerElRef.current?.focus();
    },
    [host, sid, onRestoreTrayItem, composerElRef],
  );

  const handleRequestEditItem = useCallback(
    (reqId: string) => {
      if (hasUnsentDraftContent()) {
        setConflictEditId(reqId);
        return;
      }
      performRestore(reqId, false);
    },
    [hasUnsentDraftContent, performRestore],
  );

  const handleEditLatest = useCallback(() => {
    const ordered = pendingTray?.orderedItems ?? [];
    for (let i = ordered.length - 1; i >= 0; i--) {
      const it = ordered[i];
      const editable = it.canRestore && !it.restoreDisabled && (it.group !== SessionTrayGroupKind.UNSURE || it.restoredFromCrash);
      if (editable) {
        performRestore(it.requestId, false);
        return;
      }
    }
  }, [pendingTray?.orderedItems, performRestore]);

  const pendingVersion = useMemo(() => {
    const items = pendingTray?.orderedItems ?? [];
    if (items.length === 0) return "";
    return items
      .map((it) => `${it.requestId}:${it.group}:${it.statusText?.key ?? ""}:${it.reasonText?.key ?? ""}:${it.localAttachments.length}`)
      .join(",");
  }, [pendingTray?.orderedItems]);

  const pendingFooter = useMemo(
    () => (
      <PendingTray
        tray={pendingTray}
        attachments={attachments ?? host?.attachments}
        onTerminal={exited ? undefined : onToTerminal}
        onCancelItem={onCancelTrayItem}
        onIgnoreItem={onIgnoreTrayItem}
        onPromoteItem={onPromoteTrayItem}
        onRestoreItem={handleRequestEditItem}
        onRetryItem={onRetryTrayItem}
        onResumeItem={onResumeTrayItem}
        onCancelAllPaused={onCancelAllPaused}
        rowRefs={trayRowRefs}
      />
    ),
    [
      pendingTray,
      attachments,
      host?.attachments,
      exited,
      onToTerminal,
      onCancelTrayItem,
      onIgnoreTrayItem,
      onPromoteTrayItem,
      handleRequestEditItem,
      onRetryTrayItem,
      onResumeTrayItem,
      onCancelAllPaused,
    ],
  );

  return (
    <div className="ccol" ref={setColRef}>
      <ChatBody
        vm={vm}
        remote={remote}
        sent={sentCount}
        attachments={attachments}
        outboxAttachments={outboxAttachments}
        retainedReasons={retainedReasons}
        pendingFooter={pendingFooter}
        pendingVersion={pendingVersion}
        onRestoreText={onRestoreText}
        onTerminal={exited ? undefined : onToTerminal}
        onLoadEarlier={onLoadEarlier}
        onRetrySession={onRetrySession}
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
          dock={dock}
          agent={header?.agent}
          room={room}
          height={colHeight}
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
          onReportApprovalLayout={onReportApprovalLayout}
          onSetDockFold={onSetDockFold}
          onResolveApproval={onResolveApproval}
          onToggleQuestionOption={onToggleQuestionOption}
          onAnswerQuestion={onAnswerQuestion}
          onAnswerPlan={onAnswerPlan}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      )}
      {header?.taskOwned && <div className="schedule-reply-hint">{i18n.t("session.reply_moves")}</div>}
      {showEndCard && vm.bottomCard ? (
        <EndCard
          card={vm.bottomCard}
          onResume={() => onSimpleCommand(SessionSimpleCommandKind.RESUME)}
        />
      ) : null}
      {!showEndCard && !dockDenying && (
        subscribeDraftLocally ? (
          <SessionDraftComposer
            host={host}
            sessionId={sid}
            composerKey={composerKey}
            composerElRef={composerElRef}
            composer={composer}
            onSend={onSend}
            onInterrupt={() => onSimpleCommand(SessionSimpleCommandKind.INTERRUPT)}
            onEditLatest={handleEditLatest}
            onDraft={onDraft}
            demoted={dockOpen}
            wide={wide}
          />
        ) : (
          <Composer
            key={composerKey}
            ref={composerElRef}
            composer={composer}
            onSend={onSend}
            onInterrupt={() => onSimpleCommand(SessionSimpleCommandKind.INTERRUPT)}
            onEditLatest={handleEditLatest}
            onSetSwarm={(enabled) => host?.sessionSetSwarm(sid, enabled)}
            draft={draft}
            onDraft={onDraft}
            draftView={activeDraft}
            trayView={resolvedTrayView}
            attach={attach}
            cardProps={cardProps}
            dropping={dropping}
            demoted={dockOpen}
            wide={wide}
          />
        )
      )}
      {conflictEditId && (
        <EditConflictDialog
          onMerge={() => {
            const id = conflictEditId;
            setConflictEditId(null);
            performRestore(id, false);
          }}
          onReplace={() => {
            const id = conflictEditId;
            setConflictEditId(null);
            performRestore(id, true);
          }}
          onCancel={() => setConflictEditId(null)}
        />
      )}
    </div>
  );
}

function EditConflictDialog({
  onMerge,
  onReplace,
  onCancel,
}: {
  onMerge: () => void;
  onReplace: () => void;
  onCancel: () => void;
}) {
  useEscape(onCancel);
  const root = useRef<HTMLDivElement>(null);
  useOverlayExit(root);
  useDialogFocus(root);
  return (
    <OverlayPortal>
      <div className="overlay" ref={root}>
        <div className="dim" onClick={onCancel} />
        <div className="dialog" role="alertdialog" aria-modal="true">
          <h5>{i18n.t("queue.edit_conflict_title")}</h5>
          <p>{i18n.t("queue.edit_conflict_body")}</p>
          <div className="btns stack">
            <button type="button" className="btn pri" onClick={onMerge}>
              {i18n.t("queue.edit_conflict_merge")}
            </button>
            <button type="button" className="btn" onClick={onReplace}>
              {i18n.t("queue.edit_conflict_replace")}
            </button>
            <button type="button" className="btn" onClick={onCancel}>
              {i18n.t("common.cancel")}
            </button>
          </div>
        </div>
      </div>
    </OverlayPortal>
  );
}

/** Subscribes to ATTACHMENT_DRAFT close to Composer so typing never re-renders the timeline. */
function SessionDraftComposer({
  host,
  sessionId,
  composerKey,
  composerElRef,
  composer,
  onSend,
  onInterrupt,
  onEditLatest,
  onDraft,
  demoted,
  wide,
}: {
  host: CoreHost;
  sessionId: string;
  composerKey: number;
  composerElRef: RefObject<HTMLTextAreaElement | null>;
  composer?: SessionComposerView;
  onSend: (text: string, mode: SendMode) => void;
  onInterrupt: () => void;
  onEditLatest: () => void;
  onDraft: (v: string) => void;
  demoted: boolean;
  wide: boolean;
}) {
  const scope = useMemo(() => sessionDraftScope(sessionId), [sessionId]);
  const draftVm = useAttachmentDraftView(host, scope);
  const draft = draftVm.draft ?? composer?.draft;

  useEffect(() => {
    return () => host.draftFlush(scope);
  }, [host, scope]);

  const attachWhy = renderText(draft?.attachBlockedReason);
  const onPickFiles = useCallback(
    (entries: DraftCandidateEntry[], forceFile: boolean) => {
      host.stageAndAddDraftItems(scope, entries, forceFile);
    },
    [host, scope],
  );
  const onShowDraftNotice = useCallback(
    (why: string) => host.draftShowNotice(scope, why),
    [host, scope],
  );
  const drop = useDropPaste(onPickFiles, attachWhy, onShowDraftNotice);
  const handleFocusChange = useCallback(
    (focused: boolean) => {
      if (!focused) host.draftFlush(scope);
    },
    [host, scope],
  );

  return (
    <Composer
      key={composerKey}
      ref={composerElRef}
      composer={composer}
      onSend={onSend}
      onInterrupt={onInterrupt}
      onEditLatest={onEditLatest}
      onSetSwarm={(enabled) => host.sessionSetSwarm(sessionId, enabled)}
      draft={draft?.text ?? ""}
      onDraft={onDraft}
      draftView={draft}
      trayView={
        <TrayView
          draft={draft}
          attachments={host.attachments}
          onRemove={(id) => host.draftRemoveItem(scope, id)}
          onRetry={(id) => host.draftRetryItem(scope, id)}
          onPause={(id) => host.attachmentPauseUpload(scope, id)}
          onResume={(id) => host.attachmentResumeUpload(scope, id)}
          onSetOriginal={(orig) => host.draftSetOriginal(scope, orig)}
          onOpenViewer={(idx) => host.draftImageViewerOpen(scope, idx)}
          onNavigateViewer={(delta) => host.draftImageViewerNavigate(scope, { delta })}
          onCloseViewer={() => host.draftImageViewerClose(scope)}
        />
      }
      attach={<AttachButton draft={draft} onPickFiles={onPickFiles} onBlocked={onShowDraftNotice} />}
      cardProps={wide ? drop.props : { onPaste: drop.props.onPaste }}
      dropping={drop.over}
      demoted={demoted}
      wide={wide}
      onFocusChange={handleFocusChange}
    />
  );
}

function EndCard({ card, onResume }: { card: SessionBottomCardView; onResume: () => void }) {
  const mark = card.running ? "run" : "off";
  const btnCls = card.resumePrimary ? "btn pri" : "btn";
  const errCls = "d red";
  const title = renderText(card.title);
  const body = renderText(card.body);
  const action = renderText(card.resumeLabel);
  const err = renderText(card.errorText);
  return (
    <div className="endcard">
      <div className="h">
        <StateMark kind={mark} />
        {title}
      </div>
      {body && <div className="d">{body}</div>}
      {card.showResumeAction && (
        <div className="btns">
          <button className={btnCls} onClick={onResume}>
            {action}
          </button>
        </div>
      )}
      {err && <div className={errCls}>{err}</div>}
    </div>
  );
}
