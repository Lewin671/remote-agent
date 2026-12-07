import * as l10n from "./i18n";
import {
  ExitIntentKind,
  useAppRootView,
  useExitConfirmView,
  type CoreHost,
} from "./core/host";
import { Banner } from "./ui";

/** Rejoin keeps only the server; account keys and cached ciphertext are erased. */
export function RejoinButton({
  host,
  server,
  children,
}: {
  host: CoreHost;
  server: string;
  children: string;
}) {
  const vm = useExitConfirmView(host);
  return (
    <button
      className="btn pri"
      disabled={vm.busy}
      onClick={() => host.exitRequest(ExitIntentKind.REJOIN_PAIRING, server)}
    >
      {children}
    </button>
  );
}

export function RetainedIdentityDeniedScreen({ host }: { host: CoreHost }) {
  const root = useAppRootView(host);
  const view = root.retainedDenied;
  const server = view?.server || root.server;
  return (
    <div className="center">
      <div className="gone">
        {view?.showLegacyRepairBanner && (
          <Banner
            kind="warn"
            action={l10n.t("common.got_it")}
            onAction={() => host.appRootDismissUpgradeNotice()}
          >
            <strong>{l10n.t("security.upgrade_repair_title")}</strong>{" "}
            {l10n.t("security.upgrade_repair_notice")}
          </Banner>
        )}
        <div className="et">
          {l10n.t("security.the_server_does_not_recognize_this_device")}
        </div>
        <p className="muted small">
          {l10n.t("security.it_may_have_been_removed_or_the_service_may")}
        </p>
        <RejoinButton host={host} server={server}>
          {l10n.t("security.rejoin_with_a_pairing_code")}
        </RejoinButton>
        <p className="muted small">
          {l10n.t("security.the_account_keys_and_cache_in_this_browser_will")}
        </p>
      </div>
    </div>
  );
}
