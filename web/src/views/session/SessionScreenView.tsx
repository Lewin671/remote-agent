import * as i18n from "../../i18n";
import type { AttachmentExecutor } from "../../attachment-executor";
import { getCoreHost, type Go } from "../../core/host";
import { renderText } from "../../core/text";
import type { AttachmentDraftView, OutboxAttachmentSummary } from "../../gen/remoteagent/core/v1/attachments_pb";
import { SessionCommandStatus } from "../../gen/remoteagent/core/v1/home_view_pb";
import {
  ComputerReachability,
  SessionDockKind,
  SessionSimpleCommandKind,
  SharedFileWebPreviewKind,
  type SessionImageView,
  type SessionSharedFileItem,
  type SessionTimelineItem,
  type SessionViewerImageView,
  type SessionViewModel,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { ApprovalMode, SendMode } from "../../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../../gen/remoteagent/v1/local_pb";
import { type Remote } from "../../remote";
import { saveBlobAsDownload } from "../../shared-files";
import { ConnBar } from "../../ui";
import { getView, setView } from "../../view";
import { OpenImage, ViewerImagesMeta, viewerImageKey, type ImageAnchor } from "../Images";
import { ScheduleStrip } from "../pages";
import { SharedFileViewContext, type SharedFilePreviewTarget } from "../SharedFiles";
import { SessionChatColumn } from "./SessionChatColumn";
import { commandErrorText, SessionHeader, ViewSwitch, type Tab } from "./SessionHeader";
import {
  renderSessionDockPage,
  SessionLookupFailedPage,
  SessionMissingPage,
  SessionOverlays,
  type SessionPageOverlay,
} from "./SessionOverlays";
import { EMPTY_ITEMS } from "./SessionTimeline";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";

const TerminalView = lazy(() =>
  import("../Terminal").then((m) => ({ default: m.TerminalView })),
);

interface RetainedReason { id: string; reason: string; }
interface DockState { seen: Set<string>; closed: Set<string>; }
type CardProps = React.HTMLAttributes<HTMLDivElement>;
interface ComposerRefHolder { ref: RefObject<HTMLTextAreaElement | null>; }
const EMPTY_REASONS: RetainedReason[] = [];
const LOCAL_DOCK_STATE = new WeakMap<object, DockState>();
function getDockState(remote?: Remote) {
  const key = remote ?? LOCAL_DOCK_STATE;
  let state = LOCAL_DOCK_STATE.get(key);
  if (!state) {
    state = { seen: new Set(), closed: new Set() };
    LOCAL_DOCK_STATE.set(key, state);
  }
  return state;
}

function useWidth<T extends HTMLElement>(): [(el: T | null) => void, number] {
  const [w, setW] = useState(0);
  const ro = useRef<ResizeObserver>(undefined);
  const ref = useCallback((el: T | null) => {
    ro.current?.disconnect();
    ro.current = undefined;
    if (!el) return;
    ro.current = new ResizeObserver(() => setW(el.clientWidth));
    ro.current.observe(el);
    setW(el.clientWidth);
  }, []);
  return [ref, w];
}

export interface SessionScreenViewProps {
  vm: SessionViewModel;
  wide: boolean;
  go?: Go;
  remote?: Remote;
  scheduleTaskCount?: number;
  draft: string;
  draftView?: AttachmentDraftView;
  attachments?: AttachmentExecutor;
  trayView?: ReactNode;
  attach?: ReactNode;
  dropping?: boolean;
  cardProps?: CardProps;
  composerRef?: ComposerRefHolder["ref"];
  composerKey?: number;
  approvalReason?: string;
  toast?: string;
  sentCount?: number;
  defaultTab?: Tab;
  defaultPage?: SessionPageOverlay;
  defaultMenu?: boolean;
  defaultDenying?: boolean;
  defaultExpandedQueueAll?: boolean;
  defaultKeyboardCollapsed?: boolean;
  onBack: () => void;
  onDraft: (v: string) => void;
  onApprovalReasonChange?: (approvalId: string, v: string) => void;
  onClearToast?: () => void;
  onSend: (text: string, mode: SendMode) => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onResolveApproval?: (approvalId: string, allow: boolean, always: boolean, denyReason: string) => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion?: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onAnswerPlan?: (choice: PlanChoice) => void;
  onSimpleCommand?: (kind: SessionSimpleCommandKind) => void;
  onRename?: (title: string) => void;
  onSetApprovalMode?: (mode: ApprovalMode) => void;
  onSetModel?: (model: string, effort: string) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
  onCancelTrayItem?: (requestId: string) => void;
  onIgnoreTrayItem?: (requestId: string) => void;
  onPromoteTrayItem?: (requestId: string) => void;
  onRestoreTrayItem?: (requestId: string) => void;
  onRetryTrayItem?: (requestId: string) => void;
  onResumeTrayItem?: (requestId: string) => void;
  onCancelAllPaused?: () => void;
  onUndoCancel?: () => void;
  onRestoreText?: (text: string, requestId?: string) => void;
  onLoadEarlier: () => void;
  onRetrySession?: () => void;
  onRetryEvents?: () => void;
  onRefreshModels?: () => void;
  onExpandGroup: (groupId: string) => void;
  onScheduleRevealed?: () => void;
  onOpenImageViewer?: (anchor: ImageAnchor) => void;
  onNavigateImageViewer?: (delta: number) => void;
  onCloseImageViewer?: () => void;
}

const noopStr = (_id: string) => undefined;
const noop = () => undefined;

export function SessionScreenView({
  vm,
  wide,
  onBack,
  go,
  remote,
  scheduleTaskCount = 0,
  draft,
  onDraft,
  draftView,
  attachments,
  trayView,
  attach,
  dropping = false,
  cardProps,
  composerRef: externalComposerRef,
  composerKey = 0,
  approvalReason,
  onApprovalReasonChange,
  toast = "",
  onClearToast,
  sentCount = 0,
  defaultTab,
  defaultPage = "",
  defaultMenu = false,
  defaultDenying = false,
  defaultExpandedQueueAll = false,
  defaultKeyboardCollapsed = false,
  onSend,
  onEditApprovalDeny,
  onResolveApproval = noop,
  onToggleQuestionOption,
  onAnswerQuestion = noop,
  onAnswerPlan = noop,
  onSimpleCommand = noop,
  onRename = noop,
  onSetApprovalMode = noop,
  onSetModel = noop,
  onRetryCommand,
  onAbandonCommand,
  onCancelTrayItem = noopStr,
  onIgnoreTrayItem = noopStr,
  onPromoteTrayItem = noopStr,
  onRestoreTrayItem = noopStr,
  onRetryTrayItem = noopStr,
  onResumeTrayItem = noopStr,
  onCancelAllPaused = noop,
  onUndoCancel = noop,
  onRestoreText,
  onLoadEarlier,
  onRetrySession,
  onRetryEvents,
  onRefreshModels,
  onExpandGroup,
  onScheduleRevealed,
  onOpenImageViewer,
  onNavigateImageViewer,
  onCloseImageViewer,
}: SessionScreenViewProps) {
  const sid = vm.sessionId;
  const header = vm.header;
  const actions = vm.actions;
  const dock = vm.dock;
  const composer = vm.composer;
  const timeline = vm.timeline;

  const [rootRef, width] = useWidth<HTMLDivElement>();
  const canSplit = wide && width >= 840;

  const hasContent =
    (vm.timeline?.items.length ?? 0) > 0 ||
    (vm.composer?.pendingTray?.totalCount ?? 0) > 0 ||
    !!vm.composer?.pendingTray?.undo?.visible;
  const pending = (!header || (!header.found && !header.missing && !header.lookupFailed)) && !hasContent;
  const exited = !!header?.exited;
  const reachabilityUnknown = (() => {
    return header?.computerReachability === ComputerReachability.UNKNOWN;
  })();
  const unlinked = !!header?.computerUnlinked && !reachabilityUnknown;
  const showEndCard = exited || unlinked;

  const seenApprovals = useRef(new Set<string>());
  const resolvedByUs = useRef(new Set<string>());
  const currentApprovalId = dock?.hasItem && dock.kind === SessionDockKind.APPROVAL && dock.detail.case === "approval" ? dock.detail.value.approvalId : "";
  if (currentApprovalId) {
    seenApprovals.current.add(currentApprovalId);
    if (dock?.command?.busy) resolvedByUs.current.add(currentApprovalId);
  }
  const retainedReasons = useMemo(() => {
    if (!remote || !timeline?.loaded || remote.approvalReasons.size === 0) return EMPTY_REASONS;
    const out: RetainedReason[] = [];
    for (const [id, reason] of remote.approvalReasons) {
      if (reason && id !== currentApprovalId && seenApprovals.current.has(id) && !resolvedByUs.current.has(id)) {
        out.push({ id, reason });
      }
    }
    return out.length > 0 ? out : EMPTY_REASONS;
  }, [remote, timeline?.loaded, currentApprovalId, remote?.approvalReasons.size]);

  const [tabPick, setTab] = useState<Tab>(() => {
    if (defaultTab) return defaultTab;
    if (remote?.termFirst.delete(sid)) return wide ? "split" : "term";
    return !header?.found ? "chat" : getView();
  });
  const pickTab = (t: Tab) => {
    setTab(t);
    if (remote) setView(t);
  };
  let tab: Tab = tabPick === "split" && !canSplit ? "chat" : tabPick;
  if ((exited || pending) && tab !== "chat") tab = "chat";
  const toTerminal = useCallback(() => setTab(canSplit ? "split" : "term"), [canSplit]);

  const [sheet, setSheet] = useState("" as "" | "mode" | "model");
  const [menu, setMenu] = useState(defaultMenu);
  const [scheduling, setScheduling] = useState(false);
  const [confirmEnd, setConfirmEnd] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [dockDenying, setDockDenying] = useState(defaultDenying);
  const [dockOpen, setDockOpen] = useState(false);
  const [directOpen, setDirectOpen] = useState(false);
  const directBtnRef = useRef(null as HTMLButtonElement | null);
  const [page, setPage] = useState(defaultPage as SessionPageOverlay);
  useEffect(() => {
    setMenu(false);
    setDirectOpen(false);
    setDockDenying(defaultDenying);
    setPage(defaultPage);
  }, [sid, defaultPage, defaultDenying]);

  const closeDirect = useCallback(() => setDirectOpen(false), []);
  const toggleDirect = useCallback(() => setDirectOpen((v) => !v), []);

  const forkCmd = actions?.fork;
  const forkErr = commandErrorText(forkCmd);
  const wasForkBusy = useRef(false);
  useEffect(() => {
    if (forkCmd?.busy) {
      wasForkBusy.current = true;
      return;
    }
    if (wasForkBusy.current) {
      wasForkBusy.current = false;
      if (!forkErr && forkCmd?.status !== SessionCommandStatus.UNKNOWN && !forkCmd?.expired) {
        setMenu(false);
      }
    }
  }, [forkCmd?.busy, forkCmd?.status, forkCmd?.expired, forkErr]);

  const internalComposerRef = useRef<HTMLTextAreaElement>(null);
  const composerElRef = externalComposerRef ?? internalComposerRef;
  const { seen: dockSeen, closed: dockClosed } = getDockState(remote);

  const [viewingShared, setViewingShared] = useState<SharedFilePreviewTarget | undefined>(undefined);
  const items = timeline?.items ?? EMPTY_ITEMS;
  const viewerImages = timeline?.viewerImages;
  const viewerMetaByKey = useMemo(() => {
    const map = new Map<string, SessionViewerImageView>();
    for (const v of viewerImages ?? []) {
      map.set(viewerImageKey(v.seq, v.eventImageIndex), v);
    }
    return map;
  }, [viewerImages]);
  const previewRefsByKey = useMemo(() => {
    const map = new Map<string, SessionImageView>();
    const visit = (list: readonly SessionTimelineItem[]) => {
      for (const item of list) {
        switch (item.kind.case) {
          case "userMessage":
            item.kind.value.imageViews.forEach((ref, i) => map.set(viewerImageKey(item.seq, i), ref));
            break;
          case "toolCall": {
            const seq = item.kind.value.seq || item.seq;
            item.kind.value.imageViews.forEach((ref, i) => map.set(viewerImageKey(seq, i), ref));
            break;
          }
          case "toolGroup":
            for (const call of item.kind.value.calls) {
              const seq = call.seq || item.seq;
              call.imageViews.forEach((ref, i) => map.set(viewerImageKey(seq, i), ref));
            }
            break;
          case "generatedImages":
            item.kind.value.imageViews.forEach((ref, i) => map.set(viewerImageKey(item.seq, i), ref));
            break;
          case "quietScheduledGroup":
            visit(item.kind.value.items);
            break;
        }
      }
    };
    visit(items);
    return map;
  }, [items]);
  const openImage = useCallback(
    (anchor: ImageAnchor) => {
      onOpenImageViewer?.(anchor);
    },
    [onOpenImageViewer],
  );
  const imageViewer = vm.imageViewer;
  const currentViewerPreview = imageViewer?.currentImage
    ? previewRefsByKey.get(viewerImageKey(imageViewer.currentImage.seq, imageViewer.currentImage.eventImageIndex))
    : undefined;

  const openSharedFile = useCallback((file: SessionSharedFileItem, blob: Blob) => {
    if (
      file.webPreviewKind === SharedFileWebPreviewKind.UNSPECIFIED ||
      !file.webPreviewMime
    ) {
      saveBlobAsDownload(blob, file.displayName);
      return;
    }
    setViewingShared({
      file,
      blob,
      kind: file.webPreviewKind,
      previewBlob: new Blob([blob], { type: file.webPreviewMime }),
    });
  }, []);

  const sharedItemsById = useMemo(() => {
    const map = new Map<string, SessionSharedFileItem>();
    for (const item of items) {
      if (item.kind.case === "sharedFiles") {
        for (const f of item.kind.value.files) map.set(f.fileId, f);
      }
    }
    return map;
  }, [items]);
  const sharedItemsRef = useRef(sharedItemsById);
  sharedItemsRef.current = sharedItemsById;
  const [pendingAutoOpen, setPendingAutoOpen] = useState<{ sessionId: string; fileId: string; blob: Blob } | undefined>(undefined);

  useEffect(() => {
    setPendingAutoOpen(undefined);
    if (!remote) return;
    const host = getCoreHost(remote);
    host.sharedFileSetVisibleSession(sid);
    host.sharedFiles.setAutoOpenHandler((eff, blob) => {
      if (eff.sessionId !== sid) return;
      const item = sharedItemsRef.current.get(eff.fileId);
      if (item) {
        openSharedFile(item, blob);
      } else {
        setPendingAutoOpen({ sessionId: eff.sessionId, fileId: eff.fileId, blob });
      }
    });
    return () => {
      host.sharedFileSetVisibleSession("");
      host.sharedFiles.setAutoOpenHandler(undefined);
      setPendingAutoOpen(undefined);
    };
  }, [remote, sid, openSharedFile]);

  useEffect(() => {
    if (!pendingAutoOpen || pendingAutoOpen.sessionId !== sid) return;
    const item = sharedItemsById.get(pendingAutoOpen.fileId);
    if (!item) return;
    setPendingAutoOpen(undefined);
    openSharedFile(item, pendingAutoOpen.blob);
  }, [pendingAutoOpen, sid, sharedItemsById, openSharedFile]);

  const sharedFileCtx = useMemo(
    () => ({
      openFile: openSharedFile,
      onToast: (_msg: string) => undefined,
    }),
    [openSharedFile],
  );
  const outboxAttachments = useMemo(() => {
    const map = new Map<string, readonly OutboxAttachmentSummary[]>();
    for (const it of composer?.pendingTray?.orderedItems ?? []) {
      if (it.requestId && it.localAttachments.length > 0) {
        map.set(it.requestId, it.localAttachments);
      }
    }
    return map;
  }, [composer?.pendingTray?.orderedItems]);

  if (header?.missing) {
    return <SessionMissingPage header={header} onBack={onBack} />;
  }
  if (!header?.found && !!header?.lookupFailed && !hasContent) {
    return <SessionLookupFailedPage header={header} onBack={onBack} onRetrySession={onRetrySession} />;
  }

  const title = renderText(header?.title) || i18n.t("common.loading");
  const agentLabel = header?.agentName || "";

  const dockPage = renderSessionDockPage({
    page,
    dock,
    header,
    title,
    agentLabel,
    approvalReason,
    onApprovalReasonChange,
    onClosePage: () => setPage(""),
    onToTerminal: toTerminal,
    onEditApprovalDeny,
    onResolveApproval,
    onToggleQuestionOption,
    onAnswerQuestion,
    onAnswerPlan,
    onRetryCommand,
    onAbandonCommand,
  });
  if (dockPage) return dockPage;

  const tabs: [Tab, string][] = canSplit
    ? [
        ["chat", i18n.t("session.chat")],
        ["split", i18n.t("session.split")],
        ["term", i18n.t("session.terminal")],
      ]
    : [
        ["chat", i18n.t("session.chat")],
        ["term", i18n.t("session.terminal")],
      ];
  const popup = dock?.hasItem && dock.kind === SessionDockKind.TERMINAL_POPUP;

  const renderSeg = () => {
    return (
      <ViewSwitch
        className={"seg" + (tab === "term" && !wide ? " ondark" : "")}
        tabs={tabs}
        tab={tab}
        inactive={exited}
        popup={!!popup}
        onPick={pickTab}
      />
    );
  };

  return (
    <SharedFileViewContext.Provider value={sharedFileCtx}>
      <ViewerImagesMeta.Provider value={viewerMetaByKey}>
        <OpenImage.Provider value={openImage}>
          <div className={"session" + (tab === "term" && !wide ? " termmode" : "")} ref={rootRef}>
            <SessionHeader
              header={header}
              title={title}
              wide={wide}
              tab={tab}
              pending={pending}
              exited={exited}
              directOpen={directOpen}
              directBtnRef={directBtnRef}
              onToggleDirect={toggleDirect}
              seg={renderSeg()}
              onBack={onBack}
              onOpenMenu={() => setMenu(true)}
            />
            {remote && <ConnBar remote={remote} />}
            {remote && scheduleTaskCount > 0 && (
              <Suspense fallback={<div className="schedule-strip" aria-hidden />}>
                <ScheduleStrip
                  remote={remote}
                  sessionId={sid}
                  go={(route) => {
                    location.hash = "/" + route;
                  }}
                />
              </Suspense>
            )}
            {!wide && <div className="segrow">{renderSeg()}</div>}
            <div className={"panes p-" + tab}>
              {tab !== "term" && (
                <SessionChatColumn
                  vm={vm}
                  remote={remote}
                  wide={wide}
                  exited={exited}
                  showEndCard={showEndCard}
                  sentCount={sentCount}
                  draft={draft}
                  onDraft={onDraft}
                  draftView={draftView}
                  attachments={attachments}
                  outboxAttachments={outboxAttachments}
                  retainedReasons={retainedReasons}
                  trayView={trayView}
                  attach={attach}
                  dropping={dropping}
                  cardProps={cardProps}
                  composerElRef={composerElRef}
                  composerKey={composerKey}
                  approvalReason={approvalReason}
                  onApprovalReasonChange={onApprovalReasonChange}
                  toast={toast}
                  onClearToast={onClearToast}
                  dockSeen={dockSeen}
                  dockClosed={dockClosed}
                  defaultDenying={defaultDenying}
                  dockDenying={dockDenying}
                  onDockDenyingChange={setDockDenying}
                  dockOpen={dockOpen}
                  onDockOpenChange={setDockOpen}
                  defaultExpandedQueueAll={defaultExpandedQueueAll}
                  defaultKeyboardCollapsed={defaultKeyboardCollapsed}
                  onSend={onSend}
                  onSimpleCommand={onSimpleCommand}
                  onOpenPage={setPage}
                  onToTerminal={toTerminal}
                  onEditApprovalDeny={onEditApprovalDeny}
                  onResolveApproval={onResolveApproval}
                  onToggleQuestionOption={onToggleQuestionOption}
                  onAnswerQuestion={onAnswerQuestion}
                  onAnswerPlan={onAnswerPlan}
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
                  onRetryEvents={onRetryEvents}
                  onExpandGroup={onExpandGroup}
                  onScheduleRevealed={onScheduleRevealed}
                />
              )}
              {tab !== "chat" && remote && (
                <div className="tcol">
                  <Suspense fallback={null}>
                    <TerminalView
                      remote={remote}
                      session={{ id: sid, machineId: header?.machineId ?? "" }}
                      header={header}
                      compact={tab === "split"}
                      wide={wide}
                      running={!exited}
                    />
                  </Suspense>
                </div>
              )}
            </div>
            <SessionOverlays
              sid={sid}
              header={header}
              actions={actions}
              title={title}
              wide={wide}
              exited={exited}
              remote={remote}
              go={go}
              menu={menu}
              onCloseMenu={() => setMenu(false)}
              sheet={sheet}
              onSetSheet={setSheet}
              scheduling={scheduling}
              onSetScheduling={setScheduling}
              confirmEnd={confirmEnd}
              onSetConfirmEnd={setConfirmEnd}
              renaming={renaming}
              onSetRenaming={setRenaming}
              directOpen={directOpen}
              onCloseDirect={closeDirect}
              directBtnRef={directBtnRef}
              imageViewer={imageViewer}
              currentViewerPreview={currentViewerPreview}
              viewingShared={viewingShared}
              onCloseViewingShared={() => setViewingShared(undefined)}
              onSimpleCommand={onSimpleCommand}
              onRename={onRename}
              onSetApprovalMode={onSetApprovalMode}
              onSetModel={onSetModel}
              onRefreshModels={onRefreshModels}
              onAbandonCommand={onAbandonCommand}
              onNavigateImageViewer={onNavigateImageViewer}
              onCloseImageViewer={onCloseImageViewer}
            />
          </div>
        </OpenImage.Provider>
      </ViewerImagesMeta.Provider>
    </SharedFileViewContext.Provider>
  );
}
