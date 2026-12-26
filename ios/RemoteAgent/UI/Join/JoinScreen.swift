// First-run onboarding and pairing flow, driven strictly by Go `clientcore`'s
// `OnboardingViewModel` (Screen 51).
import RACore
import RAProto
import SwiftUI

struct LegacyRepairBanner: View {
    let show: Bool
    let dismiss: () -> Void

    var body: some View {
        if show {
            Banner(
                L10n.securityUpgradeRepairTitle() + "\n" + L10n.securityUpgradeRepairNotice(),
                tone: .warn,
                action: L10n.commonGotIt(),
                onAction: dismiss
            )
            .padding(.horizontal, 16)
            .padding(.bottom, 12)
        }
    }
}

struct SecurityBanner: View {
    let banner: PBSecurityBannerView
    var onAction: (() -> Void)? = nil

    private var tone: BannerTone {
        switch banner.tone {
        case .error: .error
        case .warn: .warn
        case .info, .unspecified, .UNRECOGNIZED: .plain
        }
    }

    private var actionLabel: String? {
        let label = banner.actionLabel.rendered()
        return label.isEmpty ? nil : label
    }

    var body: some View {
        let text = banner.hasText ? banner.text.rendered() : ""
        if banner.visible && !text.isEmpty {
            if let label = actionLabel, let onAction {
                Banner(text, tone: tone, action: label, onAction: onAction)
            } else {
                Banner(text, tone: tone)
            }
        }
    }
}

/// First run: the entry, and create, join or emergency recovery pushed from it — routed strictly by `OnboardingViewModel.mode`.
struct JoinScreen: View {
    @Environment(AppModel.self) private var app
    /// Follows the core's mode; the system's own way back empties it, and the core is told.
    @State private var path: [PBOnboardingMode] = []

    var body: some View {
        let vm = app.screens.onboarding
        NavigationStack(path: $path) {
            OnboardingEntryView(vm: vm)
                .toolbar(.hidden, for: .navigationBar)
                .navigationDestination(for: PBOnboardingMode.self) { OnboardingStep(mode: $0) }
        }
        .onChange(of: vm.mode, initial: true) { _, mode in path = mode.isPushed ? [mode] : [] }
        .onChange(of: path) { _, shown in
            guard shown.isEmpty, app.screens.onboarding.mode.isPushed else { return }
            Task { await app.coreHost.onboardingSetMode(.entry) }
        }
        .task {
            await LaunchDriver.driveOnboarding(app)
        }
    }
}

private extension PBOnboardingMode {
    /// Whether this is a page over the entry, not the entry itself.
    var isPushed: Bool {
        switch self {
        case .create, .join, .recovery: true
        case .entry, .unspecified, .UNRECOGNIZED: false
        }
    }
}

/// One page pushed from the first-run entry, with a way back for as long as the core offers it.
private struct OnboardingStep: View {
    @Environment(AppModel.self) private var app
    let mode: PBOnboardingMode

    var body: some View {
        let vm = app.screens.onboarding
        Group {
            switch mode {
            case .create: CreateAccountScreen(vm: vm)
            case .recovery: EmergencyRecoveryScreen(vm: vm)
            default:
                CoreJoinFlow(
                    vm: vm.join,
                    title: vm.join.isExistingRepair ? L10n.securityOneTimeSecuritySetup() : L10n.securityJoinAnExistingAccount(),
                    showLegacyRepairBanner: vm.showLegacyRepairBanner
                )
            }
        }
        .navigationBarBackButtonHidden(vm.mode == mode && !vm.canBack)
    }
}

private struct OnboardingEntryView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.horizontalSizeClass) private var sizeClass
    let vm: PBOnboardingViewModel

    var body: some View {
        let wide = sizeClass == .regular
        let cardRadius = DS.Radius.page(sizeClass)
        Page(wall: .home) {
            ScrollView {
                VStack(alignment: .leading, spacing: 28) {
                    // Centred, the weight of it a third of the way down (design-system §6 「未登录首屏」), not the name in the corner over an empty page.
                    VStack(spacing: 0) {
                        AppMark.badge(size: wide ? 54 : 58, radius: wide ? 15 : 16)
                        Text("remote-agent")
                            .font(.title.bold())
                            .foregroundStyle(DS.ink)
                            .padding(.top, 16)
                        Text(L10n.securityControlAiCodingClisOnYourComputerFromAny())
                            .font(.subheadline)
                            .foregroundStyle(DS.ink2)
                            .multilineTextAlignment(.center)
                            .fixedSize(horizontal: false, vertical: true)
                            .frame(maxWidth: wide ? 320 : 268)
                            .padding(.top, 8)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.init(top: 72, leading: 24, bottom: 0, trailing: 24))
                    Spacer(minLength: 0)
                    LegacyRepairBanner(show: vm.showLegacyRepairBanner) {
                        Task { await app.coreHost.appRootDismissUpgradeNotice() }
                    }
                    VStack(spacing: 12) {
                        VStack(spacing: 0) {
                            EntryRow(
                                title: L10n.securityCreateAccount(),
                                subtitle: L10n.securityThisDeviceBecomesTheManagingClient()
                            ) {
                                Task { await app.coreHost.onboardingSetMode(.create) }
                            }
                            RowSeparator().padding(.horizontal, DS.Space.card)
                            EntryRow(
                                title: L10n.securityJoinAnExistingAccount(),
                                subtitle: L10n.securityJoinWithACodeFromTheManagingClient()
                            ) {
                                Task { await app.coreHost.onboardingSetMode(.join) }
                            }
                            RowSeparator().padding(.horizontal, DS.Space.card)
                            EntryRow(
                                title: L10n.securityRecoverManagementWithARecoveryCode(),
                                subtitle: L10n.securityUseWhenTheManagingClientIsLost()
                            ) {
                                Task { await app.coreHost.onboardingSetMode(.recovery) }
                            }
                        }
                        .background { CardGround(shape: RoundedRectangle(cornerRadius: cardRadius, style: .continuous)) }
                        .clipShape(RoundedRectangle(cornerRadius: cardRadius, style: .continuous))
                        .padding(.horizontal, 16)
                        Text(L10n.securityEntryE2EeNote())
                            .font(.footnote)
                            .foregroundStyle(DS.ink2)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        PrivacyPolicyLink().frame(maxWidth: .infinity)
                    }
                }
                .padding(.vertical, 24)
                .frame(maxWidth: wide ? 432 : 480)
                .containerRelativeFrame(.vertical)
                .frame(maxWidth: .infinity)
            }
            .scrollBounceBehavior(.basedOnSize)
            .pageScroll()
        }
    }
}

/// Core-driven join/re-pair flow rendering `PBJoinPairingView`.
struct CoreJoinFlow: View {
    @Environment(AppModel.self) private var app
    let vm: PBJoinPairingView
    let title: String
    let showLegacyRepairBanner: Bool
    @State private var scanning = false

    var body: some View {
        let comparing = vm.step == .compareSas || vm.step == .waitingApproval
        Group {
            if scanning {
                QRScanner(
                    onResult: { raw in
                        scanning = false
                        Task { await app.coreHost.onboardingJoinSubmit(rawLink: raw) }
                    },
                    onCancel: { scanning = false }
                )
            } else {
                Page {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 0) {
                            switch vm.step {
                            case .form, .unspecified, .UNRECOGNIZED:
                                JoinFormView(
                                    vm: vm,
                                    showLegacyRepairBanner: showLegacyRepairBanner,
                                    onOpenScanner: { scanning = true }
                                )
                            case .working:
                                JoinWorkingView(vm: vm)
                            case .compareSas, .waitingApproval:
                                JoinCompareView(vm: vm)
                            }
                            if vm.showSetupReset { StartOver().padding(.top, 8) }
                        }
                        .frame(maxWidth: 480)
                        .frame(maxWidth: .infinity)
                    }
                    .scrollDismissesKeyboard(.interactively)
                    .scrollBounceBehavior(.basedOnSize)
                    .pageScroll()
                }
                .debugSignal("join.cancel") {
                    Task { await app.coreHost.onboardingJoinCancel() }
                }
                .debugSignal("join.confirm") {
                    Task { await app.coreHost.onboardingJoinConfirmSAS() }
                }
            }
        }
        .navBar(comparing ? L10n.securityComparePatterns() : title)
        .toolbar(scanning ? .hidden : .automatic, for: .navigationBar)
        .onDisappear {
            let cur = app.screens.onboarding.join
            if cur.canCancel && (cur.step == .working || cur.step == .compareSas || cur.step == .waitingApproval) {
                let host = app.coreHost
                Task { await host.onboardingJoinCancel() }
            }
        }
    }
}

private struct JoinLink: View {
    let text: String
    let action: () -> Void

    var body: some View {
        TextAction(text, style: .subheadline, alignment: .center, action: action).frame(maxWidth: .infinity)
    }
}

/// Serializes rapid latest-wins onboarding text edits so out-of-order tasks cannot revert user input.
@MainActor
final class OnboardingFieldRelay {
    private var relay: CoalescingRelay<@Sendable () async -> Void>?

    func send(_ work: @escaping @Sendable () async -> Void) {
        if relay == nil {
            relay = CoalescingRelay { action in
                await action()
            }
        }
        relay?.send(work)
    }

    func flush() async {
        await relay?.flush()
    }
}

private struct JoinFormView: View {
    @Environment(AppModel.self) private var app
    let vm: PBJoinPairingView
    let showLegacyRepairBanner: Bool
    let onOpenScanner: () -> Void
    @State private var localServer = ""
    @State private var lastServerEditSeq: UInt64 = 0
    @State private var codeRelay = OnboardingFieldRelay()
    @State private var serverRelay = OnboardingFieldRelay()

    private func submitJoin() {
        let host = app.coreHost
        Task {
            await codeRelay.flush()
            await serverRelay.flush()
            await host.onboardingJoinSubmit()
        }
    }

    var body: some View {
        LegacyRepairBanner(show: showLegacyRepairBanner) {
            Task { await app.coreHost.appRootDismissUpgradeNotice() }
        }
        Prose(
            vm.isExistingRepair
                ? L10n.securityTheOriginalDeviceIdentityKeysAndHistoryAreKeptScan()
                : L10n.securityOnTheManagingClientOpenSettingsAddDeviceScan()
        )
        SecurityBanner(banner: vm.banner) {
            Task { await app.coreHost.onboardingJoinBannerAction() }
        }
        .padding(.horizontal, 16).padding(.bottom, 10)
        PairingCodeField(
            formattedCode: vm.formattedCode,
            settledEditSeq: app.screens.settledOnboardingCodeEditSeq,
            placeholder: L10n.securityEnterThe8DigitPairingCode(),
            onEdit: { raw in
                let seq = app.coreHost.nextOnboardingEditSeq()
                let host = app.coreHost
                codeRelay.send { await host.onboardingJoinEdit(codeInput: raw, seq: seq) }
                return seq
            },
            onSubmit: {
                if vm.canSubmit {
                    submitJoin()
                }
            }
        )
        .padding(.horizontal, 16).padding(.bottom, 10)
        InputField(
            L10n.securityServer(),
            text: Binding(
                get: { localServer },
                set: { next in
                    let trimmed = next.trimmingCharacters(in: .whitespacesAndNewlines)
                    localServer = trimmed
                    let seq = app.coreHost.nextOnboardingEditSeq()
                    lastServerEditSeq = seq
                    let host = app.coreHost
                    serverRelay.send { await host.onboardingJoinEdit(serverInput: trimmed, seq: seq) }
                }
            ),
            placeholder: "https://",
            keyboard: .URL,
            contentType: .URL,
            submitLabel: .join
        ) {
            if vm.canSubmit {
                submitJoin()
            }
        }
        .disabled(!vm.serverEditable)
        .padding(.horizontal, 16).padding(.bottom, 10)
        .onChange(of: vm.serverInput, initial: true) { _, next in
            if app.screens.settledOnboardingServerEditSeq >= lastServerEditSeq && localServer != next {
                localServer = next
            }
        }
        Btn(
            vm.primaryActionLabel.rendered(),
            kind: .primary,
            enabled: vm.canSubmit
        ) {
            submitJoin()
        }
        .padding(.horizontal, 16).padding(.top, 6)
        JoinLink(text: L10n.securityScanQrCode(), action: onOpenScanner).padding(.top, 8)
    }
}

private struct JoinWorkingView: View {
    @Environment(AppModel.self) private var app
    let vm: PBJoinPairingView

    var body: some View {
        if vm.busy {
            IconText(Mark.progress, L10n.securityConnecting())
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16).padding(.top, 4)
        }
        SecurityBanner(banner: vm.banner) {
            Task { await app.coreHost.onboardingJoinBannerAction() }
        }
        .padding(.horizontal, 16).padding(.top, 12)
        if vm.canCancel {
            Btn(L10n.commonCancel()) {
                Task { await app.coreHost.onboardingJoinCancel() }
            }
            .padding(.horizontal, 16).padding(.top, 24)
        }
    }
}

/// The 4 patterns two devices compare, the same picture on both, with what to do about them under it.
struct PatternFigure: View {
    let emoji: [String]
    let text: String
    @ScaledMetric(relativeTo: .largeTitle) private var size: CGFloat = 40

    var body: some View {
        VStack(spacing: 12) {
            HStack(spacing: 12) {
                ForEach(Array(emoji.enumerated()), id: \.offset) { _, e in
                    Text(e).font(.system(size: min(size, 64)))
                }
            }
            .lineLimit(1).minimumScaleFactor(0.5)
            .accessibilityElement(children: .combine)
            .accessibilityLabel(L10n.securityIosPairPatterns(patterns: emoji.joined(separator: L10n.commonIosSpokenSeparator())))
            Text(text).font(.footnote).ink(DS.ink2).multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.init(top: 28, leading: DS.Space.page, bottom: 16, trailing: DS.Space.page))
    }
}

private struct JoinCompareView: View {
    @Environment(AppModel.self) private var app
    let vm: PBJoinPairingView

    var body: some View {
        let comparisonPending = vm.step == .compareSas
        PatternFigure(emoji: vm.sasEmoji, text: L10n.securityCompareTheManagingClientS4PatternsIfThey())
        if comparisonPending {
            Btn(L10n.securityPatternsMatchTrustAndContinue(), kind: .primary, enabled: vm.canConfirmSas && !vm.busy) {
                Task { await app.coreHost.onboardingJoinConfirmSAS() }
            }
            .padding(.horizontal, 16)
        }
        IconText(
            Mark.progress,
            comparisonPending ? L10n.securityConfirmThePatternsOnThisDeviceFirst() : L10n.securityConfirmedHereWaitingForManagingClientApprovalAndBinding()
        )
        .frame(maxWidth: .infinity).padding(.vertical, 20)
        SecurityBanner(banner: vm.banner) {
            Task { await app.coreHost.onboardingJoinBannerAction() }
        }
        .padding(.horizontal, 16).padding(.bottom, 16)
        VStack(spacing: 8) {
            Btn(L10n.securityPatternsDifferReturnToCodeEntry(), enabled: vm.canCancel) {
                Task { await app.coreHost.onboardingJoinCancel() }
            }
            Text(L10n.securityReturningStopsThisWaitRejectTheOldRequestOn())
                .font(.footnote).ink(DS.ink2).multilineTextAlignment(.center)
                .padding(.horizontal, 8)
        }
        .padding(.horizontal, 16).padding(.bottom, 16)
    }
}

private struct EntryRow: View {
    let title: String
    let subtitle: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(.body)
                        .foregroundStyle(DS.ink)
                        .fixedSize(horizontal: false, vertical: true)
                    Text(subtitle)
                        .font(.footnote)
                        .foregroundStyle(DS.ink2)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                Arrow(DS.ink3)
            }
            .padding(.vertical, 12).padding(.horizontal, DS.Space.card)
            .frame(minHeight: 50)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
    }
}
