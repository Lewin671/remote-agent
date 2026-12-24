import { t as message } from "../i18n";
import { demoDevices } from "../test/remote-fixture";
// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { DemoRemote } from "../dev/demo";
import {
  DeviceActions,
  PairCodePage,
} from "./DeviceManagement";
// This UI test exercises pairing/SAS, not Vite's cold QR-library import.
// QR loading behavior is covered in lazy-qr.test.tsx.
const qr = vi.hoisted(() => ({ generate: vi.fn(async (_url: string) => "data:image/gif;base64,pairing-fixture") }));
vi.mock("../qr-code", () => ({ pairingQRCode: qr.generate }));
(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement, root: Root;
const remotes: DemoRemote[] = [];
afterEach(() => {
  if (root) act(() => root.unmount());
  host?.remove();
  for (const r of remotes.splice(0)) r.dispose();
  qr.generate.mockClear();
});
async function mount(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(node));
}
const button = (label: string) =>
  [...host.querySelectorAll("button")].find((b) => b.textContent === label)!;
async function click(label: string) {
  await act(async () => button(label).click());
}
function demo(q: string) {
  const r = DemoRemote.create(new URLSearchParams(q), async () => {});
  remotes.push(r);
  r.start();
  return r;
}
it.each(["authority", "member", "machine"])(
  "offers remove and archive actions only to the authority: %s",
  async (role) => {
    const r = demo(`role=${role}&archive=1`);
    const go = vi.fn();
    await mount(<DeviceActions remote={r} id="mini" machine go={go} />);
    expect(!!button(message("security.rejoin_and_resume_sessions"))).toBe(role === "authority");
    expect(!!button(message("security.delete_this_computer_s_records"))).toBe(role === "authority");
  },
);
it("shows a QR code and dispatches SAS confirmation, approve, and replacement candidate toggles through Core", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const { AddDeviceActionKind, AddDeviceStep, getCoreHost } = await import("../core/host");
  const { AddDeviceViewModelSchema, PairingCandidateItemViewSchema } = await import(
    "../gen/remoteagent/core/v1/security_view_pb"
  );
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");

  const r = demo("role=authority");
  const coreHost = getCoreHost(r);
  vi.spyOn(coreHost, "addDeviceOpen").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "addDeviceClose").mockImplementation(() => undefined);
  const actSpy = vi.spyOn(coreHost, "addDeviceAction").mockImplementation(() => undefined);
  const code = { formattedCode: "1234 5678", qrUrl: "https://app.example.com/#/pair?code=12345678" };
  const vmSpy = vi.spyOn(coreHost, "viewAddDevice").mockReturnValue(
    create(AddDeviceViewModelSchema, { step: AddDeviceStep.WAITING_JOINER, ...code }),
  );
  await mount(<PairCodePage remote={r} onBack={() => {}} />);
  expect(qr.generate).toHaveBeenCalledExactlyOnceWith("https://app.example.com/#/pair?code=12345678");
  expect(host.querySelector(".security-qr")?.getAttribute("src")).toBe("data:image/gif;base64,pairing-fixture");
  expect(host.textContent).toContain("1234 5678");

  // The code is used up once a device asks to join.
  vmSpy.mockReturnValue(
    create(AddDeviceViewModelSchema, {
      step: AddDeviceStep.COMPARE_SAS,
      ...code,
      sasEmoji: ["🚀", "🧭", "🔑", "🧩"],
      sasConfirmedChecked: false,
      canApprove: false,
      canCancel: true,
      replaceOldLabel: create(TextSchema, { key: "security.also_remove_old_devices" }),
      replaceOldHint: create(TextSchema, { key: "security.also_remove_old_devices_hint" }),
      replacementCandidates: [
        create(PairingCandidateItemViewSchema, {
          deviceId: "old-pixel-stale",
          title: "Pixel 3",
          subtitle: create(TextSchema, {
            join: [
              create(TextSchema, { literal: "Android 14 · Pixel 3 · old-pix1" }),
              create(TextSchema, { key: "time.yesterday" }),
            ],
            separatorLiteral: " · ",
          }),
          selected: true,
        }),
        create(PairingCandidateItemViewSchema, {
          deviceId: "old-pixel-active",
          title: "Active Pixel",
          subtitle: create(TextSchema, {
            join: [
              create(TextSchema, { literal: "Android 15 · Pixel 3 · old-pix2" }),
              create(TextSchema, { key: "time.just_now" }),
            ],
            separatorLiteral: " · ",
          }),
          selected: false,
        }),
      ],
    }),
  );

  await act(async () => root.render(<PairCodePage key="compare" remote={r} onBack={() => {}} />));
  expect(host.querySelector(".security-qr")).toBeNull();
  expect(host.textContent).not.toContain("1234 5678");
  expect(host.textContent).toContain(message("security.also_remove_old_devices"));
  expect(host.textContent).toContain("Android 14 · Pixel 3");
  expect(host.textContent).toContain("old-pix1");
  expect(host.textContent).toContain(message("time.yesterday"));
  expect(host.textContent).toContain("old-pix2");
  expect(host.textContent).toContain(message("time.just_now"));
  expect(button(message("security.allow_to_join")).disabled).toBe(true);

  const checkboxes = [...host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
  expect(checkboxes).toHaveLength(3);
  expect(checkboxes.map((box) => box.checked)).toEqual([true, false, false]);

  await act(async () => checkboxes[2].click());
  expect(actSpy).toHaveBeenCalledWith(AddDeviceActionKind.SET_SAS_CONFIRMED, { flag: true });

  await act(async () => checkboxes[0].click());
  expect(actSpy).toHaveBeenCalledWith(AddDeviceActionKind.TOGGLE_REMOVE_CANDIDATE, {
    deviceId: "old-pixel-stale",
    flag: false,
  });
});

it("labels an unfinished candidate and offers explicit removal to pair again", async () => {
  const { ClientsPage } = await import("./Settings");
  const { DeviceKind } = await import("../gen/remoteagent/v1/relay_pb");
  const { patchSyncState } = await import("../test/remote-fixture");
  const r = demo("role=authority");
  vi.spyOn(r, "loadDevices").mockResolvedValue();
  const nextDevices = new Map(demoDevices(r));
  nextDevices.set("candidate", { id: "candidate", kind: DeviceKind.CLIENT, createdMs: 0n, lastSeenMs: 0n, metaRev: 0n, pairingIncomplete: true });
  patchSyncState(r, { devices: nextDevices });
  await mount(<ClientsPage remote={r} go={() => {}} onBack={() => {}} />);
  expect(host.textContent).toContain(message("settings.unfinished_pairing"));
  expect(host.textContent).toContain(message("security.after_removing_this_unfinished_pairing_generate_a_new_code"));
  expect(host.querySelectorAll(".row.client")).toHaveLength(3);
  const { getCoreHost } = await import("../core/host");
  const remove = vi.spyOn(getCoreHost(r), "removeDevice").mockImplementation(() => undefined);
  await click(message("security.remove_unfinished_pairing"));
  await act(async () => [...document.querySelectorAll<HTMLButtonElement>("button")].find(b => b.textContent === message("common.remove"))!.click());
  expect(remove).toHaveBeenCalledWith("candidate");
});

it("calls this device 当前 in its list and detail", async () => {
  const { ClientsPage, ClientPage } = await import("./Settings");
  const r = demo("role=authority");
  await mount(<ClientsPage remote={r} go={() => {}} onBack={() => {}} />);
  expect(host.querySelector(".row.client .v")?.textContent).toBe(message("settings.current"));
  await act(async () => root.render(<ClientPage remote={r} id={r.account.deviceId} onBack={() => {}} />));
  expect(host.querySelector(".navbar")?.textContent).toContain(message("settings.current"));
  expect(host.querySelector(".navbar")?.textContent).not.toContain("当前客户端");
});

it("closes the rename sheet in demo mode and preserves the renamed name across loadDevices", async () => {
  const { ClientPage } = await import("./Settings");
  const r = demo("role=authority");
  await mount(<ClientPage remote={r} id={r.account.deviceId} onBack={() => {}} />);
  const nameRow = [...host.querySelectorAll<HTMLButtonElement>("button.row")].find((b) =>
    b.textContent?.includes(message("settings.name")),
  )!;
  await act(async () => nameRow.click());
  const input = document.querySelector<HTMLInputElement>("input.field")!;
  expect(input).toBeTruthy();
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  await act(async () => {
    setter.call(input, "Demo Desk");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const saveBtn = [...document.querySelectorAll<HTMLButtonElement>(".dialog button.pri")].find((b) =>
    b.textContent === message("common.save"),
  )!;
  await act(async () => saveBtn.click());
  expect(document.querySelector(".dialog")).toBeNull();
  expect(host.querySelector(".navbar")?.textContent).toContain("Demo Desk");

  // Re-syncing demo fixtures via loadDevices / syncDemoToCore must NOT revert the rename.
  await act(async () => {
    await r.loadDevices();
  });
  expect(host.querySelector(".navbar")?.textContent).toContain("Demo Desk");
});

it("retries from the banner that says what went wrong", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const { AddDeviceActionKind, AddDeviceStep, getCoreHost } = await import("../core/host");
  const { AddDeviceViewModelSchema, SecurityBannerViewSchema } = await import("../gen/remoteagent/core/v1/security_view_pb");
  const { TextSchema } = await import("../gen/remoteagent/core/v1/text_pb");

  const r = demo("role=authority");
  const coreHost = getCoreHost(r);
  vi.spyOn(coreHost, "addDeviceOpen").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "addDeviceClose").mockImplementation(() => undefined);
  const actSpy = vi.spyOn(coreHost, "addDeviceAction").mockImplementation(() => undefined);

  vi.spyOn(coreHost, "viewAddDevice").mockReturnValue(
    create(AddDeviceViewModelSchema, {
      step: AddDeviceStep.DELIVERING,
      formattedCode: "1234 5678",
      sasEmoji: ["🚀", "🧭", "🔑", "🧩"],
      banner: create(SecurityBannerViewSchema, {
        visible: true,
        text: create(TextSchema, { literal: "relay down" }),
        actionLabel: create(TextSchema, { key: "common.retry" }),
      }),
    }),
  );
  await mount(<PairCodePage remote={r} onBack={() => {}} />);
  await click(message("common.retry"));
  expect(actSpy).toHaveBeenCalledWith(AddDeviceActionKind.RETRY);
});

it("exposes native unchecked checkbox role and accessible label text across all security confirmation rows and multiselect question options", async () => {
  const { create } = await import("@bufbuild/protobuf");
  const { getCoreHost, AddDeviceStep } = await import("../core/host");
  const { AddDeviceViewModelSchema, PairingCandidateItemViewSchema } = await import("../gen/remoteagent/core/v1/security_view_pb");
  const { CodeBackup } = await import("./AuthorityKit");
  const { Dock } = await import("./Dock");
  const {
    SessionDockKind,
    SessionDockViewSchema,
    SessionQuestionDockViewSchema,
    SessionQuestionOptionViewSchema,
    SessionQuestionStepViewSchema,
  } = await import("../gen/remoteagent/core/v1/session_view_pb");

  // 1) Recovery code offline backup confirmation (create / recover / rotate / handoff)
  await mount(<CodeBackup code="ABCD-EFGH-1234" saved={false} onSaved={() => {}} />);
  const backupInput = host.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
  expect(backupInput).not.toBeNull();
  expect(backupInput.checked).toBe(false);
  expect(backupInput.closest("label")?.textContent?.trim()).toBe(message("security.i_saved_the_new_recovery_code_offline"));

  // 2) SAS pattern match & old-device replacement confirmations
  const r = demo("role=authority");
  const coreHost = getCoreHost(r);
  vi.spyOn(coreHost, "addDeviceOpen").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "addDeviceClose").mockImplementation(() => undefined);
  vi.spyOn(coreHost, "viewAddDevice").mockReturnValue(
    create(AddDeviceViewModelSchema, {
      step: AddDeviceStep.COMPARE_SAS,
      formattedCode: "1234 5678",
      sasEmoji: ["🚀", "🧭", "🔑", "🧩"],
      sasConfirmedChecked: false,
      replacementCandidates: [
        create(PairingCandidateItemViewSchema, {
          deviceId: "old-dev",
          title: "Old Phone",
          selected: false,
        }),
      ],
    }),
  );
  await act(async () => root.render(<PairCodePage remote={r} onBack={() => {}} />));
  const pairChecks = [...host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
  expect(pairChecks).toHaveLength(2);
  expect(pairChecks[0].checked).toBe(false);
  expect(pairChecks[0].closest("label")?.textContent).toContain("Old Phone");
  expect(pairChecks[1].checked).toBe(false);
  expect(pairChecks[1].closest("label")?.textContent).toContain(
    message("security.patterns_match_the_new_device_confirmed_first"),
  );

  // 3) Multi-select Question dock options expose role="checkbox" + aria-checked="false" when unchecked
  const qDock = create(SessionDockViewSchema, {
    hasItem: true,
    kind: SessionDockKind.QUESTION,
    itemId: "q1",
    detail: {
      case: "question",
      value: create(SessionQuestionDockViewSchema, {
        questionId: "q1",
        question: create(SessionQuestionStepViewSchema, {
          multiSelect: true,
          questionText: "选择要检查的项",
          options: [
            create(SessionQuestionOptionViewSchema, { optionNum: 1, label: "权限校验" }),
            create(SessionQuestionOptionViewSchema, { optionNum: 2, label: "日志脱敏" }),
          ],
        }),
        selectedOptionNums: [2],
      }),
    },
  });
  await act(async () =>
    root.render(
      <Dock
        dock={qDock}
        onExpand={() => {}}
        onDetail={() => {}}
        onPlan={() => {}}
        onTerminal={() => {}}
        onEditApprovalDeny={() => {}}
        onReportApprovalLayout={() => {}}
        onSetDockFold={() => {}}
        onResolveApproval={() => {}}
        onToggleQuestionOption={() => {}}
        onAnswerQuestion={() => {}}
        onAnswerPlan={() => {}}
        onRetryCommand={() => {}}
        onAbandonCommand={() => {}}
      />,
    ),
  );
  const optChecks = [...host.querySelectorAll<HTMLButtonElement>('[role="checkbox"]')];
  expect(optChecks).toHaveLength(2);
  expect(optChecks[0].getAttribute("aria-checked")).toBe("false");
  expect(optChecks[1].getAttribute("aria-checked")).toBe("true");
});
