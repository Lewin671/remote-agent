import { useEffect, useRef, useState, type ReactNode } from "react";
import * as l10n from "../i18n";
import { t } from "../i18n";
import { AgentMark } from "../agent-mark";
import { compatWebBase, isArchivedWeb, openCompatWeb, openLatestWeb } from "../compat-web";
import { ApprovalMode, Agent } from "../gen/remoteagent/v1/event_pb";
import {
  MachineRingKind,
  MachineRingTone,
  MachineStatusDot,
  type MachineRingView,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import { OrchestratorPanelMode } from "../gen/remoteagent/core/v1/new_session_view_pb";
import {
  ConnectionGroupStage,
  type CliVersionView,
  type MachineSettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  MachinePollMode,
  routeForMachineStatus,
  routeForMachineStorage,
  routeForProjects,
  routeForUsage,
  useCoreHost,
  useMachineSettingsView,
  useMachineStatusView,
  type Go,
} from "../core/host";
import { renderText } from "../core/text";
import type { Remote } from "../remote";
import { DirectSettingsSheet } from "./ConnectionGroup";
import { MachineDeviceActions, useDeviceActionSucceeded } from "./DeviceManagement";
import { OrchestratorRoleEditor, orchestratorRoleValue, type ModelSelectionPatch, type OrchestratorRole } from "./NewTaskModels";
import { Cpu as LCpu, Gauge as LGauge, MemoryStick as LMemoryStick } from "lucide-react";
import {
  Check,
  ChevronRight,
  DiskIcon,
  icon,
} from "../icons";

const CpuIcon = icon(LCpu);
const Gauge = icon(LGauge);
const MemoryIcon = icon(LMemoryStick);
import { Alert, Banner, NavBar, Sheet, StateMark, Switch, type Mark } from "../ui";

const RING_R = 23;
const RING_C = 2 * Math.PI * RING_R;

export function statusDotToMark(dot: MachineStatusDot): Mark | undefined {
  switch (dot) {
    case MachineStatusDot.GREEN_LIVE: return "online";
    case MachineStatusDot.GRAY_STATIC: return "off";
    case MachineStatusDot.ORANGE_STATIC: return "wait";
    default: return undefined;
  }
}

export function StatusDotMark({ dot, fallback }: { dot: MachineStatusDot; fallback?: Mark }) {
  if (dot === MachineStatusDot.RED_STATIC) {
    return <i className="mark err" aria-hidden />;
  }
  const kind = statusDotToMark(dot) ?? fallback;
  return kind ? <StateMark kind={kind} /> : null;
}

function ringToneClass(tone: MachineRingTone): string {
  switch (tone) {
    case MachineRingTone.WARN: return " warn";
    case MachineRingTone.CRITICAL: return " crit";
    default: return "";
  }
}

function ringIcon(kind: MachineRingKind) {
  switch (kind) {
    case MachineRingKind.CPU: return <CpuIcon />;
    case MachineRingKind.MEMORY: return <MemoryIcon />;
    case MachineRingKind.DISK: return <DiskIcon />;
    default: return null;
  }
}

function StatusRingTile({ r }: { r: MachineRingView }) {
  const ratio = r.hasValue ? Math.min(1, Math.max(0, r.fraction)) : 0;
  const fill = ratio * RING_C;
  return (
    <div className={`rg${ringToneClass(r.tone)}`}>
      <span className="ms-sr">{renderText(r.a11yLabel)}</span>
      <span className="w" aria-hidden="true">
        <svg className="ring-svg" viewBox="0 0 54 54">
          <circle className="t" cx="27" cy="27" r={RING_R} />
          {fill > 0 && (
            <circle
              className="p"
              cx="27"
              cy="27"
              r={RING_R}
              strokeDasharray={`${fill.toFixed(1)} ${RING_C.toFixed(1)}`}
            />
          )}
        </svg>
        <span className="g">{ringIcon(r.kind)}</span>
      </span>
      <b>{renderText(r.valueText) || "—"}</b>
      <small>{renderText(r.label)}</small>
    </div>
  );
}

function MachineStatusOverviewCard({
  vm,
  rings,
  onOpenStatus,
}: {
  vm: MachineSettingsViewModel;
  rings: MachineRingView[];
  onOpenStatus: () => void;
}) {
  if (!vm.showStatusEntry && rings.length === 0) return null;
  const active = vm.member && vm.online && vm.protocolMismatch === 0;
  const badgeText =
    renderText(vm.statusCardBadge) ||
    (!vm.member
      ? l10n.t("settings.status_removed")
      : vm.online
        ? l10n.t("machine_status.live")
        : l10n.t("settings.offline"));

  return (
    <button
      type="button"
      className={"rings-card" + (active ? "" : " off")}
      disabled={!active}
      aria-label={l10n.t("settings.status_card_title")}
      onClick={onOpenStatus}
    >
      <div className="rings-hd">
        <b>{l10n.t("settings.status_card_title")}</b>
        <span className={vm.statusCardWarn ? "warn-txt" : undefined}>
          <StatusDotMark dot={vm.statusCardDot} fallback={active ? "online" : "off"} />
          <span>{badgeText}</span>
          {active && <ChevronRight className="chev" />}
        </span>
      </div>
      {rings.length > 0 && (
        <div className="rings-row">
          {rings.map((r, i) => (
            <StatusRingTile key={r.kind || i} r={r} />
          ))}
        </div>
      )}
    </button>
  );
}

interface Choice {
  key: string | number;
  label: string;
  desc?: string;
  disabled?: boolean;
  danger?: boolean;
  selected: boolean;
  onPick: () => void;
}

function ChoiceList({ label, items }: { label: string; items: Choice[] }) {
  return (
    <div className="list" role="radiogroup" aria-label={label}>
      {items.map((o) => (
        <button
          key={o.key}
          type="button"
          role="radio"
          aria-checked={o.selected}
          className={"mi" + (o.danger ? " danger" : "")}
          disabled={o.disabled}
          onClick={o.onPick}
        >
          <div className="mt">
            <b className={o.danger ? "nowrap" : undefined}>{o.label}</b>
            {o.desc && <div className="md">{o.desc}</div>}
          </div>
          {o.selected && <span className="ck"><Check /></span>}
        </button>
      ))}
    </div>
  );
}

function ChoiceSheet({ title, hint, items, onClose }: { title: string; hint?: string; items: Choice[]; onClose: () => void }) {
  return (
    <Sheet onClose={onClose} title={title}>
      <ChoiceList label={title} items={items} />
      {hint && <div className="hint">{hint}</div>}
    </Sheet>
  );
}

/** What keeps a computer from being used, one at a time: it was removed, it is away, or its version cannot be talked to. Only an update is for the user to do. */
function MachineStateBanner({ vm }: { vm: MachineSettingsViewModel }) {
  const text = renderText(vm.removedBanner) || renderText(vm.offlineOrMismatchBanner);
  if (!text) return null;
  const skew = vm.member && vm.online ? vm.protocolMismatch : 0;
  const compat = skew < 0 && !!compatWebBase(), latest = skew > 0 && isArchivedWeb();
  return (
    <div className="set-banners">
      <Banner
        kind={skew !== 0 ? "warn" : ""}
        action={compat ? t("common.web_open_compat") : latest ? t("common.web_open_latest") : undefined}
        onAction={compat ? () => openCompatWeb() : latest ? openLatestWeb : undefined}
      >
        {text}
      </Banner>
    </div>
  );
}

/** What went wrong reading or saving a computer's settings. */
function MachineSettingsBanners({ vm, onRetry }: { vm: MachineSettingsViewModel; onRetry: () => void }) {
  const unread = vm.online ? renderText(vm.settingsError) : "", unsaved = renderText(vm.saveError);
  if (!unread && !unsaved) return null;
  return (
    <div className="set-banners">
      {unread && <Banner kind="err" action={t("common.retry")} onAction={onRetry}>{unread}</Banner>}
      {/* Nobody knows whether it was saved: reading it again tells. */}
      {unsaved && (
        <Banner kind={vm.saveUnknown ? "warn" : "err"} action={vm.saveUnknown ? t("settings.ios_reload") : undefined} onAction={vm.saveUnknown ? onRetry : undefined}>
          {unsaved}
        </Banner>
      )}
    </div>
  );
}

/** One coding CLI on one computer: whether it is offered there, its version, and what a new project starts with. */
function CliSettingsSheet({
  cli,
  vm,
  onClose,
  onSelectAgent,
  onToggleAgent,
  onUpdateAgentDefaults,
}: {
  cli: CliVersionView;
  vm: MachineSettingsViewModel;
  onClose: () => void;
  onSelectAgent: (agent: Agent) => void;
  onToggleAgent: (agent: Agent, enabled: boolean) => void;
  onUpdateAgentDefaults: (agent: Agent, patch: ModelSelectionPatch & { mode?: ApprovalMode }) => void;
}) {
  const [page, setPage] = useState<"model" | "effort" | "mode" | "preset" | "role">();
  const [role, setRole] = useState<OrchestratorRole>("planner");
  const { agent, defaults: d } = cli;
  const orch = d?.orchestrator;
  const enabled = vm.editable && !vm.savePending;
  const select = useRef(onSelectAgent);
  select.current = onSelectAgent;
  // A computer that was away when its page opened has not sent the models yet.
  useEffect(() => select.current(agent), [agent]);

  const back = () => setPage(undefined);
  const pick = (patch: ModelSelectionPatch & { mode?: ApprovalMode }) => () => {
    onUpdateAgentDefaults(agent, patch);
    back();
  };

  if (d && orch && page === "role") {
    return (
      <Sheet onClose={onClose} title="Orchestrator" back={back}>
        <OrchestratorRoleEditor inSheet orch={orch} role={role} onRoleChange={setRole} enabled={enabled} onSelect={(patch) => onUpdateAgentDefaults(agent, patch)} />
      </Sheet>
    );
  }
  if (d && page) {
    const [title, items]: [string, Choice[]] =
      page === "model"
        ? [t("settings.cli_sheet_model"), d.modelChoices.map((o) => ({ key: o.id, label: renderText(o.label), selected: o.selected, onPick: pick({ model: o.id }) }))]
        : page === "effort"
          ? [t("settings.cli_sheet_effort"), d.effortChoices.map((o) => ({ key: o.id, label: renderText(o.label), selected: o.selected, onPick: pick({ effort: o.id }) }))]
          : page === "preset"
            ? [t("models.orchestrator_planner_model"), (orch?.presets ?? []).map((o) => ({ key: o.slug, label: o.shortName, selected: o.checked, onPick: pick({ model: o.slug }) }))]
            : [t("settings.cli_sheet_mode"), d.modeChoices.map((o) => ({
                key: o.mode, label: renderText(o.label), desc: renderText(o.disabledReason), disabled: o.disabled, danger: o.danger, selected: o.selected, onPick: pick({ mode: o.mode }),
              }))];
    return (
      <Sheet onClose={onClose} title={title} back={back}>
        <ChoiceList label={title} items={items} />
      </Sheet>
    );
  }

  const changed = cli.showToggle && renderText(vm.cliSwitchesBanner);
  const frozen = cli.showToggle && renderText(vm.cliSwitchesDisabledReason);
  const footer = cli.showToggle && renderText(vm.cliSwitchesFooter);
  const mode = d?.modeChoices.find((o) => o.selected);
  const modeRow = { name: t("settings.cli_sheet_mode"), value: renderText(mode?.label), danger: mode?.danger, open: () => setPage("mode") };
  const rows: { name: string; value: string; danger?: boolean; open: () => void }[] = [
    { name: t("settings.cli_sheet_model"), value: renderText(d?.selectedModelLabel), open: () => setPage("model") },
  ];
  if (orch?.mode === OrchestratorPanelMode.DUAL_ROLE) {
    const edit = (r: OrchestratorRole) => () => { setRole(r); setPage("role"); };
    rows.push(
      { name: t("models.orchestrator_planner_model"), value: orchestratorRoleValue(orch, "planner"), open: edit("planner") },
      { name: t("models.orchestrator_executor_model"), value: orchestratorRoleValue(orch, "executor"), open: edit("executor") },
    );
  } else if (orch?.mode === OrchestratorPanelMode.LEGACY_PRESETS && orch.presets.length > 0) {
    rows.push({ name: t("models.orchestrator_planner_model"), value: (orch.presets.find((p) => p.checked) ?? orch.presets[0]).shortName, open: () => setPage("preset") });
  } else if (orch?.mode !== OrchestratorPanelMode.FIXED && (d?.effortChoices.length ?? 0) > 1) {
    rows.push({ name: t("settings.cli_sheet_effort"), value: renderText(d?.effortChoices.find((o) => o.selected)?.label), open: () => setPage("effort") });
  }
  rows.push(modeRow);
  const orchNote = renderText(orch?.mode === OrchestratorPanelMode.DUAL_ROLE ? orch.sameModelNote : orch?.fixedNote);

  return (
    <Sheet onClose={onClose} title={cli.name} action={{ label: t("common.done"), onClick: onClose }}>
      {(changed || frozen) && (
        <div className="set-banners">
          {changed && <Banner kind={vm.cliSwitchesBannerIsError ? "err" : ""}>{changed}</Banner>}
          {frozen && <Banner>{frozen}</Banner>}
        </div>
      )}
      <div className="grp">
        {cli.showToggle && (
          <div className="row col-sw">
            <span className="row-name">
              {t("settings.cli_enable_on_computer")}
              {cli.lockedLastEnabled && <small>{t("settings.cli_switches_keep_one")}</small>}
            </span>
            <Switch on={cli.enabled} busy={cli.saving} disabled={!cli.canToggle} onChange={(on) => onToggleAgent(agent, on)} label={t("settings.cli_enable_on_computer")} />
          </div>
        )}
        <div className="row">
          <span className="row-name">{t("settings.cli_installed_version")}</span>
          <span className="v">{(cli.verified ? "" : t("settings.cli_unverified_short") + " · ") + (cli.version || "—")}</span>
        </div>
      </div>
      {!cli.verified && <div className="hint">{t("settings.version_unverified_run_remote_agent_doctor_on_this_computer")}</div>}
      {footer && <div className="hint">{footer}</div>}
      {cli.enabled && (
        <>
          <div className="fl">{t("settings.new_project_defaults")}</div>
          <div className="grp">
            {rows.map((r) => (
              <button key={r.name} type="button" className="row" disabled={!enabled} onClick={r.open}>
                <span className="row-name">{r.name}</span>
                <span className={"v" + (r.danger ? " red-txt" : "")}><span className="vt">{r.value}</span></span>
                <ChevronRight className="chev" />
              </button>
            ))}
          </div>
          {orchNote && <div className="hint">{orchNote}</div>}
          <div className="hint">{t("settings.cli_new_project_defaults_footer")}</div>
        </>
      )}
    </Sheet>
  );
}

/** 附件存储二级页 (`m/<id>/storage`). */
export function AttachmentStorageScreenView({
  id,
  vm,
  onBack,
  onRetrySettings,
  onUpdateDaemonSettings,
}: {
  id: string;
  vm: MachineSettingsViewModel;
  onBack: () => void;
  onRetrySettings: () => void;
  onUpdateDaemonSettings: (patch: { imageUploadQuotaBytes?: bigint; cleanImages?: boolean }) => void;
}) {
  const [pickingLimit, setPickingLimit] = useState(false);
  const [clearConfirm, setClearConfirm] = useState(false);
  const name = vm.name || id;
  const storage = vm.attachmentStorage;
  const editable = vm.editable && !vm.savePending;

  if (!vm.found) {
    return (
      <div className="page set">
        <NavBar onBack={onBack} title={l10n.t("settings.attachment_storage")} />
        <div className="center muted" data-late={vm.loading ? "1" : undefined}>
          {renderText(vm.offlineOrMismatchBanner)}
        </div>
      </div>
    );
  }

  const limitLabel = renderText(storage?.limitLabel) || renderText(storage?.quotaChoices.find((c) => c.selected)?.label) || "—";
  const usedLabel = renderText(storage?.usedTotalText) || renderText(storage?.uploadedText) || "—";

  return (
    <div className="page set">
      <NavBar onBack={onBack} title={l10n.t("settings.attachment_storage")} sub={name} />
      <div className="body set">
        <MachineStateBanner vm={vm} />
        <MachineSettingsBanners vm={vm} onRetry={onRetrySettings} />
        {!storage?.loaded ? (
          vm.online && !renderText(vm.settingsError) && (
            <div className="center muted" data-late={vm.settingsLoading ? "1" : undefined}>{l10n.t("common.loading")}</div>
          )
        ) : (
          <>
            <div className="grp stor-card">
              <div className="stor-hd">
                <b>{l10n.t("settings.storage_used_headline", { used: usedLabel })}</b>
                <span className={storage.summaryWarn ? "warn-txt" : undefined}>{l10n.t("settings.storage_limit_headline", { limit: limitLabel })}</span>
              </div>
              <div className="stor-bar" aria-hidden="true">
                {storage.uploadedPercent > 0 && <i className="u" style={{ width: `${storage.uploadedPercent}%` }} />}
                {storage.previewPercent > 0 && <i className="c" style={{ width: `${storage.previewPercent}%` }} />}
                {storage.showEmergencyReserve && storage.reservePercent > 0 && (
                  <i className="r" style={{ width: `${storage.reservePercent}%` }} />
                )}
              </div>
              <div className="stor-leg">
                <span><b className="u" />{l10n.t("settings.storage_legend_uploaded")}</span>
                <span><b className="c" />{l10n.t("settings.storage_legend_preview")}</span>
                {storage.showEmergencyReserve && (
                  <span><b className="r" />{l10n.t("settings.storage_legend_reserve")}</span>
                )}
              </div>
            </div>

            <div className="label">{l10n.t("settings.storage_section_details")}</div>
            <div className="grp">
              <div className="row col">
                <div className="line">
                  <span>{l10n.t("settings.uploaded_images_and_files")}</span>
                  <span className="v">{renderText(storage.uploadedText) || "—"}</span>
                </div>
                {renderText(storage.uploadedDetail) && (
                  <div className="hint">{renderText(storage.uploadedDetail)}</div>
                )}
              </div>
              <div className="row">
                <span className="row-name">{l10n.t("settings.preview_cache")}</span>
                <span className="v">{renderText(storage.previewCacheText) || "—"}</span>
              </div>
              {storage.showEmergencyReserve && (
                <div className="row col">
                  <div className="line">
                    <span>{l10n.t("machine_status.emergency_reserve")}</span>
                    <span className="v">{renderText(storage.emergencyReserveText)}</span>
                  </div>
                  <div className="hint">{l10n.t("machine_status.emergency_reserve_note")}</div>
                </div>
              )}
              <button
                type="button"
                className="row"
                disabled={!editable || storage.quotaChoices.length === 0}
                onClick={() => setPickingLimit(true)}
              >
                <span className="row-name">{l10n.t("settings.storage_limit_row")}</span>
                <span className="v">{limitLabel}</span>
                <ChevronRight className="chev" />
              </button>
            </div>

            <div className="grp">
              <button
                type="button"
                className="row act"
                disabled={!editable || !storage.canClear || storage.cleaning}
                onClick={() => setClearConfirm(true)}
              >
                <span className="row-name">{l10n.t("settings.storage_clear_row")}</span>
                <span className="v">{renderText(storage.clearButtonLabel)}</span>
              </button>
            </div>
            <div className="gf">
              {renderText(storage.footerText)}
            </div>
          </>
        )}
      </div>
      {pickingLimit && storage && (
        <ChoiceSheet
          title={l10n.t("settings.storage_limit_row")}
          onClose={() => setPickingLimit(false)}
          items={storage.quotaChoices.map((c) => ({
            key: String(c.bytes),
            label: renderText(c.label),
            selected: c.selected,
            onPick: () => {
              onUpdateDaemonSettings({ imageUploadQuotaBytes: c.bytes });
              setPickingLimit(false);
            },
          }))}
        />
      )}
      {clearConfirm && (
        <Alert
          title={l10n.t("settings.clear_reclaimable_attachments_and_cache")}
          text={l10n.t("settings.clears_reclaimable_originals_previews_and_unsynced_large_image_cache")}
          ok={l10n.t("settings.clear_settings")}
          onCancel={() => setClearConfirm(false)}
          onOk={() => {
            setClearConfirm(false);
            onUpdateDaemonSettings({ cleanImages: true });
          }}
        />
      )}
    </div>
  );
}

type RuntimeSheet = "timeout" | "idle";

function resolveCliAgentParam(subParam: string, cliVersions: CliVersionView[]): Agent | undefined {
  if (!subParam || !cliVersions.length) return undefined;
  const num = Number(subParam);
  if (Number.isFinite(num) && num > 0) {
    const found = cliVersions.find((v) => v.agent === num);
    if (found) return found.agent;
  }
  const slug = subParam.trim().toLowerCase();
  const bySlug = cliVersions.find((v) => {
    const n = v.name.trim().toLowerCase();
    return (
      n === slug ||
      (slug === "codex" && v.agent === Agent.CODEX) ||
      ((slug === "claude" || slug === "claude_code" || slug === "claude-code") && v.agent === Agent.CLAUDE) ||
      (slug === "antigravity" && v.agent === Agent.ANTIGRAVITY)
    );
  });
  return bySlug?.agent;
}

export function MachineSettingsScreenView({
  id,
  vm,
  section,
  subParam,
  go,
  onBack,
  onRetrySettings,
  onSelectAgent = () => undefined,
  onToggleAgent = () => undefined,
  onUpdateAgentDefaults,
  onUpdateDaemonSettings,
  statusRingsOverride,
  directOpenDefault = false,
  renderDirectSheet,
  deviceActionsSlot,
}: {
  id: string;
  vm: MachineSettingsViewModel;
  section?: string;
  subParam?: string;
  go: Go;
  onBack: () => void;
  onRetrySettings: () => void;
  onSelectAgent?: (agent: Agent) => void;
  onToggleAgent?: (agent: Agent, enabled: boolean) => void;
  onUpdateAgentDefaults: (agent: Agent, patch: ModelSelectionPatch & { mode?: ApprovalMode }) => void;
  onUpdateDaemonSettings: (patch: { approvalTimeoutSeconds?: number; idleCloseMinutes?: number; imageUploadQuotaBytes?: bigint; cleanImages?: boolean }) => void;
  statusRingsOverride?: MachineRingView[];
  directOpenDefault?: boolean;
  renderDirectSheet?: (close: () => void) => ReactNode;
  deviceActionsSlot?: ReactNode;
}) {
  const [activeCliAgent, setActiveCliAgent] = useState<Agent>();
  const [directOpen, setDirectOpen] = useState(directOpenDefault);
  const [runtimeSheet, setRuntimeSheet] = useState<RuntimeSheet>();
  const handledDeepLinkRef = useRef("");

  useEffect(() => {
    const key = `${id}:${section ?? ""}:${subParam ?? ""}`;
    if (handledDeepLinkRef.current === key) return;
    if (section === "direct" || section === "connection") {
      handledDeepLinkRef.current = key;
      setDirectOpen(true);
      return;
    }
    if (section === "cli" && vm.found && vm.cliVersions.length > 0) {
      const target = resolveCliAgentParam(subParam ?? "", vm.cliVersions) ?? vm.cliVersions[0].agent;
      handledDeepLinkRef.current = key;
      setActiveCliAgent(target);
    }
  }, [id, section, subParam, vm.found, vm.cliVersions]);

  if (section === "storage") {
    return (
      <AttachmentStorageScreenView
        id={id}
        vm={vm}
        onBack={onBack}
        onRetrySettings={onRetrySettings}
        onUpdateDaemonSettings={onUpdateDaemonSettings}
      />
    );
  }

  if (!vm.found) {
    const done = renderText(vm.management?.action?.succeededText);
    return (
      <div className="page set">
        <NavBar onBack={onBack} />
        {done ? (
          <div className="body set"><div className="set-banners"><Banner kind="">{done}</Banner></div></div>
        ) : (
          <div className="center muted" data-late={vm.loading ? "1" : undefined}>
            {renderText(vm.offlineOrMismatchBanner)}
          </div>
        )}
      </div>
    );
  }

  const name = vm.name || id;
  const headerSubText = renderText(vm.headerSubtitle) || (vm.online ? l10n.t("common.ios_online") : l10n.t("settings.offline"));
  const headerSub = (
    <span className="set-nav-sub">
      <StatusDotMark dot={vm.headerDot} fallback={vm.online ? "online" : "off"} />
      <span>{headerSubText}</span>
    </span>
  );

  const rings = vm.online && vm.member && vm.protocolMismatch === 0 && statusRingsOverride?.length
    ? statusRingsOverride
    : vm.statusRings;

  const cg = vm.connection;
  const directUnsupported = cg?.stage === ConnectionGroupStage.UNSUPPORTED;
  const directSpinning = !!cg?.rowSpinning;
  const directDot = !directUnsupported && cg && cg.rowDot !== MachineStatusDot.UNSPECIFIED ? cg.rowDot : undefined;
  const directSub = renderText(cg?.rowSubtitleText);

  const editable = vm.editable && !vm.savePending;
  const timeout = vm.approvalTimeoutChoices.find((c) => c.selected), idle = vm.idleCloseChoices.find((c) => c.selected);
  const storage = vm.attachmentStorage;

  const usageSummaryText = vm.showUsageEntry
    ? renderText(vm.usageSummaryText) || renderText(vm.usageEmptyText) || l10n.t("settings.usage_summary_empty")
    : "";

  const projectCountText =
    renderText(vm.projectCountText) ||
    (vm.projectCount > 0 ? l10n.t("settings.project_count_value", { count: vm.projectCount }) : "");

  const shortIdText = vm.shortId || "—";

  const activeCli = activeCliAgent !== undefined
    ? vm.cliVersions.find((v) => v.agent === activeCliAgent)
    : undefined;

  return (
    <div className="page set">
      <NavBar onBack={onBack} title={name} sub={headerSub} />
      <div className="body set">
        <MachineStateBanner vm={vm} />

        {/* Module 0: Computer status overview rings */}
        <MachineStatusOverviewCard
          vm={vm}
          rings={rings}
          onOpenStatus={() => go(routeForMachineStatus(id))}
        />

        {/* Module 1: Quota & Usage */}
        {(vm.quotaRows.length > 0 || vm.showUsageEntry) && (
          <>
            <div className="label">{l10n.t("settings.section_quota_and_usage")}</div>
            <div className="grp">
              {vm.quotaRows.map((sec) => {
                const primary = renderText(sec.summaryPrimaryText);
                const win = renderText(sec.summaryWindowText);
                return (
                  <button
                    key={sec.agent}
                    type="button"
                    className="row has-ic quota-line"
                    onClick={() => go("q/" + encodeURIComponent(id))}
                  >
                    <span className="lead"><AgentMark agent={sec.agent} named /></span>
                    <span className="row-name"><b>{sec.agentName}</b></span>
                    <span className="v duo">
                      <span className={"nowrap" + (sec.summaryPrimaryWarn ? " warn-txt" : "")}>{primary}</span>
                      {win && (
                        <>
                          <span className="duo-dot">·</span>
                          <span className="qt-win">{win}</span>
                        </>
                      )}
                    </span>
                    <ChevronRight className="chev" />
                  </button>
                );
              })}
              {vm.showUsageEntry && (
                <button
                  type="button"
                  className="row has-ic"
                  onClick={() => go(routeForUsage(id))}
                >
                  <span className="lead"><Gauge /></span>
                  <span className="row-name"><b>{l10n.t("settings.usage_and_speed")}</b></span>
                  <span className="v">{usageSummaryText}</span>
                  <ChevronRight className="chev" />
                </button>
              )}
            </div>
          </>
        )}

        {/* Module 2: Coding CLIs */}
        {vm.cliVersions.length > 0 && (
          <>
            <div className="label">{l10n.t("settings.section_coding_clis")}</div>
            {renderText(vm.cliSwitchesBanner) && (
              <div className="set-banners"><Banner kind={vm.cliSwitchesBannerIsError ? "err" : ""}>{renderText(vm.cliSwitchesBanner)}</Banner></div>
            )}
            <div className="grp">
              {vm.cliVersions.map((v) => {
                const modelLbl = renderText(v.defaultModelLabel) || l10n.t("models.default");
                const modeLbl = renderText(v.defaultModeLabel);
                const disabledLbl = renderText(v.disabledLabel) || l10n.t("settings.cli_disabled");
                return (
                  <button
                    key={v.agent}
                    type="button"
                    className="row has-ic cli-row"
                    onClick={() => setActiveCliAgent(v.agent)}
                  >
                    <span className={"lead" + (v.enabled ? "" : " muted-ic")}>
                      <AgentMark agent={v.agent} named />
                    </span>
                    <span className="row-name">
                      <b className={v.enabled ? undefined : "muted-lbl"}>{v.name}</b>
                      {!v.verified && (
                        <small>
                          <span>{l10n.t("settings.cli_unverified_short")}</span>
                          {v.version ? ` · ${v.version}` : ""}
                        </small>
                      )}
                    </span>
                    {v.enabled ? (
                      <span className="v duo">
                        <span className="vt">{modelLbl}</span>
                        {modeLbl && (
                          <>
                            <span className="duo-dot">·</span>
                            <span className={(v.defaultModeDanger ? "red-txt " : "") + "nowrap"}>{modeLbl}</span>
                          </>
                        )}
                      </span>
                    ) : (
                      <span className="v">{disabledLbl}</span>
                    )}
                    <ChevronRight className="chev" />
                  </button>
                );
              })}
            </div>
          </>
        )}

        {/* Module 3: Runtime & Storage. Where the computer has not said what a row is set to, the row says 「—」 and cannot be opened. */}
        <MachineSettingsBanners vm={vm} onRetry={onRetrySettings} />
        <div className="label">{l10n.t("settings.section_runtime_and_storage")}</div>
        <div className="grp">
          {vm.member && cg && (
            <button
              type="button"
              className="row"
              onClick={() => setDirectOpen(true)}
            >
              <span className="row-name">
                {l10n.t("transport.direct")}
                {directSub && <small>{directSub}</small>}
              </span>
              <span className="v">
                {directSpinning && <StateMark kind="run" />}
                {!directSpinning && directDot && <StatusDotMark dot={directDot} />}
                <span className="vt">{renderText(cg.rowValueText)}</span>
              </span>
              <ChevronRight className="chev" />
            </button>
          )}
          <button
            type="button"
            className="row"
            disabled={!editable || !timeout}
            onClick={() => setRuntimeSheet("timeout")}
          >
            <span className="row-name">{l10n.t("settings.approval_timeout")}</span>
            <span className="v">{renderText(timeout?.label) || "—"}</span>
            <ChevronRight className="chev" />
          </button>
          <button
            type="button"
            className="row"
            disabled={!editable || !idle}
            onClick={() => setRuntimeSheet("idle")}
          >
            <span className="row-name">{l10n.t("settings.idle_close_short")}</span>
            <span className="v">{renderText(idle?.label) || "—"}</span>
            <ChevronRight className="chev" />
          </button>
          <button
            type="button"
            className="row"
            disabled={!vm.member || vm.protocolMismatch !== 0}
            onClick={() => go(routeForMachineStorage(id))}
          >
            <span className="row-name">{l10n.t("settings.attachment_storage")}</span>
            <span className={"v" + (storage?.loaded && storage.summaryWarn ? " warn-txt" : "")}>{renderText(storage?.summaryText) || "—"}</span>
            <ChevronRight className="chev" />
          </button>
        </div>

        {/* Module 4: Management */}
        <div className="label">{l10n.t("settings.section_management")}</div>
        <div className="grp">
          {(vm.projectCount > 0 || !!projectCountText) && (
            <button
              type="button"
              className="row"
              onClick={() => go(routeForProjects(id))}
            >
              <span className="row-name">{l10n.t("settings.projects_row")}</span>
              <span className="v">{projectCountText}</span>
              <ChevronRight className="chev" />
            </button>
          )}
          <div className="row">
            <span className="row-name">{l10n.t("settings.device_id")}</span>
            <span className="v mono">{shortIdText}</span>
          </div>
        </div>

        {deviceActionsSlot}
      </div>

      {activeCli && (
        <CliSettingsSheet
          cli={activeCli}
          vm={vm}
          onClose={() => setActiveCliAgent(undefined)}
          onSelectAgent={onSelectAgent}
          onToggleAgent={onToggleAgent}
          onUpdateAgentDefaults={onUpdateAgentDefaults}
        />
      )}
      {directOpen && renderDirectSheet?.(() => setDirectOpen(false))}
      {runtimeSheet === "timeout" && (
        <ChoiceSheet
          title={l10n.t("settings.approval_timeout")}
          hint={l10n.t("settings.timeout_footer")}
          onClose={() => setRuntimeSheet(undefined)}
          items={vm.approvalTimeoutChoices.map((c) => ({
            key: c.seconds,
            label: renderText(c.label),
            selected: c.selected,
            onPick: () => {
              onUpdateDaemonSettings({ approvalTimeoutSeconds: c.seconds });
              setRuntimeSheet(undefined);
            },
          }))}
        />
      )}
      {runtimeSheet === "idle" && (
        <ChoiceSheet
          title={l10n.t("settings.idle_close_short")}
          hint={l10n.t("settings.sessions_end_automatically_after_this_much_inactivity_not_running")}
          onClose={() => setRuntimeSheet(undefined)}
          items={vm.idleCloseChoices.map((c) => ({
            key: c.minutes,
            label: renderText(c.label),
            selected: c.selected,
            onPick: () => {
              onUpdateDaemonSettings({ idleCloseMinutes: c.minutes });
              setRuntimeSheet(undefined);
            },
          }))}
        />
      )}
    </div>
  );
}

function MachinePageBody({
  host,
  remote,
  id,
  vm,
  section,
  subParam,
  go,
  onBack,
  statusRingsOverride,
}: {
  host: ReturnType<typeof useCoreHost>;
  remote: Remote;
  id: string;
  vm: MachineSettingsViewModel;
  section?: string;
  subParam?: string;
  go: Go;
  onBack: () => void;
  statusRingsOverride?: ReturnType<typeof useMachineStatusView>["rings"];
}) {
  return (
    <MachineSettingsScreenView
      id={id}
      vm={vm}
      section={section}
      subParam={subParam}
      go={go}
      onBack={onBack}
      onRetrySettings={() => host.machineSettingsOpen(id)}
      onSelectAgent={(a) => host.machineSettingsSelectAgent(id, a)}
      onToggleAgent={(a, enabled) => host.toggleMachineAgent(id, a, enabled)}
      onUpdateAgentDefaults={(a, p) => host.updateMachineAgentDefaults(id, a, p)}
      onUpdateDaemonSettings={(p) => host.updateMachineDaemonSettings(id, p)}
      statusRingsOverride={statusRingsOverride}
      directOpenDefault={remote.demoFlag("diagsheet")}
      renderDirectSheet={(close) => (
        <DirectSettingsSheet remote={remote} id={id} connection={vm.connection} onClose={close} />
      )}
      deviceActionsSlot={<MachineDeviceActions remote={remote} id={id} mgmt={vm.management} go={go} />}
    />
  );
}

function MachinePageOverview(props: Omit<Parameters<typeof MachinePageBody>[0], "statusRingsOverride">) {
  const statusVm = useMachineStatusView(props.host, props.id, MachinePollMode.OVERVIEW);
  return <MachinePageBody {...props} statusRingsOverride={statusVm.rings} />;
}

export function MachinePage({
  remote,
  id,
  section,
  subParam,
  go,
  onBack,
}: {
  remote: Remote;
  id: string;
  section?: string;
  subParam?: string;
  go: Go;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useMachineSettingsView(host, id);
  useDeviceActionSucceeded(id, vm.management?.action?.succeededSeq, onBack);

  if (section === "storage") {
    return (
      <MachinePageBody
        host={host}
        remote={remote}
        id={id}
        vm={vm}
        section={section}
        subParam={subParam}
        go={go}
        onBack={onBack}
      />
    );
  }
  return (
    <MachinePageOverview
      host={host}
      remote={remote}
      id={id}
      vm={vm}
      section={section}
      subParam={subParam}
      go={go}
      onBack={onBack}
    />
  );
}
