import * as l10n from "../i18n";
import { isArchivedWeb } from "../compat-web";
import { pairingQRCode } from "../qr-code";
import { LoaderCircle } from "../icons";
import { useEffect, useRef, useState } from "react";
import {
  AddDeviceActionKind,
  AddDeviceStep,
  SecurityBannerTone,
  useAddDeviceView,
  useClientDetailView,
  useCoreHost,
  useMachineSettingsView,
} from "../core/host";
import { renderText as fmt } from "../core/text";
import { errorText, type Remote } from "../remote";
import { Alert, Banner, NavBar } from "../ui";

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

export function DeviceActions({
  remote,
  id,
  machine,
  go,
  onRemoved,
}: {
  remote: Remote;
  id: string;
  machine?: boolean;
  go?: (r: string) => void;
  onRemoved?: () => void;
}) {
  const host = useCoreHost(remote);
  const machineVm = useMachineSettingsView(host, machine ? id : "");
  const clientVm = useClientDetailView(host, machine ? "" : id);
  const [confirm, setConfirm] = useState<"remove" | "delete" | undefined>();
  const mgmt = machine ? machineVm.management : clientVm.management;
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

  useEffect(() => {
    host.addDeviceOpen({
      replacesDeviceId: replaces,
      webOrigin: location.origin + (isArchivedWeb() ? "/" : location.pathname),
      autoStart: false,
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
          <p className="gf">{fmt(vm.nonManagerHint)}</p>
        </div>
      </div>
    );
  }

  const showCode =
    vm.step === AddDeviceStep.WAITING_JOINER ||
    vm.step === AddDeviceStep.COMPARE_SAS ||
    vm.step === AddDeviceStep.APPROVING ||
    vm.step === AddDeviceStep.DELIVERING;
  const bannerText = qrError || (vm.banner?.visible ? fmt(vm.banner.text) : "");
  const bannerKind = !qrError && vm.banner?.tone === SecurityBannerTone.WARN ? "warn" : "err";

  return (
    <div className="page set">
      <NavBar
        title={replaces ? l10n.t("security.rejoin_and_resume_sessions") : l10n.t("home.add_device")}
        onBack={onBack}
      />
      <div className="body security-body">
        <p className="txt">{l10n.t("security.computer_run_remote_agent_account_join_and_enter_the")}</p>
        {vm.step === AddDeviceStep.DONE && (
          <>
            <Banner kind="">{l10n.t("security.device_joined")}</Banner>
            {fmt(vm.removeOldWarning) && (
              <Banner kind="warn">{fmt(vm.removeOldWarning)}</Banner>
            )}
          </>
        )}
        {vm.step !== AddDeviceStep.DONE && !showCode && (
          <>
            {replaces && (
              <p className="txt">
                {l10n.t("security.only_this_computer_can_rejoin_its_original_archive_with")}
              </p>
            )}
            {vm.step === AddDeviceStep.FAILED && vm.canRetry ? (
              <button
                className="btn pri"
                disabled={vm.busy}
                onClick={() => host.addDeviceAction(AddDeviceActionKind.RETRY)}
              >
                {l10n.t("common.retry")}
              </button>
            ) : (
              <button
                className="btn pri"
                disabled={!vm.canGenerate}
                onClick={() => host.addDeviceAction(AddDeviceActionKind.GENERATE)}
              >
                {vm.busy ? l10n.t("security.generating") : l10n.t("security.generate_pairing_code")}
              </button>
            )}
          </>
        )}
        {vm.step !== AddDeviceStep.DONE && showCode && (
          <>
            {qr?.url === vm.qrUrl && (
              <img className="security-qr" src={qr.src} alt={l10n.t("security.qr_code_for_adding_a_device")} />
            )}
            {vm.formattedCode && <div className="pair-code">{vm.formattedCode}</div>}
            {fmt(vm.validUntilText) && <p className="pcs">{fmt(vm.validUntilText)}</p>}

            {vm.sasEmoji.length > 0 ? (
              <>
                <div className="emoji">{vm.sasEmoji.join(" ")}</div>
                <p className="txt center-text">
                  {l10n.t("security.compare_the_4_patterns_on_the_new_device_confirm")}
                </p>
                {vm.step === AddDeviceStep.COMPARE_SAS && (
                  <>
                    <div className="grp">
                      <label className="row backup-check">
                        <input
                          type="checkbox"
                          checked={vm.sasConfirmedChecked}
                          onChange={(e) =>
                            host.addDeviceAction(AddDeviceActionKind.SET_SAS_CONFIRMED, {
                              flag: e.target.checked,
                            })
                          }
                        />
                        {l10n.t("security.patterns_match_the_new_device_confirmed_first")}
                      </label>
                    </div>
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
                              <input
                                type="checkbox"
                                checked={c.selected}
                                onChange={(e) =>
                                  host.addDeviceAction(AddDeviceActionKind.TOGGLE_REMOVE_CANDIDATE, {
                                    deviceId: c.deviceId,
                                    flag: e.target.checked,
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
                    <button
                      className="btn pri"
                      disabled={!vm.canApprove}
                      onClick={() => host.addDeviceAction(AddDeviceActionKind.APPROVE)}
                    >
                      {l10n.t("security.allow_to_join")}
                    </button>
                  </>
                )}
                {(vm.step === AddDeviceStep.APPROVING || vm.step === AddDeviceStep.DELIVERING) && (
                  <>
                    <p role="status" className="wait-line">
                      <LoaderCircle />
                      {l10n.t("security.approved_waiting_for_the_new_device_to_finish_binding")}
                    </p>
                    {vm.canRetry && (
                      <button
                        className="btn"
                        disabled={vm.busy}
                        onClick={() => host.addDeviceAction(AddDeviceActionKind.RETRY)}
                      >
                        {l10n.t("common.retry")}
                      </button>
                    )}
                  </>
                )}
              </>
            ) : (
              <p role="status" className="wait-line">
                <LoaderCircle />
                {l10n.t("security.waiting_for_the_new_device_to_enter_the_pairing")}
              </p>
            )}
            {vm.canCancel && (
              <button
                className="btn"
                disabled={vm.busy}
                onClick={() => host.addDeviceAction(AddDeviceActionKind.CANCEL)}
              >
                {l10n.t("security.cancel_pairing")}
              </button>
            )}
          </>
        )}
        {bannerText && <div className="set-banners"><Banner kind={bannerKind}>{bannerText}</Banner></div>}
      </div>
    </div>
  );
}
