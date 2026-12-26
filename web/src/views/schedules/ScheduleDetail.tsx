import { useEffect, useRef, useState } from "react";
import {
  routeForMachineCli,
  routeForMachineSettings,
  routeForSession,
  useCoreHost,
  useScheduleDetailView,
  useScheduleFormView,
  type Go,
} from "../../core/host";
import { Agent } from "../../gen/remoteagent/v1/event_pb";
import {
  ScheduleFormMode,
  ScheduleMenuItemKind,
  ScheduleOperationKind,
  ScheduleRunStatus,
  ScheduleTargetType,
  type ScheduleDetailViewModel,
  type ScheduleFormViewModel,
  type ScheduleResultCardView,
} from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { t } from "../../i18n";
import { ChevronDown, ChevronRight, Ellipsis, ExclamationMark, LoaderCircle, Repeat } from "../../icons";
import { Markdown } from "../../markdown";
import type { Remote } from "../../remote";
import { Banner, Exp, InputDialog, LoadingRow, NavBar, Switch, useWide } from "../../ui";
import { ScheduleMessageEditor, ScheduleMutationBanner, ScheduleText } from "../ScheduleText";
import { ScheduleConfigSheet } from "./ScheduleForm";
import { Field, runStatusIcon, ScheduleMenu, str, unreadDot } from "./shared";
import { TimingSheetForm } from "./TimingSheet";

const BODY_SCHEDULE_CLS = "body schedule-body";
const HOME_NOTE_CLS = "home-note";
const SPIN_CLS = "spin";
const LINK_CLS = "link";
const QUIET_CLS = "quiet";
const FOOT_CLS = "foot";
const DETAIL_BODY_CLS = "body schedule-body schedule-detail-body";

function TaskNameDialog({ vm, onSetTitle, onSave, onClose }: { vm: ScheduleFormViewModel; onSetTitle: (title: string) => void; onSave: () => void; onClose: () => void }) {
  const why = str(vm.mutation?.error);
  return (
    <InputDialog
      title={t("schedule.rename_task")}
      label={t("schedule.task_name")}
      value={vm.title}
      note={t("schedule.saving_blank_uses_the_message_s_first_sentence")}
      error={why && t("settings.save_error", { reason: why })}
      busy={!!vm.mutation?.busy}
      editable={vm.editable}
      canSave={vm.canSubmit}
      save={str(vm.submitLabel)}
      onChange={onSetTitle}
      onSave={onSave}
      onClose={onClose}
    />
  );
}

export function ScheduleResultCard({ card, onOpenSession }: {
  card: ScheduleResultCardView; onOpenSession: (sessionId: string, runId: string, firstSeq: bigint) => void;
}) {
  const wide = useWide();
  const [expanded, setExpanded] = useState(false), [long, setLong] = useState(false), body = useRef<HTMLDivElement>(null);
  const fallback = !card.markdownBody ? str(card.fallbackReasonText) : "";
  const content = card.markdownBody || fallback;
  useEffect(() => {
    const el = body.current;
    if (!el) return;
    const measure = () => {
      const children = [...el.children] as HTMLElement[];
      children.forEach((c) => { c.hidden = false; c.classList.remove("schedule-first-block-clipped"); });
      if (expanded || wide) { setLong(false); return; }
      const limit = (parseFloat(getComputedStyle(el).lineHeight) || 24) * 8;
      el.style.setProperty("--schedule-result-limit", `${limit}px`);
      let height = 0, cut = false;
      for (const [index, child] of children.entries()) {
        height += child.getBoundingClientRect().height + (parseFloat(getComputedStyle(child).marginTop) || 0);
        if (height > limit) cut = true;
        child.hidden = cut && index > 0;
        if (cut && index === 0) child.classList.add("schedule-first-block-clipped");
      }
      setLong(cut);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [content, expanded, wide]);

  return (
    <section className="schedule-result">
      <div className="schedule-result-head">
        {card.unreadOnEntry && unreadDot(t("schedule.unread_on_entry"))}
        <span>{str(card.timeText)}</span>
        {card.showConversationAction && (
          <button onClick={() => onOpenSession(card.sessionId, card.runId, card.firstSeq)}>{t("schedule.conversation")}<ChevronRight /></button>
        )}
      </div>
      {card.resultTitle && <h4>{card.resultTitle}</h4>}
      {content && (
        <>
          <div className="ai" ref={body}>
            {!card.markdownBody ? <p className="preline">{fallback}</p> : <Markdown doc={card.markdownDocument} text={card.markdownBody} />}
          </div>
          {long && !expanded && <button className="schedule-expand" onClick={() => setExpanded(true)}>{t("markdown.expand")}<ChevronDown /></button>}
        </>
      )}
      {!content && card.resultLoading && <LoadingRow text={t("projects.reading_directory")} />}
    </section>
  );
}

export interface ScheduleDetailActions {
  onBack(): void;
  onOperate(op: ScheduleOperationKind): void;
  onMarkRead(): void;
  onMarkUnread(): void;
  onOpenSession(sessionId: string, runId?: string, firstSeq?: bigint): void;
  onShowLatestResult(): void;
  onToggleQuietGroup(groupKey: string): void;
  onShowAllRuns(): void;
  onOpenRun(runId: string): void;
  onSetNotify(value: boolean): void;
  onRetryMachine(): void;
  onOpenEdit(mode: ScheduleFormMode): void;
  onRetryMutation(): void;
  onAbandonMutation(): void;
  onOpenMachineSettings?(agent?: Agent): void;
}

export function ScheduleDetailView({ vm, actions }: { vm: ScheduleDetailViewModel; actions: ScheduleDetailActions }) {
  const [menuOpen, setMenuOpen] = useState(false), moreRef = useRef<HTMLButtonElement>(null);
  if (vm.loading && !vm.found) {
    return (
      <div className="page schedules-page schedule-detail">
        <NavBar title={t("queue.android_scheduled")} onBack={actions.onBack} />
        <div className={BODY_SCHEDULE_CLS}><p className={HOME_NOTE_CLS} data-late="1"><LoaderCircle className={SPIN_CLS} />{t("schedule.reading_tasks")}</p></div>
      </div>
    );
  }
  if (!vm.found) {
    const notFoundStr = str(vm.notFoundText);
    return (
      <div className="page schedules-page schedule-detail">
        <NavBar title={t("queue.android_scheduled")} onBack={actions.onBack} />
        <div className={BODY_SCHEDULE_CLS}>
          <p className={HOME_NOTE_CLS}>
            {notFoundStr}
            {vm.canRetryMachineList && <> <button className={LINK_CLS} onClick={actions.onRetryMachine}>{t("common.retry")}</button></>}
          </p>
        </div>
      </div>
    );
  }
  const machineErr = str(vm.machineError), takeover = vm.takeover;
  const hasPauseAction = vm.actions?.menuItems.some((m) => m.kind === ScheduleMenuItemKind.PAUSE) ?? false;
  const isRedundantOnceSub =
    !vm.repeats &&
    vm.targetType !== ScheduleTargetType.RESUME_SESSION &&
    !vm.stopped &&
    !vm.activeRun?.hasActive &&
    hasPauseAction;
  const headerSub = str((vm.attention?.show && vm.stopped) || isRedundantOnceSub ? vm.timingText : vm.subtitle);
  const readOnlyStr = str(vm.readOnlyNotice);
  const attnMsgStr = str(vm.attention?.message);
  const attnActStr = str(vm.attention?.primaryActionLabel);
  const activeStatusStr = str(vm.activeRun?.statusText);
  const earlierCountStr = str(vm.earlierCountText);
  const viewAllStr = str(vm.viewAllText);
  const timingValStr = str(vm.timingText);
  const limitsValStr = str(vm.limitsText);
  const targetLblStr = str(vm.targetLabel);
  const targetValStr = str(vm.targetValue);
  const permValStr = str(vm.permissionsText);
  const creationFootStr = str(vm.creationFooter);
  const sepIdx = creationFootStr.lastIndexOf(" · ");
  const takeoverStr = str(takeover?.label);
  const menuSubStr = str(vm.menuSubtitle);
  const canEditDef = !!vm.actions?.canEditDefinition;
  const canRename = !!vm.actions?.canRename;
  const canToggleNotify = !!vm.actions?.canToggleNotify;
  const showEnableCli = !!vm.attention?.showEnableCliAction && !!actions.onOpenMachineSettings;
  const showRecover = !!vm.attention?.showPrimaryAction;
  const stoppedLeadStr = vm.stopped ? str(vm.stoppedLead) : "";
  const subtitleRestStr = stoppedLeadStr ? str(vm.detailSubtitleRest) : headerSub;
  const runNowItem = vm.actions?.menuItems.find((m) => m.kind === ScheduleMenuItemKind.RUN_NOW);
  const runNowLabelStr = str(runNowItem?.label);
  const repeatBadge = vm.repeats ? <i className="sched-rep inline" role="img" aria-label={t("schedule.repeats")}><Repeat /></i> : null;
  const moreCls = menuOpen ? "more open" : "more";

  return (
    <div className="page schedules-page schedule-detail">
      <NavBar
        title={<>{vm.title}{repeatBadge}</>}
        sub={(stoppedLeadStr || subtitleRestStr) ? (
          <>
            {stoppedLeadStr && <span className="warn-txt">{stoppedLeadStr}</span>}
            {stoppedLeadStr && subtitleRestStr ? " · " : ""}
            {subtitleRestStr}
          </>
        ) : undefined}
        onBack={actions.onBack}
        right={
          <span className="sd-nav-right">
            {runNowItem && (
              <button
                type="button"
                className="mini sd-run-mini"
                disabled={!runNowItem.enabled}
                onClick={() => { actions.onOperate(ScheduleOperationKind.RUN); }}
              >
                {runNowLabelStr}
              </button>
            )}
            <button ref={moreRef} className={moreCls} aria-expanded={menuOpen} onClick={() => { setMenuOpen(true); }} aria-label={t("common.ios_more")}><Ellipsis /></button>
          </span>
        }
      />
      <div className={DETAIL_BODY_CLS}>
        <div className="schedule-detail-content">
          <div className="sd-head">
            <h3>{vm.title}{repeatBadge}</h3>
            {(stoppedLeadStr || subtitleRestStr) && (
              <div className="sd-sub">
                {stoppedLeadStr && <span className="warn-txt">{stoppedLeadStr}</span>}
                {stoppedLeadStr && subtitleRestStr ? " · " : ""}
                {subtitleRestStr}
              </div>
            )}
          </div>
          {machineErr && <Banner kind="err" action={vm.canRetryMachineList ? t("common.retry") : undefined} onAction={actions.onRetryMachine}>{machineErr}</Banner>}
          {vm.readOnly && readOnlyStr && <Banner>{readOnlyStr}</Banner>}
          <ScheduleMutationBanner mutation={vm.mutation} onRetry={actions.onRetryMutation} onAbandon={actions.onAbandonMutation} />
          {vm.attention?.show && (
            <div className="schedule-attention" role="status">
              <span className="schedule-attention-msg">
                <span className="ban-ic is-wt" aria-hidden="true">
                  <ExclamationMark />
                </span>
                <span>{attnMsgStr}</span>
              </span>
              {(showEnableCli || showRecover) && (
                <div className="schedule-attention-acts">
                  {showRecover && (
                    <button type="button" className="btn pri sm schedule-recover-btn" disabled={!vm.attention.primaryActionEnabled} onClick={() => actions.onOperate(ScheduleOperationKind.RECOVER)}>
                      {attnActStr}
                    </button>
                  )}
                  {showEnableCli && (
                    <button type="button" className={showRecover ? LINK_CLS : "btn pri sm schedule-recover-btn"} onClick={() => actions.onOpenMachineSettings!(vm.attention?.disabledAgent || undefined)}>
                      {t("schedule.enable_cli")}
                    </button>
                  )}
                </div>
              )}
            </div>
          )}
          {vm.activeRun?.hasActive && (
            <div className="schedule-result schedule-running">
              <div className="schedule-result-head">
                {vm.activeRun.waiting ? <i className="tab-dot wait" aria-hidden="true" /> : <LoaderCircle className={SPIN_CLS} />}
                <span>{activeStatusStr}</span>
                {vm.activeRun.canOpenSession && vm.activeRun.sessionId && (
                  <button onClick={() => actions.onOpenSession(vm.activeRun!.sessionId, vm.activeRun!.runId, vm.activeRun!.firstSeq)}>{t("schedule.conversation")}<ChevronRight /></button>
                )}
              </div>
            </div>
          )}
          {vm.resultCard?.hasResult && (
            <>
              <div className="label">
                <span>{str(vm.latestResultTitle)}</span>
                {vm.resultCard.hasNewerResult && <button type="button" className="sec-act" onClick={actions.onShowLatestResult}>{t("home.new_results")}</button>}
              </div>
              <ScheduleResultCard card={vm.resultCard} onOpenSession={actions.onOpenSession} />
            </>
          )}

          {(vm.earlierGroups.length > 0 || vm.emptyHistory) && (
            <section className="schedule-history">
              <div className="label"><span>{str(vm.earlierTitle)}</span><span>{earlierCountStr}</span></div>
              <div className="schedule-runs">
                {vm.emptyHistory && <p className="schedule-none">{str(vm.emptyHistoryText)}</p>}
                {vm.earlierGroups.map((g) => {
                  if (g.foldedQuiet && !g.expanded) {
                    const foldedTitleStr = str(g.foldedTitle);
                    const foldedSumStr = str(g.foldedSummary);
                    return (
                      <button key={g.groupKey} className="schedule-run" onClick={() => actions.onToggleQuietGroup(g.groupKey)}>
                        <span className="schedule-run-text"><span className={QUIET_CLS}>{foldedTitleStr}</span><small>{foldedSumStr}</small></span>
                        <Exp up={g.expanded} />
                      </button>
                    );
                  }
                  return g.runs.map((r) => {
                    const runTimeStr = str(r.timeText);
                    const runSumStr = str(r.summaryText);
                    const isFailed = r.status === ScheduleRunStatus.FAILED || r.status === ScheduleRunStatus.CANCELLED || r.status === ScheduleRunStatus.INTERRUPTED;
                    const runCls = isFailed ? "schedule-run failed" : "schedule-run";
                    return (
                      <button key={r.runId} className={runCls} disabled={!r.canOpenSession} onClick={() => r.canOpenSession && actions.onOpenRun(r.runId)}>
                        <span className="schedule-run-head">
                          {r.unreadOnEntry ? unreadDot(t("schedule.unread_on_entry")) : isFailed ? runStatusIcon(r.status, r.manual) : null}
                          <time>{runTimeStr}</time>
                        </span>
                        <small className={r.notified ? "" : QUIET_CLS}>{runSumStr}</small>
                      </button>
                    );
                  });
                })}
                {vm.hasMoreEarlierRuns && !vm.showAllRuns && <button className="schedule-more" onClick={actions.onShowAllRuns}>{viewAllStr}</button>}
              </div>
            </section>
          )}

          <div className="label">
            <span>{t("schedule.what_should_the_agent_do")}</span>
            <button type="button" className="link sec-act" disabled={!canEditDef} onClick={() => { actions.onOpenEdit(ScheduleFormMode.EDIT_MESSAGE); }}>{t("tools.android_edit")}</button>
          </div>
          <div className="grp schedule-prompt-card">
            <ScheduleText text={vm.message} key={vm.message} />
          </div>

          <div className="label"><span>{t("common.settings")}</span></div>
          <section className="grp schedule-spec">
            <Field name={t("schedule.when")} value={timingValStr} disabled={!canEditDef} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_TIMING)} />
            <Field name={t("schedule.notify_on_completion")} value={<Switch on={vm.notifyOnFinish} disabled={!canToggleNotify} onChange={actions.onSetNotify} label={t("schedule.notify_on_completion")} />} />
            {vm.hasLimits && <Field name={t("session.end")} value={limitsValStr} disabled={!canEditDef} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_TIMING)} />}
            <Field name={targetLblStr} value={targetValStr}
              disabled={vm.targetType === ScheduleTargetType.NEW_SESSION ? !canEditDef : !vm.canOpenTargetSession}
              onClick={() => (vm.targetType === ScheduleTargetType.NEW_SESSION ? actions.onOpenEdit(ScheduleFormMode.EDIT_TARGET) : vm.canOpenTargetSession && actions.onOpenSession(vm.targetSessionId))} />
            <Field name={t("new_session.permissions")} value={<span className={vm.permissionsIsDanger ? "red" : ""}>{permValStr}</span>}
              disabled={!vm.canEditPermissions} onClick={vm.canEditPermissions ? () => actions.onOpenEdit(ScheduleFormMode.EDIT_MODE) : undefined} />
            <Field name={t("schedule.task_name")} value={<span className="task-title">{vm.taskName}</span>} disabled={!canRename} onClick={() => actions.onOpenEdit(ScheduleFormMode.EDIT_RENAME)} />
          </section>

          {creationFootStr && (
            <p className={FOOT_CLS}>
              {0 <= sepIdx ? (
                <>
                  {creationFootStr.slice(0, sepIdx + 3)}
                  <span className="nowrap">{creationFootStr.slice(sepIdx + 3)}</span>
                </>
              ) : creationFootStr}
            </p>
          )}
          {takeover?.hasTakeover && (
            <p className={FOOT_CLS}>{takeover.sessionId ? <button className={LINK_CLS} onClick={() => actions.onOpenSession(takeover.sessionId)}>{takeoverStr}</button> : takeoverStr}</p>
          )}
        </div>
      </div>
      {menuOpen && (
        <ScheduleMenu title={vm.title} subtitle={menuSubStr} actions={vm.actions} mutation={vm.mutation} anchor={moreRef} onClose={() => setMenuOpen(false)}
          onOperate={actions.onOperate} onMarkRead={actions.onMarkRead} onMarkUnread={actions.onMarkUnread}
          onRetryMutation={actions.onRetryMutation} onAbandonMutation={actions.onAbandonMutation} />
      )}
    </div>
  );
}

export function ScheduleDetail({ remote, machineId, id, go, onBack }: { remote: Remote; machineId: string; id: string; go: Go; onBack: () => void }) {
  const host = useCoreHost(remote, go);
  const [earlierLimit, setEarlierLimit] = useState(5);
  const baseVm = useScheduleDetailView(host, machineId, id, earlierLimit);
  const vm = !baseVm.showAllRuns && baseVm.hasMoreEarlierRuns && baseVm.totalEarlierRuns === earlierLimit + 1
    ? host.viewScheduleDetail(machineId, id, baseVm.totalEarlierRuns)
    : baseVm;
  const [editMode, setEditMode] = useState<ScheduleFormMode | 0>(0);
  const [editFormKey, setEditFormKey] = useState("");
  const editForm = useScheduleFormView(host, editFormKey);

  useEffect(() => {
    setEarlierLimit(5);
    host.scheduleDetailOpen(machineId, id);
    return () => host.scheduleDetailClose(machineId, id);
  }, [host, machineId, id]);
  useEffect(() => host.onScheduleFormOpenTiming("", (formKey) => {
    if (formKey.startsWith(`edit:${machineId}/${id}`)) { setEditFormKey(formKey); setEditMode(ScheduleFormMode.EDIT_TIMING); }
  }), [host, machineId, id]);
  useEffect(() => (editFormKey ? host.onScheduleFormClose(editFormKey, () => { setEditMode(0); setEditFormKey(""); }) : undefined), [host, editFormKey]);

  const closeEdit = () => { if (editFormKey) host.scheduleFormClose(editFormKey, true); setEditMode(0); setEditFormKey(""); };
  const detailActions: ScheduleDetailActions = {
    onBack,
    onOperate: (op) => host.scheduleOperate(machineId, id, op),
    onMarkRead: () => host.scheduleMarkRead([{ machineId, taskId: id }]),
    onMarkUnread: () => host.scheduleMarkUnread(machineId, id, true),
    onOpenSession: (sid, runId = "") => { if (sid) { if (runId && (vm.resultCard?.runId === runId || vm.activeRun?.runId === runId)) host.scheduleDetailOpenRun(machineId, id, runId); else go(routeForSession(sid)); } },
    onShowLatestResult: () => host.scheduleDetailShowLatestResult(machineId, id),
    onToggleQuietGroup: (gk) => host.scheduleDetailToggleQuietGroup(machineId, id, gk),
    onShowAllRuns: () => { host.scheduleDetailShowAllRuns(machineId, id, true); setEarlierLimit(Math.max(100, vm.totalEarlierRuns)); },
    onOpenRun: (runId) => host.scheduleDetailOpenRun(machineId, id, runId),
    onSetNotify: (on) => host.scheduleSetNotify(machineId, id, on),
    onRetryMachine: () => host.scheduleRefresh(machineId),
    onOpenEdit: (mode) => { setEditFormKey(host.scheduleFormOpen(mode, { machineId, taskId: id })); setEditMode(mode); },
    onRetryMutation: () => host.scheduleRetryMutation(machineId, id, ""),
    onAbandonMutation: () => host.scheduleAbandonMutation(machineId, id, ""),
    onOpenMachineSettings: (agent) => go(agent ? routeForMachineCli(machineId, agent) : routeForMachineSettings(machineId)),
  };
  return (
    <>
      <ScheduleDetailView vm={vm} actions={detailActions} />
      {editMode === ScheduleFormMode.EDIT_RENAME && editForm.open && <TaskNameDialog vm={editForm} onSetTitle={(v) => host.scheduleFormSetTitle(editForm.formKey, v)} onSave={() => host.scheduleFormSubmit(editForm.formKey, false)} onClose={closeEdit} />}
      {editMode === ScheduleFormMode.EDIT_MESSAGE && editForm.open && (
        <ScheduleMessageEditor
          vm={editForm}
          onSetMessage={(v) => host.scheduleFormSetMessage(editForm.formKey, v)}
          onSave={() => host.scheduleFormSubmit(editForm.formKey, false)}
          onRetryMutation={() => host.scheduleRetryMutation(editForm.machineId, editForm.taskId, editForm.formKey)}
          onAbandonMutation={() => host.scheduleAbandonMutation(editForm.machineId, editForm.taskId, editForm.formKey)}
          onClose={closeEdit}
        />
      )}
      {editMode === ScheduleFormMode.EDIT_TIMING && editForm.open && <TimingSheetForm host={host} form={editForm} onClose={closeEdit} />}
      {(editMode === ScheduleFormMode.EDIT_TARGET || editMode === ScheduleFormMode.EDIT_MODE) && editForm.open && (
        <ScheduleConfigSheet host={host} vm={editForm} focus={editMode === ScheduleFormMode.EDIT_MODE ? "mode" : "target"} saves onClose={closeEdit} />
      )}
    </>
  );
}
