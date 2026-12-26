import * as i18n from "../../i18n";
import { AgentMark } from "../../agent-mark";
import { routeForUsage, type Go } from "../../core/host";
import { renderText } from "../../core/text";
import { SessionMenuItemKind } from "../../gen/remoteagent/core/v1/home_view_pb";
import {
  SessionDockKind,
  SessionSimpleCommandKind,
  type SessionActionsView,
  type SessionDockView,
  type SessionHeaderView,
  type SessionImageViewerView,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { Agent, ApprovalMode } from "../../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../../gen/remoteagent/v1/local_pb";
import { ChevronRight } from "../../icons";
import { type Remote } from "../../remote";
import { ModeSheet, RenameDialog, SessionSheet } from "../../sheets";
import { ActionSheet, Alert, NavBar, OverlayPortal, PathText, StateMark, useDialogFocus, useEscape } from "../../ui";
import { ApprovalPage, PlanPage, QuestionPage } from "../Dock";
import { ImageViewer } from "../Images";
import { ScheduleCreate } from "../pages";
import { SharedFilePreviewOverlay, type SharedFilePreviewTarget } from "../SharedFiles";
import { Suspense, useCallback, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";

export type SessionPageOverlay = "" | "plan" | "question" | { approval: string };

export function SessionAbsentPage({
  header,
  onBack,
  onRetrySession,
}: {
  header: SessionHeaderView;
  onBack: () => void;
  onRetrySession?: () => void;
}) {
  const titleText = renderText(header.absentTitle);
  const bodyText = renderText(header.absentBody);
  const canRetry = header.absentCanRetry && !!onRetrySession;
  return (
    <div className="page">
      <NavBar onBack={onBack} />
      <div className="center">
        <div>
          <div className="et">{titleText}</div>
          {bodyText && <div className="muted small">{bodyText}</div>}
          <div className="big">
            {canRetry && (
              <button className="btn pri" onClick={onRetrySession}>
                {i18n.t("common.retry")}
              </button>
            )}
            <button className={canRetry ? "btn" : "btn pri"} onClick={onBack}>
              {i18n.t("common.back")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

export function renderSessionDockPage({
  page,
  dock,
  agent,
  title,
  approvalReason,
  onApprovalReasonChange,
  onClosePage,
  onToTerminal,
  onEditApprovalDeny,
  onReportApprovalLayout,
  onResolveApproval,
  onToggleQuestionOption,
  onAnswerQuestion,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: {
  page: SessionPageOverlay;
  dock?: SessionDockView;
  agent?: Agent;
  title: string;
  approvalReason?: string;
  onApprovalReasonChange?: (approvalId: string, v: string) => void;
  onClosePage: () => void;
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
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string, fromPage?: boolean) => void;
  onToggleQuestionOption?: (questionId: string, optionNum: number) => void;
  onAnswerQuestion: (questionId: string, optionNum: number, optionNums?: number[]) => void;
  onAnswerPlan: (choice: PlanChoice) => void;
  onRetryCommand?: (slotKey: string) => void;
  onAbandonCommand: (slotKey: string) => void;
}): ReactNode | null {
  if (page === "plan" && dock?.kind === SessionDockKind.PLAN && dock.detail.case === "plan") {
    return (
      <PlanPage
        dock={dock}
        plan={dock.detail.value}
        title={title}
        onBack={onClosePage}
        onAnswerPlan={onAnswerPlan}
        onRetryCommand={onRetryCommand}
        onAbandonCommand={onAbandonCommand}
      />
    );
  }
  if (page === "question" && dock?.kind === SessionDockKind.QUESTION && dock.detail.case === "question") {
    return (
      <QuestionPage
        dock={dock}
        agent={agent}
        q={dock.detail.value}
        title={title}
        onBack={onClosePage}
        onTerminal={() => {
          onClosePage();
          onToTerminal();
        }}
        onToggleQuestionOption={onToggleQuestionOption}
        onAnswerQuestion={onAnswerQuestion}
        onRetryCommand={onRetryCommand}
        onAbandonCommand={onAbandonCommand}
      />
    );
  }
  if (typeof page === "object" && "approval" in page && dock?.kind === SessionDockKind.APPROVAL && dock.detail.case === "approval") {
    const ap = dock.detail.value;
    if (ap.approvalId === page.approval) {
      return (
        <ApprovalPage
          dock={dock}
          agent={agent}
          approval={ap}
          title={title}
          reason={approvalReason}
          onReasonChange={onApprovalReasonChange ? (v) => onApprovalReasonChange(ap.approvalId, v) : undefined}
          onBack={onClosePage}
          onEditApprovalDeny={onEditApprovalDeny}
          onReportApprovalLayout={onReportApprovalLayout}
          onResolveApproval={onResolveApproval}
          onRetryCommand={onRetryCommand}
          onAbandonCommand={onAbandonCommand}
        />
      );
    }
  }
  return null;
}

type DirectBtnRef = RefObject<HTMLButtonElement | null>;

interface SessionOverlaysProps {
  sid: string;
  header?: SessionHeaderView;
  actions?: SessionActionsView;
  wide: boolean;
  remote?: Remote;
  go?: Go;
  menu: boolean;
  sheet: "" | "mode" | "model";
  scheduling: boolean;
  confirmEnd: boolean;
  renaming: boolean;
  directOpen: boolean;
  directBtnRef: DirectBtnRef;
  imageViewer?: SessionImageViewerView;
  viewingShared?: SharedFilePreviewTarget;
  onCloseMenu: () => void;
  onSetSheet: (s: "" | "mode" | "model") => void;
  onSetScheduling: (v: boolean) => void;
  onSetConfirmEnd: (v: boolean) => void;
  onSetRenaming: (v: boolean) => void;
  onCloseDirect: () => void;
  onCloseViewingShared: () => void;
  onSimpleCommand: (kind: SessionSimpleCommandKind) => void;
  onRename: (title: string) => void;
  onSetApprovalMode: (mode: ApprovalMode) => void;
  onTerminal?: () => void;
  onSetModel: (model: string, effort: string) => void;
  onRefreshModels?: () => void;
  onAbandonCommand: (slotKey: string) => void;
  onNavigateImageViewer?: (delta: number) => void;
  onCloseImageViewer?: () => void;
}

function DirectPopover({
  chipLabel,
  chipTitle,
  chipBody,
  chipFoot,
  directActive,
  machineId,
  popStyle,
  go,
  directBtnRef,
  onClose,
}: {
  chipLabel: string;
  chipTitle: string;
  chipBody: string;
  chipFoot: string;
  directActive: boolean;
  machineId: string;
  popStyle?: { top: string; left: string };
  go?: Go;
  directBtnRef: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  const popRef = useRef<HTMLDivElement>(null);
  const closeAndFocus = useCallback(() => {
    onClose();
    directBtnRef.current?.focus();
  }, [onClose, directBtnRef]);
  useEscape(closeAndFocus);
  useDialogFocus(popRef);

  return (
    <OverlayPortal>
      <div className="dpop-back" onClick={onClose} />
      <div
        ref={popRef}
        className="dpop"
        role="dialog"
        aria-label={chipLabel}
        style={popStyle}
      >
        <div className="dpop-hd">
          <StateMark kind={directActive ? "online" : "off"} />
          <span>{chipTitle}</span>
        </div>
        <p className="dpop-body">{chipBody}</p>
        <div className="dpop-foot">
          <span>{chipFoot}</span>
          {go && (
            <button
              type="button"
              onClick={() => {
                onClose();
                go(`m/${encodeURIComponent(machineId)}/direct`);
              }}
            >
              {i18n.t("transport.popover_settings")}
              <ChevronRight />
            </button>
          )}
        </div>
      </div>
    </OverlayPortal>
  );
}

export function SessionOverlays({
  sid,
  header,
  actions,
  wide,
  remote,
  go,
  menu,
  onCloseMenu,
  sheet,
  onSetSheet,
  scheduling,
  onSetScheduling,
  confirmEnd,
  onSetConfirmEnd,
  renaming,
  onSetRenaming,
  directOpen,
  onCloseDirect,
  directBtnRef,
  imageViewer,
  viewingShared,
  onCloseViewingShared,
  onSimpleCommand,
  onRename,
  onSetApprovalMode,
  onTerminal,
  onSetModel,
  onRefreshModels,
  onAbandonCommand,
  onNavigateImageViewer,
  onCloseImageViewer,
}: SessionOverlaysProps) {
  const [popPos, setPopPos] = useState(undefined as { top: number; left: number } | undefined);

  useLayoutEffect(() => {
    if (!directOpen) return;
    const place = () => {
      const el = directBtnRef.current;
      if (!el || typeof window === "undefined") return;
      const rect = el.getBoundingClientRect();
      const w = Math.min(332, Math.max(220, window.innerWidth - 40));
      const left = Math.max(20, Math.min(rect.left + rect.width / 2 - w / 2, window.innerWidth - w - 20));
      setPopPos({ top: rect.bottom + 8, left });
    };
    place();
    window.addEventListener("resize", place);
    return () => window.removeEventListener("resize", place);
  }, [directOpen, directBtnRef]);

  const agent = header?.agent ?? Agent.UNSPECIFIED;
  const agentLabel = header?.agentName || "";
  const mname = renderText(header?.computerName);
  const project = renderText(header?.projectName);
  const forkCmd = actions?.fork;
  const chip = header?.directChip;
  const directActive = !!chip?.active;
  const chipLabel = renderText(chip?.labelText);
  const chipTitle = renderText(chip?.popoverTitle);
  const chipBody = renderText(chip?.popoverBody);
  const chipFoot = renderText(chip?.popoverFoot);

  const menuActions = (actions?.menuItems ?? [])
    .filter((item) => {
      if (item.kind === SessionMenuItemKind.PROJECT_SETTINGS) return false;
      if (item.kind === SessionMenuItemKind.SCHEDULE && (!remote || !header)) return false;
      return true;
    })
    .map((item) => {
      const onClick = () => {
        if (!item.enabled || item.busy) return;
        switch (item.kind) {
          case SessionMenuItemKind.MODE:
            onSetSheet("mode");
            break;
          case SessionMenuItemKind.MODEL:
          case SessionMenuItemKind.CONTEXT:
            onSetSheet("model");
            break;
          case SessionMenuItemKind.RENAME:
            onSetRenaming(true);
            break;
          case SessionMenuItemKind.FORK:
            onSimpleCommand(SessionSimpleCommandKind.FORK);
            break;
          case SessionMenuItemKind.ABANDON_FORK:
            if (forkCmd?.slotKey) onAbandonCommand(forkCmd.slotKey);
            break;
          case SessionMenuItemKind.SCHEDULE:
            onSetScheduling(true);
            break;
          case SessionMenuItemKind.INTERRUPT:
            onSimpleCommand(SessionSimpleCommandKind.INTERRUPT);
            break;
          case SessionMenuItemKind.END_SESSION:
            onSetConfirmEnd(true);
            break;
        }
      };
      return {
        label: renderText(item.label),
        // The model is a setting even before what it is has been read: its row keeps the ›.
        value: renderText(item.valueText) || (item.kind === SessionMenuItemKind.MODEL ? "" : undefined),
        note: renderText(item.noteText) || undefined,
        noteRed: item.noteError,
        red: item.danger,
        warn: item.warn,
        busy: item.busy,
        disabled: !item.enabled && !item.busy,
        keep: item.keepMenuOpen,
        group: item.group,
        onClick,
      };
    });

  const popStyle = popPos ? { top: `${popPos.top}px`, left: `${popPos.left}px` } : { top: "56px", left: "20px" };

  return (
    <>
      {menu && (
        <ActionSheet
          info={
            <>
              <b>
                <AgentMark agent={agent} named />
                {[agentLabel, project].filter(Boolean).join(" · ")}
              </b>
              <span className="mono">
                {header?.multipleMachines && mname && `${mname} · `}
                <PathText path={header?.shortPath ?? ""} />
              </span>
            </>
          }
          actions={menuActions}
          pop={wide}
          onClose={onCloseMenu}
        />
      )}
      {scheduling && remote && header && (
        <Suspense fallback={null}>
          <ScheduleCreate
            remote={remote}
            sessionId={sid}
            go={(route) => {
              onSetScheduling(false);
              if (go) go(route);
              else location.hash = "/" + route;
            }}
            onBack={() => onSetScheduling(false)}
          />
        </Suspense>
      )}
      {confirmEnd && (
        <Alert
          title={i18n.t("session.end_title")}
          text={renderText(actions?.endConfirmNote)}
          ok={i18n.t("session.end")}
          danger
          onCancel={() => onSetConfirmEnd(false)}
          onOk={() => {
            onSetConfirmEnd(false);
            onSimpleCommand(SessionSimpleCommandKind.STOP);
          }}
        />
      )}
      {renaming && (
        <RenameDialog
          header={header}
          actions={actions}
          onClose={() => onSetRenaming(false)}
          onRename={onRename}
        />
      )}
      {sheet === "mode" && (
        <ModeSheet
          actions={actions}
          onClose={() => onSetSheet("")}
          onSetMode={onSetApprovalMode}
          onTerminal={
            onTerminal
              ? () => {
                  onSetSheet("");
                  onTerminal();
                }
              : undefined
          }
        />
      )}
      {sheet === "model" && (
        <SessionSheet
          header={header}
          actions={actions}
          onClose={() => onSetSheet("")}
          onRefreshModels={() => onRefreshModels?.()}
          onSetModel={onSetModel}
          onCompact={() => onSimpleCommand(SessionSimpleCommandKind.COMPACT)}
          onAbandonCommand={onAbandonCommand}
          onOpenUsage={
            header?.machineId && go
              ? () => {
                  onSetSheet("");
                  go(routeForUsage(header.machineId, header.agent, header.model));
                }
              : undefined
          }
        />
      )}
      {imageViewer?.open && (
        <ImageViewer
          remote={remote}
          sid={sid}
          viewer={imageViewer}
          wide={wide}
          onNavigate={(delta) => onNavigateImageViewer?.(delta)}
          onClose={() => onCloseImageViewer?.()}
        />
      )}
      {viewingShared && remote && (
        <SharedFilePreviewOverlay
          remote={remote}
          sessionId={sid}
          wide={wide}
          target={viewingShared}
          onClose={onCloseViewingShared}
        />
      )}
      {directOpen && header && chip && (
        <DirectPopover
          chipLabel={chipLabel}
          chipTitle={chipTitle}
          chipBody={chipBody}
          chipFoot={chipFoot}
          directActive={directActive}
          machineId={header.machineId}
          popStyle={popStyle}
          go={go}
          directBtnRef={directBtnRef}
          onClose={onCloseDirect}
        />
      )}
    </>
  );
}
