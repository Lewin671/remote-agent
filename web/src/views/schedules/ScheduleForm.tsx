import { useEffect, useState } from "react";
import { useCoreHost, useScheduleFormView, type CoreHost, type Go } from "../../core/host";
import { Agent, ApprovalMode } from "../../gen/remoteagent/v1/event_pb";
import { NewSessionModelPanelState, OrchestratorPanelMode } from "../../gen/remoteagent/core/v1/new_session_view_pb";
import {
  ScheduleFormMode,
  ScheduleFormNoticeSeverity,
  type ScheduleFormViewModel,
} from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { t } from "../../i18n";
import { ChevronDown, X } from "../../icons";
import type { Remote } from "../../remote";
import { FullAccessAlert } from "../../sheets";
import { Banner, DiscardAlert, LoadingRow, Segmented, Sheet, Switch } from "../../ui";
import { ProjectPicker } from "../NewSession";
import { OrchestratorControls, OrchestratorRoleEditor, type ModelSelectionPatch, type OrchestratorRole } from "../NewTaskModels";
import { ScheduleMutationBanner, ScheduleTextarea } from "../ScheduleText";
import { ChoiceRow, Field, noticeKind, str } from "./shared";
import { TimingSheetForm } from "./TimingSheet";

const SCHEDULE_FORM_PICKER_KEY = "schedule-form";
const CLI_NAME = "CLI";
const ORCHESTRATOR_NAME = "Orchestrator";
const FULL_EVEN_CLS = "full even";
const LABEL_CLS = "label";
const WHAT_GROUP_CLS = "grp schedule-what";
const SCHEDULE_BODY_CLS = "schedule-body";
const BODY_SCHEDULE_CLS = "body schedule-body";

export function ScheduleProjectSheet({ host, vm, onBack, onClose }: { host: CoreHost; vm: ScheduleFormViewModel; onBack?: () => void; onClose: () => void }) {
  return (
    <ProjectPicker host={host} pickerKey={SCHEDULE_FORM_PICKER_KEY} machineId={vm.lockMachine ? vm.machineId : ""} onBack={onBack} onClose={onClose}
      onPick={(key) => { host.scheduleFormSelectProject(vm.formKey, key, ""); onClose(); }}
      onFolder={(machineId, path) => {
        const mid = machineId || vm.machineId;
        if (mid && host.remote) host.remote.draftMachines.set(path, mid);
        host.projectAdd(path, SCHEDULE_FORM_PICKER_KEY);
        host.scheduleFormSelectProject(vm.formKey, path, mid);
        onClose();
      }} />
  );
}

/** The project a task runs in, and the CLI that runs it. */
function WhereRows({ vm, onOpenProject, onSelectAgent }: { vm: ScheduleFormViewModel; onOpenProject: () => void; onSelectAgent?: (agent: Agent) => void }) {
  return (
    <>
      <Field name={t("schedule.project")} value={str(vm.projectName)} disabled={!vm.editable} onClick={onOpenProject} />
      {vm.hasProject && (
        <Field name={CLI_NAME} value={vm.availableAgents.length > 1 && onSelectAgent
          ? <Segmented label={CLI_NAME} value={String(vm.agent)} onChange={(v) => onSelectAgent(Number(v) as Agent)} options={vm.availableAgents.map((a) => ({ value: String(a.agent), label: a.displayName, disabled: !vm.editable }))} />
          : vm.agentName} />
      )}
    </>
  );
}

/** Which of a task's settings a sheet is about: the permissions, the model, where it runs, or a computer and all that depends on it. */
export type ScheduleConfigFocus = "mode" | "model" | "target" | "all";

/** Where the form is what gets saved the sheet only closes; where a task that exists is changed (`saves`) it asks for 保存. */
export function ScheduleConfigSheet({ host, vm, focus, saves = false, onClose }: { host: CoreHost; vm: ScheduleFormViewModel; focus: ScheduleConfigFocus; saves?: boolean; onClose: () => void }) {
  const [picking, setPicking] = useState(false), [confirmFull, setConfirmFull] = useState(false), [all, setAll] = useState(false);
  const [role, setRole] = useState<OrchestratorRole | undefined>();
  const busy = !!vm.mutation?.busy, enabled = vm.editable && !busy && !vm.mutation?.frozen;
  const panel = vm.modelPanel, panelEnabled = enabled && !!panel?.panelEnabled, orch = panel?.orchestrator;
  const select = (patch: ModelSelectionPatch & { mode?: ApprovalMode }) => host.scheduleFormSelectModel(vm.formKey, patch);
  const submit = (fullAccess: boolean) => host.scheduleFormSubmit(vm.formKey, fullAccess);
  const close = () => { if (!busy) onClose(); };
  if (picking) return <ScheduleProjectSheet host={host} vm={vm} onBack={() => setPicking(false)} onClose={() => setPicking(false)} />;
  if (role && orch?.mode === OrchestratorPanelMode.DUAL_ROLE) {
    return (
      <Sheet onClose={close} dirty={saves && vm.hasUnsavedChanges} title={ORCHESTRATOR_NAME} back={() => setRole(undefined)}>
        <OrchestratorRoleEditor inSheet orch={orch} role={role} onRoleChange={setRole} enabled={panelEnabled} onSelect={select} />
      </Sheet>
    );
  }
  const models = panel?.models ?? [], shown = all ? models : models.filter((x) => !x.hiddenWhenFolded);
  const state = panel?.panelState, modelsErr = str(panel?.modelsError);
  const note = str(orch ? orch.fixedNote : panel?.effortNote);
  const retry = modelsErr && <Banner kind="err" action={t("common.retry")} onAction={() => host.scheduleFormRetryModels(vm.formKey)}>{modelsErr}</Banner>;
  const efforts = orch ? [] : panel?.effortChoices ?? [];
  const sheetHeading = focus === "mode"
    ? t("new_session.permissions")
    : focus === "target"
      ? t("schedule.run_in")
      : focus === "all"
        ? t("schedule.computer_and_model")
        : t("models.title");
  const sheetAction = saves
    ? { label: str(vm.submitLabel), disabled: !vm.canSubmit, onClick: () => (vm.requiresFullAccessConfirm ? setConfirmFull(true) : submit(false)) }
    : { label: t("common.done"), onClick: onClose };
  const showModels = focus !== "mode";
  const showModelBody = showModels && Boolean(panel) && state !== NewSessionModelPanelState.ERROR && state !== NewSessionModelPanelState.LOADING;
  return (
    <Sheet onClose={close} dirty={saves && vm.hasUnsavedChanges} title={sheetHeading} action={sheetAction}>
      {saves && (
        <ScheduleMutationBanner mutation={vm.mutation} onRetry={() => host.scheduleRetryMutation(vm.machineId, vm.taskId, vm.formKey)} onAbandon={() => host.scheduleAbandonMutation(vm.machineId, vm.taskId, vm.formKey)} />
      )}
      {focus === "target" && <div className="grp"><WhereRows vm={vm} onOpenProject={() => setPicking(true)} onSelectAgent={(a) => host.scheduleFormSelectAgent(vm.formKey, a)} /></div>}
      {focus === "all" && !vm.lockMachine && vm.machineSelectable && vm.machineChoices.length > 1 && (
        <>
          <div className="fl">{t("common.machine")}</div>
          <div className="list">
            {vm.machineChoices.map((x) => (
              <ChoiceRow key={x.machineId} label={x.name} sub={str(x.note)} selected={x.selected} disabled={!enabled || !x.supported} onClick={() => host.scheduleFormSelectMachine(vm.formKey, x.machineId)} />
            ))}
          </div>
        </>
      )}
      {!showModels && (
        <div className="list">
          {vm.modeChoices.map((x) => (
            <ChoiceRow key={x.mode} label={str(x.label)} sub={x.enabled ? "" : str(x.disabledReason)} selected={x.selected} disabled={!enabled || !x.enabled} danger={x.isDanger} onClick={() => select({ mode: x.mode })} />
          ))}
        </div>
      )}
      {showModels && state === NewSessionModelPanelState.ERROR && retry}
      {showModels && state === NewSessionModelPanelState.LOADING && <LoadingRow text={str(panel?.loadingText)} />}
      {showModelBody && panel && (
        <>
          {orch && <OrchestratorControls orch={orch} enabled={panelEnabled} onOpenRole={setRole} onSelectModel={select} />}
          {efforts.length > 0 && (
            <>
              <div className="fl">{str(panel.effortTitle)}</div>
              <Segmented className={FULL_EVEN_CLS} label={t("models.effort")} value={panel.selectedEffort} onChange={(effort) => select({ effort })} options={efforts.map((v) => ({ value: v, label: v, disabled: !panelEnabled }))} />
            </>
          )}
          {/* The sheet's own title is 模型: the list says it again only to stand apart from what is over it. */}
          {(focus !== "model" || orch || efforts.length > 0) && <div className="fl">{t("models.title")}</div>}
          <div className="list">
            <ChoiceRow label={str(panel.defaultModelLabel)} selected={panel.defaultModelChecked} disabled={!panelEnabled} onClick={() => select({ model: "" })} />
            {shown.map((x) => <ChoiceRow key={x.slug} label={x.displayName || x.slug} hint={x.trailingHint} selected={x.checked} disabled={!panelEnabled} onClick={() => select({ model: x.slug })} />)}
            {shown.length < models.length && <button className="mi link-row" onClick={() => setAll(true)}><div className="mt">{t("models.all")}</div><ChevronDown className="chev" /></button>}
          </div>
          {note && <p className="hint">{note}</p>}
          {retry}
        </>
      )}
      {confirmFull && (
        <FullAccessAlert
          title={str(vm.fullAccessConfirmTitle)}
          text={str(vm.fullAccessConfirmBody)}
          ok={str(vm.fullAccessConfirmAction)}
          onCancel={() => setConfirmFull(false)}
          onOk={() => { setConfirmFull(false); submit(true); }}
        />
      )}
    </Sheet>
  );
}

export interface ScheduleFormActions {
  onSetMessage(value: string): void;
  onSetTitle(value: string): void;
  onSetNotify(value: boolean): void;
  onOpenTiming(): void;
  onOpenProjectPicker?(): void;
  onSelectAgent?(agent: Agent): void;
  onOpenConfig?(focus: ScheduleConfigFocus): void;
  onSubmit(allowFullAccess?: boolean): void;
  onRetryMutation(): void;
  onAbandonMutation(): void;
}

/** What a new task does, when, and where: a page of its own, or a sheet over the conversation its messages go to. */
export function ScheduleFormView({ vm, sessionScoped = false, actions, onClose = () => {} }: {
  vm: ScheduleFormViewModel; sessionScoped?: boolean; actions: ScheduleFormActions; onClose?: () => void;
}) {
  const [confirmFull, setConfirmFull] = useState(false), [discard, setDiscard] = useState(false);
  const titleHint = str(vm.titlePlaceholder);
  const submit = () => {
    if (vm.requiresFullAccessConfirm) { setConfirmFull(true); }
    else { actions.onSubmit(false); }
  };
  const timingSumStr = str(vm.timingSummary);
  const msgErrStr = str(vm.messageError);
  const manyMachines = vm.machineChoices.length > 1;
  const model = [str(vm.modelLabel), vm.orchestratorSummary || vm.effortLabel].filter(Boolean).join(" · ");
  const openConfig = actions.onOpenConfig;
  const said = vm.notices.filter((n) => n.severity === ScheduleFormNoticeSeverity.INFO);
  // A page names its groups; the sheet in a conversation has few enough rows to go without.
  const group = (heading: string) => !sessionScoped && <div className={LABEL_CLS}><span>{heading}</span></div>;
  const permFocus: ScheduleConfigFocus = "mode";
  const modelFocus: ScheduleConfigFocus = manyMachines ? "all" : "model";
  const body = (
    <>
      <ScheduleMutationBanner mutation={vm.mutation} onRetry={actions.onRetryMutation} onAbandon={actions.onAbandonMutation} />
      {vm.notices.filter((n) => !said.includes(n)).map((n, i) => <Banner key={i} kind={noticeKind(n.severity)}>{str(n.text)}</Banner>)}
      {group(t("schedule.what_should_the_agent_do"))}
      <div className={WHAT_GROUP_CLS}>
        <ScheduleTextarea aria-label={t("schedule.what_should_the_agent_do")} placeholder={t("schedule.prompt_example")}
          value={vm.message} onChange={(e) => actions.onSetMessage(e.target.value)} />
        <label className="row schedule-name" data-name-hint={titleHint}>
          <span>{t("schedule.task_name")}</span>
          <input placeholder={titleHint} value={vm.title} onChange={(e) => actions.onSetTitle(e.target.value)} />
        </label>
      </div>
      {vm.messageTooLong && <p className="gf red">{msgErrStr || t("schedule.too_long_maximum_32_kb")}</p>}
      {group(t("schedule.time_and_notification"))}
      <div className="grp">
        <Field name={t("schedule.when")} value={timingSumStr} disabled={!vm.editable} onClick={actions.onOpenTiming} />
        <Field name={t("schedule.notify_on_completion")} value={<Switch on={vm.notifyOnFinish} disabled={!vm.editable} onChange={actions.onSetNotify} label={t("schedule.notify_on_completion")} />} />
      </div>
      {!sessionScoped && actions.onOpenProjectPicker && openConfig && (
        <>
          {group(t("schedule.how_it_runs"))}
          <div className="grp">
            <WhereRows vm={vm} onOpenProject={actions.onOpenProjectPicker} onSelectAgent={actions.onSelectAgent} />
            {vm.hasProject && (
              <>
                <Field name={t("new_session.permissions")} value={<span className={vm.approvalModeIsDanger ? "red" : ""}>{str(vm.approvalModeLabel)}</span>}
                  disabled={!vm.editable} onClick={() => openConfig(permFocus)} />
                <Field name={manyMachines ? t("schedule.computer_and_model") : t("models.title")} disabled={!vm.editable} onClick={() => openConfig(modelFocus)}
                  value={manyMachines ? <span className="one-line-or-two"><span>{vm.machineName}</span><span>{model}</span></span> : model} />
              </>
            )}
          </div>
        </>
      )}
      {said.length > 0 && <div className="gf">{said.map((n, i) => <p key={i}>{str(n.text)}</p>)}</div>}
      {confirmFull && (
        <FullAccessAlert
          title={str(vm.fullAccessConfirmTitle)}
          text={str(vm.fullAccessConfirmBody)}
          ok={str(vm.fullAccessConfirmAction)}
          onCancel={() => setConfirmFull(false)}
          onOk={() => { setConfirmFull(false); actions.onSubmit(true); }}
        />
      )}
    </>
  );
  if (sessionScoped) {
    return (
      <Sheet onClose={onClose} dirty={vm.hasUnsavedChanges} title={t("schedule.schedule_messages_to_this_conversation")}
        action={{ label: str(vm.submitLabel), disabled: !vm.canSubmit, onClick: submit }}>
        <div className={SCHEDULE_BODY_CLS}>{body}</div>
      </Sheet>
    );
  }
  return (
    <div className="page rise schedules-page schedule-create">
      <header className="nt-hd">
        <button className="fbtn" aria-label={t("common.close")} onClick={() => (vm.hasUnsavedChanges ? setDiscard(true) : onClose())}><X /></button>
        <b>{t("home.new_schedule")}</b>
        <button className="btn pri sm" disabled={!vm.canSubmit} onClick={submit}>{str(vm.submitLabel)}</button>
      </header>
      <div className={BODY_SCHEDULE_CLS}>{body}</div>
      {discard && <DiscardAlert onCancel={() => setDiscard(false)} onOk={onClose} />}
    </div>
  );
}

export function ScheduleCreate({ remote, go, onBack, sessionId }: { remote: Remote; go: Go; onBack: () => void; sessionId?: string }) {
  const host = useCoreHost(remote, go);
  const [formKey, setFormKey] = useState("");
  const vm = useScheduleFormView(host, formKey);
  const [timingOpen, setTimingOpen] = useState(false), [choosingProject, setChoosingProject] = useState(false);
  const [config, setConfig] = useState<ScheduleConfigFocus | undefined>();

  useEffect(() => {
    setFormKey(host.scheduleFormOpen(sessionId ? ScheduleFormMode.CREATE_FOR_SESSION : ScheduleFormMode.CREATE_NEW, { sessionId }));
  }, [host, sessionId]);
  useEffect(() => {
    if (!formKey) return;
    const offClose = host.onScheduleFormClose(formKey, onBack), offTiming = host.onScheduleFormOpenTiming(formKey, () => setTimingOpen(true));
    return () => { offClose(); offTiming(); };
  }, [host, formKey, onBack]);

  const actions: ScheduleFormActions = {
    onSetMessage: (v) => host.scheduleFormSetMessage(vm.formKey, v),
    onSetTitle: (v) => host.scheduleFormSetTitle(vm.formKey, v),
    onSetNotify: (v) => host.scheduleFormSetNotify(vm.formKey, v),
    onOpenTiming: () => setTimingOpen(true),
    onOpenProjectPicker: () => setChoosingProject(true),
    onSelectAgent: (a) => host.scheduleFormSelectAgent(vm.formKey, a),
    onOpenConfig: setConfig,
    onSubmit: (allowFull = false) => host.scheduleFormSubmit(vm.formKey, allowFull),
    onRetryMutation: () => host.scheduleRetryMutation(vm.machineId, "", vm.formKey),
    onAbandonMutation: () => host.scheduleAbandonMutation(vm.machineId, "", vm.formKey),
  };
  const handleDiscardClose = () => {
    if (formKey) host.scheduleFormClose(formKey, true);
    onBack();
  };
  return (
    <>
      <ScheduleFormView vm={vm} sessionScoped={!!sessionId} actions={actions} onClose={handleDiscardClose} />
      {timingOpen && <TimingSheetForm host={host} form={vm} onApplied={() => setTimingOpen(false)} onClose={() => { host.scheduleFormUpdateTiming({ formKey: vm.formKey, resetDraft: true }); setTimingOpen(false); }} />}
      {choosingProject && <ScheduleProjectSheet host={host} vm={vm} onClose={() => setChoosingProject(false)} />}
      {config && <ScheduleConfigSheet host={host} vm={vm} focus={config} onClose={() => setConfig(undefined)} />}
    </>
  );
}
