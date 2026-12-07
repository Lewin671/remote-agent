import * as i18n from "../i18n";
// Tool calls in the chat (design-system §6 工具调用): one line of 13 ink2
// per call, with finished runs folded; the command running now is its own
// gray block at the end of the chat, with how long it has run.
import { useRef, type ReactNode } from "react";
import { renderText } from "../core/text";
import { SessionToolStatus, type SessionToolCallItem, type SessionToolGroupItem } from "../gen/remoteagent/core/v1/session_view_pb";
import { Check, LoaderCircle, X } from "../icons";
import { CopyButton } from "../markdown";
import { Exp, StateMark } from "../ui";
import { ImageStrip } from "./Images";
import { useRowExpanded } from "./RowState";

// Change geometry once so the virtual list measures only the final size.
// Height animation would resize and reposition the list on every frame.
function CommandRow({ name, title, text, className = "single", mark, meta }: { name: string; title: string; text: string; className?: string; mark?: ReactNode; meta?: ReactNode }) {
  const [open, setOpen] = useRowExpanded(`command/${name}`);
  // A pointer-down may clear the selection before click gets to read it.
  const hadSelection = useRef(false);
  const toggle = () => {
    if (!window.getSelection()?.toString()) setOpen(!open);
  };
  return (
    <div className="tool-entry">
      <div
        className={`tool ${className} command-row${open ? " expanded" : ""}`}
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onPointerDown={() => {
          hadSelection.current = !!window.getSelection()?.toString();
        }}
        onClick={(e) => {
          const selecting = hadSelection.current;
          hadSelection.current = false;
          if (!selecting && !(e.target as Element).closest("button")) toggle();
        }}
        onKeyDown={(e) => {
          if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) {
            e.preventDefault();
            toggle();
          }
        }}
      >
        {mark}
        {open ? (
          <div className="tool-command">
            <code>{text}</code>
            <CopyButton text={text} />
          </div>
        ) : (
          <code>{title}</code>
        )}
        {meta}
      </div>
    </div>
  );
}

export function ToolCallView({
  item,
  itemSeq = 0n,
}: {
  item: SessionToolCallItem;
  itemSeq?: bigint;
}) {
  const imageSeq = item.seq || itemSeq;
  const commandText = item.commandText || item.title;

  if (item.status === SessionToolStatus.RUNNING) {
    const frozen = item.runningFrozen;
    const status = renderText(item.runningMetaText);
    return (
      <>
        <CommandRow
          name={item.callId}
          className="now"
          title={renderText(item.runningPreview) || item.title}
          text={commandText}
          mark={<span className={frozen ? "sp faint" : "sp"} role="img" aria-label={frozen ? i18n.t("tools.waiting_sync") : i18n.t("list_state.running")}>{frozen ? <LoaderCircle /> : <StateMark kind="run" />}</span>}
          meta={status ? <span className="muted">{status}</span> : undefined}
        />
        <ImageStrip refs={item.imageViews} seq={imageSeq} className="under-tool" />
      </>
    );
  }

  if (item.status === SessionToolStatus.BACKGROUND || item.isBackground || item.status === SessionToolStatus.UNCONFIRMED) {
    const isUnconfirmed = item.status === SessionToolStatus.UNCONFIRMED;
    const label = isUnconfirmed
      ? renderText(item.statusLabel)
      : renderText(item.backgroundLabel) || i18n.t("tools.background");
    return (
      <>
        <CommandRow
          name={item.callId}
          title={isUnconfirmed ? (renderText(item.runningPreview) || item.title) : item.title}
          text={commandText}
          mark={<span className="sp faint" role="img" aria-label={isUnconfirmed ? label : i18n.t("tools.background")}><LoaderCircle /></span>}
          meta={<span className="muted">{label}</span>}
        />
        <ImageStrip refs={item.imageViews} seq={imageSeq} className="under-tool" />
      </>
    );
  }

  const ok = item.status === SessionToolStatus.OK;
  const completedMeta = renderText(item.completedMetaText);
  return (
    <>
      <CommandRow
        name={item.callId}
        title={item.title}
        text={commandText}
        mark={<span className={ok ? "ok" : "x"}>{ok ? <Check /> : <X />}</span>}
        meta={completedMeta ? <span className="muted">{completedMeta}</span> : undefined}
      />
      <ImageStrip refs={item.imageViews} seq={imageSeq} className="under-tool" />
    </>
  );
}

function toolGroupMark(status: SessionToolStatus): ReactNode {
  if (status === SessionToolStatus.ERROR || status === SessionToolStatus.DENIED) {
    return <span className="x"><X /></span>;
  }
  if (
    status === SessionToolStatus.RUNNING ||
    status === SessionToolStatus.UNCONFIRMED ||
    status === SessionToolStatus.BACKGROUND
  ) {
    return <span className="sp faint"><LoaderCircle /></span>;
  }
  return <span className="ok"><Check /></span>;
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
          {toolGroupMark(group.status)}
          <span>{renderText(group.summary)}</span>
          <span className="muted"><Exp up={open} /></span>
        </button>
        {open && (
          <div className="grpbody">
            {group.calls.map((c, i) => (
              <CommandRow key={c.callId || i} name={c.callId || String(i)} title={c.title} text={c.commandText || c.title} />
            ))}
          </div>
        )}
      </div>
      <ImageStrip refs={images} anchors={anchors} className="under-tool" />
    </>
  );
}
