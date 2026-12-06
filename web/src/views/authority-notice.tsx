import * as l10n from "../i18n";
import { useCoreHost, useSettingsView } from "../core/host";
import { renderText } from "../core/text";
import type { Remote } from "../remote";
import { Banner } from "../ui";

// What the home page needs of the account's management: kept apart from the
// pages of settings and security, which are fetched when first opened.

export function RecoveryNotice({
  remote,
  go,
}: {
  remote: Remote;
  go: (r: string) => void;
}) {
  const vm = useSettingsView(useCoreHost(remote));
  const msg = renderText(vm.recoveryBannerText);
  if (!vm.isManager || !msg) return null;
  function openSecurity() {
    go("settings/security");
  }
  return (
    <Banner
      kind="warn"
      action={vm.recoveryPending ? l10n.t("dock.handle") : undefined}
      onAction={vm.recoveryPending ? openSecurity : undefined}
    >
      {msg}
    </Banner>
  );
}
