import { Fragment, useEffect, useRef, useState, type ReactNode } from "react";
import * as l10n from "../i18n";
import { t } from "../i18n";
import { AgentMark } from "../agent-mark";
import { DeviceKind } from "../gen/remoteagent/v1/relay_pb";
import {
  MachineStatusDot,
  QuotaBannerSeverity,
  QuotaTone,
  type QuotaCliSection,
  type QuotaRowView,
  type QuotaViewModel,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import { BannerAction } from "../gen/remoteagent/core/v1/home_view_pb";
import {
  ClientIconKind,
  MachineAlertKind,
  MachineCardAppearance,
  MachineCardMetaIcon,
  PalettePreference,
  type ClientDetailViewModel,
  type ClientRowView,
  type DevicesViewModel,
  type MachineListCardView,
  type NotificationsView,
  type PaletteChoiceView,
  type SettingsViewModel,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import {
  ExitIntentKind,
  PushRegistrationState,
  RunningSendPreference,
  ThemePreference,
  routeForMachineSettings,
  useAppRootView,
  useClientDetailView,
  useCoreHost,
  useDevicesView,
  useQuotaView,
  useSettingsView,
  type CoreHost,
  type Go,
} from "../core/host";
import { renderText as textOf } from "../core/text";
import type { Remote } from "../remote";
import { getPalette, PALETTES, setPalette, type Palette } from "../theme";
import { DeviceActions, useDeviceActionSucceeded } from "./DeviceManagement";
import { RejoinButton } from "../Rejoin";
import { applyUpdate, useUpdate } from "../update";
import { Banner, GlassButton, NavBar, Segmented, Sheet, Switch } from "../ui";
import { ConnCheck } from "./ConnCheck";
import { Globe as LGlobe, Smartphone as LSmartphone, Tablet as LTablet } from "lucide-react";
import {
  ChevronLeft,
  ChevronRight,
  DiskIcon,
  icon,
  Laptop,
  LoaderCircle,
  Plus,
  Zap,
} from "../icons";

const Globe = icon(LGlobe);
const Smartphone = icon(LSmartphone);
const Tablet = icon(LTablet);
import { StatusDotMark } from "./MachineSettings";

export {
  AttachmentStorageScreenView,
  MachinePage,
  MachineSettingsScreenView,
} from "./MachineSettings";
export { LicensesPage } from "./Licenses";

const renderText = textOf;

const PALETTE_PREF_BY_ID: Record<Palette, PalettePreference> = {
  blue: PalettePreference.BLUE,
  teal: PalettePreference.TEAL,
  green: PalettePreference.GREEN,
  gray: PalettePreference.GRAY,
  wine: PalettePreference.WINE,
};

function paletteNameFor(id: Palette): string {
  switch (id) {
    case "teal":
      return l10n.t("settings.palette_teal");
    case "green":
      return l10n.t("settings.palette_green");
    case "gray":
      return l10n.t("settings.palette_gray");
    case "wine":
      return l10n.t("settings.palette_wine");
    default:
      return l10n.t("settings.palette_blue");
  }
}

function isValidPaletteId(id: string): id is Palette {
  return (PALETTES as readonly string[]).includes(id);
}

function PaletteSwatches({
  choices,
  selectedPref,
  heading,
  onSelect,
}: {
  choices?: readonly PaletteChoiceView[];
  selectedPref?: PalettePreference;
  heading: string;
  onSelect: (palette: PalettePreference, id: Palette) => void;
}) {
  const activeLocal = getPalette();
  const resolved =
    choices && choices.length > 0
      ? choices.map((c) => {
          const id: Palette = isValidPaletteId(c.id) ? c.id : PALETTES[0];
          return {
            id,
            palette: c.palette,
            spoken: textOf(c.label) || paletteNameFor(id),
            selected: c.selected,
          };
        })
      : PALETTES.map((id) => {
          const pref = PALETTE_PREF_BY_ID[id];
          const sel =
            selectedPref !== undefined && selectedPref !== PalettePreference.UNSPECIFIED
              ? selectedPref === pref
              : activeLocal === id;
          return {
            id,
            palette: pref,
            spoken: paletteNameFor(id),
            selected: sel,
          };
        });
  return (
    <div className="pal-swatches" role="radiogroup" aria-label={heading}>
      {resolved.map((c) => {
        const btnCls = c.selected ? ["pal-swatch", "on"].join(" ") : "pal-swatch";
        const dotCls = ["pal-dot", "pal-" + c.id].join(" ");
        return (
          <button
            key={c.id}
            type="button"
            role="radio"
            aria-checked={c.selected}
            data-palette-choice={c.id}
            className={btnCls}
            onClick={() => {
              onSelect(c.palette, c.id);
            }}
            aria-label={c.spoken}
            title={c.spoken}
          >
            <i className={dotCls} aria-hidden="true" />
          </button>
        );
      })}
    </div>
  );
}

const QUOTA_ERR_CLASS = "gf red";
const QUOTA_ROW_CLASS = "qrow";

function quotaRowClass(tone: QuotaTone): string {
  switch (tone) {
    case QuotaTone.WARN: return "qrow warn";
    case QuotaTone.FULL: return "qrow full";
    case QuotaTone.STALE: return "qrow stale";
    default: return QUOTA_ROW_CLASS;
  }
}

function bannerKind(sev: QuotaBannerSeverity): "warn" | "err" {
  return sev === QuotaBannerSeverity.FULL ? "err" : "warn";
}

const CLIENT_ICONS: Partial<Record<ClientIconKind, typeof Globe>> = {
  [ClientIconKind.TABLET]: Tablet,
  [ClientIconKind.BROWSER]: Globe,
  [ClientIconKind.DESKTOP]: Laptop,
};

function ClientIcon({ kind }: { kind: ClientIconKind }) {
  const Icon = CLIENT_ICONS[kind] ?? Smartphone;
  return <Icon />;
}

function SyncClientEffects({ remote }: { remote: Remote }) {
  const host = useCoreHost(remote);
  const update = useUpdate();

  useEffect(() => {
    host.syncBrowserPrefs();
  }, [host]);

  useEffect(() => {
    const ver = versionText(import.meta.env.VITE_PRODUCT_VERSION, import.meta.env.VITE_BUILD_COMMIT);
    host.reportClientUpdateState({
      currentVersion: ver,
      checking: update === "checking",
      latest: update === "latest",
      availableVersion: update === "ready" ? "next" : "",
      downloadedVersion: update === "ready" ? "next" : "",
      errorMessage: update === "failed" ? l10n.t("settings.could_not_download_retry_later") : "",
    });
  }, [host, update]);

  return null;
}

function machineMetaSegments(m: MachineListCardView) {
  const out: { icon: MachineCardMetaIcon; txt: string }[] = [];
  for (const seg of m.metaSegments) {
    const txt = renderText(seg.text);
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
  const disambigA11y = renderText(m.disambiguatorA11y) || undefined;
  const segments = machineMetaSegments(m);
  const hasMeta = m.statusDot !== MachineStatusDot.UNSPECIFIED || segments.length !== 0;
  return (
    <button type="button" className={cardClass} onClick={() => go(host)}>
      <span className="mc-hd">
        <span className="mc-title-wrap">
          <span className="mc-name" title={m.name}>{m.name}</span>
          {m.disambiguator && (
            <span className="mc-tag" aria-label={disambigA11y}>{m.disambiguator}</span>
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
          <span>{renderText(alert.text)}</span>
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
                  <span className={q.warn ? "val warn" : "val"}>{renderText(q.valueText)}</span>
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
  const notifSummary = renderText(vm.notifications?.summaryText);
  const notifWarn = !!vm.notifications?.summaryWarn;
  const clientsSummary = renderText(vm.clientsSummaryText);
  const secSummary = renderText(vm.security?.summaryText);
  const machineCount = renderText(vm.machineCountText);
  const addHint = renderText(vm.addDeviceHint);
  const recoveryBanner = renderText(vm.recoveryBannerText);
  const clockSkewBanner = vm.clockSkewed ? renderText(vm.clockSkewBannerText) : "";
  const unlinkedBanner = vm.unlinked ? renderText(vm.unlinkedBannerText) : "";

  const hasUpdate = !!vm.update?.hasUpdate;
  const checking = !!vm.update?.checking;
  const currentVersion =
    vm.update?.currentVersion ||
    versionText(import.meta.env.VITE_PRODUCT_VERSION, import.meta.env.VITE_BUILD_COMMIT);
  const updateError = renderText(vm.update?.errorText);
  const updateStatus = renderText(vm.update?.statusText);
  const addClick = onAddDevice ?? (() => go("settings/add-device"));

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
            <Banner kind="warn">{unlinkedBanner}</Banner>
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
            <b>{renderText(vm.emptyMachinesText) || l10n.t("settings.empty_computers_title")}</b>
          </div>
          {renderText(vm.emptyMachinesBody) ? (
            <p>{renderText(vm.emptyMachinesBody)}</p>
          ) : (
            !vm.canAddDevice && addHint && <p>{addHint}</p>
          )}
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
          <span className="row-name">{l10n.t("settings.notifications_title")}</span>
          {notifSummary && (
            <span className={"v" + (notifWarn ? " warn-txt" : "")}>{notifSummary}</span>
          )}
          <ChevronRight className="chev" />
        </button>
        <div className="row">
          <span className="row-name">{l10n.t("settings.appearance")}</span>
          <ThemeSeg value={vm.appearance?.theme ?? ThemePreference.AUTO} onChange={onSetTheme} />
        </div>
        <div className="row pal-row">
          <span className="row-name">{textOf(vm.appearance?.paletteRowLabel) || l10n.t("settings.palette")}</span>
          <PaletteSwatches
            choices={vm.appearance?.paletteChoices}
            selectedPref={vm.appearance?.palette}
            heading={textOf(vm.appearance?.paletteRowLabel) || l10n.t("settings.palette")}
            onSelect={(pal, id) => {
              if (onSetPalette) {
                onSetPalette(pal);
              } else {
                setPalette(id);
              }
            }}
          />
        </div>
        <div className="row">
          <span className="row-name">{l10n.t("settings.running_send")}</span>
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
          <span className="row-name">{l10n.t("settings.clients_title")}</span>
          {clientsSummary && (
            <span className={"v" + (vm.clientsSummaryWarn ? " warn-txt" : "")}>{clientsSummary}</span>
          )}
          <ChevronRight className="chev" />
        </button>
        <button type="button" className="row" onClick={() => go("settings/security")}>
          <span className="row-name">{l10n.t("security.account_security")}</span>
          {secSummary && <span className={"v" + (vm.security?.recoveryPending ? " warn-txt" : "")}>{secSummary}</span>}
          <ChevronRight className="chev" />
        </button>
        <button type="button" className="row" onClick={onOpenConnCheck}>
          <span className="row-name">{l10n.t("settings.server_and_connection")}</span>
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
            <span className="row-name">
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
            aria-label={l10n.t("settings.check_for_updates")}
            onClick={onCheckForUpdates}
          >
            <span className="row-name">
              <span>{l10n.t("settings.version_label")}</span>
              {(checking || updateError || updateStatus) && (
                <small>
                  {checking ? (
                    <>
                      <LoaderCircle />
                      {" "}
                      {updateStatus || l10n.t("settings.checking")}
                    </>
                  ) : updateError ? (
                    <span className="red-txt">{updateError}</span>
                  ) : (
                    updateStatus
                  )}
                </small>
              )}
            </span>
            <span className="v mono">{currentVersion}</span>
            <ChevronRight className="chev" />
          </button>
        )}
        <button type="button" className="row" onClick={() => go("settings/licenses")}>
          <span className="row-name">{l10n.t("settings.open_source_licenses")}</span>
          <ChevronRight className="chev" />
        </button>
      </div>

      {/* Bottom Separated Danger Group */}
      {vm.canExitAccount && (
        <div className="grp mt">
          <button type="button" className="row danger" onClick={onOpenLeave}>
            <span className="row-name">{l10n.t("settings.exit_and_delete_local_keys")}</span>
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

function PushBanners({
  notif,
  help,
  onHelp,
  onEnableAttention,
  onRetryPush,
}: {
  notif?: NotificationsView;
  help: boolean;
  onHelp: () => void;
  onEnableAttention: () => void;
  onRetryPush: () => void;
}) {
  if (!notif || notif.banners.length === 0) return null;
  return (
    <>
      {notif.banners.map((b, i) => {
        const showHelp = help && b.action === BannerAction.SHOW_HELP && !!b.helpText;
        const body = renderText(showHelp ? b.helpText : b.text);
        const actionLabel = showHelp ? undefined : renderText(b.actionLabel) || undefined;
        const kind: "" | "warn" | "err" = b.errorTone ? "err" : b.warnTone ? "warn" : "";
        const onAction = b.actionDisabled || showHelp
          ? undefined
          : b.action === BannerAction.SHOW_HELP
            ? onHelp
            : b.action === BannerAction.ENABLE_ATTENTION
              ? onEnableAttention
              : b.action === BannerAction.RETRY_PUSH
                ? onRetryPush
                : undefined;
        return (
          <div className="set-banners" key={i}>
            <Banner kind={kind} action={actionLabel} onAction={onAction}>
              {body}
            </Banner>
          </div>
        );
      })}
    </>
  );
}

/** 通知设置二级页 (`settings/notifications`). */
export function NotificationsScreenView({
  notif,
  onBack,
  onSetNotificationPref,
  onEnablePushNotifications,
}: {
  notif?: NotificationsView;
  onBack: () => void;
  onSetNotificationPref: (patch: { notifyAttention?: boolean; notifyTurnEnded?: boolean; notifyScheduled?: boolean }) => void;
  onEnablePushNotifications: () => void;
}) {
  const [help, setHelp] = useState(false);
  const swEnabled = !!notif?.switchesEnabled;
  const keepChecked = swEnabled || notif?.pushState === PushRegistrationState.REGISTERING;

  return (
    <div className="page set">
      <NavBar
        onBack={onBack}
        title={l10n.t("settings.notifications_title")}
        sub={l10n.t("settings.notifications_subtitle")}
      />
      <div className="body set">
        <PushBanners
          notif={notif}
          help={help}
          onHelp={() => setHelp(true)}
          onEnableAttention={() => onSetNotificationPref({ notifyAttention: true })}
          onRetryPush={onEnablePushNotifications}
        />

        <div className="label">{l10n.t("settings.notifications_group_alerts")}</div>
        <div className="grp">
          <div className="row col-sw">
            <span className="row-name">
              <b>{l10n.t("settings.when_i_need_to_act")}</b>
              <small>{l10n.t("settings.notifications_when_i_need_to_act_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyAttention}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyAttention: v })}
              label={l10n.t("settings.when_i_need_to_act")}
            />
          </div>
          <div className="row col-sw">
            <span className="row-name">
              <b>{l10n.t("settings.when_a_turn_ends")}</b>
              <small>{l10n.t("settings.notifications_when_a_turn_ends_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyTurnEnded}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyTurnEnded: v })}
              label={l10n.t("settings.when_a_turn_ends")}
            />
          </div>
          <div className="row col-sw">
            <span className="row-name">
              <b>{l10n.t("settings.scheduled_task_results")}</b>
              <small>{l10n.t("settings.notifications_scheduled_results_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyScheduled}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyScheduled: v })}
              label={l10n.t("settings.scheduled_task_results")}
            />
          </div>
        </div>
        <div className="gf">{l10n.t("settings.notifications_security_footer")}</div>
      </div>
    </div>
  );
}

export function NotificationsPage({ remote, onBack }: { remote: Remote; onBack: () => void }) {
  const host = useCoreHost(remote);
  const vm = useSettingsView(host);
  useEffect(() => {
    host.syncBrowserPrefs();
  }, [host]);
  return (
    <NotificationsScreenView
      notif={vm.notifications}
      onBack={onBack}
      onSetNotificationPref={(patch) => host.setNotificationPref(patch)}
      onEnablePushNotifications={() => host.enablePushNotifications()}
    />
  );
}

/** 纯客户端列表二次页 (`settings/clients` / `#/devices`). */
export function ClientsScreenView({
  vm,
  go,
  onBack,
  onRetry,
  unfinishedSlot,
  managementStandaloneSlot,
}: {
  vm: DevicesViewModel;
  go: Go;
  onBack: () => void;
  onRetry: () => void;
  unfinishedSlot?: ReactNode;
  managementStandaloneSlot?: ReactNode;
}) {
  const hintText = renderText(vm.errorText);
  const actionError = renderText(vm.deviceAction?.errorText);
  const actionDone = renderText(vm.deviceAction?.succeededText);
  const clientCountText = renderText(vm.clientCountText);
  const clientsGroupLabel = renderText(vm.clientsGroupLabel);
  const unfinishedGroupLabel = renderText(vm.unfinishedGroupLabel);
  const unfinishedHint = renderText(vm.unfinishedGroupHint);
  return (
    <div className="page set">
      <NavBar
        onBack={onBack}
        title={l10n.t("settings.clients_title")}
      />
      <div className="body set">
        {actionError && <div className="set-banners"><Banner kind="err">{actionError}</Banner></div>}
        {actionDone && <div className="set-banners"><Banner kind="">{actionDone}</Banner></div>}
        {unfinishedSlot}
        {!unfinishedSlot && vm.unfinishedPairings.length > 0 && (
          <>
            <div className="label">{unfinishedGroupLabel}</div>
            <div className="grp">
              {vm.unfinishedPairings.map((d) => {
                const sub = renderText(d.subtitleText);
                const trailing = renderText(d.trailingText);
                return (
                  <div key={d.deviceId} className="row has-ic">
                    <span className="lead">{d.kind === DeviceKind.MACHINE ? <Laptop /> : <Smartphone />}</span>
                    <span className="row-name">
                      <b>{d.displayName || d.description || d.deviceId}</b>
                      {sub && <small>{sub}</small>}
                    </span>
                    {trailing && <span className={d.trailingWarning ? "v warn-txt" : "v"}>{trailing}</span>}
                  </div>
                );
              })}
            </div>
            <p className="gf">{unfinishedHint}</p>
          </>
        )}

        <div className="label">
          <span>{clientsGroupLabel}</span>
          {clientCountText && <span className="lbl-meta">{clientCountText}</span>}
        </div>
        <div className="grp">
          {(hintText || vm.loadFailed) && (
            <div className="row help">
              {hintText || l10n.t("settings.could_not_read_the_device_list")}
              <button type="button" className="link" onClick={onRetry}>
                {t("common.retry")}
              </button>
            </div>
          )}
          {vm.clients.map((c: ClientRowView) => {
            const sub = renderText(c.subtitleText);
            const trailing = renderText(c.trailingText);
            return (
              <button
                key={c.deviceId}
                type="button"
                className="row has-ic client"
                onClick={() => go("c/" + encodeURIComponent(c.deviceId))}
              >
                <span className="lead ico"><ClientIcon kind={c.iconKind} /></span>
                <span className="row-name client-info">
                  <b>{c.displayName || c.description || c.deviceId}</b>
                  {sub && <small>{sub}</small>}
                </span>
                <span className={c.trailingWarning ? "v warn-txt" : "v"}>{trailing}</span>
                <ChevronRight className="chev" />
              </button>
            );
          })}
          {vm.isManager && (
            <button type="button" className="row has-ic act" onClick={() => go("settings/add-device")}>
              <span className="lead"><Plus /></span>
              <span className="row-name">{l10n.t("settings.clients_add_client")}</span>
            </button>
          )}
        </div>
        {!vm.isManager && (managementStandaloneSlot ?? (renderText(vm.addDeviceHint) ? <p className="gf">{renderText(vm.addDeviceHint)}</p> : null))}
        <div className="gf">{l10n.t("settings.clients_footer_redesign")}</div>
      </div>
    </div>
  );
}

export function ClientsPage({
  remote,
  go,
  onBack,
}: {
  remote: Remote;
  go: Go;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useDevicesView(host);
  useEffect(() => {
    void remote.loadDevices(true);
    return () => host.clearDeviceAction("");
  }, [remote, host]);

  const unfinishedGroupLabel = renderText(vm.unfinishedGroupLabel);
  const unfinishedHint = renderText(vm.unfinishedGroupHint);
  const unfinishedSlot = vm.unfinishedPairings.length > 0 && (
    <>
      <div className="label">{unfinishedGroupLabel}</div>
      <p className="gf">{unfinishedHint}</p>
      {vm.unfinishedPairings.map((d) => {
        const sub = renderText(d.subtitleText);
        const trailing = renderText(d.trailingText);
        return (
          <div key={d.deviceId}>
            <div className="grp">
              <div className="row has-ic">
                <span className="lead">
                  {d.kind === DeviceKind.MACHINE ? <Laptop /> : <Smartphone />}
                </span>
                <span className="row-name">
                  <b>{d.kind === DeviceKind.MACHINE ? l10n.t("settings.computer") : l10n.t("security.client")}</b>
                  {sub && <small>{sub}</small>}
                </span>
                {trailing && <span className={d.trailingWarning ? "v warn-txt" : "v"}>{trailing}</span>}
              </div>
            </div>
            {d.canRemove && <DeviceActions remote={remote} id={d.deviceId} />}
          </div>
        );
      })}
    </>
  );

  return (
    <ClientsScreenView
      vm={vm}
      go={go}
      onBack={onBack}
      onRetry={() => void remote.loadDevices()}
      unfinishedSlot={unfinishedSlot}
    />
  );
}

export function ClientDetailScreenView({
  vm,
  onBack,
  onUpdateName,
  onClearRenameError,
  onOpenLeave,
  removeSlot,
}: {
  vm: ClientDetailViewModel;
  onBack: () => void;
  onUpdateName: (name: string, clear: boolean) => void;
  onClearRenameError?: () => void;
  onOpenLeave?: () => void;
  removeSlot?: ReactNode;
}) {
  const [renaming, setRenaming] = useState(false);
  const [draft, setDraft] = useState("");
  const wasSaving = useRef(false);
  const handledRenameSeq = useRef(vm.renameSuccessSeq);
  const renameSaving = vm.renameSaving;
  const renameError = renderText(vm.renameError);
  const closeRename = () => {
    setRenaming(false);
    onClearRenameError?.();
  };

  useEffect(() => {
    if (vm.renameSuccessSeq > handledRenameSeq.current) {
      handledRenameSeq.current = vm.renameSuccessSeq;
      setRenaming(false);
    } else if (wasSaving.current && !renameSaving && !renameError) {
      setRenaming(false);
    }
    wasSaving.current = renameSaving;
  }, [vm.renameSuccessSeq, renameSaving, renameError]);

  if (!vm.found) {
    const done = renderText(vm.management?.action?.succeededText);
    return (
      <div className="page set">
        <NavBar onBack={onBack} />
        {done ? (
          <div className="body set"><div className="set-banners"><Banner kind="">{done}</Banner></div></div>
        ) : (
          <div className="center muted" data-late={vm.loading ? "1" : undefined}>
            {renderText(vm.emptyText)}
          </div>
        )}
      </div>
    );
  }

  const title = vm.displayName || vm.defaultName || vm.description || vm.shortId;
  const sub = renderText(vm.roleLabel);

  return (
    <div className="page set">
      <NavBar onBack={onBack} title={title} sub={sub} />
      <div className="body set">
        <div className="label">{sub}</div>
        <div className="grp">
          {vm.showNameRow && (
            <button
              type="button"
              className="row"
              disabled={!vm.canRename || renameSaving}
              onClick={() => {
                if (!vm.canRename || renameSaving) return;
                onClearRenameError?.();
                setDraft(vm.customName);
                setRenaming(true);
              }}
            >
              <span className="row-name">{l10n.t("settings.name")}</span>
              <span className="v">{vm.customName || l10n.t("settings.unnamed")}</span>
              {vm.canRename && <ChevronRight className="chev" />}
            </button>
          )}
          {vm.canRestoreDefault && (
            <button
              type="button"
              className="row act"
              disabled={renameSaving}
              onClick={() => onUpdateName("", true)}
            >
              <span className="row-name">{l10n.t("settings.restore_default_name")}</span>
              <span className="v">{vm.defaultName}</span>
            </button>
          )}
          {vm.description && (
            <div className="row">
              <span className="row-name">{l10n.t("settings.runs_on")}</span>
              <span className="v">{vm.description}</span>
            </div>
          )}
          <div className="row">
            <span className="row-name">{l10n.t("settings.last_used")}</span>
            <span className="v">{renderText(vm.lastUsedText) || "—"}</span>
          </div>
          {renderText(vm.addedText) && (
            <div className="row">
              <span className="row-name">{l10n.t("settings.added")}</span>
              <span className="v">{renderText(vm.addedText)}</span>
            </div>
          )}
          <div className="row">
            <span className="row-name">{l10n.t("settings.device_id")}</span>
            <span className="v mono">{vm.shortId || "—"}</span>
          </div>
        </div>
        <div className="gf">{renderText(vm.managementHint)}</div>
        {renameError && !renaming && (
          <div className="set-banners">
            <Banner kind="err">{renameError}</Banner>
          </div>
        )}
        {vm.showExitAction ? (
          <div className="grp">
            <button type="button" className="row danger" onClick={onOpenLeave}>
              <span className="row-name">{l10n.t("settings.exit_and_delete_local_keys")}</span>
            </button>
          </div>
        ) : vm.management?.canRemove ? (
          removeSlot
        ) : null}
      </div>
      {renaming && (
        <Sheet onClose={closeRename} title={l10n.t("settings.client_name")}>
          <input
            className="field"
            autoFocus
            value={draft}
            placeholder={vm.defaultName}
            maxLength={vm.maxNameLength || 40}
            aria-label={l10n.t("settings.client_name")}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing && !renameSaving) onUpdateName(draft, false);
            }}
          />
          <div className="hint">{l10n.t("settings.names_sync_encrypted_the_server_cannot_read_them_leave")}</div>
          {renameError && <Banner kind="err">{renameError}</Banner>}
          <div className="btns sheet-foot">
            <button type="button" className="btn" onClick={closeRename}>{l10n.t("common.cancel")}</button>
            <button type="button" className="btn pri" disabled={renameSaving} onClick={() => onUpdateName(draft, false)}>
              {renameSaving ? l10n.t("common.ios_saving") : l10n.t("common.save")}
            </button>
          </div>
        </Sheet>
      )}
    </div>
  );
}

export function ClientPage({
  remote,
  id,
  onBack,
}: {
  remote: Remote;
  id: string;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useClientDetailView(host, id);
  useDeviceActionSucceeded(id, vm.management?.action?.succeededSeq, onBack);

  useEffect(() => {
    void remote.loadDevices(false);
    return () => host.clearClientRenameError(id);
  }, [remote, host, id]);

  return (
    <ClientDetailScreenView
      vm={vm}
      onBack={onBack}
      onUpdateName={(name, clear) => host.updateClientName(id, name, clear)}
      onClearRenameError={() => host.clearClientRenameError(id)}
      onOpenLeave={() => host.exitRequest(ExitIntentKind.LEAVE_ACCOUNT, remote.account.server)}
      removeSlot={<DeviceActions remote={remote} id={id} />}
    />
  );
}

export function QuotaScreenView({
  vm,
  onBack,
}: {
  vm: QuotaViewModel;
  onBack: () => void;
}) {
  if (!vm.found) {
    return (
      <div className="page set">
        <NavBar onBack={onBack} />
        <div className="center muted" data-late={vm.loading ? "1" : undefined}>
          {renderText(vm.emptyText)}
        </div>
      </div>
    );
  }
  const offlineNotice = renderText(vm.offlineNotice);
  const bannerMsg = vm.banner ? renderText(vm.banner.message) : "";
  const emptyTop = renderText(vm.emptyText);
  const footerNote = renderText(vm.footerNote);

  return (
    <div className="page set">
      <NavBar
        onBack={onBack}
        title={l10n.t("settings.account_quota")}
        sub={renderText(vm.subtitle)}
      />
      <div className="body set">
        {offlineNotice && (
          <div className="set-banners">
            <Banner kind="warn">{offlineNotice}</Banner>
          </div>
        )}
        {vm.banner && bannerMsg && (
          <div className="set-banners">
            <Banner kind={bannerKind(vm.banner.severity)}>{bannerMsg}</Banner>
          </div>
        )}
        {vm.sections.length === 0 && emptyTop && <div className="gf">{emptyTop}</div>}
        {vm.sections.map((sec) => (
          <QuotaSectionView key={sec.agent} sec={sec} />
        ))}
        {footerNote && <div className="gf">{footerNote}</div>}
      </div>
    </div>
  );
}

export function QuotaPage({
  remote,
  id,
  onBack,
}: {
  remote: Remote;
  id: string;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useQuotaView(host, id);
  return <QuotaScreenView vm={vm} onBack={onBack} />;
}

function QuotaSectionView({ sec }: { sec: QuotaCliSection }) {
  return (
    <>
      {sec.accounts.map((acc, ai) => {
        const err = renderText(acc.errorText);
        const freshness = renderText(acc.freshnessText);
        const status = renderText(acc.statusText);
        const emptyDetail = renderText(acc.emptyDetail);
        return (
          <div key={ai}>
            {acc.groups.length === 0 ? (
              <>
                <div className="label">{renderText(acc.headerText)}</div>
                <div className="grp">
                  <div className={QUOTA_ROW_CLASS}>
                    <b className={acc.emptyIsError ? "red" : undefined}>{renderText(acc.emptyTitle)}</b>
                    {emptyDetail && <div className="rs">{emptyDetail}</div>}
                  </div>
                </div>
              </>
            ) : (
              acc.groups.map((g, gi) => (
                <div key={gi}>
                  <div className="label">{renderText(g.headerText)}</div>
                  {gi === 0 && err && <div className={QUOTA_ERR_CLASS}>{err}</div>}
                  <div className="grp">
                    {g.rows.map((r: QuotaRowView) => {
                      const meta = renderText(r.metaText);
                      return (
                        <div className={quotaRowClass(r.tone)} key={r.windowName || renderText(r.label)}>
                          <div className="l">
                            <b>{renderText(r.label)}</b>
                            <span className="n">{renderText(r.remainingText)}</span>
                          </div>
                          {r.hasPercent && (
                            <div className="bar">
                              <i style={{ width: `${Math.max(0, Math.min(100, r.remainingPercent))}%` }} />
                            </div>
                          )}
                          {meta && <div className="rs">{meta}</div>}
                        </div>
                      );
                    })}
                  </div>
                </div>
              ))
            )}
            {freshness && <div className="gf">{freshness}</div>}
            {status && <div className="gf">{status}</div>}
          </div>
        );
      })}
    </>
  );
}

export function RemovedScreen({ host, remote }: { host: CoreHost; remote?: Remote }) {
  const root = useAppRootView(host);
  const vm = root.removed;
  const server = vm?.server || root.server || remote?.account.server || "";
  const fmt = renderText;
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
  const hash = commit && !version.includes("dev.") ? commit.slice(0, 7) : "";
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
