import { t } from "../i18n";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { renderText } from "../core/text";
import {
  NewSessionModelPanelState,
  OrchestratorPanelMode,
  type NewSessionModelPanelView,
  type OrchestratorPanelView,
} from "../gen/remoteagent/core/v1/new_session_view_pb";
import { Check, ChevronLeft, ChevronRight } from "../icons";
import { Banner, Segmented } from "../ui";

export type OrchestratorRole = "planner" | "executor";

export type ModelSelectionPatch = {
  model?: string;
  effort?: string;
  standardContext?: boolean;
  orchestratorPlannerModel?: string;
  orchestratorPlannerEffort?: string;
  orchestratorExecutorModel?: string;
  orchestratorExecutorEffort?: string;
};

export function shouldPinModelControls(bodyHeight: number, controlsHeight: number, rowHeight: number) {
  return rowHeight > 0 && bodyHeight - controlsHeight >= rowHeight * 2 + 8;
}

/** One scroll owner in both modes. Sticky controls avoid reparenting content on resize. */
function ModelPanelBody({ children }: { children: ReactNode }) {
  const root = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const body = root.current!;
    const controls = body.querySelector<HTMLElement>(".model-controls");
    const row = body.querySelector<HTMLElement>(".mi");
    const measure = () => {
      body.dataset.pinned = String(!!controls && shouldPinModelControls(body.clientHeight, controls.offsetHeight, row?.getBoundingClientRect().height ?? 0));
    };
    measure();
    const observer = new ResizeObserver(measure);
    [body, controls, row].forEach((el) => el && observer.observe(el));
    return () => observer.disconnect();
  });
  return <div className="model-panel-body" ref={root}>{children}</div>;
}

export function OrchestratorControls({
  orch,
  enabled,
  onOpenRole,
  onSelectModel,
}: {
  orch: OrchestratorPanelView;
  enabled: boolean;
  onOpenRole: (role: OrchestratorRole) => void;
  onSelectModel: (patch: ModelSelectionPatch) => void;
}) {
  if (orch.mode === OrchestratorPanelMode.DUAL_ROLE) {
    const sameNote = renderText(orch.sameModelNote);
    return (
      <>
        <div className="orch-pair">
          <button type="button" className="orch-row" disabled={!enabled} onClick={() => onOpenRole("planner")}>
            <span className="orch-k">{t("models.orchestrator_planner")}</span>
            <span className="orch-v">
              {orch.plannerDisplayName}
              {orch.plannerEffort && <span className="orch-eff"> · {orch.plannerEffort}</span>}
            </span>
            <ChevronRight className="orch-chev" />
          </button>
          <button type="button" className="orch-row" disabled={!enabled} onClick={() => onOpenRole("executor")}>
            <span className="orch-k">{t("models.orchestrator_executor")}</span>
            <span className="orch-v">
              {orch.executorDisplayName}
              {orch.executorEffort && <span className="orch-eff"> · {orch.executorEffort}</span>}
            </span>
            <ChevronRight className="orch-chev" />
          </button>
        </div>
        {sameNote && <div className="hint orch-note">{sameNote}</div>}
      </>
    );
  }
  if (orch.mode === OrchestratorPanelMode.LEGACY_PRESETS && orch.presets.length > 0) {
    return (
      <>
        <div className="fl">{t("models.orchestrator_planner_model")}</div>
        <Segmented
          className="full"
          label={t("models.orchestrator_planner_model")}
          value={orch.selectedPresetSlug}
          onChange={(model) => onSelectModel({ model })}
          options={orch.presets.map((p) => ({ value: p.slug, label: p.shortName, disabled: !enabled }))}
        />
      </>
    );
  }
  if (orch.mode === OrchestratorPanelMode.FIXED) {
    const fixedNote = renderText(orch.fixedNote);
    return fixedNote ? <div className="hint orch-note">{fixedNote}</div> : null;
  }
  return null;
}

export function OrchestratorRoleEditor({
  orch,
  role,
  onRoleChange,
  enabled,
  onSelect,
}: {
  orch: OrchestratorPanelView;
  role: OrchestratorRole;
  onRoleChange: (role: OrchestratorRole) => void;
  enabled: boolean;
  onSelect: (patch: ModelSelectionPatch) => void;
}) {
  const isPlanner = role === "planner";
  const models = isPlanner ? orch.plannerModels : orch.executorModels;
  const efforts = isPlanner ? orch.plannerEffortChoices : orch.executorEffortChoices;
  const selectedEffort = isPlanner ? orch.plannerEffort : orch.executorEffort;
  const sameNote = renderText(orch.sameModelNote);
  return (
    <div className="orch-sub">
      <div className="orch-tabs" role="tablist" aria-label={t("models.orchestrator_roles_label")}>
        <button
          type="button"
          role="tab"
          aria-selected={isPlanner}
          className={"orch-tab" + (isPlanner ? " on" : "")}
          onClick={() => onRoleChange("planner")}
        >
          <span className="orch-tab-k">{t("models.orchestrator_planner")}</span>
          <span className="orch-tab-v">
            {orch.plannerShortName}
            {orch.plannerEffort ? ` · ${orch.plannerEffort}` : ""}
          </span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={!isPlanner}
          className={"orch-tab" + (!isPlanner ? " on" : "")}
          onClick={() => onRoleChange("executor")}
        >
          <span className="orch-tab-k">{t("models.orchestrator_executor")}</span>
          <span className="orch-tab-v">
            {orch.executorShortName}
            {orch.executorEffort ? ` · ${orch.executorEffort}` : ""}
          </span>
        </button>
      </div>
      <div className="orch-desc">
        {isPlanner ? t("models.orchestrator_planner_desc") : t("models.orchestrator_executor_desc")}
      </div>
      <div
        className="list"
        role="group"
        aria-label={isPlanner ? t("models.orchestrator_planner_model") : t("models.orchestrator_executor_model")}
      >
        {models.map((m) => (
          <button
            key={m.slug}
            type="button"
            className="mi"
            disabled={!enabled}
            aria-pressed={m.checked}
            onClick={() =>
              onSelect(isPlanner ? { orchestratorPlannerModel: m.slug } : { orchestratorExecutorModel: m.slug })
            }
          >
            <span className="mt">{m.displayName || m.slug}</span>
            {m.checked && <span className="ck"><Check /></span>}
          </button>
        ))}
      </div>
      {efforts.length > 0 && (
        <>
          <div className="orch-div" />
          <div className="orch-eff-block">
            <div className="fl">{t("models.effort")}</div>
            <Segmented
              className="full"
              label={t("models.effort")}
              value={selectedEffort}
              onChange={(effort) =>
                onSelect(isPlanner ? { orchestratorPlannerEffort: effort } : { orchestratorExecutorEffort: effort })
              }
              options={efforts.map((value) => ({ value, label: value, disabled: !enabled }))}
            />
          </div>
        </>
      )}
      {sameNote && <div className="hint orch-note">{sameNote}</div>}
    </div>
  );
}

/** Only new-task panels use this layout. Settings and schedules retain theirs. */
export function NewTaskModelPanel({ panel, onSelectModel, onRetryModels, onClose }: {
  panel: NewSessionModelPanelView;
  onSelectModel: (patch: ModelSelectionPatch) => void;
  onRetryModels: () => void;
  onClose: () => void;
}) {
  const [page, setPage] = useState<"main" | "all" | "orch">("main");
  const [orchRole, setOrchRole] = useState<OrchestratorRole>("planner");
  const orch = panel.orchestrator;
  const canShowOrchSub = orch?.mode === OrchestratorPanelMode.DUAL_ROLE;
  const activePage = page === "orch" && !canShowOrchSub ? "main" : page;
  const list = panel.models;
  const shown = activePage === "all" ? list : list.filter((m) => !m.hiddenWhenFolded);
  const enabled = panel.panelEnabled;
  const errMsg = renderText(panel.modelsError);
  const loadMsg = renderText(panel.loadingText);
  const effortTitle = renderText(panel.effortTitle);
  const effortNote = renderText(panel.effortNote);
  const contextNote = renderText(panel.contextNote);
  const defaultModel = renderText(panel.defaultModelLabel);
  const isLoading = panel.panelState === NewSessionModelPanelState.LOADING;
  const isReady = !isLoading && panel.panelState !== NewSessionModelPanelState.ERROR;
  const pick = (slug: string) => { onSelectModel({ model: slug }); setPage("main"); };
  const options = (values: readonly string[]) => values.map((value) => ({ value, label: value, disabled: !enabled }));
  return (
    <div className="new-task-model-panel" data-page={activePage}>
      <div className="sheet-head">
        {activePage === "all" ? (
          <button className="model-back" onClick={() => setPage("main")} aria-label={t("models.back")}><ChevronLeft />{t("models.all")}</button>
        ) : activePage === "orch" ? (
          <button className="model-back" onClick={() => setPage("main")} aria-label={t("models.back")}><ChevronLeft />Orchestrator</button>
        ) : (
          <b>{t("models.title")}</b>
        )}
        <button className="side-act" onClick={onClose}>{t("common.done")}</button>
      </div>
      {errMsg && <Banner kind="warn" action={t("common.retry")} onAction={onRetryModels}>{errMsg}</Banner>}
      {isLoading && <div className="model-loading hint">{loadMsg}</div>}
      {isReady && activePage === "orch" && orch && (
        <ModelPanelBody key="orch">
          <OrchestratorRoleEditor
            orch={orch}
            role={orchRole}
            onRoleChange={setOrchRole}
            enabled={enabled}
            onSelect={onSelectModel}
          />
        </ModelPanelBody>
      )}
      {isReady && activePage !== "orch" && (
        <ModelPanelBody key={activePage}>
          {activePage === "main" && (
            <div className="model-controls">
              {orch ? (
                <OrchestratorControls
                  orch={orch}
                  enabled={enabled}
                  onOpenRole={(role) => { setOrchRole(role); setPage("orch"); }}
                  onSelectModel={onSelectModel}
                />
              ) : (
                <>
                  {panel.effortChoices.length > 0 && (
                    <>
                      <div className="fl">{effortTitle}</div>
                      <Segmented className="full" label={t("models.effort")} value={panel.selectedEffort} onChange={(effort) => onSelectModel({ effort })} options={options(panel.effortChoices)} />
                    </>
                  )}
                  {effortNote && <div className="hint">{effortNote}</div>}
                </>
              )}
              {panel.supportsContextWindow && (panel.contextFixed ? (
                <div className="hint">{contextNote}</div>
              ) : (
                <>
                  <div className="fl">{t("models.context_window")}</div>
                  <Segmented
                    className="full"
                    label={t("models.context_window")}
                    value={panel.standardContext ? "standard" : "extended"}
                    onChange={(value) => onSelectModel({ standardContext: value === "standard" })}
                    options={[{ value: "extended", label: t("models.extended_window"), disabled: !enabled }, { value: "standard", label: t("models.standard_window"), disabled: !enabled }]}
                  />
                </>
              ))}
            </div>
          )}
          <div className="model-list-scroll">
            <div className="list" role="group" aria-label={t("models.title")}>
              <button className="mi" disabled={!enabled} aria-pressed={panel.defaultModelChecked} onClick={() => pick("")}>
                <span className="mt">{defaultModel}</span>
                {panel.defaultModelChecked && <span className="ck"><Check /></span>}
              </button>
              {shown.map((m) => (
                <button key={m.slug} className="mi" disabled={!enabled} aria-pressed={m.checked} onClick={() => pick(m.slug)}>
                  <span className="mt">{m.displayName || m.slug}</span>
                  {m.trailingHint ? (
                    <span className="mi-hint">{m.trailingHint}</span>
                  ) : m.checked ? (
                    <span className="ck"><Check /></span>
                  ) : null}
                </button>
              ))}
              {activePage === "main" && shown.length < list.length && (
                <button className="mi link-row" onClick={() => setPage("all")}><span className="mt">{t("models.all")}</span><ChevronRight /></button>
              )}
            </div>
          </div>
        </ModelPanelBody>
      )}
    </div>
  );
}

/** Measure real text before shortening the CLI badge so it avoids a resize loop. */
export function NewTaskTools({ children }: { children: ReactNode }) {
  const root = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const box = root.current!;
    const measure = () => {
      const cli = box.querySelector<HTMLElement>(".cli");
      const name = cli?.querySelector<HTMLElement>(".cli-name");
      const summary = box.querySelector<HTMLElement>(".project-summary");
      const model = summary?.querySelector<HTMLElement>(".mdl");
      if (!cli || !name || !summary || !model) return;
      const pair = summary.querySelector<HTMLElement>(".orch-pair-sum");
      const swarm = box.querySelector(".swarm-toggle") as HTMLElement | null;
      const swarmW = swarm ? swarm.getBoundingClientRect().width + 2 : 0;
      const overflow = (model.scrollWidth - model.clientWidth) + (pair ? pair.scrollWidth - pair.clientWidth : 0);
      const fullCLI = cli.getBoundingClientRect().width + (box.dataset.compact === "true" ? name.scrollWidth + 4 : 0);
      const fullModel = summary.getBoundingClientRect().width + overflow;
      box.dataset.compact = String(fullCLI + fullModel + swarmW + 2 > box.clientWidth + 0.5);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    box.querySelectorAll(".cli-name, .mdl, .effort, .orch-pair-sum").forEach((el) => observer.observe(el));
    document.fonts?.addEventListener("loadingdone", measure);
    return () => { observer.disconnect(); document.fonts?.removeEventListener("loadingdone", measure); };
  });
  return <div className="new-task-tools" ref={root}>{children}</div>;
}
