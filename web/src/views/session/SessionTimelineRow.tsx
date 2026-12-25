import { equals } from "@bufbuild/protobuf";
import * as i18n from "../../i18n";
import { renderText } from "../../core/text";
import {
  SessionNoteKind,
  SessionNoteTone,
  SessionTimelineItemSchema,
  type SessionNotifyReceiptItem,
  type SessionTimelineItem,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { Bell, Check, ChevronDown, ChevronRight, Minus, X } from "../../icons";
import { Markdown } from "../../markdown";
import { type Remote } from "../../remote";
import { Exp } from "../../ui";
import { FileChips } from "../Files";
import { GenCard, ImageStrip } from "../Images";
import { BubbleFoot, type BubbleAction } from "../PendingBubbles";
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
    out.push({ key: item.id || `${item.seq}`, item });
    if (item.kind.case === "quietScheduledGroup" && item.kind.value.expanded) {
      for (const child of item.kind.value.items) out.push({ key: child.id || `${child.seq}`, item: child });
    }
  }
  return out;
}

export function itemEndSeq(item: SessionTimelineItem): bigint {
  return item.endSeq > item.seq ? item.endSeq : item.seq;
}

function fnvMix(hash: number, str: string): number {
  let h = hash >>> 0;
  for (let i = 0; i !== str.length; i++) {
    h ^= str.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h;
}

function fnvMixInt(hash: number, n: number): number {
  let h = (hash ^ (n | 0)) >>> 0;
  h = Math.imul(h, 0x01000193) >>> 0;
  return h;
}

/** Fast content fingerprint of rendered timeline rows and chrome for exact scroll-snapshot matching. */
export function timelineContentVersion(
  rows: readonly TimelineRowEntry[],
  chromeTag: string,
): string {
  let h = fnvMix(0x811c9dc5, chromeTag);
  h = fnvMixInt(h, rows.length);
  for (let i = 0; i !== rows.length; i++) {
    const r = rows[i];
    const it = r.item;
    h = fnvMix(h, r.key);
    h = fnvMixInt(h, Number(it.seq & 0xffffffffn));
    h = fnvMixInt(h, Number(it.endSeq & 0xffffffffn));
    h = fnvMix(h, it.kind.case ?? "");
    switch (it.kind.case) {
      case "userMessage": {
        const m = it.kind.value;
        h = fnvMix(h, m.text);
        h = fnvMixInt(h, m.imageViews.length);
        h = fnvMixInt(h, m.files.length);
        h = fnvMixInt(h, m.isScheduled ? 1 : 0);
        break;
      }
      case "agentMessage":
        h = fnvMix(h, it.kind.value.markdown);
        break;
      case "reasoning":
        h = fnvMix(h, it.kind.value.markdown);
        break;
      case "toolCall": {
        const tc = it.kind.value;
        h = fnvMixInt(h, tc.status);
        h = fnvMix(h, renderText(tc.line));
        h = fnvMix(h, tc.commandText);
        h = fnvMixInt(h, tc.imageViews.length);
        break;
      }
      case "toolGroup": {
        const tg = it.kind.value;
        h = fnvMixInt(h, tg.status);
        h = fnvMixInt(h, tg.calls.length);
        for (let j = 0; j !== tg.calls.length; j++) {
          const c = tg.calls[j];
          h = fnvMix(h, c.callId);
          h = fnvMixInt(h, c.status);
          h = fnvMix(h, renderText(c.line));
          h = fnvMix(h, c.commandText);
          h = fnvMixInt(h, c.imageViews.length);
        }
        break;
      }
      case "sharedFiles": {
        const sf = it.kind.value.files;
        h = fnvMixInt(h, sf.length);
        for (let j = 0; j !== sf.length; j++) {
          h = fnvMix(h, sf[j].fileId);
          h = fnvMixInt(h, sf[j].status);
        }
        break;
      }
      case "generatedImages":
        h = fnvMixInt(h, it.kind.value.imageViews.length);
        h = fnvMix(h, it.kind.value.revisedPrompt);
        break;
      case "asyncQuestion": {
        const qs = it.kind.value.questions;
        h = fnvMixInt(h, qs.length);
        for (let j = 0; j !== qs.length; j++) {
          h = fnvMix(h, qs[j].questionText);
          h = fnvMixInt(h, qs[j].options.length);
        }
        break;
      }
      case "plan":
        h = fnvMix(h, it.kind.value.markdown);
        break;
      case "note":
        h = fnvMixInt(h, it.kind.value.kind);
        h = fnvMixInt(h, it.kind.value.tone);
        h = fnvMix(h, it.kind.value.text?.literal ?? it.kind.value.text?.key ?? "");
        break;
      case "notifyReceipt":
        h = fnvMix(h, it.kind.value.body);
        h = fnvMix(h, it.kind.value.preview);
        h = fnvMixInt(h, it.kind.value.expandable ? 1 : 0);
        break;
      case "turnEnd":
        h = fnvMix(h, it.kind.value.label?.literal ?? it.kind.value.label?.key ?? "");
        break;
      case "errorLine":
        h = fnvMix(h, it.kind.value.rawReason);
        h = fnvMix(h, it.kind.value.text?.literal ?? it.kind.value.text?.key ?? "");
        break;
      case "inputState": {
        const s = it.kind.value;
        h = fnvMix(h, s.preview);
        h = fnvMixInt(h, s.canRestore ? 1 : 0);
        h = fnvMixInt(h, s.canOpenTerminal ? 1 : 0);
        break;
      }
      case "quietScheduledGroup":
        h = fnvMix(h, it.kind.value.groupId);
        h = fnvMixInt(h, it.kind.value.expanded ? 1 : 0);
        h = fnvMixInt(h, it.kind.value.items.length);
        break;
      case "skeleton":
        h = fnvMix(h, it.kind.value.text?.literal ?? it.kind.value.text?.key ?? "");
        break;
    }
  }
  return `${rows.length}:${h.toString(16)}`;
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

export interface TimelineRowProps {
  item: SessionTimelineItem;
  sessionId: string;
  remote?: Remote;
  locale: string;
  onTerminal?: () => void;
  onRestoreText?: (requestId: string) => void;
  onExpandGroup: (groupId: string) => void;
}

function timelineItemEqual(a: SessionTimelineItem, b: SessionTimelineItem): boolean {
  if (a === b) return true;
  if (a.id !== b.id || a.seq !== b.seq || a.endSeq !== b.endSeq || a.kind.case !== b.kind.case) {
    return false;
  }
  switch (a.kind.case) {
    case "agentMessage":
      return a.kind.value.markdown === (b.kind as typeof a.kind).value.markdown;
    case "reasoning":
      return a.kind.value.markdown === (b.kind as typeof a.kind).value.markdown;
    case "plan":
      return a.kind.value.markdown === (b.kind as typeof a.kind).value.markdown;
    default:
      return equals(SessionTimelineItemSchema, a, b);
  }
}

export function timelineRowPropsEqual(prev: TimelineRowProps, next: TimelineRowProps): boolean {
  if (
    prev.sessionId !== next.sessionId ||
    prev.remote !== next.remote ||
    prev.locale !== next.locale ||
    prev.onTerminal !== next.onTerminal ||
    prev.onRestoreText !== next.onRestoreText ||
    prev.onExpandGroup !== next.onExpandGroup
  ) {
    return false;
  }
  return timelineItemEqual(prev.item, next.item);
}

export const TimelineRow = memo(function TimelineRow({
  item,
  sessionId,
  remote,
  locale: _locale,
  onTerminal,
  onRestoreText,
  onExpandGroup,
}: TimelineRowProps) {
  switch (item.kind.case) {
    case "userMessage": {
      const m = item.kind.value;
      const caption = renderText(m.originCaption);
      return (
        <div className="me">
          <ImageStrip refs={m.imageViews} seq={item.seq} numbered />
          <FileChips files={m.files} />
          {m.isScheduled ? (
            <ScheduleText key={item.id} text={m.text} meta={caption} />
          ) : (
            m.textSegments.length > 0 && (
              <div className="bub">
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
        <div className="ai">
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
          <div className="ai commentary">
            <Markdown doc={r.document} text={r.markdown} />
          </div>
        </RememberDetails>
      );
    }
    case "toolCall":
      return <ToolCallView item={item.kind.value} itemSeq={item.seq} />;
    case "toolGroup": {
      return <ToolGroupView group={item.kind.value} itemSeq={item.seq} />;
    }
    case "sharedFiles": {
      return <SharedFileCards remote={remote} sessionId={sessionId} files={item.kind.value.files} />;
    }
    case "generatedImages": {
      return <GenCard refs={item.kind.value.imageViews} seq={item.seq} prompt={item.kind.value.revisedPrompt} sourceLabel={item.kind.value.sourceLabel} />;
    }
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
      const words = renderText(n.text), by = renderText(n.meta);
      if (n.kind !== SessionNoteKind.APPROVAL && n.kind !== SessionNoteKind.QUESTION && n.kind !== SessionNoteKind.INTERRUPTED) {
        return <div className="sysline">{words}</div>;
      }
      // Something decided, and by whom: a line like the tools' own. Only a command is set in mono.
      return (
        <div className="record">
          <span>{n.tone === SessionNoteTone.POSITIVE ? <Check /> : n.tone === SessionNoteTone.NEUTRAL ? <Minus /> : <X />}</span>
          {n.kind === SessionNoteKind.APPROVAL ? <code>{words}</code> : <span className="tx">{words}</span>}
          {by && <span className="muted">{by}</span>}
        </div>
      );
    }
    case "notifyReceipt":
      return <NotifyReceipt receipt={item.kind.value} />;
    case "turnEnd":
      return <div className="sep">{renderText(item.kind.value.label)}</div>;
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
      const actions: BubbleAction[] = [];
      if (s.canOpenTerminal && onTerminal) actions.push({ kind: "main", label: i18n.t("session.go_terminal"), run: onTerminal });
      if (s.canRestore && onRestoreText) actions.push({ kind: "alt", label: i18n.t("composer.restore"), run: () => onRestoreText(s.requestId) });
      const status = renderText(s.statusText);
      const words = s.preview || i18n.t("composer.message_fallback");
      return (
        <div className="me unsent">
          <div className={"bub" + (s.preview ? "" : " faint")}>{words}</div>
          <BubbleFoot status={status} tone={s.tone} actions={actions} />
        </div>
      );
    }
    case "quietScheduledGroup": {
      const g = item.kind.value;
      return (
        <button className="schedule-quiet" aria-expanded={g.expanded} onClick={() => onExpandGroup(g.groupId)}>
          {renderText(g.title)}
          <Exp up={g.expanded} />
        </button>
      );
    }
    case "skeleton":
      return <div className="record muted">{renderText(item.kind.value.text) || i18n.t("session.skeleton")}</div>;
    default:
      return null;
  }
}, timelineRowPropsEqual);
