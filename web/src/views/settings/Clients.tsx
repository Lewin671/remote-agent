import { useEffect, useRef, useState, type ReactNode } from "react";
import { Globe as LGlobe, Smartphone as LSmartphone, Tablet as LTablet } from "lucide-react";
import * as l10n from "../../i18n";
import { t } from "../../i18n";
import { DeviceKind } from "../../gen/remoteagent/v1/relay_pb";
import {
  ClientIconKind,
  type ClientDetailViewModel,
  type ClientRowView,
  type DevicesViewModel,
} from "../../gen/remoteagent/core/v1/settings_view_pb";
import {
  ExitIntentKind,
  useClientDetailView,
  useCoreHost,
  useDevicesView,
  type Go,
} from "../../core/host";
import { renderText as fmt } from "../../core/text";
import { ChevronRight, icon, Laptop, Plus } from "../../icons";
import type { Remote } from "../../remote";
import { Banner, InputDialog, NavBar } from "../../ui";
import { ClientDeviceActions, useDeviceActionSucceeded } from "../DeviceManagement";

const Globe = icon(LGlobe);
const Smartphone = icon(LSmartphone);
const Tablet = icon(LTablet);

const PAGE_SET = "page set";
const BODY_SET = "body set";
const ADD_DEVICE_ROUTE = "settings/add-device";

const CLIENT_ICONS: Partial<Record<ClientIconKind, typeof Globe>> = {
  [ClientIconKind.TABLET]: Tablet,
  [ClientIconKind.BROWSER]: Globe,
  [ClientIconKind.DESKTOP]: Laptop,
};

function ClientIcon({ kind }: { kind: ClientIconKind }) {
  const Icon = CLIENT_ICONS[kind] ?? Smartphone;
  return <Icon />;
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
  const hintText = fmt(vm.errorText);
  const actionError = fmt(vm.deviceAction?.errorText);
  const actionDone = fmt(vm.deviceAction?.succeededText);
  const clientCountText = fmt(vm.clientCountText);
  const clientsGroupLabel = fmt(vm.clientsGroupLabel);
  const unfinishedGroupLabel = fmt(vm.unfinishedGroupLabel);
  const unfinishedHint = fmt(vm.unfinishedGroupHint);
  return (
    <div className={PAGE_SET}>
      <NavBar
        title={l10n.t("settings.clients_title")}
        onBack={onBack}
      />
      <div className={BODY_SET}>
        {actionError && <div className="set-banners"><Banner kind="err">{actionError}</Banner></div>}
        {actionDone && <div className="set-banners"><Banner kind="">{actionDone}</Banner></div>}
        {unfinishedSlot}
        {!unfinishedSlot && vm.unfinishedPairings.length > 0 && (
          <>
            <div className="label">{unfinishedGroupLabel}</div>
            <div className="grp">
              {vm.unfinishedPairings.map((d) => {
                const sub = fmt(d.subtitleText);
                const trailing = fmt(d.trailingText);
                return (
                  <div key={d.deviceId} className="row has-ic">
                    <span className="lead">{d.kind === DeviceKind.MACHINE ? <Laptop /> : <Smartphone />}</span>
                    <span className="row-name">
                      <b>{d.displayName || l10n.t("security.new_device")}</b>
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
            const sub = fmt(c.subtitleText);
            const trailing = fmt(c.trailingText);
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
            <button type="button" className="row has-ic act" onClick={() => go(ADD_DEVICE_ROUTE)}>
              <span className="lead"><Plus /></span>
              <span className="row-name">{l10n.t("settings.clients_add_client")}</span>
            </button>
          )}
        </div>
        {!vm.isManager && (managementStandaloneSlot ?? (fmt(vm.addDeviceHint) ? <p className="gf">{fmt(vm.addDeviceHint)}</p> : null))}
        {/* The words at the right of this device's own row are not a time. */}
        {vm.clients.some((c) => !c.isSelf) && <div className="gf">{l10n.t("settings.clients_footer_redesign")}</div>}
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

  const unfinishedGroupLabel = fmt(vm.unfinishedGroupLabel);
  const unfinishedHint = fmt(vm.unfinishedGroupHint);
  const unfinishedSlot = vm.unfinishedPairings.length > 0 && (
    <>
      <div className="label">{unfinishedGroupLabel}</div>
      {vm.unfinishedPairings.map((d) => {
        const sub = fmt(d.subtitleText);
        const trailing = fmt(d.trailingText);
        return (
          <div key={d.deviceId}>
            <div className="grp">
              <div className="row has-ic">
                <span className="lead">
                  {d.kind === DeviceKind.MACHINE ? <Laptop /> : <Smartphone />}
                </span>
                <span className="row-name">
                  <b>{d.displayName || l10n.t("security.new_device")}</b>
                  {sub && <small>{sub}</small>}
                </span>
                {trailing && <span className={d.trailingWarning ? "v warn-txt" : "v"}>{trailing}</span>}
              </div>
            </div>
            {d.canRemove && <ClientDeviceActions remote={remote} id={d.deviceId} />}
          </div>
        );
      })}
      <p className="gf">{unfinishedHint}</p>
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
  const renameError = fmt(vm.renameError);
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
    const done = fmt(vm.management?.action?.succeededText);
    return (
      <div className={PAGE_SET}>
        <NavBar onBack={onBack} />
        {done ? (
          <div className={BODY_SET}><div className="set-banners"><Banner kind="">{done}</Banner></div></div>
        ) : (
          <div className="center muted" data-late={vm.loading ? "1" : undefined}>
            {fmt(vm.emptyText)}
          </div>
        )}
      </div>
    );
  }

  const heading = vm.displayName || l10n.t("security.new_device");
  const sub = fmt(vm.roleLabel);

  return (
    <div className={PAGE_SET}>
      <NavBar title={heading} sub={sub} onBack={onBack} />
      <div className={BODY_SET}>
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
            <span className="v">{fmt(vm.lastUsedText) || "—"}</span>
          </div>
          {fmt(vm.addedText) && (
            <div className="row">
              <span className="row-name">{l10n.t("settings.added")}</span>
              <span className="v">{fmt(vm.addedText)}</span>
            </div>
          )}
          <div className="row">
            <span className="row-name">{l10n.t("settings.device_id")}</span>
            <span className="v mono">{vm.shortId || "—"}</span>
          </div>
        </div>
        <div className="gf">{fmt(vm.managementHint)}</div>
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
        <InputDialog
          title={l10n.t("settings.client_name")}
          label={l10n.t("settings.client_name")}
          placeholder={vm.defaultName}
          value={draft}
          note={l10n.t("settings.saving_blank_uses_the_default_name")}
          error={renameError}
          busy={renameSaving}
          onChange={(v) => setDraft([...v].slice(0, vm.maxNameLength || 40).join(""))}
          onSave={() => onUpdateName(draft, false)}
          onClose={closeRename}
        />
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
      removeSlot={<ClientDeviceActions remote={remote} id={id} mgmt={vm.management} />}
    />
  );
}
