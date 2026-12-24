import * as i18n from "../i18n";
// A message that has not reached the CLI (docs/design-components.md
// 「待发流式气泡」): at the end of the chat while it waits, and in its place in
// the chat when it never went. It is the bubble of a sent message on a
// fainter ground, with a dot, where it stands and what can be done about it
// underneath. What it says and what it allows is Core's
// (SessionPendingTrayView, SessionInputStateItem).

import { Fragment, type MouseEvent, type PointerEvent, type ReactNode } from "react";
import type { AttachmentExecutor } from "../attachment-executor";
import { renderText } from "../core/text";
import { AttachmentItemKind } from "../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionTrayDot,
  SessionTrayTone,
  type SessionPendingTrayView,
  type SessionTrayItemView,
} from "../gen/remoteagent/core/v1/session_view_pb";
import { Paperclip, Pencil } from "../icons";
import { useFresh } from "../motion";
import { FileChip } from "./Files";
import { PendingImages } from "./Images";

/** Something that can be done about a message that has not gone. */
export interface BubbleAction {
  kind: "main" | "side" | "plain";
  label: string;
  icon?: ReactNode;
  disabled?: boolean;
  run: () => void;
}

/** The input keeps the keyboard while a button beside it is pressed. */
const keepFocus = (e: PointerEvent | MouseEvent) => {
  e.preventDefault();
};

/** The line under such a message. The actions stay together: they move under a long status as one. */
export function BubbleFoot({
  status,
  tone,
  dot = SessionTrayDot.STILL,
  actions,
}: {
  status: string;
  tone: SessionTrayTone;
  dot?: SessionTrayDot;
  actions: readonly BubbleAction[];
}) {
  if (!status && !actions.length) return null;
  const said = tone === SessionTrayTone.RED ? " err" : tone === SessionTrayTone.ORANGE ? " warn" : "";
  return (
    <span className={"me-foot" + said}>
      {status && (
        <span className="st">
          {dot !== SessionTrayDot.UNSPECIFIED && (
            <i className={"pdot" + (dot === SessionTrayDot.PULSING ? " pulse" : "")} aria-hidden="true" />
          )}
          <span>{status}</span>
        </span>
      )}
      {actions.length > 0 && (
        <span className="acts">
          {actions.map((a) => (
            <button
              type="button"
              key={a.label}
              className={"pchip " + a.kind}
              disabled={a.disabled}
              onPointerDown={keepFocus}
              onClick={a.run}
            >
              {a.icon}
              {a.label}
            </button>
          ))}
        </span>
      )}
    </span>
  );
}

interface PendingHandlers {
  onTerminal?: () => void;
  onCancelItem: (requestId: string) => void;
  onIgnoreItem: (requestId: string) => void;
  onPromoteItem: (requestId: string) => void;
  onRestoreItem: (requestId: string) => void;
  onRetryItem: (requestId: string) => void;
  onResumeItem: (requestId: string) => void;
}

function actionsOf(it: SessionTrayItemView, on: PendingHandlers): BubbleAction[] {
  const id = it.requestId;
  const out: BubbleAction[] = [];
  if (it.canPromote) out.push({ kind: "main", label: i18n.t("queue.send_now"), disabled: it.promoteDisabled, run: () => on.onPromoteItem(id) });
  if (it.canResume) out.push({ kind: "main", label: i18n.t("composer.send"), disabled: it.resumeDisabled, run: () => on.onResumeItem(id) });
  if (it.canRetry) out.push({ kind: "main", label: i18n.t("common.retry"), disabled: it.retryDisabled, run: () => on.onRetryItem(id) });
  if (it.canOpenTerminal && on.onTerminal) out.push({ kind: "main", label: i18n.t("session.go_terminal"), disabled: it.openTerminalDisabled, run: on.onTerminal });
  if (it.canRestore) out.push({ kind: "side", label: i18n.t("queue.edit"), icon: <Pencil />, disabled: it.restoreDisabled, run: () => on.onRestoreItem(id) });
  if (it.canCancel) out.push({ kind: "plain", label: i18n.t("queue.delete"), disabled: it.cancelDisabled, run: () => on.onCancelItem(id) });
  if (it.canIgnore) out.push({ kind: "plain", label: i18n.t("queue.ignore"), run: () => on.onIgnoreItem(id) });
  return out;
}

function PendingBubble({ item: it, attachments, rises, on }: {
  item: SessionTrayItemView;
  attachments?: AttachmentExecutor;
  rises: boolean;
  on: PendingHandlers;
}) {
  const words = renderText(it.bodyText);
  const images = it.localAttachments.filter((a) => a.kind === AttachmentItemKind.IMAGE);
  const files = it.localAttachments.filter((a) => a.kind !== AttachmentItemKind.IMAGE);
  return (
    <div className={"me unsent" + (rises ? " mo-rise" : "")} data-pending={it.requestId}>
      <PendingImages images={images} attachments={attachments} />
      {files.length > 0 && (
        <span className="file-chips">
          {files.map((f) => (
            <FileChip key={f.itemId} file={{ name: f.displayName, sizeText: renderText(f.sizeText) }} />
          ))}
        </span>
      )}
      {(words || it.clipCount > 0) && (
        <div className={"bub" + (it.dimmed ? " dim" : "")}>
          {words && <span>{words}</span>}
          {it.clipCount > 0 && (
            <span className="clip" role="img" aria-label={i18n.t("queue.attachments_a11y", { count: it.clipCount })}>
              <Paperclip />
              {it.clipCount}
            </span>
          )}
        </div>
      )}
      <BubbleFoot status={renderText(it.statusText)} tone={it.tone} dot={it.dot} actions={actionsOf(it, on)} />
    </div>
  );
}

export function PendingBubbles({ tray, attachments, onCancelAllPaused, ...on }: PendingHandlers & {
  tray?: SessionPendingTrayView;
  attachments?: AttachmentExecutor;
  onCancelAllPaused: () => void;
}) {
  const fresh = useFresh(
    (tray?.orderedItems ?? []).map((it) => it.requestId),
    true,
    { bulk: 3, swaps: true },
  );
  if (!tray?.totalCount) return null;
  return (
    <div role="region" aria-label={i18n.t("queue.keyboard_summary", { count: tray.totalCount })}>
      {tray.groups.map((group) => (
        <Fragment key={group.kind}>
          {group.title && (
            <div className="sep">
              <span>
                {renderText(group.title)}
                {group.canCancelAll && (
                  <button disabled={group.cancelAllDisabled} onPointerDown={keepFocus} onClick={onCancelAllPaused}>
                    {i18n.t("queue.cancel_all")}
                  </button>
                )}
              </span>
            </div>
          )}
          {group.items.map((it) => (
            <PendingBubble key={it.requestId} item={it} attachments={attachments} rises={fresh(it.requestId)} on={on} />
          ))}
        </Fragment>
      ))}
    </div>
  );
}
