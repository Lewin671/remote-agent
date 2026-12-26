// Account creation and emergency recovery screens driven strictly by Go `clientcore`'s
// `OnboardingViewModel.create` and `OnboardingViewModel.recovery`.
import RACore
import RAProto
import SwiftUI

/// The way out of a setup stopped half way, at the foot of its page; it asks before it does anything.
struct StartOver: View {
    @Environment(AppModel.self) private var app

    var body: some View {
        TextAction(L10n.securityExitAndStartOver(), color: DS.red, alignment: .center) {
            Task { await app.coreHost.exitRequest(intent: .setupReset) }
        }
        .frame(maxWidth: .infinity)
    }
}

struct CreateAccountScreen: View {
    @Environment(AppModel.self) private var app
    let vm: PBOnboardingViewModel
    @State private var localServer = ""
    @State private var lastServerEditSeq: UInt64 = 0
    @State private var setupToken = ""
    @State private var serverRelay = OnboardingFieldRelay()

    var body: some View {
        let create = vm.create
        Page(gray: true) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LegacyRepairBanner(show: vm.showLegacyRepairBanner) {
                        Task { await app.coreHost.appRootDismissUpgradeNotice() }
                    }
                    if create.step == .backupCode {
                        RecoveryCodeFigure(
                            title: L10n.securityRecoveryCodeShownOnlyOnce(),
                            code: create.recoveryCode,
                            saved: Binding(
                                get: { create.codeSavedChecked },
                                set: { checked in
                                    Task { await app.coreHost.onboardingCreateEdit(codeSavedChecked: checked) }
                                }
                            )
                        )
                        .privacySensitive()
                    } else if create.hasResumed {
                        SecurityBanner(banner: create.resumed).padding(.horizontal, 16).padding(.bottom, 12)
                    } else {
                        Prose(iosAuthorityNotice)
                    }
                    form(create)
                    if create.busy { LoadingRow() }
                    SecurityBanner(banner: create.banner)
                        .padding(.horizontal, 16).padding(.top, 8)
                    if create.showSetupReset { StartOver().padding(.top, 8) }
                }
                .frame(maxWidth: 480)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
            .pageScroll()
        }
        .navBar(L10n.securityCreateAccount())
        .onChange(of: create.serverInput, initial: true) { _, next in
            if app.screens.settledOnboardingServerEditSeq >= lastServerEditSeq && localServer != next {
                localServer = next
            }
        }
    }

    private func form(_ create: PBCreateAccountView) -> some View {
        let begun = create.hasPendingCreate_p || create.step == .backupCode || create.step == .missingCodeAck
        return VStack(alignment: .leading, spacing: 12) {
            if !begun {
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
                            serverRelay.send { await host.onboardingCreateEdit(serverInput: trimmed, seq: seq) }
                        }
                    ),
                    placeholder: "https://",
                    keyboard: .URL
                )
            }
            if create.showSetupToken {
                InputField(
                    L10n.securitySetupTokenIfRequiredByTheServer(),
                    text: $setupToken,
                    placeholder: L10n.securityOptional()
                )
                .privacySensitive()
            }
            Btn(
                create.step == .missingCodeAck ? L10n.securityEnterTheAccount() : begun ? L10n.securityContinueCreation() : L10n.securityCreateAccount(),
                kind: .primary,
                enabled: create.canSubmit && !create.busy
            ) {
                let server = begun ? create.serverInput : localServer
                let token = setupToken
                let saved = create.step == .backupCode && create.codeSavedChecked
                let host = app.coreHost
                Task {
                    await serverRelay.flush()
                    await host.onboardingCreateSubmit(serverInput: server, setupToken: token, confirmCodeSaved: saved)
                }
            }
        }
        .padding(.horizontal, 16).padding(.bottom, 16)
    }
}

struct EmergencyRecoveryScreen: View {
    @Environment(AppModel.self) private var app
    let vm: PBOnboardingViewModel
    @State private var localServer = ""
    @State private var lastServerEditSeq: UInt64 = 0
    @State private var oldCode = ""
    @State private var serverRelay = OnboardingFieldRelay()

    var body: some View {
        let rec = vm.recovery
        let inForm = rec.phase == .form || rec.phase == .unspecified
        let statusHint = rec.statusHintText.rendered()
        let backupStatus = rec.backupStatusText.rendered()
        Page(gray: true) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LegacyRepairBanner(show: vm.showLegacyRepairBanner) {
                        Task { await app.coreHost.appRootDismissUpgradeNotice() }
                    }
                    if inForm { Prose(iosAuthorityNotice) }
                    if !rec.newRecoveryCode.isEmpty {
                        RecoveryCodeFigure(
                            code: rec.newRecoveryCode,
                            saved: rec.needsCodeConfirm ? Binding(
                                get: { rec.codeSavedChecked },
                                set: { checked in
                                    Task { await app.coreHost.onboardingRecoveryEdit(codeSavedChecked: checked) }
                                }
                            ) : nil
                        )
                        .privacySensitive()
                    }
                    if !backupStatus.isEmpty {
                        Prose(backupStatus)
                    }
                    if !statusHint.isEmpty {
                        if rec.statusTone == .warn || rec.statusTone == .error {
                            GroupBanner(statusHint, tone: rec.statusTone == .error ? .error : .warn)
                        } else {
                            Prose(statusHint)
                        }
                    }
                    VStack(alignment: .leading, spacing: 12) {
                        if inForm {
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
                                        serverRelay.send { await host.onboardingRecoveryEdit(serverInput: trimmed, seq: seq) }
                                    }
                                ),
                                placeholder: "https://",
                                keyboard: .URL
                            )
                        }
                        if rec.needsOldCodeInput {
                            InputField(
                                L10n.securityOriginalRecoveryCode(),
                                text: $oldCode,
                                placeholder: "XXXX-XXXX-…",
                                look: .mono,
                                lines: 2...6
                            )
                            .privacySensitive()
                        }
                        if rec.primaryAction != .unspecified {
                            let hasOldCode = !oldCode.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                            Btn(
                                rec.primaryActionLabel.rendered(),
                                kind: rec.phase == .rejected ? .secondary : .primary,
                                enabled: rec.canPrimaryAction && (!rec.needsOldCodeInput || hasOldCode)
                            ) {
                                runAction(rec.primaryAction, rec: rec)
                            }
                        }
                        if rec.secondaryAction != .unspecified {
                            Btn(
                                rec.secondaryActionLabel.rendered(),
                                kind: .secondary,
                                enabled: rec.canSecondaryAction
                            ) {
                                runAction(rec.secondaryAction, rec: rec)
                            }
                        }
                    }
                    .padding(.horizontal, 16).padding(.bottom, 16)
                    if rec.busy { LoadingRow() }
                    SecurityBanner(banner: rec.banner)
                        .padding(.horizontal, 16).padding(.top, 8)
                    if rec.showSetupReset { StartOver().padding(.top, 8) }
                }
                .frame(maxWidth: 480)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
            .pageScroll()
        }
        .navBar(L10n.securityRecoverManagementWithARecoveryCode())
        .onChange(of: rec.serverInput, initial: true) { _, next in
            if app.screens.settledOnboardingServerEditSeq >= lastServerEditSeq && localServer != next {
                localServer = next
            }
        }
    }

    private func runAction(_ kind: PBOnboardingRecoveryActionKind, rec: PBEmergencyRecoveryView) {
        let host = app.coreHost
        if rec.needsOldCodeInput && kind == rec.primaryAction {
            let srv = localServer
            let code = oldCode.trimmingCharacters(in: .whitespacesAndNewlines)
            oldCode = ""
            Task {
                await serverRelay.flush()
                await host.onboardingRecoveryAction(kind, serverInput: srv, oldCode: code)
            }
        } else {
            Task {
                await serverRelay.flush()
                await host.onboardingRecoveryAction(kind)
            }
        }
    }
}
