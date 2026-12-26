import * as l10n from "../i18n";
import { isArchivedWeb } from "../compat-web";
import { pairingQRCode } from "../qr-code";
import { Check, LoaderCircle } from "../icons";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  AddDeviceActionKind,
  AddDeviceStep,
  SecurityBannerTone,
  useAddDeviceView,
  useClientDetailView,
  useCoreHost,
  useMachineSettingsView,
  type CoreHost,
} from "../core/host";
import type { DeviceManagementActionsView } from "../gen/remoteagent/core/v1/settings_view_pb";
import { renderText as fmt } from "../core/text";
import { errorText, type Remote } from "../remote";
import { Alert, Banner, NavBar, RoundCheck } from "../ui";

export function useDeviceActionSucceeded(id: string, succeededSeq: bigint | undefined, onRemoved?: () => void) {
  const seq = succeededSeq ?? 0n;
  const handled = useRef({ id, seq });
  useEffect(() => {
    if (handled.current.id !== id) {
      handled.current = { id, seq };
      return;
    }
    if (seq > handled.current.seq) {
      handled.current.seq = seq;
      onRemoved?.();
    }
  }, [id, seq, onRemoved]);
}

export interface DeviceActionsProps {
  remote: Remote;
  id: string;
  machine?: boolean;
  mgmt?: DeviceManagementActionsView;
  go?: (r: string) => void;
  onRemoved?: () => void;
}

function DeviceActionsContent({
  host,
  id,
  machine,
  mgmt,
  go,
  onRemoved,
}: {
  host: CoreHost;
  id: string;
  machine?: boolean;
  mgmt?: DeviceManagementActionsView;
  go?: (r: string) => void;
  onRemoved?: () => void;
}) {
  const [confirm, setConfirm] = useState<"remove" | "delete" | undefined>();
  const action = mgmt?.action;
  const busy = !!action?.busy;
  const error = fmt(action?.errorText);
  const done = fmt(action?.succeededText);
  const succeededRef = useRef(false);
  succeededRef.current = !!action?.succeededSeq;
  useDeviceActionSucceeded(id, action?.succeededSeq, onRemoved);
  useEffect(() => () => {
    if (machine || !succeededRef.current) host.clearDeviceAction(id);
  }, [host, id, machine]);

  const canRemove = !!mgmt?.canRemove;
  const canRejoin = !!mgmt?.canRejoin;
  const canDeleteRecords = !!mgmt?.canDeleteRecords;
  const explanation = fmt(mgmt?.explanationText);
  const hasActions = canRemove || canRejoin || canDeleteRecords;
  if (!hasActions && !error && !done) {
    return explanation ? <p className="gf">{explanation}</p> : null;
  }
  const isRemoveConfirm = confirm === "remove";
  return (
    <>
      {hasActions && (
        <div className="grp">
          {canRemove && (
            <button className="row danger" disabled={busy} onClick={() => setConfirm("remove")}>
              {fmt(mgmt?.removeLabel)}
            </button>
          )}
          {canRejoin && (
            <button className="row act" disabled={busy} onClick={() => go?.("settings/add-device/" + id)}>
              {fmt(mgmt?.rejoinLabel)}
            </button>
          )}
          {canDeleteRecords && (
            <button className="row danger" disabled={busy} onClick={() => setConfirm("delete")}>
              {fmt(mgmt?.deleteRecordsLabel)}
            </button>
          )}
        </div>
      )}
      {explanation && <p className="gf">{explanation}</p>}
      {error && <div className="set-banners"><Banner kind="err">{error}</Banner></div>}
      {done && <div className="set-banners"><Banner kind="">{done}</Banner></div>}
      {confirm && (
        <Alert
          title={isRemoveConfirm ? fmt(mgmt?.removeConfirmTitle) : fmt(mgmt?.deleteRecordsConfirmTitle)}
          text={isRemoveConfirm ? fmt(mgmt?.removeConfirmText) : fmt(mgmt?.deleteRecordsConfirmText)}
          ok={isRemoveConfirm ? fmt(mgmt?.removeConfirmOk) : fmt(mgmt?.deleteRecordsConfirmOk)}
          danger
          onCancel={() => setConfirm(undefined)}
          onOk={() => {
            const pending = confirm;
            setConfirm(undefined);
            if (pending === "remove") host.removeDevice(id);
            else host.deleteMachineRecords(id);
          }}
        />
      )}
    </>
  );
}

function MachineDeviceActionsConnected({ remote, id, go, onRemoved }: Omit<DeviceActionsProps, "machine" | "mgmt">) {
  const host = useCoreHost(remote);
  const vm = useMachineSettingsView(host, id);
  return <DeviceActionsContent host={host} id={id} machine mgmt={vm.management} go={go} onRemoved={onRemoved} />;
}

function ClientDeviceActionsConnected({ remote, id, go, onRemoved }: Omit<DeviceActionsProps, "machine" | "mgmt">) {
  const host = useCoreHost(remote);
  const vm = useClientDetailView(host, id);
  return <DeviceActionsContent host={host} id={id} mgmt={vm.management} go={go} onRemoved={onRemoved} />;
}

export function MachineDeviceActions({ remote, id, mgmt, go, onRemoved }: Omit<DeviceActionsProps, "machine">) {
  const host = useCoreHost(remote);
  if (mgmt !== undefined) {
    return <DeviceActionsContent host={host} id={id} machine mgmt={mgmt} go={go} onRemoved={onRemoved} />;
  }
  return <MachineDeviceActionsConnected remote={remote} id={id} go={go} onRemoved={onRemoved} />;
}

export function ClientDeviceActions({ remote, id, mgmt, go, onRemoved }: Omit<DeviceActionsProps, "machine">) {
  const host = useCoreHost(remote);
  if (mgmt !== undefined) {
    return <DeviceActionsContent host={host} id={id} mgmt={mgmt} go={go} onRemoved={onRemoved} />;
  }
  return <ClientDeviceActionsConnected remote={remote} id={id} go={go} onRemoved={onRemoved} />;
}

export function DeviceActions(props: DeviceActionsProps) {
  return props.machine ? (
    <MachineDeviceActions
      remote={props.remote}
      id={props.id}
      mgmt={props.mgmt}
      go={props.go}
      onRemoved={props.onRemoved}
    />
  ) : (
    <ClientDeviceActions
      remote={props.remote}
      id={props.id}
      mgmt={props.mgmt}
      go={props.go}
      onRemoved={props.onRemoved}
    />
  );
}
export function PairCodePage({
  remote,
  replaces = "",
  onBack,
}: {
  remote: Remote;
  replaces?: string;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useAddDeviceView(host);
  const [qr, setQr] = useState<{ url: string; src: string }>();
  const [qrError, setQrError] = useState("");

  // Before the first paint: opening asks for a code, so the button that asks for one is not seen on the way.
  useLayoutEffect(() => {
    host.addDeviceOpen({
      replacesDeviceId: replaces,
      webOrigin: location.origin + (isArchivedWeb() ? "/" : location.pathname),
      autoStart: true,
    });
    return () => host.addDeviceClose(replaces);
  }, [host, replaces]);

  const pairURL = vm.qrUrl;
  useEffect(() => {
    if (!pairURL) {
      setQr(undefined);
      return;
    }
    let stopped = false;
    setQrError("");
    void pairingQRCode(pairURL)
      .then((src) => {
        if (!stopped) setQr({ url: pairURL, src });
      })
      .catch((e) => {
        if (!stopped) setQrError(errorText(e));
      });
    return () => {
      stopped = true;
    };
  }, [pairURL]);

  if (vm.step === AddDeviceStep.NOT_MANAGER) {
    return (
      <div className="page set">
        <NavBar title={l10n.t("home.add_device")} onBack={onBack} />
        <div className="body">
          <p className="txt">{fmt(vm.nonManagerHint)}</p>
        </div>
      </div>
    );
  }

  /** Let in already: the wait is for the new device to confirm the patterns itself. */
  const allowed = vm.step === AddDeviceStep.APPROVING || vm.step === AddDeviceStep.DELIVERING;
  const showCode =
    allowed || vm.step === AddDeviceStep.WAITING_JOINER || vm.step === AddDeviceStep.COMPARE_SAS;
  const bannerText = qrError || (vm.banner?.visible ? fmt(vm.banner.text) : "");
  const bannerKind = !qrError && vm.banner?.tone === SecurityBannerTone.WARN ? "warn" : "err";
  const bannerAction = qrError ? "" : fmt(vm.banner?.actionLabel);
  /** Let in and then held up, there is nothing left to wait for or to compare: only what went wrong. */
  const held = allowed && !!bannerText;

  return (
    <div className="page set">
      <NavBar
        title={replaces ? l10n.t("security.rejoin_and_resume_sessions") : l10n.t("home.add_device")}
        onBack={onBack}
      />
      <div className="body security-body">
        {fmt(vm.howTo) && <p className="txt">{fmt(vm.howTo)}</p>}
        {vm.step === AddDeviceStep.DONE && (
          <>
            <div className="done-figure" role="status">
              <span aria-hidden="true"><Check /></span>
              {l10n.t("security.device_joined")}
            </div>
            {fmt(vm.removeOldWarning) && (
              <Banner kind="warn">{fmt(vm.removeOldWarning)}</Banner>
            )}
            <button className="btn pri" onClick={onBack}>{l10n.t("common.done")}</button>
            {!replaces && (
              <button
                className="link mid"
                disabled={!vm.canGenerate}
                onClick={() => host.addDeviceAction(AddDeviceActionKind.GENERATE)}
              >
                {l10n.t("security.add_another_device")}
              </button>
            )}
          </>
        )}
        {(vm.step === AddDeviceStep.IDLE || vm.step === AddDeviceStep.GENERATING) && (
          <p role="status" className="wait-line">
            <LoaderCircle />
            {l10n.t("security.generating")}
          </p>
        )}
        {showCode && !held && (
          <>
            {vm.step === AddDeviceStep.WAITING_JOINER && (
              <>
                {qr?.url === vm.qrUrl && (
                  <img className="security-qr" src={qr.src} alt={l10n.t("security.qr_code_for_adding_a_device")} />
                )}
                {vm.formattedCode && <div className="pair-code">{vm.formattedCode}</div>}
                {fmt(vm.validUntilText) && <p className="pcs">{fmt(vm.validUntilText)}</p>}
              </>
            )}

            {allowed || vm.sasEmoji.length > 0 ? (
              <>
                {/* A page opened again while the device is still on its way has no patterns to show. */}
                {vm.sasEmoji.length > 0 && (
                  <>
                    <div className="emoji">{vm.sasEmoji.join(" ")}</div>
                    <p className="txt center-text">
                      {allowed
                        ? l10n.t("security.approved_confirm_the_patterns_on_the_new_device")
                        : l10n.t("security.compare_the_4_patterns_on_the_new_device_confirm")}
                    </p>
                  </>
                )}
                {vm.step === AddDeviceStep.COMPARE_SAS && (
                  <>
                    {vm.replacementCandidates.length > 0 && (
                      <div className="grp">
                        <div className="row">
                          <b>{fmt(vm.replaceOldLabel) || l10n.t("security.also_remove_old_devices")}</b>
                        </div>
                        {fmt(vm.replaceOldHint) && (
                          <div className="row help">{fmt(vm.replaceOldHint)}</div>
                        )}
                        {vm.replacementCandidates.map((c) => {
                          const detail = fmt(c.subtitle);
                          return (
                            <label key={c.deviceId} className="row backup-check">
                              <RoundCheck
                                checked={c.selected}
                                onChange={(checked) =>
                                  host.addDeviceAction(AddDeviceActionKind.TOGGLE_REMOVE_CANDIDATE, {
                                    deviceId: c.deviceId,
                                    flag: checked,
                                  })
                                }
                              />
                              <span className="row-name">
                                <b>{c.title}</b>
                                {detail && <small>{detail}</small>}
                              </span>
                            </label>
                          );
                        })}
                      </div>
                    )}
                    <div className="grp">
                      <label className="row backup-check">
                        <RoundCheck
                          checked={vm.sasConfirmedChecked}
                          onChange={(checked) =>
                            host.addDeviceAction(AddDeviceActionKind.SET_SAS_CONFIRMED, {
                              flag: checked,
                            })
                          }
                        />
                        {l10n.t("security.patterns_match_the_new_device_confirmed_first")}
                      </label>
                    </div>
                    <div className="btns">
                      <button
                        className="btn"
                        disabled={!vm.canCancel || vm.busy}
                        onClick={() => {
                          host.addDeviceAction(AddDeviceActionKind.CANCEL);
                          onBack();
                        }}
                      >
                        {l10n.t("approval.deny")}
                      </button>
                      <button
                        className="btn pri"
                        disabled={!vm.canApprove}
                        onClick={() => host.addDeviceAction(AddDeviceActionKind.APPROVE)}
                      >
                        {l10n.t("security.allow_to_join")}
                      </button>
                    </div>
                  </>
                )}
                {allowed && (
                  <p role="status" className="wait-line">
                    <LoaderCircle />
                    {l10n.t("security.approved_waiting_for_the_new_device_to_finish_binding")}
                  </p>
                )}
              </>
            ) : (
              <p role="status" className="wait-line">
                <LoaderCircle />
                {l10n.t("security.waiting_for_the_new_device_to_enter_the_pairing")}
              </p>
            )}
          </>
        )}
        {bannerText && (
          <div className="set-banners">
            <Banner
              kind={bannerKind}
              action={bannerAction || undefined}
              onAction={bannerAction ? () => host.addDeviceAction(AddDeviceActionKind.RETRY) : undefined}
            >
              {bannerText}
            </Banner>
          </div>
        )}
      </div>
    </div>
  );
}
