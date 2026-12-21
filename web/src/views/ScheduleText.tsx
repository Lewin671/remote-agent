import * as l10n from "../i18n";
import { useEffect, useRef, useState, type TextareaHTMLAttributes } from "react";
import type { ScheduleFormViewModel, ScheduleMutationView } from "../gen/remoteagent/core/v1/schedules_view_pb";
import { renderText } from "../core/text";
import { ChevronDown, ChevronUp } from "../icons";
import { Alert, Banner, useEscape } from "../ui";

export function ScheduleMutationBanner({ mutation, onRetry, onAbandon }: {
  mutation?: ScheduleMutationView; onRetry?: () => void; onAbandon?: () => void;
}) {
  const err = renderText(mutation?.error), notice = renderText(mutation?.notice), hint = mutation?.frozen ? renderText(mutation.frozenHint) : "";
  const retry = mutation?.canRetry && onRetry ? renderText(mutation.retryLabel) : "";
  const abandon = mutation?.canAbandon && onAbandon ? renderText(mutation.abandonLabel) : "";
  if (!err && !notice && !hint && !retry && !abandon) return null;
  return (
    <>
      {err && <Banner kind="err">{err}</Banner>}
      {notice && <Banner>{notice}</Banner>}
      {(hint || retry || abandon) && <div className="banner warn"><span>{hint}</span>{retry && <button onClick={onRetry}>{retry}</button>}{abandon && <button onClick={onAbandon}>{abandon}</button>}</div>}
    </>
  );
}

/** Measure wrapped lines too, with optional slack so 1-2 extra lines never hide behind an expand button. */
export function ScheduleText({ text, meta, lines = 6, slack = 0 }: { text: string; meta?: string; lines?: number; slack?: number }) {
  const ref = useRef<HTMLDivElement>(null);
  const threshold = lines + slack;
  const [expanded, setExpanded] = useState(false);
  const [long, setLong] = useState(text.split("\n").length > threshold);
  useEffect(() => {
    const el = ref.current!;
    const measure = () => {
      const style = getComputedStyle(el);
      const prev = el.style.display;
      el.style.display = "block";
      const full = el.scrollHeight;
      el.style.display = prev;
      setLong(full > (parseFloat(style.lineHeight) || 24) * threshold + 1 || text.split("\n").length > threshold);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text, threshold]);
  return <>
    <div className={"schedule-text" + (expanded ? " expanded" : "")}><div ref={ref} className="schedule-text-content" style={{ WebkitLineClamp: long ? lines : threshold }}>{text}</div></div>
    {long ? <button className={meta ? "schedule-text-meta" : "schedule-expand"} aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{meta && `${meta} · `}{expanded ? l10n.t("markdown.collapse") : l10n.t("markdown.expand")}{expanded ? <ChevronUp /> : <ChevronDown />}</button> : meta && <small>{meta}</small>}
  </>;
}

export function ScheduleTextarea(props: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  const ref = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    const el = ref.current!;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [props.value]);
  return <textarea {...props} ref={ref} rows={2} className="schedule-autosize" />;
}

export function ScheduleMessageEditor({ vm, onSetMessage, onClose, onSave, onRetryMutation, onAbandonMutation }: {
  vm: ScheduleFormViewModel;
  onSetMessage: (message: string) => void;
  onClose: () => void;
  onSave: () => void;
  onRetryMutation?: () => void;
  onAbandonMutation?: () => void;
}) {
  const [discard, setDiscard] = useState(false);
  const busy = !!vm.mutation?.busy;
  const editable = vm.editable && !busy && !vm.mutation?.frozen;
  const cancel = () => { if (!busy) { if (vm.hasUnsavedChanges) setDiscard(true); else onClose(); } };
  useEscape(cancel);
  return <div className="schedule-editor" role="dialog" aria-modal="true" aria-label={l10n.t("schedule.what_should_the_agent_do")}>
    <header className="schedule-editor-nav">
      <button disabled={busy} onClick={cancel}>{l10n.t("common.cancel")}</button>
      <b>{l10n.t("schedule.what_should_the_agent_do")}</b>
      <button disabled={!vm.canSubmit} onClick={onSave}>{renderText(vm.submitLabel) || l10n.t("common.save")}</button>
    </header>
    <textarea autoFocus disabled={!editable} aria-label={l10n.t("schedule.what_should_the_agent_do")} value={vm.message} onChange={e => onSetMessage(e.target.value)} />
    {vm.messageTooLong && <p className="hint red">{renderText(vm.messageError) || l10n.t("schedule.too_long_maximum_32_kb")}</p>}
    <ScheduleMutationBanner mutation={vm.mutation} onRetry={onRetryMutation} onAbandon={onAbandonMutation} />
    {discard && <Alert title={l10n.t("schedule.discard_changes")} text={l10n.t("schedule.these_changes_will_not_be_saved")} ok={l10n.t("schedule.discard_changes_schedule_text")} danger onCancel={() => setDiscard(false)} onOk={onClose} />}
  </div>;
}
