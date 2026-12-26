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
import { Banner, LoadingRow, Segmented, useScrollEdgeFade, WIDE_MEDIA_QUERY } from "../ui";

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
  const { fadeClass, onScroll } = useScrollEdgeFade(root);
  const opened = useRef(false);
  useLayoutEffect(() => {
    const body = root.current;
    if (!body) return;
    const observed = new Set<Element>();
    const measure = () => {
      const controls = body.querySelector<HTMLElement>(".model-controls");
      const row = body.querySelector<HTMLElement>(".mi");
      const pinned = !!controls && shouldPinModelControls(body.clientHeight, controls.offsetHeight, row?.getBoundingClientRect().height ?? 0);
      body.dataset.pinned = String(pinned);
      if (controls && !pinned) {
        // The keyboard leaves too little height to show two models under their controls: it goes, and the panel grows.
        const typing = document.activeElement;
        if (body.scrollHeight > body.clientHeight && typing instanceof HTMLTextAreaElement && !matchMedia(WIDE_MEDIA_QUERY).matches) typing.blur();
        return;
      }
      // Two or three rows show over the keyboard: it opens on the chosen one, clear of the fade.
      if (opened.current) return;
      opened.current = true;
      const chosen = body.querySelector('.model-list-scroll .mi[aria-pressed="true"]');
      if (chosen) body.scrollTop += chosen.getBoundingClientRect().bottom + 28 - body.getBoundingClientRect().bottom;
    };
    const observer = new ResizeObserver(measure);
    const syncObserved = () => {
      const next = new Set<Element>([body]);
      const controls = body.querySelector<HTMLElement>(".model-controls");
      const row = body.querySelector<HTMLElement>(".mi");
      if (controls) next.add(controls);
      if (row) next.add(row);
      for (const el of observed) {
        if (!next.has(el)) {
          observer.unobserve(el);
          observed.delete(el);
        }
      }
      for (const el of next) {
        if (!observed.has(el)) {
          observer.observe(el);
          observed.add(el);
        }
      }
    };
    syncObserved();
    measure();
    const mo = typeof MutationObserver !== "undefined"
      ? new MutationObserver(() => {
          syncObserved();
          measure();
        })
      : undefined;
    mo?.observe(body, { childList: true, subtree: true });
    return () => {
      mo?.disconnect();
      observer.disconnect();
    };
  }, []);
  return <div className={"model-panel-body" + fadeClass} ref={root} onScroll={onScroll}>{children}</div>;
}

/** What a role runs with: the model's whole name in a row, the short one where two roles share the width. */
export function orchestratorRoleValue(orch: OrchestratorPanelView, role: OrchestratorRole, short = false): string {
  const [name, effort] =
    role === "planner"
      ? [short ? orch.plannerShortName : orch.plannerDisplayName, orch.plannerEffort]
      : [short ? orch.executorShortName : orch.executorDisplayName, orch.executorEffort];
  return [name, effort].filter(Boolean).join(" · ");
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
    const roles: [OrchestratorRole, string][] = [["planner", t("models.orchestrator_planner")], ["executor", t("models.orchestrator_executor")]];
    return (
      <>
        <div className="list orch-pair">
          {roles.map(([role, name]) => (
            <button key={role} type="button" className="mi" disabled={!enabled} onClick={() => onOpenRole(role)}>
              <span className="mt">{name}</span><span className="mv">{orchestratorRoleValue(orch, role)}</span><ChevronRight className="chev" />
            </button>
          ))}
        </div>
        {sameNote && <div className="hint">{sameNote}</div>}
      </>
    );
  }
  if (orch.mode === OrchestratorPanelMode.LEGACY_PRESETS && orch.presets.length > 0) {
    return (
      <>
        <div className="fl">{t("models.orchestrator_planner_model")}</div>
        <Segmented
          className="full even"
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
    return fixedNote ? <div className="hint">{fixedNote}</div> : null;
  }
  return null;
}

/** One role of an Orchestrator at a time: how hard it thinks, then its model. In a sheet the models have a title of their own, as they do beside other settings. */
export function OrchestratorRoleEditor({
  orch,
  role,
  inSheet = false,
  onRoleChange,
  enabled,
  onSelect,
}: {
  orch: OrchestratorPanelView;
  inSheet?: boolean;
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
    <>
      <div className="orch-tabs" role="tablist" aria-label={t("models.orchestrator_roles_label")}>
        <button type="button" role="tab" aria-selected={isPlanner} className={"orch-tab" + (isPlanner ? " on" : "")} onClick={() => onRoleChange("planner")}>
          <b>{t("models.orchestrator_planner")}</b>
          <span>{orchestratorRoleValue(orch, "planner", true)}</span>
        </button>
        <button type="button" role="tab" aria-selected={!isPlanner} className={"orch-tab" + (isPlanner ? "" : " on")} onClick={() => onRoleChange("executor")}>
          <b>{t("models.orchestrator_executor")}</b>
          <span>{orchestratorRoleValue(orch, "executor", true)}</span>
        </button>
      </div>
      <div className="hint">{isPlanner ? t("models.orchestrator_planner_desc") : t("models.orchestrator_executor_desc")}</div>
      {efforts.length > 0 && (
        <>
          <div className="fl">{t("models.effort")}</div>
          <Segmented
            className="full even"
            label={t("models.effort")}
            value={selectedEffort}
            onChange={(effort) => onSelect(isPlanner ? { orchestratorPlannerEffort: effort } : { orchestratorExecutorEffort: effort })}
            options={efforts.map((value) => ({ value, label: value, disabled: !enabled }))}
          />
        </>
      )}
      {inSheet && <div className="fl">{t("models.title")}</div>}
      <div className="list" role="group" aria-label={isPlanner ? t("models.orchestrator_planner_model") : t("models.orchestrator_executor_model")}>
        {models.map((m) => (
          <button key={m.slug} type="button" className="mi" disabled={!enabled} aria-pressed={m.checked}
            onClick={() => onSelect(isPlanner ? { orchestratorPlannerModel: m.slug } : { orchestratorExecutorModel: m.slug })}>
            <span className="mt">{m.displayName || m.slug}</span>
            {m.checked && <span className="ck"><Check /></span>}
          </button>
        ))}
      </div>
      {sameNote && <div className="hint">{sameNote}</div>}
    </>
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
          <><button className="sheet-back" onClick={() => setPage("main")} aria-label={t("models.back")}><ChevronLeft /></button><b>{t("models.all")}</b></>
        ) : activePage === "orch" ? (
          <><button className="sheet-back" onClick={() => setPage("main")} aria-label={t("models.back")}><ChevronLeft /></button><b>Orchestrator</b></>
        ) : (
          <b>{t("models.title")}</b>
        )}
        <button className="side-act" onClick={onClose}>{t("common.done")}</button>
      </div>
      {errMsg && <Banner kind="err" action={t("common.retry")} onAction={onRetryModels}>{errMsg}</Banner>}
      {isLoading && <div className="model-loading"><LoadingRow text={loadMsg} /></div>}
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
                      <Segmented className="full even" label={t("models.effort")} value={panel.selectedEffort} onChange={(effort) => onSelectModel({ effort })} options={options(panel.effortChoices)} />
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
                    className="full even"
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
                <button className="mi link-row" onClick={() => setPage("all")}><span className="mt">{t("models.all")}</span><ChevronRight className="chev" /></button>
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
    const box = root.current;
    if (!box) return;
    const observed = new Set<Element>();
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
    const observer = new ResizeObserver(measure);
    const syncObserved = () => {
      const next = new Set<Element>([box]);
      box.querySelectorAll(".cli-name, .mdl, .effort, .orch-pair-sum").forEach((el) => next.add(el));
      for (const el of observed) {
        if (!next.has(el)) {
          observer.unobserve(el);
          observed.delete(el);
        }
      }
      for (const el of next) {
        if (!observed.has(el)) {
          observer.observe(el);
          observed.add(el);
        }
      }
    };
    syncObserved();
    measure();
    const mo = typeof MutationObserver !== "undefined"
      ? new MutationObserver(() => {
          syncObserved();
          measure();
        })
      : undefined;
    mo?.observe(box, { childList: true, subtree: true, characterData: true });
    document.fonts?.addEventListener("loadingdone", measure);
    return () => {
      mo?.disconnect();
      observer.disconnect();
      document.fonts?.removeEventListener("loadingdone", measure);
    };
  }, []);
  return <div className="new-task-tools" ref={root}>{children}</div>;
}
