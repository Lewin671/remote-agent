import { localeStore, t } from "../i18n";
// @vitest-environment happy-dom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import {
  NewSessionModelPanelState,
  NewSessionModelPanelViewSchema,
  OrchestratorPanelMode,
  OrchestratorPanelViewSchema,
  OrchestratorRoleOptionViewSchema,
  ModelOptionViewSchema,
} from "../gen/remoteagent/core/v1/new_session_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { NewTaskModelPanel, NewTaskTools, shouldPinModelControls } from "./NewTaskModels";
import { ConfigSummary } from "./NewSession";

it("pins only when the remaining height fits two actual model rows and padding", () => {
  expect(shouldPinModelControls(228, 132, 44)).toBe(true);
  expect(shouldPinModelControls(227, 132, 44)).toBe(false);
  expect(shouldPinModelControls(228, 132, 52)).toBe(false);
  expect(shouldPinModelControls(204, 132, 32)).toBe(true);
});

it.each([
  { available: 320, modelWidth: 130, compact: "false" },
  { available: 220, modelWidth: 130, compact: "true" },
  { available: 220, modelWidth: 260, compact: "true" },
])("collapses the CLI before truncating a model ($available/$modelWidth)", ({ available, modelWidth, compact }) => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function(this: HTMLElement) {
    return { width: this.matches(".cli") ? 100 : 140 } as DOMRect;
  });
  const client = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function(this: HTMLElement) {
    return this.matches(".new-task-tools") ? available : 130;
  });
  const scroll = vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(function(this: HTMLElement) {
    return this.matches(".cli-name") ? 50 : modelWidth;
  });
  try {
    act(() => root.render(<NewTaskTools>
      <button className="cli" aria-label="CLI：Codex"><span className="cli-name">Codex</span></button>
      <ConfigSummary bare summary={{ agent: "Codex", model: "A very long model", effort: "medium" }} />
    </NewTaskTools>));
    expect(host.querySelector(".new-task-tools")?.getAttribute("data-compact")).toBe(compact);
    expect(host.querySelector(".effort")?.textContent).toBe(" · medium");
    expect(host.querySelector(".project-summary")?.getAttribute("aria-label")).toBe(t("models.summary_effort_label", {"model":"A very long model","effort":"medium"}, "zh-CN"));
  } finally {
    act(() => root.unmount()); host.remove(); rect.mockRestore(); client.mockRestore(); scroll.mockRestore();
  }
});


it.each(["zh-CN", "en"] as const)("selects the context window by stable option values in %s", (locale) => {
  localeStore.overrideForTesting(locale);
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const onSelectModel = vi.fn();
  const basePanel = (standardContext: boolean) =>
    create(NewSessionModelPanelViewSchema, {
      panelState: NewSessionModelPanelState.READY,
      panelEnabled: true,
      supportsContextWindow: true,
      standardContext,
    });
  try {
    act(() => root.render(<NewTaskModelPanel panel={basePanel(false)} onSelectModel={onSelectModel} onRetryModels={() => {}} onClose={() => {}} />));
    const controls = host.querySelectorAll(".seg");
    const buttons = controls[controls.length - 1].querySelectorAll("button");
    act(() => buttons[1].click());
    expect(onSelectModel).toHaveBeenLastCalledWith({ standardContext: true });
    act(() => root.render(<NewTaskModelPanel panel={basePanel(true)} onSelectModel={onSelectModel} onRetryModels={() => {}} onClose={() => {}} />));
    act(() => host.querySelectorAll(".seg button")[0].dispatchEvent(new MouseEvent("click", { bubbles: true })));
    expect(onSelectModel).toHaveBeenLastCalledWith({ standardContext: false });
  } finally {
    act(() => root.unmount()); host.remove(); localeStore.overrideForTesting();
  }
});

it("renders dual-role Orchestrator pair card, drills into role subpage, and dispatches isolated role patches", () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const onSelectModel = vi.fn();
  const panel = create(NewSessionModelPanelViewSchema, {
    panelState: NewSessionModelPanelState.READY,
    panelEnabled: true,
    defaultModelLabel: create(TextSchema, { literal: "默认（Gemini 4 Neon）" }),
    models: [
      create(ModelOptionViewSchema, { slug: "gemini-4-neon", displayName: "Gemini 4 Neon" }),
      create(ModelOptionViewSchema, { slug: "gemini-pro-orchestrator-neon", displayName: "Orchestrator", checked: true }),
    ],
    orchestrator: create(OrchestratorPanelViewSchema, {
      mode: OrchestratorPanelMode.DUAL_ROLE,
      plannerModel: "gemini-4-neon",
      plannerDisplayName: "Gemini 4 Neon",
      plannerShortName: "Neon",
      plannerEffort: "high",
      plannerModels: [
        create(OrchestratorRoleOptionViewSchema, { slug: "gemini-4-neon", displayName: "Gemini 4 Neon", shortName: "Neon", efforts: ["low", "medium", "high", "xhigh"], defaultEffort: "high", checked: true }),
        create(OrchestratorRoleOptionViewSchema, { slug: "claude-opus-5-5", displayName: "Claude Opus 5.5", shortName: "Opus 5.5", efforts: ["low", "medium", "high"], defaultEffort: "high" }),
      ],
      plannerEffortChoices: ["low", "medium", "high", "xhigh"],
      executorModel: "gemini-4-hydrogen",
      executorDisplayName: "Gemini 4 Hydrogen",
      executorShortName: "Hydrogen",
      executorEffort: "high",
      executorModels: [
        create(OrchestratorRoleOptionViewSchema, { slug: "gemini-4-hydrogen", displayName: "Gemini 4 Hydrogen", shortName: "Hydrogen", efforts: ["low", "medium", "high", "xhigh"], defaultEffort: "high", checked: true }),
        create(OrchestratorRoleOptionViewSchema, { slug: "claude-sonnet-5-5", displayName: "Claude Sonnet 5.5", shortName: "Sonnet 5.5", efforts: ["low", "medium", "high"], defaultEffort: "high" }),
      ],
      executorEffortChoices: ["low", "medium", "high", "xhigh"],
    }),
  });
  try {
    act(() => root.render(<NewTaskModelPanel panel={panel} onSelectModel={onSelectModel} onRetryModels={() => {}} onClose={() => {}} />));
    const pairRows = host.querySelectorAll<HTMLButtonElement>(".orch-pair .mi");
    expect(pairRows.length).toBe(2);
    expect(pairRows[0].textContent).toContain("Gemini 4 Neon");
    expect(pairRows[1].textContent).toContain("Gemini 4 Hydrogen");

    // Tap Planner row -> enters Orchestrator subpage on planner tab
    act(() => pairRows[0].click());
    expect(host.querySelector(".new-task-model-panel")?.getAttribute("data-page")).toBe("orch");
    const roleRows = host.querySelectorAll<HTMLButtonElement>(".list .mi");
    expect(roleRows.length).toBe(2);
    act(() => roleRows[1].click());
    expect(onSelectModel).toHaveBeenLastCalledWith({ orchestratorPlannerModel: "claude-opus-5-5" });

    // Switch to Executor tab and pick Claude Sonnet 5.5 + medium effort
    const tabs = host.querySelectorAll<HTMLButtonElement>(".orch-tab");
    act(() => tabs[1].click());
    const execRows = host.querySelectorAll<HTMLButtonElement>(".list .mi");
    act(() => execRows[1].click());
    expect(onSelectModel).toHaveBeenLastCalledWith({ orchestratorExecutorModel: "claude-sonnet-5-5" });
    const effortButtons = host.querySelectorAll<HTMLButtonElement>(".seg button");
    act(() => effortButtons[1].click());
    expect(onSelectModel).toHaveBeenLastCalledWith({ orchestratorExecutorEffort: "medium" });
  } finally {
    act(() => root.unmount()); host.remove();
  }
});

it("does not recreate ResizeObserver in NewTaskTools or ModelPanelBody on parent re-renders", () => {
  let roCount = 0;
  const origRO = globalThis.ResizeObserver;
  vi.stubGlobal("ResizeObserver", class {
    constructor() { roCount++; }
    observe() {}
    unobserve() {}
    disconnect() {}
  });
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const panel = create(NewSessionModelPanelViewSchema, {
    panelState: NewSessionModelPanelState.READY,
    panelEnabled: true,
    models: [create(ModelOptionViewSchema, { slug: "m1", displayName: "Model 1", checked: true })],
  });
  try {
    act(() => root.render(
      <div>
        <NewTaskTools>
          <button className="cli"><span className="cli-name">Codex</span></button>
          <ConfigSummary bare summary={{ agent: "Codex", model: "Model 1", effort: "" }} />
        </NewTaskTools>
        <NewTaskModelPanel panel={panel} onSelectModel={() => {}} onRetryModels={() => {}} onClose={() => {}} />
        <span>0</span>
      </div>,
    ));
    const afterMount = roCount;
    expect(afterMount).toBeGreaterThan(0);
    for (let i = 1; i < 10; i++) {
      act(() => root.render(
        <div>
          <NewTaskTools>
            <button className="cli"><span className="cli-name">Codex</span></button>
            <ConfigSummary bare summary={{ agent: "Codex", model: "Model 1", effort: "" }} />
          </NewTaskTools>
          <NewTaskModelPanel panel={panel} onSelectModel={() => {}} onRetryModels={() => {}} onClose={() => {}} />
          <span>{i}</span>
        </div>,
      ));
    }
    // Zero additional ResizeObservers created across parent re-renders.
    expect(roCount).toBe(afterMount);
  } finally {
    act(() => root.unmount());
    host.remove();
    vi.stubGlobal("ResizeObserver", origRO);
  }
});
