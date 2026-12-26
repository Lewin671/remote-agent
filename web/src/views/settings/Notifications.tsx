import { useEffect, useState } from "react";
import * as l10n from "../../i18n";
import { BannerAction } from "../../gen/remoteagent/core/v1/home_view_pb";
import type { NotificationsView } from "../../gen/remoteagent/core/v1/settings_view_pb";
import { PushRegistrationState, useCoreHost, useSettingsView } from "../../core/host";
import { renderText as fmt } from "../../core/text";
import type { Remote } from "../../remote";
import { Banner, NavBar, Switch } from "../../ui";

const PAGE_SET = "page set";
const BODY_SET = "body set";

function PushBanners({
  notif,
  help,
  onHelp,
  onEnableAttention,
  onRetryPush,
}: {
  notif?: NotificationsView;
  help: boolean;
  onHelp: () => void;
  onEnableAttention: () => void;
  onRetryPush: () => void;
}) {
  if (!notif || notif.banners.length === 0) return null;
  return (
    <>
      {notif.banners.map((b, i) => {
        const showHelp = help && b.action === BannerAction.SHOW_HELP && !!b.helpText;
        const body = fmt(showHelp ? b.helpText : b.text);
        const actionLabel = showHelp ? undefined : fmt(b.actionLabel) || undefined;
        const kind: "" | "warn" | "err" = b.errorTone ? "err" : b.warnTone ? "warn" : "";
        const onAction = b.actionDisabled || showHelp
          ? undefined
          : b.action === BannerAction.SHOW_HELP
            ? onHelp
            : b.action === BannerAction.ENABLE_ATTENTION
              ? onEnableAttention
              : b.action === BannerAction.RETRY_PUSH
                ? onRetryPush
                : undefined;
        return (
          <div className="set-banners" key={i}>
            <Banner kind={kind} action={actionLabel} onAction={onAction}>
              {body}
            </Banner>
          </div>
        );
      })}
    </>
  );
}

/** 通知设置二级页 (`settings/notifications`). */
export function NotificationsScreenView({
  notif,
  onBack,
  onSetNotificationPref,
  onEnablePushNotifications,
}: {
  notif?: NotificationsView;
  onBack: () => void;
  onSetNotificationPref: (patch: { notifyAttention?: boolean; notifyTurnEnded?: boolean; notifyScheduled?: boolean }) => void;
  onEnablePushNotifications: () => void;
}) {
  const [help, setHelp] = useState(false);
  const swEnabled = !!notif?.switchesEnabled;
  const keepChecked = swEnabled || notif?.pushState === PushRegistrationState.REGISTERING;
  const rowCls = "row col-sw";
  const rowNameCls = "row-name";
  const footerCls = "gf";

  return (
    <div className={PAGE_SET}>
      <NavBar
        title={l10n.t("settings.notifications_title")}
        sub={l10n.t("settings.notifications_subtitle")}
        onBack={onBack}
      />
      <div className={BODY_SET}>
        <PushBanners
          notif={notif}
          help={help}
          onHelp={() => setHelp(true)}
          onEnableAttention={() => onSetNotificationPref({ notifyAttention: true })}
          onRetryPush={onEnablePushNotifications}
        />

        <div className="label">{l10n.t("settings.notifications_group_alerts")}</div>
        <div className="grp">
          <div className={rowCls}>
            <span className={rowNameCls}>
              <b>{l10n.t("settings.when_i_need_to_act")}</b>
              <small>{l10n.t("settings.notifications_when_i_need_to_act_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyAttention}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyAttention: v })}
              label={l10n.t("settings.when_i_need_to_act")}
            />
          </div>
          <div className={rowCls}>
            <span className={rowNameCls}>
              <b>{l10n.t("settings.when_a_turn_ends")}</b>
              <small>{l10n.t("settings.notifications_when_a_turn_ends_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyTurnEnded}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyTurnEnded: v })}
              label={l10n.t("settings.when_a_turn_ends")}
            />
          </div>
          <div className={rowCls}>
            <span className={rowNameCls}>
              <b>{l10n.t("settings.scheduled_task_results")}</b>
              <small>{l10n.t("settings.notifications_scheduled_results_desc")}</small>
            </span>
            <Switch
              on={keepChecked && !!notif?.notifyScheduled}
              disabled={!swEnabled}
              onChange={(v) => onSetNotificationPref({ notifyScheduled: v })}
              label={l10n.t("settings.scheduled_task_results")}
            />
          </div>
        </div>
        <div className={footerCls}>{l10n.t("settings.notifications_security_footer")}</div>
      </div>
    </div>
  );
}

export function NotificationsPage({ remote, onBack }: { remote: Remote; onBack: () => void }) {
  const host = useCoreHost(remote);
  const vm = useSettingsView(host);
  useEffect(() => {
    host.syncBrowserPrefs();
  }, [host]);
  return (
    <NotificationsScreenView
      notif={vm.notifications}
      onBack={onBack}
      onSetNotificationPref={(patch) => host.setNotificationPref(patch)}
      onEnablePushNotifications={() => host.enablePushNotifications()}
    />
  );
}
