import * as i18n from "../i18n";
// Tool calls in the chat (design-components 对话里的行): one line of 13 ink2
// per call, with finished runs folded; the command running now is a card
// of its own at the end of the chat, with how long it has run.
import type { ReactNode } from "react";
import { renderText } from "../core/text";
import { SessionToolStatus, type SessionToolCallItem, type SessionToolGroupItem } from "../gen/remoteagent/core/v1/session_view_pb";
import { Check, CircleDashed, X } from "../icons";
import { CopyButton } from "../markdown";
import { Exp, StateMark } from "../ui";
import { ImageStrip } from "./Images";
import { useRowExpanded } from "./RowState";

// Change geometry once so the virtual list measures only the final size.
// Height animation would resize and reposition the list on every frame.
function CommandRow({ name, call, mark }: { name: string; call: SessionToolCallItem; mark?: ReactNode }) {
  const line = renderText(call.line), meta = renderText(call.meta), note = renderText(call.note);
  const command = call.commandText || line, now = call.status === SessionToolStatus.RUNNING;
  const [open, setOpen] = useRowExpanded(`command/${name}`);
  return (
    <div className="tool-entry">
      <button className={`tool command-row ${now ? "now" : "single"}`} aria-expanded={open} onClick={() => setOpen(!open)}>
        {mark}
        <code>{line}</code>
        {meta && <span className="muted">{meta}</span>}
      </button>
      {open && (
        <>
          <div className="tool-command">
            <code>{command}</code>
            <CopyButton text={command} />
          </div>
          {note && <p className="tool-note">{note}</p>}
        </>
      )}
    </div>
  );
}

function ToolMark({ status, still }: { status: SessionToolStatus; still?: boolean }) {
  if (status === SessionToolStatus.RUNNING && !still) {
    const turning = <StateMark kind="run" />;
    return <span role="img" aria-label={i18n.t("list_state.running")}>{turning}</span>;
  }
  const failed = status === SessionToolStatus.ERROR || status === SessionToolStatus.DENIED;
  const Icon = status === SessionToolStatus.OK ? Check : failed ? X : CircleDashed;
  return <span><Icon /></span>;
}

export function ToolCallView({ item, itemSeq = 0n }: { item: SessionToolCallItem; itemSeq?: bigint }) {
  return (
    <>
      <CommandRow name={item.callId} call={item} mark={<ToolMark status={item.status} still={item.runningFrozen} />} />
      <ImageStrip refs={item.imageViews} seq={item.seq || itemSeq} className="under-tool" />
    </>
  );
}

export function ToolGroupView({ group, itemSeq = 0n }: { group: SessionToolGroupItem; itemSeq?: bigint }) {
  const [open, setOpen] = useRowExpanded("tools");
  const images = group.calls.flatMap((c) => c.imageViews);
  const anchors = group.calls.flatMap((c) =>
    c.imageViews.map((_, i) => ({ seq: c.seq || itemSeq, imageIndex: i })),
  );
  return (
    <>
      <div>
        <button className="tool single tgrp" onClick={() => setOpen(!open)} aria-expanded={open}>
          <ToolMark status={group.status} still />
          <span>{renderText(group.summary)}</span>
          <Exp up={open} />
        </button>
        {open && (
          <div className="grpbody">
            {group.calls.map((c, i) => <CommandRow key={c.callId || i} name={c.callId || String(i)} call={c} />)}
          </div>
        )}
      </div>
      <ImageStrip refs={images} anchors={anchors} className="under-tool" />
    </>
  );
}
