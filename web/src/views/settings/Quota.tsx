import * as l10n from "../../i18n";
import {
  QuotaBannerSeverity,
  QuotaTone,
  type QuotaCliSection,
  type QuotaRowView,
  type QuotaViewModel,
} from "../../gen/remoteagent/core/v1/machine_view_pb";
import { useCoreHost, useQuotaView } from "../../core/host";
import { renderText as fmt } from "../../core/text";
import type { Remote } from "../../remote";
import { Banner, NavBar } from "../../ui";

const PAGE_SET = "page set";
const BODY_SET = "body set";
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

export function QuotaScreenView({
  vm,
  onBack,
}: {
  vm: QuotaViewModel;
  onBack: () => void;
}) {
  if (!vm.found) {
    return (
      <div className={PAGE_SET}>
        <NavBar onBack={onBack} />
        <div className="center muted" data-late={vm.loading ? "1" : undefined}>
          {fmt(vm.emptyText)}
        </div>
      </div>
    );
  }
  const offlineNotice = fmt(vm.offlineNotice);
  const bannerMsg = vm.banner ? fmt(vm.banner.message) : "";
  const emptyTop = fmt(vm.emptyText);
  const footerNote = fmt(vm.footerNote);

  return (
    <div className={PAGE_SET}>
      <NavBar
        title={l10n.t("settings.account_quota")}
        sub={fmt(vm.subtitle)}
        onBack={onBack}
      />
      <div className={BODY_SET}>
        {offlineNotice && (
          <div className="set-banners">
            <Banner>{offlineNotice}</Banner>
          </div>
        )}
        {vm.banner && bannerMsg && (
          <div className="set-banners">
            <Banner kind={bannerKind(vm.banner.severity)}>{bannerMsg}</Banner>
          </div>
        )}
        {vm.sections.length === 0 && emptyTop && <div className="txt">{emptyTop}</div>}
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
        const err = fmt(acc.errorText);
        const freshness = fmt(acc.freshnessText);
        const status = fmt(acc.statusText);
        const emptyDetail = fmt(acc.emptyDetail);
        return (
          <div key={ai}>
            {acc.groups.length === 0 ? (
              <>
                <div className="label">{fmt(acc.headerText)}</div>
                <div className="grp">
                  <div className={QUOTA_ROW_CLASS}>
                    <b className={acc.emptyIsError ? "red" : undefined}>{fmt(acc.emptyTitle)}</b>
                    {emptyDetail && <div className="rs">{emptyDetail}</div>}
                  </div>
                </div>
              </>
            ) : (
              acc.groups.map((g, gi) => (
                <div key={gi}>
                  <div className="label">{fmt(g.headerText)}</div>
                  {gi === 0 && err && <div className={QUOTA_ERR_CLASS}>{err}</div>}
                  <div className="grp">
                    {g.rows.map((r: QuotaRowView) => {
                      const meta = fmt(r.metaText);
                      return (
                        <div className={quotaRowClass(r.tone)} key={r.windowName || fmt(r.label)}>
                          <div className="l">
                            <b>{fmt(r.label)}</b>
                            <span className="n">{fmt(r.remainingText)}</span>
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
