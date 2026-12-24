import * as l10n from "../i18n";
import { ChevronRight } from "../icons";
import { Suspense, useState } from "react";
import { Startup } from "../Startup";
import { page } from "./pages";
import { BROWSER_AUTHORITY_NOTICE } from "../core/security-client";
import {
  CreateAccountStep,
  OnboardingMode,
  OnboardingRecoveryActionKind,
  SecurityBannerTone,
  SecurityRecoveryPhase,
  useOnboardingView,
  type CoreHost,
} from "../core/host";
import { renderText } from "../core/text";
import { Banner, NavBar } from "../ui";
import { CodeBackup, PersistenceResult } from "./AuthorityKit";
import { SetupReset } from "../SetupReset";

// Pairing and curve code are needed only after choosing to join.
const Setup = page(() => import("./Pairing").then((m) => ({ default: m.Setup })));

export function AccountEntry({ host }: { host: CoreHost }) {
  const vm = useOnboardingView(host);
  // Secret inputs stay in shell local state and are passed to Core only on submit.
  const [token, setToken] = useState("");
  const [oldCode, setOldCode] = useState("");

  const repairBanner = vm.showLegacyRepairBanner && (
    <Banner
      kind="warn"
      action={l10n.t("common.got_it")}
      onAction={() => host.appRootDismissUpgradeNotice()}
    >
      <strong>{l10n.t("security.upgrade_repair_title")}</strong>{" "}
      {l10n.t("security.upgrade_repair_notice")}
    </Banner>
  );

  if (vm.mode === OnboardingMode.JOIN) {
    return (
      <div className="page first-run">
        <Suspense fallback={<Startup />}>
          <Setup
            host={host}
            title={vm.join?.isExistingRepair ? l10n.t("security.one_time_security_setup") : l10n.t("security.join_an_existing_account")}
            onBack={vm.canBack ? () => host.onboardingSetMode(OnboardingMode.ENTRY) : undefined}
          />
        </Suspense>
      </div>
    );
  }

  if (vm.mode === OnboardingMode.ENTRY || vm.mode === OnboardingMode.UNSPECIFIED) {
    return (
      <div className="setup authority-setup account-entry">
        <div className="entry-hero">
          <div className="appmark" aria-hidden="true">
            <svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.3" strokeLinecap="round" strokeLinejoin="round">
              <path d="m6.2 7.2 5.4 4.8-5.4 4.8" />
              <path d="M13.2 16.8h4.8" />
            </svg>
          </div>
          <h3 className="hl">remote-agent</h3>
          <p className="hl-sub">{l10n.t("security.control_ai_coding_clis_on_your_computer_from_any")}</p>
        </div>
        {repairBanner}
        <div className="entry-actions">
          <div className="grp">
            <button
              className="row entry-row"
              aria-label={l10n.t("security.create_account")}
              onClick={() => host.onboardingSetMode(OnboardingMode.CREATE)}
            >
              <span className="row-name">
                {l10n.t("security.create_account")}
                <small>{l10n.t("security.this_device_becomes_the_managing_client")}</small>
              </span>
              <span className="v"><ChevronRight /></span>
            </button>
            <button
              className="row entry-row"
              aria-label={l10n.t("security.join_an_existing_account")}
              onClick={() => host.onboardingSetMode(OnboardingMode.JOIN)}
            >
              <span className="row-name">
                {l10n.t("security.join_an_existing_account")}
                <small>{l10n.t("security.join_with_a_code_from_the_managing_client")}</small>
              </span>
              <span className="v"><ChevronRight /></span>
            </button>
            <button
              className="row entry-row"
              aria-label={l10n.t("security.recover_management_with_a_recovery_code")}
              onClick={() => host.onboardingSetMode(OnboardingMode.RECOVERY)}
            >
              <span className="row-name">
                {l10n.t("security.recover_management_with_a_recovery_code")}
                <small>{l10n.t("security.use_when_the_managing_client_is_lost")}</small>
              </span>
              <span className="v"><ChevronRight /></span>
            </button>
          </div>
          <p className="gf entry-note">{l10n.t("security.entry_e2ee_note")}</p>
        </div>
      </div>
    );
  }

  const isCreate = vm.mode === OnboardingMode.CREATE;
  const createVm = vm.create;
  const recVm = vm.recovery;

  return (
    <div className="page first-run">
      <NavBar
        title={
          isCreate
            ? l10n.t("security.create_account")
            : l10n.t("security.recover_management_with_a_recovery_code")
        }
        onBack={vm.canBack ? () => host.onboardingSetMode(OnboardingMode.ENTRY) : undefined}
      />
      <div className="body setup authority-setup">
        {repairBanner}
        {(isCreate ? createVm?.step === CreateAccountStep.FORM && !createVm.hasPendingCreate : recVm?.phase === SecurityRecoveryPhase.FORM) && (
          <Banner kind="">{BROWSER_AUTHORITY_NOTICE()}</Banner>
        )}

        {isCreate && createVm && (
          <>
            <form
              className="authority-form"
              onSubmit={(e) => {
                e.preventDefault();
                if (!createVm.canSubmit) return;
                host.onboardingCreateSubmit({
                  serverInput: createVm.serverInput,
                  setupToken: token,
                  confirmCodeSaved: createVm.step === CreateAccountStep.BACKUP_CODE && createVm.codeSavedChecked,
                });
              }}
            >
              {createVm.resumed && (
                <Banner kind={createVm.resumed.tone === SecurityBannerTone.WARN ? "warn" : ""}>
                  {renderText(createVm.resumed.text)}
                </Banner>
              )}
              {createVm.step === CreateAccountStep.FORM && !createVm.hasPendingCreate && (
                <label className="field">
                  <small>{l10n.t("security.server")}</small>
                  <input
                    name="server"
                    autoComplete="off"
                    aria-label={l10n.t("security.server")}
                    placeholder="https://ra.example.com"
                    value={createVm.serverInput}
                    onChange={(e) => host.onboardingCreateEdit({ serverInput: e.target.value.trim() })}
                  />
                </label>
              )}
              {createVm.hasPersistenceResult && (
                <PersistenceResult persisted={createVm.storagePersisted} />
              )}
              {createVm.recoveryCode && (
                <CodeBackup
                  title={l10n.t("security.recovery_code_shown_only_once")}
                  code={createVm.recoveryCode}
                  saved={createVm.codeSavedChecked}
                  onSaved={(checked) => host.onboardingCreateEdit({ codeSavedChecked: checked })}
                />
              )}
              {createVm.showSetupToken && (
                <label className="field">
                  <small>{l10n.t("security.setup_token_if_required_by_the_server")}</small>
                  <input
                    name="setup-token"
                    aria-label="Setup token"
                    placeholder={l10n.t("security.optional")}
                    type="password"
                    autoComplete="new-password"
                    value={token}
                    onChange={(e) => setToken(e.target.value)}
                  />
                </label>
              )}
              <button
                type="submit"
                className="btn pri"
                disabled={!createVm.canSubmit}
              >
                {createVm.busy
                  ? l10n.t("security.processing")
                  : createVm.step === CreateAccountStep.MISSING_CODE_ACK
                    ? l10n.t("security.enter_the_account")
                    : createVm.step === CreateAccountStep.FORM && !createVm.hasPendingCreate
                      ? l10n.t("security.create_account")
                      : l10n.t("security.continue_creation")}
              </button>
              {createVm.banner?.visible && (
                <Banner kind={createVm.banner.tone === SecurityBannerTone.WARN ? "warn" : "err"}>
                  {renderText(createVm.banner.text)}
                </Banner>
              )}
            </form>
            {createVm.showSetupReset && <SetupReset host={host} />}
          </>
        )}
        {!isCreate && recVm && (() => {
          const statusHint = renderText(recVm.statusHintText);
          const backupStatus = renderText(recVm.backupStatusText);
          const primaryDisabled = !recVm.canPrimaryAction || (recVm.needsOldCodeInput && !oldCode.trim());
          const runRecoveryAction = (kind: OnboardingRecoveryActionKind) => {
            if (recVm.needsOldCodeInput && kind === recVm.primaryAction) {
              const codeToSend = oldCode;
              setOldCode("");
              host.onboardingRecoveryAction(kind, { serverInput: recVm.serverInput, oldCode: codeToSend });
            } else {
              host.onboardingRecoveryAction(kind);
            }
          };
          return (
            <>
              {recVm.phase === SecurityRecoveryPhase.FORM && (
                <label className="field">
                  <small>{l10n.t("security.server")}</small>
                  <input
                    name="server"
                    autoComplete="off"
                    aria-label={l10n.t("security.server")}
                    placeholder="https://ra.example.com"
                    value={recVm.serverInput}
                    onChange={(e) => host.onboardingRecoveryEdit({ serverInput: e.target.value.trim() })}
                  />
                </label>
              )}
              {recVm.hasPersistenceResult && <PersistenceResult persisted={recVm.storagePersisted} />}
              <p className="txt">{l10n.t("security.if_this_browser_is_already_a_member_recovery_will")}</p>
              {recVm.newRecoveryCode && (
                <CodeBackup
                  code={recVm.newRecoveryCode}
                  saved={recVm.codeSavedChecked}
                  onSaved={(checked) => host.onboardingRecoveryEdit({ codeSavedChecked: checked })}
                />
              )}
              {recVm.canConfirmCodeSaved && (
                <button
                  className="btn"
                  disabled={recVm.busy}
                  onClick={() => host.onboardingRecoveryAction(OnboardingRecoveryActionKind.CONFIRM_CODE_SAVED)}
                >
                  {l10n.t("security.i_saved_the_new_recovery_code_offline")}
                </button>
              )}
              {backupStatus && <p className="txt">{backupStatus}</p>}
              {statusHint && (
                recVm.statusTone === SecurityBannerTone.WARN || recVm.statusTone === SecurityBannerTone.ERROR
                  ? <Banner kind={recVm.statusTone === SecurityBannerTone.ERROR ? "err" : "warn"}>{statusHint}</Banner>
                  : <p className="txt">{statusHint}</p>
              )}
              {recVm.needsOldCodeInput && (
                <label className="field">
                  <small>{l10n.t("security.original_recovery_code")}</small>
                  <textarea
                    className="recovery-input"
                    rows={3}
                    aria-label={l10n.t("security.original_recovery_code")}
                    placeholder="XXXX-XXXX-…"
                    value={oldCode}
                    onChange={(e) => setOldCode(e.target.value)}
                  />
                </label>
              )}
              {recVm.primaryAction !== OnboardingRecoveryActionKind.UNSPECIFIED && (
                <button
                  className={recVm.phase === SecurityRecoveryPhase.REJECTED ? "btn" : "btn pri"}
                  disabled={primaryDisabled}
                  onClick={() => runRecoveryAction(recVm.primaryAction)}
                >
                  {renderText(recVm.primaryActionLabel)}
                </button>
              )}
              {recVm.secondaryAction !== OnboardingRecoveryActionKind.UNSPECIFIED && (
                <button
                  className="btn"
                  disabled={!recVm.canSecondaryAction}
                  onClick={() => runRecoveryAction(recVm.secondaryAction)}
                >
                  {renderText(recVm.secondaryActionLabel)}
                </button>
              )}
              {recVm.banner?.visible && (
                <Banner kind={recVm.banner.tone === SecurityBannerTone.WARN ? "warn" : "err"}>
                  {renderText(recVm.banner.text)}
                </Banner>
              )}
              {recVm.showSetupReset && <SetupReset host={host} />}
            </>
          );
        })()}
      </div>
    </div>
  );
}
