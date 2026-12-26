// Adding a device, driven strictly by Go `clientcore`'s `AddDeviceViewModel` (Screen 52)
// and Core's managed `TIMER_KIND_SECURITY_POLL` timers. Zero iOS polling loops live here.
import RACore
import RAProto
import SwiftUI
import UIKit
import UniformTypeIdentifiers

struct AddDeviceScreen: View {
    var replacing = ""
    @Environment(AppModel.self) private var app
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @ScaledMetric(relativeTo: .largeTitle) private var codeSize: CGFloat = 40

    var body: some View {
        let vm = context.core.addDevice
        let isManager = app.isDemo ? context.core.settings.isManager : (vm.step != .notManager)
        let nonManagerHint = vm.nonManagerHint.rendered().or(context.core.settings.addDeviceHint.rendered())
        SettingsPage {
            if !isManager {
                Prose(nonManagerHint)
            } else {
                let howTo = app.isDemo ? L10n.securityComputerRunRemoteAgentAccountJoinAndEnterThe() : vm.howTo.rendered()
                if !howTo.isEmpty { Prose(howTo) }
                if !app.isDemo {
                    stepContent(vm)
                    SecurityBanner(banner: vm.banner) {
                        switch vm.banner.action {
                        case .retry:
                            Task { await context.coreHost.addDeviceAction(.retry) }
                        case .refill, .restart:
                            Task { await context.coreHost.addDeviceAction(.generate) }
                        case .none, .UNRECOGNIZED:
                            break
                        }
                    }
                    .padding(.horizontal, 16).padding(.top, 8)
                }
            }
        }
        .navBar(replacing.isEmpty ? L10n.homeAddDevice() : L10n.securityRejoinAndResumeSessions())
        .debugSignal("schedule.pair.start") {
            #if DEBUG
            guard URL(string: context.account.server)?.host == "127.0.0.1" else { return }
            Task {
                await context.coreHost.addDeviceAction(.generate)
                let deadline = ContinuousClock.now + .seconds(10)
                while ContinuousClock.now < deadline {
                    let raw = context.core.addDevice.rawCode
                    if !raw.isEmpty {
                        ScheduleAcceptance.write("pair-code", raw)
                        return
                    }
                    try? await Task.sleep(nanoseconds: 50_000_000)
                }
            }
            #endif
        }
        .debugSignal("schedule.pair.approve") {
            #if DEBUG
            guard URL(string: context.account.server)?.host == "127.0.0.1" else { return }
            Task {
                let deadline = ContinuousClock.now + .seconds(15)
                while ContinuousClock.now < deadline {
                    let cur = context.core.addDevice
                    if cur.step == .compareSas && !cur.sasEmoji.isEmpty {
                        ScheduleAcceptance.write("pair-sas", cur.sasEmoji.joined(separator: " "))
                        await context.coreHost.addDeviceAction(.setSasConfirmed, flag: true)
                        await context.coreHost.addDeviceAction(.approve)
                        return
                    }
                    try? await Task.sleep(nanoseconds: 50_000_000)
                }
            }
            #endif
        }
        .task {
            await context.coreHost.openSettings()
            guard !app.isDemo else { return }
            await context.coreHost.addDeviceOpen(replacesDeviceID: replacing)
        }
        .onDisappear {
            guard !app.isDemo else { return }
            let host = context.coreHost
            let rep = replacing
            Task { await host.addDeviceClose(replacesDeviceID: rep) }
        }
    }

    @ViewBuilder private func stepContent(_ vm: PBAddDeviceViewModel) -> some View {
        switch vm.step {
        case .notManager, .failed:
            // What went wrong is on the banner, with the way to try again.
            EmptyView()
        case .idle, .generating, .unspecified, .UNRECOGNIZED:
            LoadingRow()
        case .waitingJoiner:
            VStack(spacing: 0) {
                if !vm.qrURL.isEmpty {
                    QRCodeView(text: vm.qrURL, label: L10n.securityQrCodeForAddingADevice())
                }
                Text(vm.formattedCode)
                    .font(.system(size: min(codeSize, 56), weight: .semibold, design: .monospaced))
                    .kerning(2.4).lineLimit(1).minimumScaleFactor(0.5)
                    .ink(DS.ink)
                    .textSelection(.enabled)
                    .padding(.top, 20)
                let validText = vm.validUntilText.rendered()
                if !validText.isEmpty {
                    Text(validText).font(.footnote).ink(DS.ink2).padding(.top, 8)
                }
                IconText(Mark.progress, L10n.securityWaitingForTheNewDeviceToEnterThePairing()).padding(.top, 14)
                // Leaving the page takes the code back.
                TextAction(L10n.securityIosCopyPairingCode(), alignment: .center) {
                    Self.copyPairingCode(vm.rawCode)
                }
                .padding(.top, 8)
            }
            .frame(maxWidth: .infinity)
            .padding(16)
        case .compareSas:
            PatternFigure(emoji: vm.sasEmoji, text: L10n.securityCompareThe4PatternsOnTheNewDeviceConfirm())
            if !vm.replacementCandidates.isEmpty {
                let headerLabel = vm.replaceOldLabel.rendered().or(L10n.securityAlsoRemoveOldDevices())
                let hintText = vm.replaceOldHint.rendered()
                GroupCard {
                    Text(headerLabel)
                        .font(.body.weight(.medium))
                        .ink(DS.ink)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 16)
                        .padding(.top, 12)
                        .padding(.bottom, hintText.isEmpty ? 6 : 4)
                    if !hintText.isEmpty {
                        Text(hintText)
                            .font(.footnote)
                            .ink(DS.ink2)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 16)
                            .padding(.bottom, 8)
                    }
                    ForEach(vm.replacementCandidates, id: \.deviceID) { cand in
                        let sub = cand.subtitle.rendered()
                        CheckRow(
                            isOn: Binding(
                                get: { cand.selected },
                                set: { selected in
                                    Task {
                                        await context.coreHost.addDeviceAction(
                                            .toggleRemoveCandidate,
                                            flag: selected,
                                            deviceID: cand.deviceID
                                        )
                                    }
                                }
                            )
                        ) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(cand.title).font(.subheadline.weight(.semibold)).ink(DS.ink).lineLimit(1)
                                if !sub.isEmpty {
                                    Text(sub).font(.footnote).ink(DS.ink2).lineLimit(2)
                                }
                            }
                        }
                        .padding(.horizontal, 16)
                        .padding(.vertical, 6)
                    }
                }
                .padding(.bottom, 12)
            }
            CheckRow(
                L10n.securityPatternsMatchTheNewDeviceConfirmedFirst(),
                isOn: Binding(
                    get: { vm.sasConfirmedChecked },
                    set: { checked in
                        Task { await context.coreHost.addDeviceAction(.setSasConfirmed, flag: checked) }
                    }
                )
            )
            .padding(.horizontal, DS.Space.page).padding(.bottom, 12)
            HStack(spacing: 10) {
                Btn(L10n.approvalDeny(), kind: .secondary, enabled: vm.canCancel && !vm.busy) {
                    Task { await context.coreHost.addDeviceAction(.cancel) }
                    nav.back(from: .addDevice(replacing: replacing))
                }
                Btn(L10n.securityAllowToJoin(), kind: .primary, enabled: vm.canApprove && !vm.busy) {
                    Task { await context.coreHost.addDeviceAction(.approve) }
                }
            }
            .padding(.horizontal, 16).padding(.bottom, 16)
        case .approving, .delivering:
            // Held up, there is nothing left to wait for or to compare: only what went wrong, on the banner.
            if !vm.banner.visible {
                if !vm.sasEmoji.isEmpty {
                    PatternFigure(emoji: vm.sasEmoji, text: L10n.securityApprovedConfirmThePatternsOnTheNewDevice())
                }
                IconText(Mark.progress, L10n.securityApprovedWaitingForTheNewDeviceToFinishBinding())
                    .frame(maxWidth: .infinity).padding(.vertical, 12)
            }
        case .done:
            DoneFigure(text: L10n.securityDeviceJoined())
            let warning = vm.removeOldWarning.rendered()
            if !warning.isEmpty {
                GroupBanner(warning, tone: .warn)
            }
            Btn(L10n.commonDone(), kind: .primary) { nav.back(from: .addDevice(replacing: replacing)) }
                .padding(.horizontal, 16).padding(.top, 8)
            if replacing.isEmpty {
                TextAction(L10n.securityAddAnotherDevice(), enabled: vm.canGenerate && !vm.busy, alignment: .center) {
                    Task { await context.coreHost.addDeviceAction(.generate) }
                }
                .frame(maxWidth: .infinity).padding(.top, 8)
            }
        }
    }

    /// Copies a live device-enrollment pairing code locally with a 5-minute expiration so it never syncs via Universal Clipboard.
    @MainActor
    static func copyPairingCode(_ code: String, pasteboard: UIPasteboard = .general) {
        pasteboard.setItems(
            [[UTType.utf8PlainText.identifier: code]],
            options: [
                .localOnly: true,
                .expirationDate: Date().addingTimeInterval(300),
            ]
        )
    }
}

/// What a pairing ends on: a check, and what has come of it.
private struct DoneFigure: View {
    let text: String
    @ScaledMetric(relativeTo: .largeTitle) private var side: CGFloat = 52

    var body: some View {
        let side = min(side, 76)
        VStack(spacing: 14) {
            Image(systemName: "checkmark").font(.system(size: side * 0.42, weight: .bold)).foregroundStyle(DS.priInk)
                .frame(width: side, height: side)
                .background { Circle().fill(DS.pri) }
                .accessibilityHidden(true)
            Text(text).font(.body.weight(.semibold)).ink(DS.ink).multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.init(top: 28, leading: DS.Space.page, bottom: 16, trailing: DS.Space.page))
    }
}
