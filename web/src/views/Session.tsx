import {
  routeForTask,
  sessionDraftScope,
  useAttachmentDraftView,
  useCoreHost,
  useScheduleSessionStripView,
  useSessionView,
  type DraftCandidateEntry,
  type Go,
  type SessionWindowOptions,
} from "../core/host";
import { renderText } from "../core/text";
import {
  SessionSimpleCommandKind,
  type SessionRestoreComposerEffect,
} from "../gen/remoteagent/core/v1/session_view_pb";
import { ApprovalMode, SendMode } from "../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../gen/remoteagent/v1/local_pb";
import { type Remote } from "../remote";
import { useRemote } from "../ui";
import { AttachButton, TrayView, useDropPaste } from "./Attach";
import { type ImageAnchor } from "./Images";
import { SessionScreenView, type SessionScreenViewProps } from "./session/SessionScreenView";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";

export { SessionScreenView, type SessionScreenViewProps };

const DEFAULT_WINDOW_LIMIT = 80;

export interface SessionRouteMeta {
  sessionId: string;
  found: boolean;
  scheduleRoute?: string;
}

export function SessionPage({
  remote,
  sessionId,
  onBack,
  wide,
  go,
  onRouteMeta,
}: {
  remote: Remote;
  sessionId: string;
  onBack: () => void;
  wide: boolean;
  go?: Go;
  onRouteMeta?: (meta: SessionRouteMeta | null) => void;
}) {
  useRemote(remote);
  const host = useCoreHost(remote, go);
  const [windowLimit, setWindowLimit] = useState(DEFAULT_WINDOW_LIMIT);
  const [expandedGroups, setExpandedGroups] = useState<string[]>([]);

  useEffect(() => {
    setWindowLimit(DEFAULT_WINDOW_LIMIT);
    setExpandedGroups([]);
  }, [sessionId]);

  useEffect(() => {
    host.scheduleSetVisibleSession(sessionId);
    return () => host.scheduleSetVisibleSession("");
  }, [host, sessionId]);

  const scheduleFocus = host.getScheduleFocus(sessionId);
  const stripVm = useScheduleSessionStripView(host, sessionId);
  const windowOpts = useMemo<SessionWindowOptions>(
    () => ({
      limit: windowLimit,
      revealSeq: scheduleFocus?.seq ?? 0n,
      revealRunId: scheduleFocus?.runId ?? "",
      expandedGroupIds: expandedGroups,
    }),
    [windowLimit, scheduleFocus?.seq, scheduleFocus?.runId, expandedGroups],
  );

  const vm = useSessionView(host, sessionId, windowOpts, { refreshModels: true, refreshSettings: true });
  const header = vm.header;
  const headerFound = !!header?.found;
  const headerScheduleRoute =
    headerFound && header?.taskOwned && header.scheduledTaskId
      ? routeForTask(header.machineId, header.scheduledTaskId)
      : undefined;
  useLayoutEffect(() => {
    if (!onRouteMeta) return;
    onRouteMeta({ sessionId, found: headerFound, scheduleRoute: headerScheduleRoute });
    return () => onRouteMeta(null);
  }, [onRouteMeta, sessionId, headerFound, headerScheduleRoute]);
  const machineId = header?.machineId ?? "";
  const caps = header?.capabilities;
  const scope = useMemo(() => sessionDraftScope(sessionId), [sessionId]);
  const draftVm = useAttachmentDraftView(host, scope);
  const draft = vm.composer?.draft ?? draftVm.draft;

  useEffect(() => {
    host.draftOpen(scope, machineId);
  }, [host, scope, machineId]);

  const [toast, setToast] = useState("");
  const toastRef = useRef(setToast);
  toastRef.current = setToast;
  const [sent, setSent] = useState(0);
  const [composerKey, setComposerKey] = useState(0);
  const composerRef = useRef<HTMLTextAreaElement>(null);

  const attachWhy = renderText(caps?.imageUploadBlockedReason);
  const onPickFiles = useCallback(
    (entries: DraftCandidateEntry[], forceFile: boolean) => {
      host.stageAndAddDraftItems(scope, entries, forceFile);
    },
    [host, scope],
  );
  const drop = useDropPaste(onPickFiles, attachWhy, toastRef.current);

  useEffect(() => {
    return host.onRestoreComposer(sessionId, (_eff: SessionRestoreComposerEffect) => {
      setComposerKey((k) => k + 1);
      setTimeout(() => composerRef.current?.focus());
    });
  }, [host, sessionId]);

  const handleSend = useCallback(
    (_text: string, mode: SendMode) => {
      host.draftSendSession(sessionId, mode);
      setSent((n) => n + 1);
    },
    [host, sessionId],
  );

  const handleBack = () => {
    if (go && header?.taskOwned && header.scheduledTaskId && header.machineId) {
      go(routeForTask(header.machineId, header.scheduledTaskId));
      return;
    }
    onBack();
  };

  const approvalId = vm.dock?.detail.case === "approval" ? vm.dock.detail.value.approvalId : "";
  const approvalReason = approvalId ? (remote.approvalReasons.get(approvalId) ?? "") : "";

  const timelineRef = useRef(vm.timeline);
  timelineRef.current = vm.timeline;

  const onEditApprovalDeny = useCallback(
    (approvalId: string, open: boolean) => host.sessionEditApprovalDeny(sessionId, approvalId, open),
    [host, sessionId],
  );
  const onResolveApproval = useCallback(
    (approvalId: string, allow: boolean, always: boolean, denyReason: string) =>
      host.sessionResolveApproval(sessionId, approvalId, allow, always, denyReason),
    [host, sessionId],
  );
  const onToggleQuestionOption = useCallback(
    (questionId: string, optionNum: number) => host.sessionToggleQuestionOption(sessionId, questionId, optionNum),
    [host, sessionId],
  );
  const onAnswerQuestion = useCallback(
    (questionId: string, optionNum: number, optionNums?: number[]) =>
      host.sessionAnswerQuestion(sessionId, questionId, optionNum, optionNums ?? []),
    [host, sessionId],
  );
  const onAnswerPlan = useCallback((choice: PlanChoice) => host.sessionAnswerPlan(sessionId, choice), [host, sessionId]);
  const onSimpleCommand = useCallback(
    (kind: SessionSimpleCommandKind) => host.sessionSimpleCommand(sessionId, kind),
    [host, sessionId],
  );
  const onRename = useCallback((title: string) => host.sessionRename(sessionId, title), [host, sessionId]);
  const onSetApprovalMode = useCallback(
    (mode: ApprovalMode) => host.sessionSetApprovalMode(sessionId, mode),
    [host, sessionId],
  );
  const onSetModel = useCallback(
    (model: string, effort: string) => host.sessionSetModel(sessionId, model, effort),
    [host, sessionId],
  );
  const onRetryCommand = useCallback((slotKey: string) => host.sessionRetryCommand(sessionId, slotKey), [host, sessionId]);
  const onAbandonCommand = useCallback(
    (slotKey: string) => host.sessionAbandonCommand(slotKey, sessionId),
    [host, sessionId],
  );
  const onCancelTrayItem = useCallback((reqId: string) => host.sessionCancelTrayItem(sessionId, reqId), [host, sessionId]);
  const onIgnoreTrayItem = useCallback((reqId: string) => host.sessionIgnoreTrayItem(sessionId, reqId), [host, sessionId]);
  const onPromoteTrayItem = useCallback((reqId: string) => host.sessionPromoteTrayItem(sessionId, reqId), [host, sessionId]);
  const onRestoreTrayItem = useCallback((reqId: string) => host.sessionRestoreTrayItem(sessionId, reqId), [host, sessionId]);
  const onRetryTrayItem = useCallback((reqId: string) => host.sessionRetryTrayItem(sessionId, reqId), [host, sessionId]);
  const onResumeTrayItem = useCallback((reqId: string) => host.sessionResumeTrayItem(sessionId, reqId), [host, sessionId]);
  const onCancelAllPaused = useCallback(() => host.sessionCancelAllPaused(sessionId), [host, sessionId]);
  const onUndoCancel = useCallback(() => host.sessionUndoCancel(sessionId), [host, sessionId]);
  const onRestoreText = useCallback(
    (_text: string, reqId?: string) => {
      if (reqId) host.draftPutBackInput(sessionId, reqId);
    },
    [host, sessionId],
  );
  const onDraft = useCallback((text: string) => host.draftSetText(scope, text), [host, scope]);
  const vmRef = useRef(vm);
  vmRef.current = vm;
  const loadEarlierPendingRef = useRef(false);
  useEffect(() => {
    if (!vm.loadingEarlierMessages) {
      loadEarlierPendingRef.current = false;
    }
  }, [vm, sessionId]);
  const onLoadEarlier = useCallback(() => {
    const tl = timelineRef.current;
    const curVm = vmRef.current;
    if (!tl) return;
    if (tl.hasEarlier) {
      setWindowLimit((n) => Math.max(n, tl.items.length) + DEFAULT_WINDOW_LIMIT);
      return;
    }
    if (curVm.hasEarlierMessages) {
      if (curVm.loadingEarlierMessages || loadEarlierPendingRef.current) return;
      loadEarlierPendingRef.current = true;
      setWindowLimit((n) => Math.max(n, tl.items.length) + 200);
      host.sessionLoadEarlier(sessionId);
      return;
    }
    if (tl.hasGap && !tl.backfilling && !tl.fetching) {
      host.retryEvents(sessionId);
    }
  }, [host, sessionId]);
  const onRetrySession = useCallback(() => host.retrySession(sessionId), [host, sessionId]);
  const onRetryEvents = useCallback(() => host.retryEvents(sessionId), [host, sessionId]);
  const onRefreshModels = useCallback(() => host.sessionOpen(sessionId, true, false), [host, sessionId]);
  const onExpandGroup = useCallback(
    (groupId: string) => setExpandedGroups((old) => (old.includes(groupId) ? old : [...old, groupId])),
    [],
  );
  const onScheduleRevealed = useCallback(() => host.clearScheduleFocus(sessionId), [host, sessionId]);
  const onOpenImageViewer = useCallback(
    (anchor: ImageAnchor) => host.sessionImageViewerOpen(sessionId, anchor),
    [host, sessionId],
  );
  const onNavigateImageViewer = useCallback(
    (delta: number) => host.sessionImageViewerNavigate(sessionId, { delta }),
    [host, sessionId],
  );
  const onCloseImageViewer = useCallback(() => host.sessionImageViewerClose(sessionId), [host, sessionId]);
  const viewerOpenRef = useRef(false);
  viewerOpenRef.current = !!vm.imageViewer?.open;
  useEffect(() => {
    return () => {
      if (viewerOpenRef.current) host.sessionImageViewerClose(sessionId);
    };
  }, [host, sessionId]);

  return (
    <SessionScreenView
      vm={vm}
      wide={wide}
      onBack={handleBack}
      go={go}
      remote={remote}
      scheduleTaskCount={stripVm.visible ? stripVm.tasks.length : 0}
      draft={draft?.text ?? ""}
      onDraft={onDraft}
      draftView={draft}
      attachments={host.attachments}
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
      attach={<AttachButton draft={draft} supportsFiles={!!caps?.supportsFiles} blocked={attachWhy} onPickFiles={onPickFiles} onBlocked={setToast} />}
      cardProps={wide ? drop.props : { onPaste: drop.props.onPaste }}
      dropping={drop.over}
      composerRef={composerRef}
      composerKey={composerKey}
      approvalReason={approvalReason}
      onApprovalReasonChange={(id, v) => {
        if (v) remote.approvalReasons.set(id, v);
        else remote.approvalReasons.delete(id);
        remote.touch();
      }}
      toast={toast}
      onClearToast={() => setToast("")}
      sentCount={sent}
      onSend={handleSend}
      onEditApprovalDeny={onEditApprovalDeny}
      onResolveApproval={onResolveApproval}
      onToggleQuestionOption={onToggleQuestionOption}
      onAnswerQuestion={onAnswerQuestion}
      onAnswerPlan={onAnswerPlan}
      onSimpleCommand={onSimpleCommand}
      onRename={onRename}
      onSetApprovalMode={onSetApprovalMode}
      onSetModel={onSetModel}
      onRetryCommand={onRetryCommand}
      onAbandonCommand={onAbandonCommand}
      onCancelTrayItem={onCancelTrayItem}
      onIgnoreTrayItem={onIgnoreTrayItem}
      onPromoteTrayItem={onPromoteTrayItem}
      onRestoreTrayItem={onRestoreTrayItem}
      onRetryTrayItem={onRetryTrayItem}
      onResumeTrayItem={onResumeTrayItem}
      onCancelAllPaused={onCancelAllPaused}
      onUndoCancel={onUndoCancel}
      onRestoreText={onRestoreText}
      onLoadEarlier={onLoadEarlier}
      onRetrySession={onRetrySession}
      onRetryEvents={onRetryEvents}
      onRefreshModels={onRefreshModels}
      onExpandGroup={onExpandGroup}
      onScheduleRevealed={onScheduleRevealed}
      onOpenImageViewer={onOpenImageViewer}
      onNavigateImageViewer={onNavigateImageViewer}
      onCloseImageViewer={onCloseImageViewer}
    />
  );
}
