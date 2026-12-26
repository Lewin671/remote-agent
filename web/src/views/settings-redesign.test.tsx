// @vitest-environment happy-dom
// Comprehensive tests for Settings & Computer Page Redesign, Secondary Pages, Cross-Page Jumps & CSS invariants.

import { readFileSync } from "node:fs";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApprovalMode, Agent } from "../gen/remoteagent/v1/event_pb";
import { BannerAction, BannerViewSchema } from "../gen/remoteagent/core/v1/home_view_pb";
import {
  MachineStatusDot,
  QuotaCliSectionSchema,
} from "../gen/remoteagent/core/v1/machine_view_pb";
import { ManageProjectsViewSchema } from "../gen/remoteagent/core/v1/project_view_pb";
import {
  AppearanceViewSchema,
  AttachmentStorageViewSchema,
  ClientDetailViewModelSchema,
  ClientRowViewSchema,
  CliVersionViewSchema,
  ConnectionGroupStage,
  ConnectionGroupViewSchema,
  DevicesViewModelSchema,
  EffortChoiceViewSchema,
  MachineAlertKind,
  MachineAgentDefaultsViewSchema,
  MachineCardAlertSchema,
  MachineCardAppearance,
  MachineCardMetaIcon,
  MachineCardMetaSegmentSchema,
  MachineCardQuotaItemSchema,
  MachineListCardViewSchema,
  MachineSettingsViewModelSchema,
  ModeChoiceViewSchema,
  NotificationPermissionState,
  NotificationsViewSchema,
  PaletteChoiceViewSchema,
  PalettePreference,
  PushPrefsAppliedEventSchema,
  QuotaSizeChoiceViewSchema,
  SettingsViewModelSchema,
} from "../gen/remoteagent/core/v1/settings_view_pb";
import { TextSchema } from "../gen/remoteagent/core/v1/text_pb";
import { localeStore, t as message } from "../i18n";
import { ManageProjectsScreen } from "./Projects";
import {
  AttachmentStorageScreenView,
  ClientDetailScreenView,
  ClientsScreenView,
  LicensesPage,
  MachineSettingsScreenView,
  NotificationsScreenView,
  SettingsScreenView,
} from "./Settings";
import { CoreHost, PushRegistrationState } from "../core/host";
import { Remote } from "../remote";
import Workspace from "../Workspace";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let host: HTMLDivElement;

beforeEach(() => {
  localStorage.clear();
  localeStore.overrideForTesting("zh-CN");
  vi.stubGlobal("RTCPeerConnection", class {});
});

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = undefined;
  localeStore.overrideForTesting(undefined);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

const lit = (literal: string) => create(TextSchema, { literal });
const makeAppearance = (selected = PalettePreference.MONO) =>
  create(AppearanceViewSchema, {
    palette: selected,
    paletteRowLabel: lit(message("settings.palette")),
    paletteChoices: [
      create(PaletteChoiceViewSchema, { palette: PalettePreference.MONO, id: "mono", label: lit(message("settings.palette_mono")), selected: selected === PalettePreference.MONO }),
      create(PaletteChoiceViewSchema, { palette: PalettePreference.NAVY, id: "navy", label: lit(message("settings.palette_navy")), selected: selected === PalettePreference.NAVY }),
      create(PaletteChoiceViewSchema, { palette: PalettePreference.TEAL, id: "teal", label: lit(message("settings.palette_teal")), selected: selected === PalettePreference.TEAL }),
      create(PaletteChoiceViewSchema, { palette: PalettePreference.GREEN, id: "green", label: lit(message("settings.palette_green")), selected: selected === PalettePreference.GREEN }),
      create(PaletteChoiceViewSchema, { palette: PalettePreference.WINE, id: "wine", label: lit(message("settings.palette_wine")), selected: selected === PalettePreference.WINE }),
    ],
  });
const settingsProps = (
  vm: ReturnType<typeof create<typeof SettingsViewModelSchema>>,
  go = vi.fn(),
  onOpenConnCheck = vi.fn(),
  onSetPalette = vi.fn(),
) => (
  <SettingsScreenView
    vm={vm}
    go={go}
    onCheckForUpdates={vi.fn()}
    onSetTheme={vi.fn()}
    onSetPalette={onSetPalette}
    onOpenConnCheck={onOpenConnCheck}
    onOpenLeave={vi.fn()}
  />
);

async function flushUi(rounds = 4) {
  for (let i = 0; i < rounds; i++) {
    await act(async () => {
      await Promise.resolve();
    });
  }
}

async function mountAsync(node: React.ReactElement) {
  if (root) {
    act(() => root?.unmount());
    host?.remove();
  }
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() => root!.render(node));
  await flushUi();
}

describe("Settings home redesign (4 groups + separated danger card)", () => {
  it("renders the 4 redesigned groups, removes push troubleshooting block, and navigates sub-pages cleanly", async () => {
    const go = vi.fn();
    const onOpenConnCheck = vi.fn();
    await mountAsync(
      settingsProps(
        create(SettingsViewModelSchema, {
          online: true,
          hasAccount: true,
          isManager: true,
          canAddDevice: true,
          canExitAccount: true,
          appearance: makeAppearance(),
          machineCountText: lit(message("settings.machine_count", { count: 4 })),
          machines: [
            create(MachineListCardViewSchema, {
              machineId: "mac",
              name: "MacBook",
              online: true,
              member: true,
              statusDot: MachineStatusDot.GREEN_LIVE,
              appearance: MachineCardAppearance.NORMAL,
              quotaItems: [create(MachineCardQuotaItemSchema, { agent: Agent.CODEX, agentName: "Codex", remainingPercent: 80, valueText: lit("80%") })],
            }),
            create(MachineListCardViewSchema, {
              machineId: "mini",
              name: "Mac mini",
              online: false,
              member: true,
              dimmed: true,
              statusDot: MachineStatusDot.GRAY_STATIC,
              appearance: MachineCardAppearance.OFFLINE,
            }),
          ],
        }),
        go,
        onOpenConnCheck,
      ),
    );

    const labels = [...host.querySelectorAll(".label > span:first-child")].map((s) => s.textContent);
    expect(labels).toEqual([
      message("settings.section_computers"),
      message("settings.section_this_device"),
      message("settings.section_account_and_devices"),
      message("settings.about"),
    ]);
    expect(host.querySelector(".label .lbl-meta")?.textContent).toBe(message("settings.machine_count", { count: 4 }));
    expect(host.textContent).not.toContain("全部设备");
    expect(host.textContent).not.toContain("全部客户端");
    expect(host.textContent).not.toContain(message("settings.session_alerts_are_off_you_will_not_be_notified"));

    const groups = [...host.querySelectorAll(".grp")];
    expect(groups[groups.length - 1]!.querySelector("button.row.danger")!.textContent).toContain(message("settings.exit_and_delete_local_keys"));

    const grid = host.querySelector(".mc-grid.multi")!;
    const macCard = [...grid.querySelectorAll<HTMLButtonElement>("button.mc")].find((b) => b.querySelector(".mc-name")?.textContent === "MacBook")!;
    expect(macCard.querySelectorAll(".mc-qt")).toHaveLength(1);
    expect(macCard.querySelector(".mc-bar i")).toBeTruthy();
    const miniCard = [...grid.querySelectorAll<HTMLButtonElement>("button.mc")].find((b) => b.querySelector(".mc-name")?.textContent === "Mac mini")!;
    expect(miniCard.classList.contains("is-off")).toBe(true);
    expect(host.querySelector<HTMLButtonElement>("button.addrow")?.textContent).toContain(message("settings.add_device_item"));

    const findRow = (txt: string) =>
      [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) => b.querySelector(".row-name")?.textContent?.startsWith(txt))!;
    await act(async () => findRow(message("settings.notifications_title")).click());
    expect(go).toHaveBeenCalledWith("settings/notifications");
    await act(async () => findRow(message("settings.clients_title")).click());
    expect(go).toHaveBeenCalledWith("settings/clients");
    await act(async () => findRow(message("security.account_security")).click());
    expect(go).toHaveBeenCalledWith("settings/security");
    await act(async () => findRow(message("settings.open_source_licenses")).click());
    expect(go).toHaveBeenCalledWith("settings/licenses");
    await act(async () => findRow(message("settings.server_and_connection")).click());
    expect(onOpenConnCheck).toHaveBeenCalledTimes(1);

    const radios = [...host.querySelectorAll<HTMLButtonElement>('[role="radiogroup"] [role="radio"]')];
    expect(radios.map((x) => { return x.textContent || x.getAttribute("aria-label"); })).toEqual([
      message("settings.theme_auto"),
      message("settings.light"),
      message("settings.dark"),
      message("settings.palette_mono"),
      message("settings.palette_navy"),
      message("settings.palette_teal"),
      message("settings.palette_green"),
      message("settings.palette_wine"),
      message("settings.running_send_steer"),
      message("settings.running_send_queue"),
    ]);
  });

  it("renders empty computer state card with authority CTA vs member guidance", async () => {
    const go = vi.fn();
    await mountAsync(
      settingsProps(
        create(SettingsViewModelSchema, {
          canAddDevice: true,
          emptyMachinesText: lit(message("settings.empty_computers_title")),
          emptyMachinesBody: lit(message("settings.empty_computers_authority_body")),
        }),
        go,
      ),
    );
    const card = host.querySelector(".set-empty-card")!;
    expect(card.textContent).toContain(message("settings.empty_computers_title"));
    const cta = card.querySelector<HTMLButtonElement>(".pri-btn")!;
    expect(cta.textContent).toBe(message("settings.add_first_computer"));
    await act(async () => cta.click());
    expect(go).toHaveBeenCalledWith("settings/add-device");

    const memberBody = message("settings.empty_computers_member_body", { name: "Android 16 · Pixel 9" });
    await mountAsync(settingsProps(create(SettingsViewModelSchema, { canAddDevice: false, emptyMachinesBody: lit(memberBody) }), go));
    expect(host.querySelector(".set-empty-card .pri-btn")).toBeNull();
    expect(host.querySelector(".set-empty-card")!.textContent).toContain(memberBody);

    await mountAsync(settingsProps(create(SettingsViewModelSchema, { canAddDevice: true, machinesLoading: true }), go));
    expect(host.querySelector(".set-empty-card .pri-btn")).toBeNull();
  });

  it("renders Plan B machine cards with valid HTML5, disambiguators, alerts, quota bars, direct badge, and grid classes", async () => {
    const renderCards = (machines: ReturnType<typeof create<typeof MachineListCardViewSchema>>[]) =>
      mountAsync(settingsProps(create(SettingsViewModelSchema, { machines })));

    await renderCards([
      create(MachineListCardViewSchema, {
        machineId: "ws", name: "Workstation-M1", disambiguator: "74c7", online: true, member: true,
        statusDot: MachineStatusDot.GREEN_LIVE, appearance: MachineCardAppearance.NORMAL, metaSeparator: " · ",
        metaSegments: [
          create(MachineCardMetaSegmentSchema, { text: lit("在线") }),
          create(MachineCardMetaSegmentSchema, { icon: MachineCardMetaIcon.DIRECT, text: lit(message("transport.direct")) }),
        ],
        quotaItems: [
          create(MachineCardQuotaItemSchema, { agent: Agent.CODEX, agentName: "Codex", remainingPercent: 75, valueText: lit("75%") }),
          create(MachineCardQuotaItemSchema, { agent: Agent.CLAUDE, agentName: "Claude Code", remainingPercent: 10, warn: true, valueText: lit("10%") }),
        ],
      }),
      create(MachineListCardViewSchema, {
        machineId: "studio", name: "MacBook Studio", disambiguator: "a91e", online: true, member: true,
        statusDot: MachineStatusDot.ORANGE_STATIC, appearance: MachineCardAppearance.NORMAL,
        alerts: [create(MachineCardAlertSchema, { kind: MachineAlertKind.DISK_LOW, text: lit("磁盘仅剩 4.2 GB"), warn: true })],
        quotaItems: [create(MachineCardQuotaItemSchema, { agent: Agent.CODEX, agentName: "Codex", remainingPercent: 0, warn: true, exhausted: true, valueText: lit(message("quota.exhausted_quota")) })],
      }),
      create(MachineListCardViewSchema, { machineId: "imac", name: "iMac", online: false, member: true, dimmed: true, statusDot: MachineStatusDot.GRAY_STATIC, appearance: MachineCardAppearance.OFFLINE }),
      create(MachineListCardViewSchema, {
        machineId: "old", name: "Old-iMac", online: false, member: false, statusDot: MachineStatusDot.UNSPECIFIED, appearance: MachineCardAppearance.REMOVED,
        metaSeparator: " · ", metaSegments: [create(MachineCardMetaSegmentSchema, { text: lit(message("settings.status_removed")) }), create(MachineCardMetaSegmentSchema, { text: lit(message("settings.machine_sub_removed")) })],
      }),
    ]);

    expect(host.querySelector(".mc-grid.multi")).toBeTruthy();
    const cards = [...host.querySelectorAll<HTMLButtonElement>(".mc-grid button.mc")];
    expect(cards).toHaveLength(4);
    for (const c of cards) {
      expect(c.querySelector("div")).toBeNull();
      const nameEl = c.querySelector(".mc-name")!;
      expect(nameEl.getAttribute("title")).toBe(nameEl.textContent);
    }
    expect(cards[0].querySelector(".mc-tag")?.textContent).toBe("74c7");
    expect(cards[0].querySelector(".mc-direct")?.textContent).toContain(message("transport.direct"));
    expect(cards[0].querySelectorAll(".mc-qt")).toHaveLength(2);
    expect(cards[1].querySelector(".mc-alert")?.textContent).toContain("4.2");
    expect(cards[1].querySelector(".mc-qt .mc-bar.warn")).toBeTruthy();
    expect(cards[1].textContent).toContain(message("quota.exhausted_quota"));
    expect(cards[2].classList.contains("is-off")).toBe(true);
    expect(cards[2].querySelector(".mc-quotas")).toBeNull();
    expect(cards[3].classList.contains("is-rem")).toBe(true);
    expect(cards[3].querySelector(".mc-meta .mark")).toBeNull();

    await renderCards([create(MachineListCardViewSchema, { machineId: "only", name: "MacBook", online: true, member: true })]);
    expect(host.querySelector(".mc-grid")).toBeTruthy();
    expect(host.querySelector(".mc-grid.multi")).toBeNull();
  });
});

describe("Notifications secondary page (settings/notifications)", () => {
  it("houses banners, 3 notification switches, and security footer cleanly", async () => {
    const onSetPref = vi.fn();
    const onEnablePush = vi.fn();
    const notif = create(NotificationsViewSchema, {
      pushState: PushRegistrationState.UNSPECIFIED,
      notifyAttention: false,
      notifyTurnEnded: false,
      notifyScheduled: false,
      switchesEnabled: true,
      banners: [
        create(BannerViewSchema, {
          warnTone: true,
          text: create(TextSchema, { key: "settings.session_alerts_are_off_you_will_not_be_notified" }),
          actionLabel: create(TextSchema, { key: "settings.enable" }),
          action: BannerAction.ENABLE_ATTENTION,
        }),
        create(BannerViewSchema, {
          errorTone: true,
          text: lit(message("settings.subscription_error", { reason: "network error" })),
          actionLabel: create(TextSchema, { key: "common.retry" }),
          action: BannerAction.RETRY_PUSH,
        }),
      ],
    });

    await mountAsync(
      <NotificationsScreenView
        notif={notif}
        onBack={() => undefined}
        onSetNotificationPref={onSetPref}
        onEnablePushNotifications={onEnablePush}
      />,
    );

    expect(host.querySelector(".navbar")?.textContent).toContain(message("settings.notifications_title"));
    expect(host.querySelector(".navbar")?.textContent).toContain(message("settings.notifications_subtitle"));
    expect(host.textContent).toContain(message("settings.session_alerts_are_off_you_will_not_be_notified"));
    expect(host.textContent).toContain("network error");
    expect(host.querySelector(".gf")?.textContent).toBe(message("settings.notifications_security_footer"));

    const switches = [...host.querySelectorAll<HTMLButtonElement>('[role="switch"]')];
    expect(switches).toHaveLength(3);
    await act(async () => switches[0].click());
    expect(onSetPref).toHaveBeenCalledWith({ notifyAttention: true });
    await act(async () => switches[2].click());
    expect(onSetPref).toHaveBeenCalledWith({ notifyScheduled: true });
  });
});

describe("Pure Clients page (settings/clients)", () => {
  it("lists paired clients, current client, unfinished pairings, and omits computers completely", async () => {
    const go = vi.fn();
    const vm = create(DevicesViewModelSchema, {
      isManager: true,
      canAddDevice: true,
      clientsGroupLabel: lit(message("settings.clients_group_paired")),
      unfinishedGroupLabel: lit(message("settings.unfinished_pairing")),
      unfinishedGroupHint: lit(message("security.after_removing_this_unfinished_pairing_generate_a_new_code")),
      clients: [
        create(ClientRowViewSchema, { deviceId: "c-self", displayName: "My iPhone", description: "iPhone 16 Pro", isSelf: true, subtitleText: lit("iPhone 16 Pro · …11112222"), trailingText: lit("本机") }),
      ],
      unfinishedPairings: [
        create(ClientRowViewSchema, {
          deviceId: "cand-1",
          displayName: "未命名设备",
          subtitleText: lit(`${message("settings.clients_pairing_incomplete_desc")} · …cand0001`),
          trailingText: lit(message("settings.clients_pairing_incomplete_badge")),
          trailingWarning: true,
        }),
      ],
    });
    await mountAsync(<ClientsScreenView vm={vm} go={go} onBack={() => undefined} onRetry={() => undefined} />);
    expect(host.querySelector(".navbar .title b")?.textContent).toBe(message("settings.clients_title"));
    expect(host.textContent).toContain(message("settings.clients_pairing_incomplete_badge"));
    expect(host.textContent).toContain(message("settings.clients_pairing_incomplete_desc"));
    expect(host.textContent).toContain(message("settings.clients_add_client"));
    // The words at the right of this device's own row are not a time.
    expect(host.textContent).not.toContain(message("settings.clients_footer_redesign"));
    expect(host.textContent).not.toContain("MacBook");
    expect(host.textContent).not.toContain("Mac mini");

    const addClientBtn = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.textContent?.includes(message("settings.clients_add_client")),
    )!;
    await act(async () => addClientBtn.click());
    expect(go).toHaveBeenCalledWith("settings/add-device");
  });
});

describe("Open-source Licenses page (settings/licenses)", () => {
  it("fetches bundled font/icon notices and handles unavailable THIRD_PARTY_NOTICES in dev gracefully", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/fonts/OFL-Inter.txt") {
        return new Response("SIL OPEN FONT LICENSE Inter", {
          status: 200,
          headers: { "content-type": "text/plain" },
        });
      }
      // Simulate Vite SPA HTML fallback for unbuilt THIRD_PARTY_NOTICES.txt in dev
      return new Response("<!doctype html><html><body>SPA</body></html>", {
        status: 200,
        headers: { "content-type": "text/html" },
      });
    });
    vi.stubGlobal("fetch", fetchMock);

    await mountAsync(<LicensesPage onBack={() => undefined} />);
    expect(host.textContent).toContain(message("settings.licenses_web_fonts_title"));
    expect(host.textContent).toContain(message("settings.licenses_web_icons_title"));
    expect(host.textContent).toContain(message("settings.licenses_web_packages_title"));

    const row = (name: string) =>
      [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
        b.querySelector("b")?.textContent === name,
      )!;

    await act(async () => row("Inter").click());
    await flushUi();
    expect(document.querySelector(".sheet .license-pre")?.textContent).toContain("SIL OPEN FONT LICENSE Inter");
    const done = [...document.querySelectorAll<HTMLButtonElement>(".sheet .sheet-head button")].find(
      (b) => b.textContent === message("common.done"),
    )!;
    await act(async () => done.click());

    await act(async () => row("THIRD_PARTY_NOTICES.txt").click());
    await flushUi();
    expect(document.querySelector(".sheet")?.textContent).toContain(
      message("settings.could_not_download_retry_later"),
    );
  });
});

describe("Computer Page 4 core modules + Archive Fix + Storage Page + Filtered Projects", () => {
  it("renders removed computer archive directly on MachineSettingsScreenView (!vm.member bug fix)", async () => {
    const removedVm = create(MachineSettingsViewModelSchema, {
      found: true,
      machineId: "mini",
      name: "Mac mini",
      member: false,
      online: false,
      headerDot: MachineStatusDot.GRAY_STATIC,
      headerSubtitle: lit("离线 · 已从账户移除"),
      removedBanner: lit("这台电脑已从账户成员名单移除，权限已吊销。"),
      showStatusEntry: true,
      statusCardDot: MachineStatusDot.GRAY_STATIC,
      statusCardBadge: lit("已移除"),
      shortId: "…8840cc19",
    });
    await mountAsync(
      <MachineSettingsScreenView
        id="mini"
        vm={removedVm}
        go={() => undefined}
        onBack={() => undefined}
        onRetrySettings={() => undefined}
        onUpdateAgentDefaults={() => undefined}
        onUpdateDaemonSettings={() => undefined}
      />,
    );
    expect(host.textContent).toContain("已移除");
    expect(host.textContent).toContain("这台电脑已从账户成员名单移除");
    expect(host.textContent).not.toContain(message("settings.this_device_was_removed_from_the_account"));
  });

  it("renders 4 modules with selective quota warn tint, formatted 7d/30d/cached usage, FULL_ACCESS red nowrap, and CLI sheet pickers", async () => {
    const onToggle = vi.fn();
    const onDefaults = vi.fn();
    const go = vi.fn();
    const fullModeChoice = create(ModeChoiceViewSchema, {
      mode: ApprovalMode.FULL_ACCESS,
      label: create(TextSchema, { literal: "完全放行" }),
      selected: true,
      danger: true,
    });
    const askModeChoice = create(ModeChoiceViewSchema, {
      mode: ApprovalMode.ASK,
      label: create(TextSchema, { literal: "询问" }),
      selected: false,
    });
    const vm = create(MachineSettingsViewModelSchema, {
      found: true,
      machineId: "m-test",
      name: "Workstation",
      member: true,
      online: true,
      editable: true,
      headerDot: MachineStatusDot.GREEN_LIVE,
      headerSubtitle: create(TextSchema, { literal: "在线 · daemon 0.94.0" }),
      showStatusEntry: true,
      statusCardDot: MachineStatusDot.ORANGE_STATIC,
      statusCardBadge: create(TextSchema, { literal: "磁盘紧张" }),
      statusCardWarn: true,
      quotaRows: [
        create(QuotaCliSectionSchema, {
          agent: Agent.CODEX,
          agentName: "Codex",
          summaryPrimaryText: create(TextSchema, { literal: "剩 18%" }),
          summaryPrimaryWarn: true,
          summaryWindowText: create(TextSchema, { literal: "5 小时" }),
        }),
      ],
      showUsageEntry: true,
      usageTokensText: create(TextSchema, { literal: "3.4亿" }),
      usageSummaryText: create(TextSchema, { literal: "近 30 天 3.4亿" }),
      cliVersions: [
        create(CliVersionViewSchema, {
          agent: Agent.CODEX,
          name: "Codex",
          version: "0.91.0",
          verified: false,
          enabled: true,
          lockedLastEnabled: false,
          saving: true,
          showToggle: true,
          canToggle: false,
          defaultModelLabel: create(TextSchema, { literal: "gpt-6-astra" }),
          defaultModeLabel: create(TextSchema, { literal: "完全放行" }),
          defaultModeDanger: true,
          defaults: create(MachineAgentDefaultsViewSchema, {
            agent: Agent.CODEX,
            agentName: "Codex",
            selectedModelLabel: create(TextSchema, { literal: "gpt-6-astra" }),
            selectedMode: ApprovalMode.FULL_ACCESS,
            modeChoices: [askModeChoice, fullModeChoice],
          }),
        }),
        create(CliVersionViewSchema, {
          agent: Agent.CLAUDE,
          name: "Claude Code",
          version: "2.1.0",
          verified: true,
          enabled: false,
          showToggle: true,
          canToggle: true,
          disabledLabel: create(TextSchema, { literal: "已停用" }),
        }),
      ],
      connection: create(ConnectionGroupViewSchema, {
        stage: ConnectionGroupStage.DIRECT,
        toggleChecked: true,
        toggleEnabled: true,
        rowDot: MachineStatusDot.GREEN_LIVE,
        rowValueText: create(TextSchema, { literal: "正在使用 · 14 ms" }),
      }),
      attachmentStorage: create(AttachmentStorageViewSchema, {
        loaded: true,
        summaryText: create(TextSchema, { literal: "480 MB / 512 MB" }),
        summaryWarn: true,
        limitLabel: create(TextSchema, { literal: "512 MB" }),
        quotaChoices: [
          create(QuotaSizeChoiceViewSchema, { bytes: 536_870_912n, label: create(TextSchema, { literal: "512 MB" }) }),
        ],
        selectedQuotaBytes: 536_870_912n,
        usedTotalText: create(TextSchema, { literal: "480 MB" }),
        uploadedText: create(TextSchema, { literal: "400 MB" }),
        previewCacheText: create(TextSchema, { literal: "80 MB" }),
        uploadedPercent: 78,
        previewPercent: 16,
        reservePercent: 6,
      }),
      projectCount: 3,
      projectCountText: create(TextSchema, { literal: "3 个" }),
      shortId: "…1234abcd",
    });

    await mountAsync(
      <MachineSettingsScreenView
        id="m-test"
        vm={vm}
        go={go}
        onBack={() => undefined}
        onRetrySettings={() => undefined}
        onToggleAgent={onToggle}
        onUpdateAgentDefaults={onDefaults}
        onUpdateDaemonSettings={() => undefined}
      />,
    );

    // Module 0 status card with warn badge without dimming
    const ringsCard = host.querySelector<HTMLButtonElement>(".rings-card")!;
    expect(ringsCard.classList.contains("off")).toBe(false);
    expect(ringsCard.querySelector(".rings-hd span")?.classList.contains("warn-txt")).toBe(true);
    await act(async () => ringsCard.click());
    expect(go).toHaveBeenCalledWith("machine-status/m-test");

    // Module 1 quota & usage: primary orange ONLY, window calm ink2
    const quotaRow = host.querySelector<HTMLButtonElement>(".quota-line")!;
    const primarySpan = quotaRow.querySelector(".v .warn-txt")!;
    const windowSpan = quotaRow.querySelector(".v .qt-win")!;
    expect(primarySpan.textContent).toBe("剩 18%");
    expect(windowSpan.textContent).toBe("5 小时");
    expect(windowSpan.classList.contains("warn-txt")).toBe(false);
    expect(host.textContent).toContain("近 30 天 3.4亿");

    // Module 2 CLI rows: unverified subtitle, FULL_ACCESS red nowrap, no flat project list
    const codexCliRow = host.querySelector<HTMLButtonElement>(".cli-row")!;
    expect(codexCliRow.textContent).toContain(message("settings.cli_unverified_short"));
    const modeTag = codexCliRow.querySelector(".red-txt.nowrap")!;
    expect(modeTag.textContent).toBe("完全放行");

    // Module 3 storage row orange summary -> navigates to m/<id>/storage
    const storageRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.textContent?.includes(message("settings.attachment_storage")),
    )!;
    expect(storageRow.querySelector(".v.warn-txt")).toBeTruthy();
    await act(async () => storageRow.click());
    expect(go).toHaveBeenCalledWith("m/m-test/storage");

    // Module 4 management: Projects row navigates to projects/<id>, Device ID mono, NO flat project rows
    const projRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.querySelector(".row-name")?.textContent === message("settings.projects_row"),
    )!;
    expect(projRow.querySelector(".v")?.textContent).toBe("3 个");
    await act(async () => projRow.click());
    expect(go).toHaveBeenCalledWith("projects/m-test");

    // Open CLI sheet: saving spinner + FULL_ACCESS sub-picker
    await act(async () => codexCliRow.click());
    expect(document.querySelector(".sheet .spin")).toBeTruthy();
    const modeRow = [...document.querySelectorAll<HTMLButtonElement>(".sheet button.row")].find((b) =>
      b.textContent?.includes(message("settings.cli_sheet_mode")),
    )!;
    expect(modeRow.querySelector(".v.red-txt")?.textContent).toBe("完全放行");
    await act(async () => modeRow.click());
    const askChoice = [...document.querySelectorAll<HTMLButtonElement>(".sheet [role='radio']")].find((b) =>
      b.textContent?.includes("询问"),
    )!;
    await act(async () => askChoice.click());
    expect(onDefaults).toHaveBeenCalledWith(Agent.CODEX, { mode: ApprovalMode.ASK });
  });

  it("uses radio picker (not <select>) on Attachment Storage secondary page and updates quota limit", async () => {
    const onUpdate = vi.fn();
    const vm = create(MachineSettingsViewModelSchema, {
      found: true,
      machineId: "mac",
      name: "MacBook",
      online: true,
      member: true,
      editable: true,
      attachmentStorage: create(AttachmentStorageViewSchema, {
        loaded: true,
        uploadedText: lit("800 MB"),
        previewCacheText: lit("200 MB"),
        selectedQuotaBytes: 2_000_000_000n,
        showEmergencyReserve: true,
        emergencyReserveText: lit("256 MB"),
        quotaChoices: [
          create(QuotaSizeChoiceViewSchema, { bytes: 2_000_000_000n, label: lit("2 GB"), selected: true }),
          create(QuotaSizeChoiceViewSchema, { bytes: 5_000_000_000n, label: lit("5 GB"), selected: false }),
        ],
      }),
    });
    await mountAsync(
      <AttachmentStorageScreenView
        id="mac"
        vm={vm}
        onBack={() => undefined}
        onRetrySettings={() => undefined}
        onUpdateDaemonSettings={onUpdate}
      />,
    );

    expect(host.querySelector("select")).toBeNull();
    expect(host.querySelector(".stor-bar")).toBeTruthy();
    expect(host.textContent).toContain(message("settings.storage_legend_uploaded"));
    expect(host.textContent).toContain(message("settings.storage_legend_preview"));
    expect(host.textContent).toContain(message("settings.storage_legend_reserve"));

    const limitRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.textContent?.includes(message("settings.storage_limit_row")),
    )!;
    await act(async () => limitRow.click());
    const choices = [...document.querySelectorAll<HTMLButtonElement>(".sheet [role='radio']")];
    expect(choices.length).toBeGreaterThan(1);
    const fiveGb = choices.find((c) => c.textContent?.includes("5 GB"))!;
    await act(async () => fiveGb.click());
    expect(onUpdate).toHaveBeenCalledWith({ imageUploadQuotaBytes: 5_000_000_000n });
  });

  it("renders machine-filtered ManageProjectsScreen with filter pill and reset action, plus CLI deep-link m/<id>/cli/<agent>", async () => {
    const onResetFilter = vi.fn();
    const go = vi.fn();
    await mountAsync(
      <ManageProjectsScreen
        vm={create(ManageProjectsViewSchema, {
          filterMachineId: "mac",
          filterMachineName: "MacBook",
        })}
        onSearch={vi.fn()}
        onTogglePin={vi.fn()}
        onToggleHide={vi.fn()}
        onOpenDirPicker={vi.fn()}
        onDirNavigate={vi.fn()}
        onCloseDirPicker={vi.fn()}
        onAddProject={vi.fn()}
        onSelectProject={vi.fn()}
        onResetFilter={onResetFilter}
        onBack={vi.fn()}
      />,
    );
    expect(host.querySelector(".manage > .banner")?.textContent).toContain("MacBook");
    const resetBtn = host.querySelector<HTMLButtonElement>(".manage > .banner button")!;
    expect(resetBtn.textContent).toBe(message("projects.filter_show_all"));
    await act(async () => resetBtn.click());
    expect(onResetFilter).toHaveBeenCalledTimes(1);

    // Deep link section="cli" subParam="2" opens Claude Code CLI sheet automatically, and the sheet asks for its models
    const onSelectAgent = vi.fn();
    await mountAsync(
      <MachineSettingsScreenView
        id="mac"
        section="cli"
        subParam="2"
        vm={create(MachineSettingsViewModelSchema, {
          found: true, machineId: "mac", name: "MacBook", online: true, member: true, editable: true,
          cliVersions: [create(CliVersionViewSchema, { agent: Agent.CLAUDE, name: "Claude Code", enabled: true, defaults: create(MachineAgentDefaultsViewSchema, { agent: Agent.CLAUDE, agentName: "Claude Code" }) })],
        })}
        go={go}
        onBack={vi.fn()}
        onRetrySettings={vi.fn()}
        onSelectAgent={onSelectAgent}
        onUpdateAgentDefaults={vi.fn()}
        onUpdateDaemonSettings={vi.fn()}
      />,
    );
    expect(document.querySelector(".sheet .sheet-head b")?.textContent).toBe("Claude Code");
    expect(onSelectAgent.mock.calls).toEqual([[Agent.CLAUDE]]);
  });

  it("renders client row subtitle and trailing from core, hides single effort choice, and allows unloaded storage retry", async () => {
    const devVm = create(DevicesViewModelSchema, {
      clientCountText: create(TextSchema, { literal: "共 3 台客户端" }),
      clients: [
        create(ClientRowViewSchema, {
          deviceId: "c-self",
          displayName: "My iPhone",
          description: "iPhone 16 Pro",
          isSelf: true,
          subtitleText: create(TextSchema, { literal: "iPhone 16 Pro · …11112222" }),
          trailingText: create(TextSchema, { literal: "本机" }),
        }),
        create(ClientRowViewSchema, {
          deviceId: "c-peer",
          displayName: "iPad Pro",
          description: "iPadOS",
          isSelf: false,
          subtitleText: create(TextSchema, { literal: "iPadOS · …33334444" }),
          trailingText: create(TextSchema, { literal: "2 小时前" }),
        }),
      ],
    });
    await mountAsync(
      <ClientsScreenView vm={devVm} go={() => undefined} onBack={() => undefined} onRetry={() => undefined} />,
    );
    expect(host.querySelector(".lbl-meta")?.textContent).toBe("共 3 台客户端");
    const peerBtn = [...host.querySelectorAll<HTMLButtonElement>("button.row.client")].find(
      (b) => b.querySelector(".row-name b")?.textContent === "iPad Pro",
    )!;
    expect(peerBtn.querySelector(".row-name small")?.textContent).toContain("…33334444");
    expect(peerBtn.querySelector(".v")?.textContent).toBe("2 小时前");

    // Unloaded storage remains clickable and AttachmentStorageScreenView shows error + retry
    const go = vi.fn();
    const onRetry = vi.fn();
    const vm = create(MachineSettingsViewModelSchema, {
      found: true,
      machineId: "m-unload",
      name: "Workbox",
      member: true,
      online: true,
      editable: true,
      cliSwitchesFooter: create(TextSchema, { literal: "停用只影响新建会话选项" }),
      cliVersions: [
        create(CliVersionViewSchema, {
          agent: Agent.CODEX,
          name: "Codex",
          version: "1.0.0",
          verified: true,
          enabled: true,
          showToggle: true,
          canToggle: true,
          defaults: create(MachineAgentDefaultsViewSchema, {
            agent: Agent.CODEX,
            agentName: "Codex",
            effortChoices: [create(EffortChoiceViewSchema, { id: "medium", label: create(TextSchema, { literal: "中" }), selected: true })],
          }),
        }),
        create(CliVersionViewSchema, {
          agent: Agent.CLAUDE,
          name: "Claude Code",
          version: "2.0.0",
          verified: true,
          enabled: true,
          showToggle: true,
          canToggle: true,
        }),
      ],
      attachmentStorage: create(AttachmentStorageViewSchema, { loaded: false }),
      settingsError: create(TextSchema, { literal: "读取设置失败" }),
    });
    await mountAsync(
      <MachineSettingsScreenView
        id="m-unload"
        vm={vm}
        go={go}
        onBack={() => undefined}
        onRetrySettings={onRetry}
        onUpdateAgentDefaults={() => undefined}
        onUpdateDaemonSettings={() => undefined}
      />,
    );
    const storBtn = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.textContent?.includes(message("settings.attachment_storage")),
    )!;
    expect(storBtn.disabled).toBe(false);
    await act(async () => storBtn.click());
    expect(go).toHaveBeenCalledWith("m/m-unload/storage");

    // Open CLI sheet: single effort hides 推理强度 row; cliSwitchesFooter displays even without leaseExpired
    const codexBtn = host.querySelector<HTMLButtonElement>(".cli-row")!;
    await act(async () => codexBtn.click());
    expect(document.querySelector(".sheet")?.textContent).toContain("停用只影响新建会话选项");
    expect(document.querySelector(".sheet")?.textContent).not.toContain(message("settings.cli_sheet_effort"));

    await mountAsync(
      <AttachmentStorageScreenView
        id="m-unload"
        vm={vm}
        onBack={() => undefined}
        onRetrySettings={onRetry}
        onUpdateDaemonSettings={() => undefined}
      />,
    );
    expect(host.textContent).toContain("读取设置失败");
    const retryBtn = host.querySelector<HTMLButtonElement>(".banner.err button")!;
    await act(async () => retryBtn.click());
    expect(onRetry).toHaveBeenCalled();
  });
});

describe("Stylesheet invariants (46px/34px alignment, desktop 640px pane, 200% wrap, locked switch)", () => {
  it("enforces design-system CSS tokens and container wrapping rules in styles.css", () => {
    const css = readFileSync("src/styles.css", "utf8");
    expect(css).toMatch(/\.set\s+\.row\.has-ic\s*\+\s*\.row\.has-ic::before\s*\{[^}]*left:\s*46px/);
    expect(css).toMatch(/\.dx\s*\+\s*\.dx::before\s*\{[^}]*left:\s*34px/);
    expect(css).toContain("calc((100% - 640px) / 2)");
    // Fixed words are never broken by a long value (a client's real name), which takes a second line instead.
    expect(css).toMatch(/\.set \.row > \.row-name:not\(:has\(\*\)\)\s*\{[^}]*flex:\s*1 0 auto/);
    expect(css).toMatch(/\.set \.row > \.v:not\(:has\(\*\)\)\s*\{[^}]*line-clamp:\s*2/);
    // Rows are stacked for larger text only: a list on a 360 px phone is 20.5rem wide.
    expect(css).toMatch(/@container\s*\(max-width:\s*17rem\)\s*\{\s*\.set \.row:not\(\.col\)\s*\{[^}]*flex-wrap:\s*wrap/);
    expect(css).toMatch(/\.nowrap\s*\{[^}]*white-space:\s*nowrap/);
    expect(css).toMatch(/\.sw:disabled:not\(\[aria-busy\]\)\s*\{[^}]*opacity:\s*\.4/);
  });

  it("renders five palette swatches from Core paletteChoices in exact order and forwards selection to Core", async () => {
    const onSetPalette = vi.fn();
    await mountAsync(
      settingsProps(
        create(SettingsViewModelSchema, { online: true, hasAccount: true, appearance: makeAppearance() }),
        vi.fn(),
        vi.fn(),
        onSetPalette,
      ),
    );
    const swatches = [...host.querySelectorAll<HTMLButtonElement>(".pal-row button.pal-swatch")];
    expect(swatches.map((b) => b.dataset.paletteChoice)).toEqual(["mono", "navy", "teal", "green", "wine"]);
    expect(swatches.map((b) => b.getAttribute("aria-label"))).toEqual([
      message("settings.palette_mono"),
      message("settings.palette_navy"),
      message("settings.palette_teal"),
      message("settings.palette_green"),
      message("settings.palette_wine"),
    ]);
    expect(swatches[0].getAttribute("aria-checked")).toBe("true");
    await act(async () => {
      swatches[4].click();
    });
    expect(onSetPalette).toHaveBeenCalledWith(PalettePreference.WINE);
  });
});

describe("Browser notification prefs sync on direct subroute visit and visibilitychange", () => {
  afterEach(() => {
    location.hash = "";
    localStorage.clear();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("calls syncBrowserPrefs when directly visiting #/settings/notifications and on foreground return", async () => {
    localStorage.setItem("ra-push", JSON.stringify({ attention: true, turns: false, scheduled: true }));
    let permission: NotificationPermission = "default";
    vi.stubGlobal("Notification", { get permission() { return permission; } });
    vi.stubGlobal("PushManager", class {});
    vi.stubGlobal("navigator", {
      serviceWorker: {},
      userAgent: "Mozilla/5.0 Chrome/120.0",
      onLine: true,
    });
    location.hash = "#/settings/notifications";

    class StubRemote extends Remote {
      constructor() { super({ server: "https://ra.example.com", deviceId: "dev-notif-direct" }); }
      override securityConfig() { return undefined; }
    }
    const remote = new StubRemote();
    const coreHost = new CoreHost(undefined);
    coreHost.attachRemote(remote);
    const syncSpy = vi.spyOn(coreHost, "syncBrowserPrefs");
    try {
      await mountAsync(<Workspace remote={remote} />);
      expect(syncSpy).toHaveBeenCalled();
      expect(coreHost.viewSettings().notifications?.notifyAttention).toBe(true);
      expect(coreHost.viewSettings().notifications?.pushState).toBe(PushRegistrationState.DISABLED);

      // User grants permission in browser settings and foreground resume syncs prefs.
      permission = "granted";
      await act(async () => {
        coreHost.setForeground(true);
        coreHost.syncBrowserPrefs();
      });
      expect(coreHost.viewSettings().notifications?.pushState).toBe(PushRegistrationState.ACTIVE);

      // Re-hydrating while a push registration failure is active must NOT clobber FAILED state.
      coreHost.dispatchSettings({
        case: "pushPrefsApplied",
        value: create(PushPrefsAppliedEventSchema, {
          opId: 0n,
          ok: false,
          supported: true,
          permission: NotificationPermissionState.GRANTED,
          pushState: PushRegistrationState.FAILED,
          errorDetail: "relay unreachable",
          retryable: true,
        }),
      });
      expect(coreHost.viewSettings().notifications?.pushState).toBe(PushRegistrationState.FAILED);
      await act(async () => {
        coreHost.syncBrowserPrefs();
      });
      expect(coreHost.viewSettings().notifications?.pushState).toBe(PushRegistrationState.FAILED);
    } finally {
      await act(async () => { root?.unmount(); });
      root = undefined;
      coreHost.dispose();
    }
  });

  it("saves a client's new name once, and not again while it is being saved", async () => {
    const onUpdateName = vi.fn();
    const baseVm = create(ClientDetailViewModelSchema, {
      found: true,
      displayName: "My Browser",
      defaultName: "Chrome",
      showNameRow: true,
      canRename: true,
      renameSaving: false,
    });
    await mountAsync(
      <ClientDetailScreenView
        vm={baseVm}
        onBack={() => undefined}
        onUpdateName={onUpdateName}
      />,
    );

    const nameRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
      b.textContent?.includes(message("settings.name")),
    )!;
    await act(async () => nameRow.click());
    const submit = () => act(async () => {
      document.querySelector(".input-dialog")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    await submit();
    expect(onUpdateName).toHaveBeenCalledTimes(1);

    await act(async () => {
      root!.render(
        <ClientDetailScreenView
          vm={create(ClientDetailViewModelSchema, { ...baseVm, renameSaving: true })}
          onBack={() => undefined}
          onUpdateName={onUpdateName}
        />,
      );
    });
    await submit();
    expect(onUpdateName).toHaveBeenCalledTimes(1);
  });

  it("resets ClientPage and MachinePage local modal state when switching device or machine routes", async () => {
    const { DemoRemote } = await import("../dev/demo");
    const { getCoreHost } = await import("../core/host");
    const { waitForDom } = await import("../test/wait");
    const { demoMachines } = await import("../test/remote-fixture");
    const r = DemoRemote.create(new URLSearchParams(), async () => undefined);
    const core = getCoreHost(r);
    const clients = core.viewDevices().clients;
    expect(clients.length).toBeGreaterThanOrEqual(2);
    const machines = [...demoMachines(r).keys()];
    expect(machines.length).toBeGreaterThanOrEqual(2);
    try {
      // 1) ClientPage: open rename dialog on client 0, navigate to client 1 -> dialog closes.
      location.hash = `#/c/${encodeURIComponent(clients[0]!.deviceId)}`;
      await mountAsync(<Workspace remote={r} />);
      await waitForDom(() => {
        expect(host.textContent).toContain(clients[0]!.displayName);
      });
      const nameRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
        b.textContent?.includes(message("settings.name")),
      )!;
      expect(nameRow).toBeDefined();
      await act(async () => { nameRow.click(); });
      expect(document.querySelector(".input-dialog")).not.toBeNull();

      await act(async () => {
        location.hash = `#/c/${encodeURIComponent(clients[1]!.deviceId)}`;
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await waitForDom(() => {
        expect(host.textContent).toContain(clients[1]!.displayName);
      });
      expect(document.querySelector(".input-dialog")).toBeNull();

      // 2) MachinePage: open runtime sheet on machine 0, switch to machine 1 -> state resets.
      location.hash = `#/m/${encodeURIComponent(machines[0]!)}`;
      await act(async () => {
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await waitForDom(() => {
        const timeoutRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
          b.textContent?.includes(message("settings.approval_timeout")),
        );
        expect(timeoutRow).toBeDefined();
      });
      const timeoutRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
        b.textContent?.includes(message("settings.approval_timeout")),
      )!;
      await act(async () => { timeoutRow.click(); });
      expect(document.querySelector(".sheet")).not.toBeNull();

      await act(async () => {
        location.hash = `#/m/${encodeURIComponent(machines[1]!)}`;
        window.dispatchEvent(new HashChangeEvent("hashchange"));
      });
      await waitForDom(() => {
        expect(document.querySelector(".sheet")).toBeNull();
      });
    } finally {
      await act(async () => { root?.unmount(); });
      root = undefined;
      r.dispose();
    }
  });

  it("skips OVERVIEW polling on MachinePage storage section and avoids duplicate machineSettingsOpen or cross-screen subscriptions in DeviceActions", async () => {
    const { DemoRemote } = await import("../dev/demo");
    const { getCoreHost } = await import("../core/host");
    const { ScreenTarget } = await import("../gen/remoteagent/core/v1/app_pb");
    const { MachinePage } = await import("./MachineSettings");
    const { DeviceActions } = await import("./DeviceManagement");
    const r = DemoRemote.create(new URLSearchParams(), async () => undefined);
    const core = getCoreHost(r);
    const watchStatusSpy = vi.spyOn(core, "watchMachineStatus");
    const openSettingsSpy = vi.spyOn(core, "machineSettingsOpen");
    const subSpy = vi.spyOn(core, "subscribe");
    try {
      await mountAsync(<MachinePage remote={r} id="mac" section="storage" go={() => undefined} onBack={() => undefined} />);
      expect(watchStatusSpy).not.toHaveBeenCalled();
      expect(openSettingsSpy).toHaveBeenCalledTimes(1);
      expect(subSpy.mock.calls.filter(([t]) => t === ScreenTarget.CLIENT_DETAIL)).toHaveLength(0);
      expect(subSpy.mock.calls.filter(([t]) => t === ScreenTarget.MACHINE_STATUS)).toHaveLength(0);

      subSpy.mockClear();
      await mountAsync(<DeviceActions remote={r} id="mac" machine />);
      expect(subSpy.mock.calls.filter(([t]) => t === ScreenTarget.CLIENT_DETAIL)).toHaveLength(0);

      subSpy.mockClear();
      await mountAsync(<DeviceActions remote={r} id="dev-1" />);
      expect(subSpy.mock.calls.filter(([t]) => t === ScreenTarget.MACHINE_SETTINGS)).toHaveLength(0);
    } finally {
      await act(async () => { root?.unmount(); });
      root = undefined;
      r.dispose();
    }
  });
});
