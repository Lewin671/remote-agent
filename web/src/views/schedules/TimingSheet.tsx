import { useEffect, useRef, useState } from "react";
import type { CoreHost } from "../../core/host";
import {
  ScheduleIntervalUnit,
  ScheduleTimingEnd,
  ScheduleTimingKind,
  type ScheduleFormViewModel,
  type ScheduleMutationView,
  type ScheduleTimingDraftView,
} from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { t } from "../../i18n";
import { Banner, Segmented, Sheet, Switch } from "../../ui";
import { ScheduleMutationBanner } from "../ScheduleText";
import { InputRow, PickValue, str } from "./shared";
import { formatZonedDate, formatZonedDatetimeLocal, isValidZone, resolveZonedWall, weekdayShortLabel } from "./tz";

const EXAMPLE_TIMEZONE = "Asia/Shanghai";
const FULL_EVEN_CLS = "full even";
const GROUP_CLS = "grp";

export type TimingUpdatePatch = Omit<Parameters<CoreHost["scheduleFormUpdateTiming"]>[0], "formKey">;

export function TimingSheetView({ draft, mutation, editable = true, onUpdate, onRetryMutation, onAbandonMutation, onApplied, onClose }: {
  draft: ScheduleTimingDraftView; mutation?: ScheduleMutationView; editable?: boolean; onUpdate: (patch: TimingUpdatePatch) => void;
  onRetryMutation?: () => void; onAbandonMutation?: () => void; onApplied?: () => void; onClose: () => void;
}) {
  const [zoneValid, setZoneValid] = useState(() => isValidZone(draft.zone));
  const [onceLocal, setOnceLocal] = useState(() =>
    draft.atMs > 0n && isValidZone(draft.zone)
      ? formatZonedDatetimeLocal(draft.atMs, draft.zone)
      : draft.date && draft.time
        ? `${draft.date}T${draft.time}`
        : draft.date || "",
  );
  const [atDirty, setAtDirty] = useState(false);
  const [untilLocal, setUntilLocal] = useState(() =>
    draft.untilMs > 0n
      ? formatZonedDatetimeLocal(draft.untilMs, draft.zone)
      : draft.untilDate && draft.untilDefaultTime
        ? `${draft.untilDate}T${draft.untilDefaultTime}`
        : "",
  );
  const [untilDirty, setUntilDirty] = useState(false);
  const openSeq = useRef(draft.appliedSeq);

  useEffect(() => { setZoneValid(isValidZone(draft.zone)); }, [draft.zone]);
  useEffect(() => {
    if (draft.atMs > 0n && isValidZone(draft.zone)) {
      setOnceLocal(formatZonedDatetimeLocal(draft.atMs, draft.zone));
      setAtDirty(false);
    } else if (draft.date || draft.time) {
      setOnceLocal(draft.date && draft.time ? `${draft.date}T${draft.time}` : draft.date || "");
    }
  }, [draft.atMs, draft.date, draft.time, draft.zone]);
  useEffect(() => {
    if (draft.untilMs > 0n && isValidZone(draft.zone)) {
      setUntilLocal(formatZonedDatetimeLocal(draft.untilMs, draft.zone));
      setUntilDirty(false);
    }
  }, [draft.untilMs, draft.zone]);
  useEffect(() => {
    if (draft.untilMs === 0n && !draft.untilDate) {
      setUntilLocal("");
      setUntilDirty(false);
    } else if (draft.untilMs === 0n && !untilDirty && draft.untilDate && draft.untilDefaultTime) {
      setUntilLocal(`${draft.untilDate}T${draft.untilDefaultTime}`);
    }
  }, [draft.untilMs, draft.untilDate, draft.untilDefaultTime, untilDirty]);
  useEffect(() => {
    if (draft.appliedSeq > openSeq.current) {
      openSeq.current = draft.appliedSeq;
      onApplied?.();
    }
  }, [draft.appliedSeq, onApplied]);

  const kind = draft.kind || ScheduleTimingKind.DAILY;
  const errText = str(draft.timingError);
  const busy = !!mutation?.busy;
  const controlsDisabled = !editable || busy || !!mutation?.frozen;
  const changeZone = (nextZone: string) => {
    const ok = isValidZone(nextZone);
    setZoneValid(ok);
    if (ok && draft.atMs > 0n && !atDirty) { setOnceLocal(formatZonedDatetimeLocal(draft.atMs, nextZone)); }
    const anchorMs = draft.untilMs > 0n
      ? draft.untilMs
      : !untilDirty && draft.end === ScheduleTimingEnd.DATE && draft.untilDate && draft.untilDefaultTime
        ? resolveZonedWall(draft.untilDate, draft.untilDefaultTime, draft.zone, draft.untilDefaultSecond).ms
        : undefined;
    const resolvedDate = ok && !untilDirty && draft.end === ScheduleTimingEnd.DATE && anchorMs !== undefined ? formatZonedDate(anchorMs, nextZone) : undefined;
    if (resolvedDate && anchorMs !== undefined) { setUntilLocal(formatZonedDatetimeLocal(anchorMs, nextZone)); setUntilDirty(false); }
    onUpdate({ zone: nextZone, ...(resolvedDate && anchorMs !== undefined ? { untilDate: resolvedDate, untilMs: anchorMs } : {}) });
  };
  const apply = () => {
    const validZone = isValidZone(draft.zone);
    setZoneValid(validZone);
    let atMs: bigint | undefined;
    let atDstGap = false;
    if (kind === ScheduleTimingKind.ONCE) {
      if (!atDirty && draft.atMs > 0n) {
        atMs = draft.atMs;
      } else {
        const [oDate = "", oTime = ""] = onceLocal.split("T");
        const atRes = resolveZonedWall(oDate, oTime, draft.zone);
        atMs = atRes.ms;
        atDstGap = !!atRes.gap;
      }
    }
    let untilMs: bigint | undefined = draft.untilMs > 0n ? draft.untilMs : undefined;
    let untilDstGap = false;
    if (kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.DATE && (untilDirty || !untilMs)) {
      const [uDate = "", rawTime = ""] = untilLocal.split("T");
      const uTime = rawTime || draft.untilDefaultTime;
      const uSec = !rawTime || (!untilDirty && !untilMs) ? draft.untilDefaultSecond : 0;
      const res = resolveZonedWall(uDate, uTime, draft.zone, uSec);
      untilDstGap = !!res.gap;
      untilMs = res.ms;
    }
    onUpdate({
      expectedRevision: draft.timingRevision,
      ...(draft.showTimezone ? { zoneValid: validZone } : {}),
      ...(atMs !== undefined ? { atMs } : {}),
      atDstGap,
      ...(untilMs !== undefined ? { untilMs } : {}),
      untilDstGap,
      apply: true,
    });
  };
  const selectedJitter = draft.jitterOptions.find((o) => o.selected) ?? draft.jitterOptions[0];
  const doneLabel = str(draft.doneLabel);
  const jitterLabel = str(draft.jitterLabel);
  const kindOptions = [
    { value: String(ScheduleTimingKind.ONCE), label: t("schedule.once_schedules"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.DAILY), label: t("schedule.daily"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.WEEKLY), label: t("schedule.weekly_on"), disabled: controlsDisabled },
    { value: String(ScheduleTimingKind.INTERVAL), label: t("schedule.every"), disabled: controlsDisabled },
  ];
  const unitOptions: [string, string][] = [
    [String(ScheduleIntervalUnit.MINUTES), t("schedule.minutes")], [String(ScheduleIntervalUnit.HOURS), t("schedule.hours")],
    [String(ScheduleIntervalUnit.DAYS), t("schedule.days")], [String(ScheduleIntervalUnit.SECONDS), t("schedule.seconds")],
  ];
  const endOptions: [string, string][] = [
    [String(ScheduleTimingEnd.NEVER), t("schedule.never")], [String(ScheduleTimingEnd.COUNT), t("schedule.after_a_run_count")], [String(ScheduleTimingEnd.DATE), t("schedule.end_date")],
  ];
  // What the time asked for means: how much later a run may start, how short an interval may be.
  const timeNote = str(draft.showJitter ? draft.jitterHint : draft.showIntervalHint ? draft.intervalHint : undefined);

  return (
    <Sheet onClose={() => !busy && onClose()} dirty={draft.dirty} title={t("schedule.when")}
      action={{ label: doneLabel, onClick: apply, disabled: !draft.timingDoneEnabled }}>
      {draft.showMutation && <ScheduleMutationBanner mutation={mutation} onRetry={onRetryMutation} onAbandon={onAbandonMutation} />}
      {errText && <Banner kind="err">{errText}</Banner>}
      <Segmented className={FULL_EVEN_CLS} label={t("schedule.frequency")} value={String(kind)} onChange={(v) => onUpdate({ kind: Number(v) as ScheduleTimingKind })} options={kindOptions} />
      {kind === ScheduleTimingKind.WEEKLY && (
        <div className="weekdays">
          {[1, 2, 3, 4, 5, 6, 7].map((d) => {
            const pressed = draft.weekdays.includes(d);
            return (
              <button key={d} disabled={controlsDisabled} aria-pressed={pressed} className={pressed ? "on" : ""}
                onClick={() => onUpdate({ replaceWeekdays: true, weekdays: pressed ? draft.weekdays.filter((x) => x !== d) : [...draft.weekdays, d] })}>
                {weekdayShortLabel(d)}
              </button>
            );
          })}
        </div>
      )}
      <div className={GROUP_CLS}>
        {kind === ScheduleTimingKind.ONCE && (
          <InputRow name={t("schedule.date_and_time")}>
            <input type="datetime-local" disabled={controlsDisabled} value={onceLocal} onChange={(e) => {
              const v = e.target.value;
              setOnceLocal(v);
              setAtDirty(true);
              const [d = "", tm = ""] = v.split("T");
              onUpdate({ date: d, time: tm });
            }} />
          </InputRow>
        )}
        {(kind === ScheduleTimingKind.DAILY || kind === ScheduleTimingKind.WEEKLY) && (
          <InputRow name={t("schedule.time")}><input type="time" disabled={controlsDisabled} value={draft.time} onChange={(e) => onUpdate({ time: e.target.value })} /></InputRow>
        )}
        {kind === ScheduleTimingKind.INTERVAL && (
          <InputRow name={t("schedule.every")}>
            <input type="number" inputMode="numeric" min="1" step="1" disabled={controlsDisabled} value={draft.interval} onChange={(e) => onUpdate({ interval: e.target.value })} />
            <PickValue label={t("schedule.unit")} disabled={controlsDisabled} value={String(draft.unit || ScheduleIntervalUnit.HOURS)} options={unitOptions} onPick={(v) => onUpdate({ unit: Number(v) as ScheduleIntervalUnit })} />
          </InputRow>
        )}
        {draft.showJitter && draft.jitterOptions.length > 0 && (
          <InputRow name={jitterLabel}>
            <PickValue label={jitterLabel} disabled={controlsDisabled} value={String(selectedJitter.minutes)} options={draft.jitterOptions.map((o) => [String(o.minutes), str(o.label)])} onPick={(v) => onUpdate({ jitterMinutes: BigInt(v) })} />
          </InputRow>
        )}
        {kind === ScheduleTimingKind.DAILY && (
          <div className="row"><span className="row-name">{t("schedule.weekdays_only")}</span><Switch on={draft.workdays} disabled={controlsDisabled} label={t("schedule.weekdays_only")} onChange={(workdays) => onUpdate({ workdays })} /></div>
        )}
      </div>
      {timeNote && <p className="hint">{timeNote}</p>}
      {(kind !== ScheduleTimingKind.ONCE || draft.showTimezone) && (
        <div className={GROUP_CLS}>
          {kind !== ScheduleTimingKind.ONCE && (
            <InputRow name={t("session.end")}>
              <PickValue label={t("session.end")} disabled={controlsDisabled} value={String(draft.end || ScheduleTimingEnd.NEVER)} options={endOptions} onPick={(v) => onUpdate({ end: Number(v) as ScheduleTimingEnd })} />
            </InputRow>
          )}
          {kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.COUNT && (
            <InputRow name={t("schedule.count")}><input type="number" inputMode="numeric" min="1" disabled={controlsDisabled} value={draft.count} onChange={(e) => onUpdate({ count: e.target.value })} /></InputRow>
          )}
          {kind !== ScheduleTimingKind.ONCE && draft.end === ScheduleTimingEnd.DATE && (
            <InputRow name={t("schedule.end_time")}>
              <input type="datetime-local" disabled={controlsDisabled} value={untilLocal} onChange={(e) => {
                const v = e.target.value;
                setUntilLocal(v); setUntilDirty(true);
                const [d = "", rawTime = ""] = v.split("T");
                const tm = rawTime || draft.untilDefaultTime;
                const sec = !rawTime ? draft.untilDefaultSecond : 0;
                const res = resolveZonedWall(d, tm, draft.zone, sec);
                onUpdate({ untilDate: d, ...(res.ms !== undefined ? { untilMs: res.ms } : {}) });
              }} />
            </InputRow>
          )}
          {draft.showTimezone && (
            <InputRow name={t("schedule.time_zone")}>
              <input
                className="zone"
                aria-label={t("schedule.time_zone")}
                aria-invalid={!zoneValid}
                disabled={controlsDisabled}
                value={draft.zone}
                onChange={(e) => changeZone(e.target.value)}
                placeholder={EXAMPLE_TIMEZONE}
              />
            </InputRow>
          )}
        </div>
      )}
      <p className="hint">{t("schedule.tasks_do_not_run_while_the_computer_sleeps_or")}</p>
    </Sheet>
  );
}

export function TimingSheetForm({ host, form, onApplied, onClose }: {
  host: CoreHost; form: ScheduleFormViewModel; onApplied?: () => void; onClose: () => void;
}) {
  if (!form.timing) return null;
  return (
    <TimingSheetView draft={form.timing} mutation={form.mutation} editable={form.editable}
      onUpdate={(patch) => host.scheduleFormUpdateTiming({ formKey: form.formKey, ...patch })}
      onRetryMutation={() => host.scheduleRetryMutation(form.machineId, form.taskId, form.formKey)}
      onAbandonMutation={() => host.scheduleAbandonMutation(form.machineId, form.taskId, form.formKey)}
      onApplied={onApplied} onClose={onClose} />
  );
}
