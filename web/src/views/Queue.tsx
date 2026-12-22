import * as i18n from "../i18n";
// Form A in-stream pending messages: soft right-aligned bubbles at the bottom
// of the chat timeline with inline local image thumbnails, hairline section
// dividers, and an explicit monochrome action row underneath each bubble.

import { type MouseEvent, type MutableRefObject, type PointerEvent } from "react";
import type { AttachmentExecutor } from "../attachment-executor";
import { renderText } from "../core/text";
import { AttachmentItemKind } from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionTrayGroupKind,
  SessionTrayTone,
  type SessionPendingTrayView,
  type SessionTrayItemView,
} from "../gen/remoteagent/core/v1/session_view_pb";
import { FileIcon, Paperclip, Pencil } from "../icons";
import { useFresh } from "../motion";
import { OutboxThumbs } from "./Images";

interface PendingTrayProps {
  tray?: SessionPendingTrayView;
  attachments?: AttachmentExecutor;
  onTerminal?: () => void;
  onCancelItem: (requestId: string) => void;
  onIgnoreItem: (requestId: string) => void;
  onPromoteItem: (requestId: string) => void;
  onRestoreItem: (requestId: string) => void;
  onRetryItem: (requestId: string) => void;
  onResumeItem: (requestId: string) => void;
  onCancelAllPaused: () => void;
  rowRefs?: MutableRefObject<Map<string, HTMLDivElement>>;
}

const keepFocus = (e: PointerEvent | MouseEvent) => {
  e.preventDefault();
};

function dotClass(item: SessionTrayItemView): string {
  if (item.tone === SessionTrayTone.RED) return "pdot red";
  if (item.tone === SessionTrayTone.ORANGE) return "pdot orange";
  if (item.group === SessionTrayGroupKind.STEER && item.showSpinner) return "pdot pulse";
  return "pdot";
}

function statusClass(item: SessionTrayItemView): string {
  if (item.tone === SessionTrayTone.RED) return "pstream-st err";
  if (item.tone === SessionTrayTone.ORANGE) return "pstream-st warn";
  return "pstream-st";
}

function buildStatusLine(item: SessionTrayItemView): string {
  const status = renderText(item.statusText);
  const reason = renderText(item.reasonText);
  if (item.group === SessionTrayGroupKind.FAILED || item.group === SessionTrayGroupKind.UNSURE) {
    if (status && reason) return `${status} · ${reason}`;
    return status || reason;
  }
  if (reason) return reason;
  return status;
}

export function PendingTray({
  tray,
  attachments,
  onTerminal,
  onCancelItem,
  onIgnoreItem,
  onPromoteItem,
  onRestoreItem,
  onRetryItem,
  onResumeItem,
  onCancelAllPaused,
  rowRefs,
}: PendingTrayProps) {
  const totalCount = tray?.totalCount ?? 0;
  const ordered = tray?.orderedItems ?? [];
  const fresh = useFresh(
    ordered.map((it) => it.requestId),
    true,
    { bulk: 3 },
  );

  if (!tray || totalCount === 0) {
    return null;
  }

  return (
    <div
      className="pstream"
      role="region"
      aria-label={i18n.t("queue.keyboard_summary", { count: totalCount })}
    >
      {tray.groups.map((group) => {
        if (group.items.length === 0) return null;
        const showQueueRule = group.kind === SessionTrayGroupKind.QUEUE;
        const showPausedRule = group.kind === SessionTrayGroupKind.PAUSED;

        return (
          <div className="pstream-grp" key={SessionTrayGroupKind[group.kind] ?? group.kind}>
            {showQueueRule && (
              <div className="stream-rule">
                <span>{i18n.t("queue.divider_after_turn")}</span>
              </div>
            )}
            {showPausedRule && (
              <div className="stream-rule">
                <span>{renderText(group.title) || i18n.t("queue.group_paused")}</span>
                {group.canCancelAll && (
                  <button
                    type="button"
                    className="rule-act"
                    disabled={group.cancelAllDisabled}
                    onPointerDown={keepFocus}
                    onClick={onCancelAllPaused}
                  >
                    {i18n.t("queue.cancel_all")}
                  </button>
                )}
              </div>
            )}
            {group.items.map((it) => {
              const id = it.requestId;
              if (it.isSkeleton) {
                return (
                  <div className="pstream-item" key={id}>
                    <div className="pstream-bub dimtxt">
                      {renderText(it.bodyText) || i18n.t("session.skeleton")}
                    </div>
                  </div>
                );
              }

              const src = renderText(it.sourceLabel);
              const rawText = it.text.trim();
              const body = rawText ? it.text : renderText(it.bodyText);
              const statusLine = buildStatusLine(it);
              const localImages = it.localAttachments.filter((a) => a.kind === AttachmentItemKind.IMAGE && a.thumbRef);
              const localFiles = it.localAttachments.filter((a) => a.kind === AttachmentItemKind.FILE);
              const hasRenderedLocalAtts = localImages.length > 0 || localFiles.length > 0;
              const showFallbackClip = it.attachmentCount > 0 && !hasRenderedLocalAtts;
              const showEdit = it.canRestore && (it.group !== SessionTrayGroupKind.UNSURE || it.restoredFromCrash);
              const showStatusDot =
                statusLine !== "" &&
                (it.group === SessionTrayGroupKind.FAILED ||
                  it.group === SessionTrayGroupKind.UNSURE ||
                  it.group === SessionTrayGroupKind.STEER ||
                  it.group === SessionTrayGroupKind.WAIT_READY ||
                  it.group === SessionTrayGroupKind.WAIT_ANSWER ||
                  it.group === SessionTrayGroupKind.PAUSED ||
                  !it.imagesWaitIdle);

              return (
                <div
                  key={id}
                  data-tray-req={id}
                  ref={(el) => {
                    if (!rowRefs) return;
                    if (el) rowRefs.current.set(id, el);
                    else rowRefs.current.delete(id);
                  }}
                  className={
                    "pstream-item" +
                    (fresh(id) ? " new" : "") +
                    (it.tone === SessionTrayTone.RED ? " is-red" : it.tone === SessionTrayTone.ORANGE ? " is-orange" : "")
                  }
                >
                  <div className={"pstream-bub" + (it.foreignDimmed ? " dimtxt" : "")}>
                    {localImages.length > 0 && (
                      <div className="pstream-thumbs">
                        <OutboxThumbs items={localImages} attachments={attachments} />
                      </div>
                    )}
                    {localFiles.length > 0 && (
                      <div className="pstream-files">
                        {localFiles.map((f) => (
                          <span key={f.itemId || f.displayName} className="pstream-file">
                            <FileIcon />
                            <span>{f.displayName}</span>
                          </span>
                        ))}
                      </div>
                    )}
                    {(src || body || showFallbackClip) && (
                      <div className="pstream-txt">
                        {src && <span className="src">{body ? src + " · " : src}</span>}
                        {body}
                        {showFallbackClip && (
                          <span
                            className="clip"
                            aria-label={i18n.t("queue.attachments_a11y", { count: it.attachmentCount })}
                          >
                            <Paperclip />
                            {it.attachmentCount}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                  <div className="pstream-meta">
                    {statusLine && (
                      <span className={statusClass(it)}>
                        {showStatusDot && <i className={dotClass(it)} aria-hidden="true" />}
                        <span>{statusLine}</span>
                      </span>
                    )}
                    <span className="pstream-acts">
                      {it.canPromote && (
                        <button
                          type="button"
                          className="pchip pri"
                          disabled={it.promoteDisabled}
                          onPointerDown={keepFocus}
                          onClick={() => onPromoteItem(id)}
                        >
                          {i18n.t("queue.send_now")}
                        </button>
                      )}
                      {it.canResume && (
                        <button
                          type="button"
                          className="pchip pri"
                          disabled={it.resumeDisabled}
                          onPointerDown={keepFocus}
                          onClick={() => onResumeItem(id)}
                        >
                          {i18n.t("composer.send")}
                        </button>
                      )}
                      {it.canRetry && (
                        <button
                          type="button"
                          className="pchip pri"
                          disabled={it.retryDisabled}
                          onPointerDown={keepFocus}
                          onClick={() => onRetryItem(id)}
                        >
                          {i18n.t("common.retry")}
                        </button>
                      )}
                      {it.canOpenTerminal && onTerminal && (
                        <button
                          type="button"
                          className="pchip pri"
                          disabled={it.openTerminalDisabled}
                          onPointerDown={keepFocus}
                          onClick={onTerminal}
                        >
                          {i18n.t("session.go_terminal")}
                        </button>
                      )}
                      {showEdit && (
                        <button
                          type="button"
                          className="pchip"
                          disabled={it.restoreDisabled}
                          onPointerDown={keepFocus}
                          onClick={() => onRestoreItem(id)}
                        >
                          <Pencil />
                          <span>{i18n.t("queue.edit")}</span>
                        </button>
                      )}
                      {it.canCancel && (
                        <button
                          type="button"
                          className="pplain"
                          disabled={it.cancelDisabled}
                          onPointerDown={keepFocus}
                          onClick={() => onCancelItem(id)}
                        >
                          {i18n.t("queue.delete")}
                        </button>
                      )}
                      {it.canIgnore && (
                        <button
                          type="button"
                          className="pplain"
                          onPointerDown={keepFocus}
                          onClick={() => onIgnoreItem(id)}
                        >
                          {i18n.t("queue.ignore")}
                        </button>
                      )}
                    </span>
                  </div>
                </div>
              );
            })}
          </div>
        );
      })}
    </div>
  );
}
