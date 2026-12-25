import * as l10n from "../i18n";
import { RoundCheck } from "../ui";
export function PersistenceResult({ persisted }: { persisted: boolean }) {
  return (
    <p className="txt" role="status">
      {persisted ? l10n.t("security.asked_the_browser_to_retain_data") : l10n.t("security.the_browser_did_not_promise_to_retain_data")}
    </p>
  );
}
export function CodeBackup({
  title = l10n.t("security.new_recovery_code_shown_only_once"),
  code,
  saved,
  onSaved,
}: {
  title?: string;
  code: string;
  saved: boolean;
  /** Left out once the code is known to be kept: there is nothing more to tick. */
  onSaved?: (v: boolean) => void;
}) {
  return (
    <>
      <div className="label">{title}</div>
      <pre className="recovery-code" aria-label={l10n.t("security.new_recovery_code")}>
        {code}
      </pre>
      <p className="gf">{l10n.t("security.save_the_recovery_code_offline_anyone_with_it_can")}</p>
      {onSaved && (
        <div className="grp">
          <label className="row backup-check">
            <RoundCheck checked={saved} onChange={onSaved} />
            {l10n.t("security.i_saved_the_new_recovery_code_offline")}</label>
        </div>
      )}
    </>
  );
}
