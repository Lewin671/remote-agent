import * as i18n from "../../i18n";
import { t } from "../../i18n";
import { AgentMark } from "../../agent-mark";
import { routeForUsage, type Go } from "../../core/host";
import { renderText } from "../../core/text";
import {
  SessionDockKind,
  SessionMenuItemKind,
  SessionSimpleCommandKind,
  type SessionActionsView,
  type SessionDockView,
  type SessionHeaderView,
  type SessionImageView,
  type SessionImageViewerView,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { Agent, ApprovalMode } from "../../gen/remoteagent/v1/event_pb";
import { type PlanChoice } from "../../gen/remoteagent/v1/local_pb";
import { ChevronRight } from "../../icons";
import { type Remote } from "../../remote";
import { ModeSheet, RenameDialog, SessionSheet } from "../../sheets";
import { ActionSheet, Alert, NavBar, PathText, Sheet, StateMark } from "../../ui";
import { ApprovalPage, PlanPage, QuestionPage } from "../Dock";
import { ImageViewer } from "../Images";
import { ScheduleCreate } from "../pages";
import { SharedFilePreviewOverlay, type SharedFilePreviewTarget } from "../SharedFiles";
import { createPortal } from "react-dom";
import { Suspense, useEffect, useLayoutEffect, useState, type ReactNode, type RefObject } from "react";

export type SessionPageOverlay = "" | "plan" | "question" | { approval: string };

export function SessionMissingPage({
  header,
  onBack,
}: {
  header?: SessionHeaderView;
  onBack: () => void;
}) {
  return (
    <div className="page">
      <NavBar onBack={onBack} />
      <div className="center">
        <div>
          <div className="et">{i18n.t("session.ios_missing")}</div>
          <div className="muted small">
            {renderText(header?.missingText) || i18n.t("errors.it_may_have_been_deleted_or_belong_to_a")}
          </div>
          <div className="big">
            <button className="btn pri" onClick={onBack}>
              {i18n.t("common.back")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

export function SessionLookupFailedPage({
  header,
  onBack,
  onRetrySession,
}: {
  header?: SessionHeaderView;
  onBack: () => void;
  onRetrySession?: () => void;
}) {
  return (
    <div className="page">
      <NavBar onBack={onBack} />
      <div className="center">
        <div>
          <div className="et">{renderText(header?.lookupErrorText) || renderText(header?.statusText) || i18n.t("session.ios_missing")}</div>
          <div className="big">
            {onRetrySession && (
              <button className="btn pri" onClick={onRetrySession}>
                {i18n.t("common.retry")}
              </button>
            )}
            <button className="btn" onClick={onBack}>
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
  header,
  title,
  agentLabel,
  approvalReason,
  onApprovalReasonChange,
  onClosePage,
  onToTerminal,
  onEditApprovalDeny,
  onResolveApproval,
  onToggleQuestionOption,
  onAnswerQuestion,
  onAnswerPlan,
  onRetryCommand,
  onAbandonCommand,
}: {
  page: SessionPageOverlay;
  dock?: SessionDockView;
  header?: SessionHeaderView;
  title: string;
  agentLabel: string;
  approvalReason?: string;
  onApprovalReasonChange?: (approvalId: string, v: string) => void;
  onClosePage: () => void;
  onToTerminal: () => void;
  onEditApprovalDeny?: (approvalId: string, open: boolean) => void;
  onResolveApproval: (approvalId: string, allow: boolean, always: boolean, denyReason: string) => void;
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
        canSend={header?.capabilities?.canSend ?? true}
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
        q={dock.detail.value}
        canSend={header?.capabilities?.canSend ?? true}
        agentName={agentLabel}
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
          approval={ap}
          canSend={header?.capabilities?.canSend ?? true}
          title={title}
          reason={approvalReason}
          onReasonChange={onApprovalReasonChange ? (v) => onApprovalReasonChange(ap.approvalId, v) : undefined}
          onBack={onClosePage}
          onEditApprovalDeny={onEditApprovalDeny}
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
  title: string;
  wide: boolean;
  exited: boolean;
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
  currentViewerPreview?: SessionImageView;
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
  onSetModel: (model: string, effort: string) => void;
  onRefreshModels?: () => void;
  onAbandonCommand: (slotKey: string) => void;
  onNavigateImageViewer?: (delta: number) => void;
  onCloseImageViewer?: () => void;
}

export function SessionOverlays({
  sid,
  header,
  actions,
  title,
  wide,
  exited,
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
  currentViewerPreview,
  viewingShared,
  onCloseViewingShared,
  onSimpleCommand,
  onRename,
  onSetApprovalMode,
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

  useEffect(() => {
    if (!directOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onCloseDirect();
        directBtnRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [directOpen, onCloseDirect, directBtnRef]);

  const agent = header?.agent ?? Agent.UNSPECIFIED;
  const agentLabel = header?.agentName || "";
  const mname = renderText(header?.computerName);
  const project = renderText(header?.projectName);
  const forkCmd = actions?.fork;
  const chip = header?.directChip;
  const directActive =
    !exited &&
    !!header?.computerOnline &&
    !header?.computerUnlinked &&
    !!chip?.active;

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
        value: renderText(item.valueText) || undefined,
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
                {[agentLabel, project, mname].filter(Boolean).join(" · ")}
              </b>
              <span className="mono">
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
        <Sheet className="schedule-session-sheet" onClose={() => onSetScheduling(false)}>
          <div className="schedule-session-overlay">
            <Suspense fallback={null}>
              <ScheduleCreate
                remote={remote}
                sessionId={sid}
                go={(route) => {
                  onSetScheduling(false);
                  location.hash = "/" + route;
                }}
                onBack={() => onSetScheduling(false)}
              />
            </Suspense>
          </div>
        </Sheet>
      )}
      {confirmEnd && (
        <Alert
          title={i18n.t("session.end_title")}
          text={renderText(actions?.endConfirmNote) || i18n.t("session.end_note", { name: mname, agent: agentLabel })}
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
          header={header}
          actions={actions}
          onClose={() => onSetSheet("")}
          onSetMode={onSetApprovalMode}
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
          previewRef={currentViewerPreview}
          title={title}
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
      {directOpen && header && typeof document !== "undefined" && createPortal(
        <>
          <div className="dpop-back" onClick={onCloseDirect} />
          <div
            className="dpop"
            role="dialog"
            aria-label={t("transport.direct")}
            style={popStyle}
          >
            <div className="dpop-hd">
              <StateMark kind={directActive ? "online" : "off"} />
              <span>
                {renderText(chip?.popoverTitle) ||
                  (directActive ? t("transport.popover_direct_title", { name: mname }) : t("transport.popover_relay_title", { name: mname }))}
              </span>
            </div>
            <p className="dpop-body">
              {renderText(chip?.popoverBody) ||
                (directActive ? t("transport.popover_direct_body") : t("transport.popover_relay_body"))}
            </p>
            <div className="dpop-foot">
              <span>
                {renderText(chip?.popoverFoot) || t("transport.popover_switched_relay")}
              </span>
              {go && (
                <button
                  type="button"
                  onClick={() => {
                    onCloseDirect();
                    go(`m/${encodeURIComponent(header.machineId)}/direct`);
                  }}
                >
                  {t("transport.popover_settings")}
                  <ChevronRight />
                </button>
              )}
            </div>
          </div>
        </>,
        document.body,
      )}
    </>
  );
}
