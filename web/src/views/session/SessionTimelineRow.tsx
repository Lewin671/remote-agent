import * as i18n from "../../i18n";
import type { AttachmentExecutor } from "../../attachment-executor";
import { renderText } from "../../core/text";
import type { OutboxAttachmentSummary } from "../../gen/remoteagent/core/v1/attachments_pb";
import {
  SessionInputNoticeKind,
  SessionNoteKind,
  SessionNoteTone,
  type SessionNotifyReceiptItem,
  type SessionTimelineItem,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { Bell, Check, ChevronDown, ChevronRight, Minus, X } from "../../icons";
import { Markdown } from "../../markdown";
import { type Remote } from "../../remote";
import { Exp } from "../../ui";
import { FileChip, FileChips } from "../Files";
import { GenCard, ImageStrip, OutboxThumbs } from "../Images";
import { RememberDetails, useRowExpanded } from "../RowState";
import { ScheduleText } from "../ScheduleText";
import { SharedFileCards } from "../SharedFiles";
import { ToolCallView, ToolGroupView } from "../Tools";
import { memo } from "react";

export interface TimelineRowEntry {
  key: string;
  item: SessionTimelineItem;
}

export function flattenTimelineItems(items: readonly SessionTimelineItem[]): TimelineRowEntry[] {
  const out: TimelineRowEntry[] = [];
  for (const item of items) {
    if (item.kind.case === "quietScheduledGroup" && item.kind.value.expanded) {
      for (const child of item.kind.value.items) {
        out.push({ key: child.id || `${child.seq}`, item: child });
      }
      continue;
    }
    out.push({ key: item.id || `${item.seq}`, item });
  }
  return out;
}

export function itemEndSeq(item: SessionTimelineItem): bigint {
  return item.endSeq > item.seq ? item.endSeq : item.seq;
}

export function recordRowSeen(seenKeys: Set<string>, r: TimelineRowEntry) {
  seenKeys.add(r.key);
  if (r.item.kind.case === "toolCall" && r.item.kind.value.callId) {
    seenKeys.add("tool:" + r.item.kind.value.callId);
  } else if (r.item.kind.case === "toolGroup") {
    for (const c of r.item.kind.value.calls) {
      if (c.callId) seenKeys.add("tool:" + c.callId);
    }
  }
}

export function isRowSeen(r: TimelineRowEntry, seenKeys: Set<string>): boolean {
  if (seenKeys.has(r.key)) return true;
  if (r.item.kind.case === "toolCall" && r.item.kind.value.callId) {
    return seenKeys.has("tool:" + r.item.kind.value.callId);
  }
  if (r.item.kind.case === "toolGroup") {
    const firstCall = r.item.kind.value.calls[0];
    if (firstCall?.callId && seenKeys.has("tool:" + firstCall.callId)) return true;
  }
  return false;
}

export function countUnseenRows(rows: readonly TimelineRowEntry[], seenWaterSeq: bigint, seenKeys: Set<string>): number {
  let unseen = 0;
  for (let i = rows.length - 1; i >= 0; i--) {
    const r = rows[i];
    const endSeq = itemEndSeq(r.item);
    if (endSeq === 0n) continue;
    if (endSeq <= seenWaterSeq) break;
    if (!isRowSeen(r, seenKeys)) unseen++;
  }
  return unseen;
}

/** A scheduled run's push, left as one grey line (design-system §7): Core
 * says what it shows; the agent's longer texts open in place. */
function NotifyReceipt({ receipt: r }: { receipt: SessionNotifyReceiptItem }) {
  const [open, setOpen] = useRowExpanded("receipt");
  const label = renderText(r.label);
  const line = (
    <>
      <Bell />
      <span className="tx">
        {label} · {open || !r.preview ? renderText(r.time) : r.preview}
      </span>
    </>
  );
  if (!r.expandable) {
    return (
      <div className="nt">
        <div className="hd">{line}</div>
      </div>
    );
  }
  return (
    <div className={"nt can" + (open ? " open" : "")}>
      <button
        className="hd"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        aria-label={open ? i18n.t("markdown.collapse") : i18n.t("session.notify_receipt_expand")}
      >
        {line}
        <ChevronDown className="chev" />
      </button>
      {open && <div className="bd">{r.body}</div>}
    </div>
  );
}

export const TimelineRow = memo(function TimelineRow({
  item,
  sessionId,
  online,
  lostAt,
  awaitingApproval,
  remote,
  hasSharedFiles,
  locale: _locale,
  attachments,
  outboxAttachments,
  onTerminal,
  onRestoreText,
  onExpandGroup,
}: {
  item: SessionTimelineItem;
  sessionId: string;
  online: boolean;
  lostAt?: number;
  awaitingApproval: boolean;
  remote?: Remote;
  hasSharedFiles: boolean;
  locale: string;
  attachments?: AttachmentExecutor;
  outboxAttachments?: Map<string, readonly OutboxAttachmentSummary[]>;
  onTerminal?: () => void;
  onRestoreText?: (text: string, requestId?: string) => void;
  onExpandGroup: (groupId: string) => void;
}) {
  switch (item.kind.case) {
    case "userMessage": {
      const m = item.kind.value;
      const caption = renderText(m.originCaption);
      return (
        <div className="me" data-msg-id={item.id}>
          <ImageStrip refs={m.imageViews} seq={item.seq} numbered />
          <FileChips files={m.files} />
          {m.isScheduled ? (
            <ScheduleText key={item.id} text={m.text} meta={caption} />
          ) : (
            m.textSegments.length > 0 && (
              <div className="mo-text">
                {m.textSegments.map((seg, i) =>
                  seg.kind.case === "text" ? (
                    <span key={i}>{seg.kind.value}</span>
                  ) : (
                    <span key={i} className="ichip">
                      {renderText(seg.imageLabel)}
                    </span>
                  ),
                )}
              </div>
            )
          )}
          {!m.isScheduled && caption && <small>{caption}</small>}
        </div>
      );
    }
    case "agentMessage": {
      const a = item.kind.value;
      return (
        <div className={"ai" + (a.intermediate ? " commentary" : "")}>
          <Markdown doc={a.document} text={a.markdown} />
        </div>
      );
    }
    case "reasoning": {
      const r = item.kind.value;
      return (
        <RememberDetails name="details" className="think">
          <summary>
            {i18n.t("session.thinking")}
            <Exp />
          </summary>
          <div className="thinktext">{r.markdown}</div>
        </RememberDetails>
      );
    }
    case "toolCall":
      return (
        <ToolCallView
          item={item.kind.value}
          itemSeq={item.seq}
          online={online}
          lostAt={lostAt}
          awaitingApproval={awaitingApproval}
        />
      );
    case "toolGroup":
      return <ToolGroupView group={item.kind.value} itemSeq={item.seq} />;
    case "sharedFiles": {
      const sf = item.kind.value;
      if (hasSharedFiles) {
        return (
          <SharedFileCards
            remote={remote}
            sessionId={sessionId}
            files={sf.files}
          />
        );
      }
      return (
        <div className="file-chips">
          {sf.files.map((f, i) => (
            <FileChip
              key={f.fileId || String(i)}
              file={{
                name: f.displayName,
                displayName: f.displayName,
                nameHead: f.nameHead,
                nameTail: f.nameTail,
                sizeText: renderText(f.sizeText),
              }}
            />
          ))}
        </div>
      );
    }
    case "generatedImages":
      return <GenCard refs={item.kind.value.imageViews} seq={item.seq} prompt={item.kind.value.revisedPrompt} />;
    case "asyncQuestion": {
      const aq = item.kind.value;
      return (
        <div className="ai">
          {aq.questions.map((q, i) => (
            <div key={i}>
              {q.header && <b>{q.header}</b>}
              <Markdown doc={q.questionDocument} text={q.questionText} />
              {q.options.length > 0 && (
                <ul>
                  {q.options.map((o, j) => (
                    <li key={j}>
                      <b>{o.label}</b>
                      {o.description && ` · ${o.description}`}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
        </div>
      );
    }
    case "plan":
      return (
        <RememberDetails name="details" className="think">
          <summary>
            {i18n.t("modes.plan")}
            <Exp />
          </summary>
          <div className="ai">
            <Markdown doc={item.kind.value.document} text={item.kind.value.markdown} />
          </div>
        </RememberDetails>
      );
    case "note": {
      const n = item.kind.value;
      if (n.kind === SessionNoteKind.APPROVAL && n.meta) {
        const ok = n.tone === SessionNoteTone.POSITIVE;
        const bad = n.tone === SessionNoteTone.NEGATIVE;
        const canceled = !ok && !bad;
        return (
          <div className="record">
            <span className={canceled ? "muted" : ok ? "ok" : "x"}>
              {canceled ? <Minus /> : ok ? <Check /> : <X />}
            </span>
            <code>{renderText(n.meta)}</code>
            <span className="muted">{renderText(n.text)}</span>
          </div>
        );
      }
      const cls = n.tone === SessionNoteTone.NEGATIVE ? " fail" : n.tone === SessionNoteTone.WARNING ? " warn" : "";
      return <div className={"sysline" + cls}>{renderText(n.text)}</div>;
    }
    case "notifyReceipt":
      return <NotifyReceipt receipt={item.kind.value} />;
    case "turnEnd": {
      const te = item.kind.value;
      if (te.interrupted) return <div className="sysline">{renderText(te.label)}</div>;
      return <div className="sep">{renderText(te.label)}</div>;
    }
    case "errorLine":
      return <div className="sysline fail">{renderText(item.kind.value.text) || item.kind.value.rawReason}</div>;
    case "forkMarker": {
      const f = item.kind.value;
      const text = renderText(f.text);
      return (
        <div className="sep fork">
          <span>
            {f.sourceSessionId ? (
              <a className="src" href={"#/s/" + encodeURIComponent(f.sourceSessionId)}>
                {text}
                <ChevronRight />
              </a>
            ) : (
              text
            )}
          </span>
        </div>
      );
    }
    case "inputState": {
      const s = item.kind.value;
      const status = renderText(s.statusText);
      const reason = renderText(s.reasonText);
      const att = s.requestId ? outboxAttachments?.get(s.requestId) : undefined;
      if (s.kind === SessionInputNoticeKind.CANCELED) {
        return null;
      }
      if (s.kind === SessionInputNoticeKind.UNSENT_ON_EXIT) {
        return s.preview ? (
          <div className="me fail unsent">
            <div>{s.preview}</div>
            <small>
              {status || i18n.t("session.ended_send_failed")}
              {onRestoreText && <button onClick={() => onRestoreText(s.preview, s.requestId)}>{i18n.t("composer.restore")}</button>}
            </small>
          </div>
        ) : (
          <div className="sysline fail">{status || i18n.t("session.ended_message_failed")}</div>
        );
      }
      if (s.kind === SessionInputNoticeKind.NEEDS_TERMINAL) {
        return (
          <div className="me warn">
            <OutboxThumbs items={att} attachments={attachments} />
            <div>{s.preview || i18n.t("composer.message_fallback")}</div>
            <small>
              {reason || status}
              {onTerminal && <button onClick={onTerminal}>{i18n.t("session.go_terminal")}</button>}
              {s.preview && onRestoreText && <button onClick={() => onRestoreText(s.preview, s.requestId)}>{i18n.t("composer.restore")}</button>}
            </small>
          </div>
        );
      }
      if (s.kind === SessionInputNoticeKind.FAILED) {
        return (
          <div className="me fail">
            <OutboxThumbs items={att} attachments={attachments} />
            <div>{s.preview || i18n.t("composer.message_fallback")}</div>
            <small>
              {reason || status}
              {s.preview && onRestoreText && <button onClick={() => onRestoreText(s.preview, s.requestId)}>{i18n.t("composer.restore")}</button>}
            </small>
          </div>
        );
      }
      return s.preview ? (
        <div className="me warn">
          <div>{s.preview}</div>
          <small>{status || i18n.t("composer.unconfirmed")}</small>
        </div>
      ) : (
        <div className="sysline warn">{status || i18n.t("composer.message_unconfirmed")}</div>
      );
    }
    case "quietScheduledGroup": {
      const g = item.kind.value;
      return (
        <button className="schedule-quiet" onClick={() => onExpandGroup(g.groupId)}>
          {renderText(g.title)} <ChevronDown />
        </button>
      );
    }
    case "skeleton":
      return <div className="record muted">{renderText(item.kind.value.text) || i18n.t("session.skeleton")}</div>;
    default:
      return null;
  }
});
