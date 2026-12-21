import * as l10n from "../i18n";
import { ChevronRight } from "../icons";
import { useEffect, useState } from "react";
import {
  AccountSecurityActionKind,
  AccountSecurityBannerAction,
  AccountSecuritySubpage,
  HandoffActionKind,
  HandoffRole,
  SecurityBannerTone,
  useAccountSecurityView,
  useCoreHost,
  useHandoffView,
  type Go,
} from "../core/host";
import { renderText as fmt } from "../core/text";
import { BROWSER_AUTHORITY_NOTICE } from "../core/security-client";
import type { Remote } from "../remote";
import { Alert, Banner, NavBar } from "../ui";
import { CodeBackup, PersistenceResult } from "./AuthorityKit";

export {
  PairCodePage,
  DeviceActions,
} from "./DeviceManagement";

function bannerToneKind(tone: SecurityBannerTone): "" | "warn" | "err" {
  if (tone === SecurityBannerTone.ERROR) return "err";
  if (tone === SecurityBannerTone.WARN) return "warn";
  return "";
}

export function SecurityPage({
  remote,
  go,
  onBack,
}: {
  remote: Remote;
  go?: Go;
  onBack: () => void;
}) {
  const host = useCoreHost(remote);
  const vm = useAccountSecurityView(host);
  const handoff = useHandoffView(host);
  const [showHandoff, setShowHandoff] = useState(false);
  const [abandonConfirm, setAbandonConfirm] = useState(false);
  const [removeUnreadyId, setRemoveUnreadyId] = useState("");
  // Secret input stays in shell local state and is passed on submit.
  const [profileCode, setProfileCode] = useState("");

  useEffect(() => {
    host.accountSecurityOpen(AccountSecuritySubpage.OVERVIEW);
    return () => host.accountSecurityClose();
  }, [host]);

  const openHandoff = () => {
    setShowHandoff(true);
    host.handoffAction(HandoffActionKind.OPEN);
  };

  const navTitle = showHandoff
    ? vm.isManager
      ? l10n.t("security.transfer_management")
      : l10n.t("security.take_over_management")
    : vm.subpage === AccountSecuritySubpage.ROTATE_RECOVERY
      ? l10n.t("security.recovery_code")
      : vm.subpage === AccountSecuritySubpage.UPGRADE_PQ
        ? l10n.t("security.pq_upgrade_title")
        : vm.subpage === AccountSecuritySubpage.PENDING_OP
          ? l10n.t("security.unfinished_security_operation")
          : l10n.t("security.account_security");

  const handleBack = () => {
    if (showHandoff) {
      setShowHandoff(false);
      return;
    }
    if (vm.subpage !== AccountSecuritySubpage.OVERVIEW) {
      host.accountSecurityAction(AccountSecurityActionKind.SET_SUBPAGE, {
        subpage: AccountSecuritySubpage.OVERVIEW,
      });
      return;
    }
    onBack();
  };

  const errBanner = showHandoff
    ? handoff.errorBanner?.visible ? handoff.errorBanner : undefined
    : vm.errorBanner?.visible ? vm.errorBanner : undefined;
  const bodyClass = "body security-body";

  const pendingOp = vm.pendingOp;
  const runBannerAction = (act: AccountSecurityBannerAction) => {
    if (act === AccountSecurityBannerAction.OPEN_ROTATE_RECOVERY) {
      setShowHandoff(false);
      host.accountSecurityAction(AccountSecurityActionKind.SET_SUBPAGE, {
        subpage: AccountSecuritySubpage.ROTATE_RECOVERY,
      });
    } else if (act === AccountSecurityBannerAction.RETRY_PENDING_REMOVE) {
      host.accountSecurityAction(AccountSecurityActionKind.RETRY_PENDING_REMOVE);
    }
  };

  const removeUnready = vm.pqUpgrade?.unreadyDevices.find((dev) => {
    return dev.deviceId === removeUnreadyId && dev.canRemove;
  });

  return (
    <div className="page set" data-route="account-security">
      {abandonConfirm && pendingOp && (
        <Alert
          title={fmt(pendingOp.discardConfirmTitle)}
          text={fmt(pendingOp.discardConfirmBody)}
          ok={fmt(pendingOp.discardConfirmOk)}
          danger
          onCancel={() => setAbandonConfirm(false)}
          onOk={() => {
            setAbandonConfirm(false);
            host.accountSecurityAction(AccountSecurityActionKind.DISCARD_PENDING, {
              flag: pendingOp.discardRequiresConfirm,
            });
          }}
        />
      )}
      {removeUnready && (
        <Alert
          title={fmt(removeUnready.removeConfirmTitle)}
          text={fmt(removeUnready.removeConfirmText)}
          ok={fmt(removeUnready.removeConfirmOk)}
          danger
          onCancel={() => setRemoveUnreadyId("")}
          onOk={() => {
            setRemoveUnreadyId("");
            host.accountSecurityAction(AccountSecurityActionKind.REMOVE_UNREADY_DEVICE, {
              deviceId: removeUnready.deviceId,
            });
          }}
        />
      )}
      <NavBar title={navTitle} onBack={handleBack} />
      <div className={bodyClass}>
        {!showHandoff && vm.subpage === AccountSecuritySubpage.OVERVIEW && (
          <>
            {vm.overviewBanners.length > 0 && (
              <div className="set-banners">
                {vm.overviewBanners.map((b, idx) => {
                  const hasAct = b.action !== AccountSecurityBannerAction.NONE;
                  return (
                    <Banner
                      key={idx}
                      kind={bannerToneKind(b.tone)}
                      action={hasAct ? fmt(b.actionLabel) : undefined}
                      onAction={hasAct ? () => runBannerAction(b.action) : undefined}
                    >
                      {fmt(b.text)}
                    </Banner>
                  );
                })}
              </div>
            )}
            {vm.hasPendingOp && (
              <div className="grp">
                <button
                  className="row"
                  onClick={() =>
                    host.accountSecurityAction(AccountSecurityActionKind.SET_SUBPAGE, {
                      subpage: AccountSecuritySubpage.PENDING_OP,
                    })
                  }
                >
                  {l10n.t("security.unfinished_security_operation")}
                  <ChevronRight className="chev" />
                </button>
              </div>
            )}
            <div className="grp">
              <div className="row">
                {l10n.t("security.current_managing_client")}
                <span className="v">{fmt(vm.managerDisplay)}</span>
              </div>
              <div className="row">
                {l10n.t("security.remote_control_expiry")}
                <span className="v">{fmt(vm.leaseExpiryText)}</span>
              </div>
              {vm.isManager && (
                <button
                  className="row"
                  disabled={!vm.canRenewNow}
                  onClick={() => host.accountSecurityAction(AccountSecurityActionKind.RENEW_LEASE)}
                >
                  {l10n.t("security.renew_now")}
                </button>
              )}
            </div>
            <p className="gf">
              {!vm.isManager && fmt(vm.leaseRenewalAdvice)
                ? fmt(vm.leaseRenewalAdvice)
                : l10n.t("security.automatically_renews_when_you_return_to_the_managing_client")}
            </p>
            <div className="grp">
              {vm.canOpenRecovery && (
                <button
                  className="row"
                  onClick={() =>
                    host.accountSecurityAction(AccountSecurityActionKind.SET_SUBPAGE, {
                      subpage: AccountSecuritySubpage.ROTATE_RECOVERY,
                    })
                  }
                >
                  {l10n.t("security.recovery_code")}
                  <ChevronRight className="chev" />
                </button>
              )}
              {vm.canOpenHandoff && (
                <button className="row" onClick={openHandoff}>
                  {vm.isManager
                    ? l10n.t("security.transfer_management")
                    : l10n.t("security.take_over_management")}
                  <ChevronRight className="chev" />
                </button>
              )}
            </div>
            {vm.pqUpgrade?.visible && (
              <div className="grp">
                <div className="row">
                  {l10n.t("security.pq_upgrade_title")}
                  {!vm.pqUpgrade.upgraded && vm.pqUpgrade.totalCount > 0 && (
                    <span className="v">{`${vm.pqUpgrade.readyCount}/${vm.pqUpgrade.totalCount}`}</span>
                  )}
                </div>
                {fmt(vm.pqUpgrade.statusText) && (
                  <div className="row help">{fmt(vm.pqUpgrade.statusText)}</div>
                )}
                {!vm.pqUpgrade.upgraded && vm.pqUpgrade.unreadyDevices.length > 0 && (
                  <>
                    <div className="row help" role="heading" aria-level={3}>
                      {fmt(vm.pqUpgrade.unreadySectionTitle)}
                    </div>
                    {vm.pqUpgrade.unreadyDevices.map((dev) => (
                      <div key={dev.deviceId} className="row">
                        <span className="row-name">
                          <b>{fmt(dev.displayName)}</b>
                          {fmt(dev.subtitle) && <small>{fmt(dev.subtitle)}</small>}
                        </span>
                        {dev.canRemove && (
                          <button
                            type="button"
                            className="link red"
                            disabled={vm.busy}
                            onClick={() => setRemoveUnreadyId(dev.deviceId)}
                          >
                            {l10n.t("common.remove")}
                          </button>
                        )}
                      </div>
                    ))}
                  </>
                )}
                {!vm.pqUpgrade.upgraded && vm.pqUpgrade.readyDevices.length > 0 && (
                  <>
                    <div className="row help" role="heading" aria-level={3}>
                      {fmt(vm.pqUpgrade.readySectionTitle)}
                    </div>
                    {vm.pqUpgrade.readyDevices.map((dev) => (
                      <div key={dev.deviceId} className="row">
                        <span className="row-name">
                          <b>{fmt(dev.displayName)}</b>
                          {fmt(dev.subtitle) && <small>{fmt(dev.subtitle)}</small>}
                        </span>
                      </div>
                    ))}
                  </>
                )}
                {!vm.pqUpgrade.upgraded && vm.pqUpgrade.canStartUpgrade && (
                  <button
                    className="row"
                    disabled={vm.busy}
                    onClick={() => host.accountSecurityAction(AccountSecurityActionKind.PREPARE_PQ_UPGRADE)}
                  >
                    {l10n.t("security.pq_upgrade_action")}
                    <ChevronRight className="chev" />
                  </button>
                )}
              </div>
            )}
          </>
        )}

        {!showHandoff && vm.subpage === AccountSecuritySubpage.UPGRADE_PQ && (
          <>
            {vm.preparedCode ? (
              <>
                <CodeBackup
                  code={vm.preparedCode}
                  saved={vm.codeSavedChecked}
                  onSaved={(checked) =>
                    host.accountSecurityAction(AccountSecurityActionKind.SET_PQ_UPGRADE_SAVED, { flag: checked })
                  }
                />
                <button
                  className="btn pri"
                  disabled={!vm.canPublishRotation}
                  onClick={() => host.accountSecurityAction(AccountSecurityActionKind.PUBLISH_PQ_UPGRADE)}
                >
                  {vm.busy ? l10n.t("security.publishing") : l10n.t("security.pq_upgrade_confirm_publish")}
                </button>
                <p className="gf">
                  {l10n.t("security.nothing_is_published_before_you_save_it_an_unpublished")}
                </p>
              </>
            ) : (
              <p className="txt">{l10n.t("security.pq_upgrade_ready")}</p>
            )}
          </>
        )}

        {!showHandoff && vm.subpage === AccountSecuritySubpage.PENDING_OP && pendingOp && (
          <div className="grp">
            <div className="row help">{fmt(pendingOp.description)}</div>
            <button
              className="row"
              disabled={!pendingOp.canContinue}
              onClick={() => host.accountSecurityAction(AccountSecurityActionKind.CONTINUE_PENDING)}
            >
              {fmt(pendingOp.continueLabel)}
            </button>
            {pendingOp.showDiscard && (
              <button
                className="row danger"
                disabled={!pendingOp.discardEnabled}
                onClick={() => {
                  if (pendingOp.discardRequiresConfirm) {
                    setAbandonConfirm(true);
                  } else {
                    host.accountSecurityAction(AccountSecurityActionKind.DISCARD_PENDING, { flag: false });
                  }
                }}
              >
                {fmt(pendingOp.discardLabel)}
              </button>
            )}
          </div>
        )}

        {!showHandoff && vm.subpage === AccountSecuritySubpage.ROTATE_RECOVERY && (
          <>
            {fmt(vm.rotationNotice) && (
              <div className="set-banners">
                <Banner kind="warn">{fmt(vm.rotationNotice)}</Banner>
              </div>
            )}
            {vm.preparedCode ? (
              <>
                <CodeBackup
                  code={vm.preparedCode}
                  saved={vm.codeSavedChecked}
                  onSaved={(checked) =>
                    host.accountSecurityAction(AccountSecurityActionKind.SET_ROTATION_SAVED, { flag: checked })
                  }
                />
                <button
                  className="btn pri"
                  disabled={!vm.canPublishRotation}
                  onClick={() => host.accountSecurityAction(AccountSecurityActionKind.PUBLISH_ROTATION)}
                >
                  {vm.busy ? l10n.t("security.publishing") : l10n.t("security.saved_publish_replacement")}
                </button>
                <p className="gf">
                  {l10n.t("security.nothing_is_published_before_you_save_it_an_unpublished")}
                </p>
              </>
            ) : (
              <>
                <p className="txt">
                  {l10n.t("security.replacing_the_recovery_code_immediately_invalidates_the_old_code")}
                </p>
                <button
                  className="btn pri"
                  disabled={!vm.canPrepareRotation}
                  onClick={() => host.accountSecurityAction(AccountSecurityActionKind.PREPARE_ROTATION)}
                >
                  {l10n.t("security.generate_new_recovery_code")}
                </button>
              </>
            )}
          </>
        )}

        {showHandoff && handoff.role === HandoffRole.OUTGOING_MANAGER && (
          <>
            <p className="txt">{l10n.t("security.once_the_successor_device_joins_and_confirms_saving_its")}</p>
            <div className="grp">
              <button
                className="row"
                disabled={!handoff.canRefresh}
                onClick={() => host.handoffAction(HandoffActionKind.REFRESH_CANDIDATES)}
              >
                {l10n.t("security.refresh_successor_devices")}
              </button>
              {handoff.candidates.length === 0 && (
                <div className="row help">{l10n.t("security.waiting_for_the_successor_device_to_generate_and_save")}</div>
              )}
              {handoff.candidates.map((c) => (
                <button
                  key={c.deviceId}
                  className="row"
                  disabled={!handoff.canTransfer}
                  onClick={() =>
                    host.handoffAction(HandoffActionKind.REQUEST_TRANSFER, { targetDeviceId: c.deviceId })
                  }
                >
                  {l10n.t("security.transfer_to")} {fmt(c.displayName)}
                </button>
              ))}
            </div>
          </>
        )}

        {showHandoff && handoff.role === HandoffRole.UNAVAILABLE && (
          <p className="txt">{l10n.t("security.computers_can_only_run_clis_and_cannot_take_over")}</p>
        )}

        {showHandoff && handoff.role === HandoffRole.INCOMING_CANDIDATE && (
          <>
            <Banner kind="">{BROWSER_AUTHORITY_NOTICE()}</Banner>
            {handoff.hasPersistenceResult && (
              <PersistenceResult persisted={handoff.storagePersisted} />
            )}
            {handoff.needsPublicProfileRestore && (
              <>
                <div className="label">{l10n.t("security.restore_account_public_key")}</div>
                <p className="txt">
                  {l10n.t("security.before_succession_pair_again_afterward_enter_the_new_recovery")}
                </p>
                <button
                  className="btn"
                  disabled={handoff.busy}
                  onClick={() => go?.("settings/rejoin")}
                >
                  {l10n.t("security.pair_again")}
                </button>
                <textarea
                  className="field"
                  aria-label={l10n.t("security.recovery_code_for_restoring_public_information")}
                  value={profileCode}
                  onChange={(e) => setProfileCode(e.target.value)}
                />
                <button
                  className="btn pri"
                  disabled={handoff.busy || !profileCode.trim()}
                  onClick={() => {
                    const c = profileCode;
                    setProfileCode("");
                    host.handoffAction(HandoffActionKind.RESTORE_PUBLIC_PROFILE, { recoveryCode: c });
                  }}
                >
                  {l10n.t("security.restore_public_information")}
                </button>
              </>
            )}
            {!handoff.needsPublicProfileRestore && !!handoff.preparedCode && (
              <>
                <CodeBackup
                  code={handoff.preparedCode}
                  saved={handoff.codeSavedChecked}
                  onSaved={(checked) =>
                    host.handoffAction(HandoffActionKind.SET_CODE_SAVED, { flag: checked })
                  }
                />
                <button
                  className="btn pri"
                  disabled={!handoff.canPublishOffer}
                  onClick={() => host.handoffAction(HandoffActionKind.PUBLISH_OFFER)}
                >
                  {handoff.busy ? l10n.t("security.publishing") : l10n.t("security.saved_notify_managing_client")}
                </button>
                <p className="gf">
                  {l10n.t("security.nothing_is_published_before_you_save_it_an_unpublished")}
                </p>
              </>
            )}
            {!handoff.needsPublicProfileRestore && !handoff.preparedCode && handoff.hasPublishedOffer && (
              <Banner kind="">
                {l10n.t("security.recovery_code_saved_and_confirmed_waiting_for_the_current")}
              </Banner>
            )}
            {!handoff.needsPublicProfileRestore && !handoff.preparedCode && !handoff.hasPublishedOffer && (
              <button
                className="btn pri"
                disabled={!handoff.canPrepareCode}
                onClick={() => host.handoffAction(HandoffActionKind.PREPARE_CODE)}
              >
                {l10n.t("security.generate_new_recovery_code")}
              </button>
            )}
          </>
        )}

        <div className="set-banners">
          {!showHandoff && fmt(vm.successNotice) && (
            <Banner kind="">{fmt(vm.successNotice)}</Banner>
          )}
          {showHandoff && fmt(handoff.messageBanner) && (
            <Banner kind="">{fmt(handoff.messageBanner)}</Banner>
          )}
          {errBanner && (
            <Banner kind={errBanner.tone === SecurityBannerTone.WARN ? "warn" : "err"}>
              {fmt(errBanner.text)}
            </Banner>
          )}
        </div>
      </div>

      {handoff.confirmingTargetId && (
        <Alert
          title={l10n.t("security.transfer_management")}
          text={fmt(handoff.confirmDialogBody)}
          ok={l10n.t("security.confirm_transfer")}
          danger
          onCancel={() => host.handoffAction(HandoffActionKind.CANCEL_TRANSFER)}
          onOk={() =>
            host.handoffAction(HandoffActionKind.CONFIRM_TRANSFER, {
              targetDeviceId: handoff.confirmingTargetId,
            })
          }
        />
      )}
    </div>
  );
}
