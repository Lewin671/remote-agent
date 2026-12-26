import { Fragment, useLayoutEffect, useState, type ReactNode } from "react";
import * as l10n from "../../i18n";
import { t } from "../../i18n";
import { AgentMark } from "../../agent-mark";
import { MachineStatusDot } from "../../gen/remoteagent/core/v1/machine_view_pb";
import {
  MachineAlertKind,
  MachineCardAppearance,
  MachineCardMetaIcon,
  PalettePreference,
  type MachineListCardView,
  type PaletteChoiceView,
  type SettingsViewModel,
} from "../../gen/remoteagent/core/v1/settings_view_pb";
import {
  ExitIntentKind,
  RunningSendPreference,
  ThemePreference,
  routeForMachineSettings,
  useAppRootView,
  useCoreHost,
  useSettingsView,
  type CoreHost,
  type Go,
} from "../../core/host";
import { renderText as fmt } from "../../core/text";
import { ChevronLeft, ChevronRight, DiskIcon, Laptop, LoaderCircle, Plus, Zap } from "../../icons";
import type { Remote } from "../../remote";
import { RejoinButton } from "../../Rejoin";
import { Banner, GlassButton, Segmented } from "../../ui";
import { applyUpdate, useUpdate } from "../../update";
import { ConnCheck } from "../ConnCheck";
import { StatusDotMark } from "../MachineSettings";

const ADD_DEVICE_ROUTE = "settings/add-device";
const ROW_NAME_CLS = "row-name";
const MC_TAG_CLS = "mc-tag";
const DEV_VERSION_TOKEN = "dev.";

function PaletteSwatches({
  choices = [],
  heading,
  onSelect,
}: {
  choices?: readonly PaletteChoiceView[];
  heading: string;
  onSelect?: (palette: PalettePreference) => void;
}) {
  return (
    <div className="pal-swatches" role="radiogroup" aria-label={heading}>
      {choices.map((c) => {
        const btnClass = c.selected ? "pal-swatch on" : "pal-swatch";
        const dotClass = `pal-dot pal-${c.id}`;
        const spoken = fmt(c.label);
        return (
          <button
            key={c.id}
            type="button"
            role="radio"
            aria-checked={c.selected}
            data-palette-choice={c.id}
            className={btnClass}
            onClick={() => onSelect?.(c.palette)}
            aria-label={spoken}
            title={spoken}
          >
            <i className={dotClass} aria-hidden="true" />
          </button>
        );
      })}
    </div>
  );
}

// Before the first paint: until the core knows them, the page would show its defaults for a frame.
function SyncClientEffects({ remote }: { remote: Remote }) {
  const host = useCoreHost(remote);
  const update = useUpdate();

  useLayoutEffect(() => {
    host.syncBrowserPrefs();
  }, [host]);

  useLayoutEffect(() => {
    const ver = versionText(import.meta.env.VITE_PRODUCT_VERSION, import.meta.env.VITE_BUILD_COMMIT);
    const readyVer = update === "ready" ? "next" : "";
    const failMsg = update === "failed" ? l10n.t("settings.could_not_download_retry_later") : "";
    host.reportClientUpdateState({
      currentVersion: ver,
      checking: update === "checking",
      latest: update === "latest",
      availableVersion: readyVer,
      downloadedVersion: readyVer,
      errorMessage: failMsg,
    });
  }, [host, update]);

  return null;
}

function machineMetaSegments(m: MachineListCardView) {
  const out: { icon: MachineCardMetaIcon; txt: string }[] = [];
  for (const seg of m.metaSegments) {
    const txt = fmt(seg.text);
    if (txt) out.push({ icon: seg.icon, txt });
  }
  return out;
}

function MachineCard({ m, go }: { m: MachineListCardView; go: Go }) {
  const host = routeForMachineSettings(m.machineId);
  const cardClass =
    m.appearance === MachineCardAppearance.REMOVED
      ? "mc is-rem"
      : m.appearance === MachineCardAppearance.OFFLINE || m.dimmed
        ? "mc is-off"
        : "mc";
  const disambigA11y = fmt(m.disambiguatorA11y) || undefined;
  const segments = machineMetaSegments(m);
  const hasMeta = m.statusDot !== MachineStatusDot.UNSPECIFIED || segments.length !== 0;
  return (
    <button type="button" className={cardClass} onClick={() => go(host)}>
      <span className="mc-hd">
        <span className="mc-title-wrap">
          <span className="mc-name" title={m.name}>{m.name}</span>
          {m.disambiguator && (
            <span className={MC_TAG_CLS} aria-label={disambigA11y}>{m.disambiguator}</span>
          )}
        </span>
        <ChevronRight className="chev" />
      </span>
      {hasMeta && (
        <span className="mc-meta">
          {m.statusDot !== MachineStatusDot.UNSPECIFIED && (
            <StatusDotMark dot={m.statusDot} fallback="off" />
          )}
          {segments.map((seg, idx) => {
            const showSep = idx !== 0 && Boolean(m.metaSeparator);
            return (
              <Fragment key={idx}>
                {showSep && <span aria-hidden={true}>{m.metaSeparator}</span>}
                {seg.icon === MachineCardMetaIcon.DIRECT ? (
                  <span className="mc-direct">
                    <Zap />
                    <span>{seg.txt}</span>
                  </span>
                ) : (
                  <span>{seg.txt}</span>
                )}
              </Fragment>
            );
          })}
        </span>
      )}
      {m.alerts.map((alert, idx) => (
        <span key={idx} className="mc-alert">
          {alert.kind === MachineAlertKind.DISK_LOW && <DiskIcon />}
          <span>{fmt(alert.text)}</span>
        </span>
      ))}
      {m.quotaItems.length > 0 && (
        <span className="mc-quotas">
          {m.quotaItems.map((q) => {
            const pct = Math.max(0, Math.min(100, q.remainingPercent));
            const barCls = q.warn ? "mc-bar warn" : "mc-bar";
            return (
              <span key={q.agent} className="mc-qt">
                <span className="l">
                  <span className="cli">
                    <AgentMark agent={q.agent} named />
                    <span>{q.agentName}</span>
                  </span>
                  <span className={q.warn ? "val warn" : "val"}>{fmt(q.valueText)}</span>
                </span>
                <span className={barCls}>
                  <i style={{ width: `${pct}%` }} />
                </span>
              </span>
            );
          })}
        </span>
      )}
    </button>
  );
}

export function SettingsScreenView({
  vm,
  go,
  onBack,
  onCheckForUpdates,
  onApplyUpdate = applyUpdate,
  onSetTheme,
  onSetPalette,
  onSetRunningSend,
  onAddDevice,
  onOpenConnCheck,
  onOpenLeave,
  syncEffectsSlot,
  overlaysSlot,
}: {
  vm: SettingsViewModel;
  go: Go;
  onBack?: () => void;
  onCheckForUpdates: () => void;
  onApplyUpdate?: () => void;
  onSetTheme: (theme: ThemePreference) => void;
  onSetPalette?: (palette: PalettePreference) => void;
  onSetRunningSend?: (mode: RunningSendPreference) => void;
  onAddDevice?: () => void;
  onOpenConnCheck?: () => void;
  onOpenLeave?: () => void;
  syncEffectsSlot?: ReactNode;
  overlaysSlot?: ReactNode;
}) {
  const notifSummary = fmt(vm.notifications?.summaryText);
  const notifWarn = !!vm.notifications?.summaryWarn;
  const clientsSummary = fmt(vm.clientsSummaryText);
  const secSummary = fmt(vm.security?.summaryText);
  const machineCount = fmt(vm.machineCountText);
  const addHint = fmt(vm.addDeviceHint);
  const recoveryBanner = fmt(vm.recoveryBannerText);
  const clockSkewBanner = vm.clockSkewed ? fmt(vm.clockSkewBannerText) : "";
  const unlinkedBanner = vm.unlinked ? fmt(vm.unlinkedBannerText) : "";

  const hasUpdate = !!vm.update?.hasUpdate;
  const checking = !!vm.update?.checking;
  const currentVersion =
    vm.update?.currentVersion ||
    versionText(import.meta.env.VITE_PRODUCT_VERSION, import.meta.env.VITE_BUILD_COMMIT);
  const updateError = fmt(vm.update?.errorText);
  const updateStatus = fmt(vm.update?.statusText);
  const addClick = onAddDevice ?? (() => go(ADD_DEVICE_ROUTE));
  const emptyBody = fmt(vm.emptyMachinesBody);
  const emptyNote = emptyBody || (!vm.canAddDevice ? addHint : "");
  let versionDetail: ReactNode = updateStatus;
  if (checking) {
    versionDetail = (
      <>
        <LoaderCircle />
        {" "}
        {updateStatus || l10n.t("settings.checking")}
      </>
    );
  } else if (updateError) {
    versionDetail = <span className="red-txt">{updateError}</span>;
  }

  return (
    <div className="body set settings">
      {syncEffectsSlot}
      {onBack && (
        <div className="tbar">
          <GlassButton label={t("common.back")} onClick={onBack}>
            <ChevronLeft />
          </GlassButton>
        </div>
      )}
      <div className="large"><h3>{l10n.t("common.settings")}</h3></div>

      {(recoveryBanner || clockSkewBanner || unlinkedBanner) && (
        <div className="set-banners">
          {recoveryBanner && (
            <Banner
              kind="warn"
              action={vm.recoveryPending && vm.isManager ? l10n.t("dock.handle") : undefined}
              onAction={vm.recoveryPending && vm.isManager ? () => go("settings/security") : undefined}
            >
              {recoveryBanner}
            </Banner>
          )}
          {clockSkewBanner && (
            <Banner kind="warn">{clockSkewBanner}</Banner>
          )}
          {unlinkedBanner && (
            <Banner>{unlinkedBanner}</Banner>
          )}
        </div>
      )}

      {/* Group 1: Computers */}
      <div className="label">
        <span>{l10n.t("settings.section_computers")}</span>
        {machineCount && <span className="lbl-meta">{machineCount}</span>}
      </div>
      {vm.machines.length === 0 ? (
        <div className="set-empty-card" data-late={vm.machinesLoading ? "1" : undefined}>
          <div className="empty-hd">
            <Laptop />
            <b>{fmt(vm.emptyMachinesText) || l10n.t("settings.empty_computers_title")}</b>
          </div>
          {emptyNote && <p>{emptyNote}</p>}
          {!vm.machinesLoading && vm.canAddDevice && (
            <button type="button" className="pri-btn" onClick={addClick}>
              <Plus />
              <span>{l10n.t("settings.add_first_computer")}</span>
            </button>
          )}
        </div>
      ) : (
        <>
          <div className={"mc-grid" + (vm.machines.length >= 2 ? " multi" : "")}>
            {vm.machines.map((m) => (
              <MachineCard key={m.machineId} m={m} go={go} />
            ))}
          </div>
          {vm.canAddDevice && (
            <button type="button" className="addrow" onClick={addClick}>
              <Plus />
              <span>{l10n.t("settings.add_device_item")}</span>
            </button>
          )}
          {!vm.canAddDevice && addHint && <div className="gf">{addHint}</div>}
        </>
      )}

      {/* Group 2: This Device (Notifications, Appearance) */}
      <div className="label"><span>{l10n.t("settings.section_this_device")}</span></div>
      <div className="grp">
        <button type="button" className="row" onClick={() => go("settings/notifications")}>
          <span className={ROW_NAME_CLS}>{l10n.t("settings.notifications_title")}</span>
          {notifSummary && (
            <span className={"v" + (notifWarn ? " warn-txt" : "")}>{notifSummary}</span>
          )}
          <ChevronRight className="chev" />
        </button>
        <div className="row">
          <span className={ROW_NAME_CLS}>{l10n.t("settings.appearance")}</span>
          <ThemeSeg value={vm.appearance?.theme ?? ThemePreference.AUTO} onChange={onSetTheme} />
        </div>
        <div className="row pal-row">
          <span className={ROW_NAME_CLS}>{fmt(vm.appearance?.paletteRowLabel)}</span>
          <PaletteSwatches
            choices={vm.appearance?.paletteChoices}
            heading={fmt(vm.appearance?.paletteRowLabel)}
            onSelect={onSetPalette}
          />
        </div>
        <div className="row">
          <span className={ROW_NAME_CLS}>{l10n.t("settings.running_send")}</span>
          <RunningSendSeg
            value={vm.runningSendMode || RunningSendPreference.STEER}
            onChange={(mode) => onSetRunningSend?.(mode)}
          />
        </div>
      </div>

      {/* Group 3: Account & Devices (Clients, Security, Server & Connection) */}
      <div className="label"><span>{l10n.t("settings.section_account_and_devices")}</span></div>
      <div className="grp">
        <button type="button" className="row" onClick={() => go("settings/clients")}>
          <span className={ROW_NAME_CLS}>{l10n.t("settings.clients_title")}</span>
          {clientsSummary && (
            <span className={"v" + (vm.clientsSummaryWarn ? " warn-txt" : "")}>{clientsSummary}</span>
          )}
          <ChevronRight className="chev" />
        </button>
        <button type="button" className="row" onClick={() => go("settings/security")}>
          <span className={ROW_NAME_CLS}>{l10n.t("security.account_security")}</span>
          {secSummary && <span className={"v" + (vm.security?.recoveryPending ? " warn-txt" : "")}>{secSummary}</span>}
          <ChevronRight className="chev" />
        </button>
        <button type="button" className="row" onClick={onOpenConnCheck}>
          <span className={ROW_NAME_CLS}>{l10n.t("settings.server_and_connection")}</span>
          <span className="v">
            <StatusDotMark dot={vm.connCheck?.settingsDot ?? MachineStatusDot.UNSPECIFIED} />
            <span className="vt">{vm.connCheck?.serverHost ?? ""}</span>
          </span>
          <ChevronRight className="chev" />
        </button>
      </div>

      {/* Group 4: About (Version, Open-Source Licenses) */}
      <div className="label"><span>{l10n.t("settings.about")}</span></div>
      <div className="grp">
        {hasUpdate ? (
          <button type="button" className="row" onClick={onApplyUpdate}>
            <span className={ROW_NAME_CLS}>
              <span>{l10n.t("settings.version_label")}</span>
              <small>{l10n.t("home.update_ready")}</small>
            </span>
            <span className="v act-txt">{l10n.t("common.reload")}</span>
            <ChevronRight className="chev" />
          </button>
        ) : (
          <button
            type="button"
            className="row"
            disabled={checking}
            onClick={onCheckForUpdates}
            aria-label={l10n.t("settings.check_for_updates")}
          >
            <span className={ROW_NAME_CLS}>
              <span>{l10n.t("settings.version_label")}</span>
              {(checking || updateError || updateStatus) && <small>{versionDetail}</small>}
            </span>
            <span className="v mono">{currentVersion}</span>
            <ChevronRight className="chev" />
          </button>
        )}
        <button type="button" className="row" onClick={() => go("settings/licenses")}>
          <span className={ROW_NAME_CLS}>{l10n.t("settings.open_source_licenses")}</span>
          <ChevronRight className="chev" />
        </button>
      </div>

      {/* Bottom Separated Danger Group */}
      {vm.canExitAccount && (
        <div className="grp mt">
          <button type="button" className="row danger" onClick={onOpenLeave}>
            <span className={ROW_NAME_CLS}>{l10n.t("settings.exit_and_delete_local_keys")}</span>
          </button>
        </div>
      )}

      {overlaysSlot}
    </div>
  );
}

export function Settings({ remote, go, onBack }: { remote: Remote; go: Go; onBack?: () => void }) {
  const host = useCoreHost(remote);
  const vm = useSettingsView(host);
  const [checking, setChecking] = useState(false);

  return (
    <SettingsScreenView
      vm={vm}
      go={go}
      onBack={onBack}
      onCheckForUpdates={() => host.checkForUpdates()}
      onSetTheme={(theme) => host.setAppearancePref(theme)}
      onSetPalette={(palette) => host.setPalettePref(palette)}
      onSetRunningSend={(mode) => host.setRunningSendPref(mode)}
      onOpenConnCheck={() => setChecking(true)}
      onOpenLeave={() => host.exitRequest(ExitIntentKind.LEAVE_ACCOUNT, remote.account.server)}
      syncEffectsSlot={<SyncClientEffects remote={remote} />}
      overlaysSlot={checking ? <ConnCheck remote={remote} onClose={() => setChecking(false)} /> : undefined}
    />
  );
}

export function RemovedScreen({ host, remote }: { host: CoreHost; remote?: Remote }) {
  const root = useAppRootView(host);
  const vm = root.removed;
  const server = vm?.server || root.server || remote?.account.server || "";
  const verifyResult = fmt(vm?.verifyResultText);
  return (
    <div className="center">
      <div className="gone">
        <div className="et">{fmt(vm?.title)}</div>
        <p className="muted">{fmt(vm?.body)}</p>
        <RejoinButton host={host} server={server}>{l10n.t("settings.rejoin_account")}</RejoinButton>
        {vm?.canRetryLogin && (
          <button className="btn" onClick={() => host.retryLogin()}>
            {l10n.t("session.try_again")}
          </button>
        )}
        <p className="muted small">
          {l10n.t("settings.the_account_keys_in_this_browser_will_be_deleted")}
        </p>
        {vm?.hasPendingOp && (
          <button
            className="link mid"
            disabled={!vm.canVerifyPending}
            onClick={() => host.appRootVerifyPendingOp()}
          >
            {fmt(vm.verifyPendingLabel)}
          </button>
        )}
        {verifyResult && <p className="muted small">{verifyResult}</p>}
      </div>
    </div>
  );
}

export function versionText(version: string, commit?: string): string {
  const hash = commit && !version.includes(DEV_VERSION_TOKEN) ? commit.slice(0, 7) : "";
  return hash ? `${version} · ${hash}` : version;
}

function ThemeSeg({ value, onChange }: { value: ThemePreference; onChange: (t: ThemePreference) => void }) {
  return (
    <Segmented
      radio
      label={l10n.t("settings.appearance")}
      value={value}
      onChange={onChange}
      options={[
        { value: ThemePreference.AUTO, label: l10n.t("settings.theme_auto") },
        { value: ThemePreference.LIGHT, label: l10n.t("settings.light") },
        { value: ThemePreference.DARK, label: l10n.t("settings.dark") },
      ]}
    />
  );
}

function RunningSendSeg({
  value,
  onChange,
}: {
  value: RunningSendPreference;
  onChange: (mode: RunningSendPreference) => void;
}) {
  return (
    <Segmented
      radio
      label={l10n.t("settings.running_send")}
      value={value}
      onChange={onChange}
      options={[
        { value: RunningSendPreference.STEER, label: l10n.t("settings.running_send_steer") },
        { value: RunningSendPreference.QUEUE, label: l10n.t("settings.running_send_queue") },
      ]}
    />
  );
}
