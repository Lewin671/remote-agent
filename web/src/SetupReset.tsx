import * as l10n from "./i18n";
import {
  ExitIntentKind,
  useExitConfirmView,
  type CoreHost,
} from "./core/host";
import { renderText as fmt } from "./core/text";
import { Alert } from "./ui";

/** Single root-level exit/reset confirmation dialog driven by Core's ExitConfirmView. */
export function ExitConfirmDialog({ host }: { host: CoreHost }) {
  const vm = useExitConfirmView(host);
  if (!vm.showDialog) return null;
  return (
    <Alert
      title={fmt(vm.title)}
      text={fmt(vm.warningBody)}
      ok={fmt(vm.confirmLabel)}
      okDisabled={!vm.canConfirm}
      canDismiss={vm.canDismiss}
      danger
      onCancel={() => host.exitConfirm(false)}
      onOk={() => host.exitConfirm(true)}
    />
  );
}

/** The retry path retains uncertain work; only this explicit confirmation discards it. */
export function SetupReset({ host }: { host: CoreHost }) {
  const vm = useExitConfirmView(host);
  return (
    <button
      className="link mid danger"
      disabled={vm.busy}
      onClick={() => host.exitRequest(ExitIntentKind.SETUP_RESET)}
    >
      {l10n.t("security.exit_and_start_over")}
    </button>
  );
}
