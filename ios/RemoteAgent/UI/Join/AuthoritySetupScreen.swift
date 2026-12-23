// Account creation and emergency recovery screens driven strictly by Go `clientcore`'s
// `OnboardingViewModel.create` and `OnboardingViewModel.recovery`.
import RACore
import RAProto
import SwiftUI

struct CreateAccountScreen: View {
    @Environment(AppModel.self) private var app
    let vm: PBOnboardingViewModel
    @State private var localServer = ""
    @State private var lastServerEditSeq: UInt64 = 0
    @State private var setupToken = ""
    @State private var acknowledgeMissing = false

    var body: some View {
        let create = vm.create
        Page(wall: .home, gray: true) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LargeTitle(L10n.securityCreateAccount())
                    LegacyRepairBanner(show: vm.showLegacyRepairBanner) {
                        Task { await app.coreHost.appRootDismissUpgradeNotice() }
                    }
                    GroupNote(iosAuthorityNotice)
                    switch create.step {
                    case .form, .unspecified, .UNRECOGNIZED:
                        createForm(create)
                    case .backupCode:
                        backupCodeStep(create)
                    case .missingCodeAck:
                        missingCodeAckStep(create)
                    }
                    if create.busy { LoadingRow() }
                    SecurityBanner(banner: create.banner)
                        .padding(.horizontal, 16).padding(.top, 8)
                    if create.showSetupReset {
                        Button(L10n.securityExitAndStartOver(), role: .destructive) {
                            Task { await app.coreHost.exitRequest(intent: .setupReset) }
                        }
                        .padding(16)
                    }
                    if vm.canBack {
                        TextAction(L10n.commonBack()) {
                            Task { await app.coreHost.onboardingSetMode(.entry) }
                        }
                        .padding(.horizontal, 16)
                    }
                }
                .frame(maxWidth: 480)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .onChange(of: create.serverInput, initial: true) { _, next in
            if app.screens.settledOnboardingEditSeq >= lastServerEditSeq && localServer != next {
                localServer = next
            }
        }
    }

    private func createForm(_ create: PBCreateAccountView) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            if !create.hasPendingCreate_p {
                InputField(
                    L10n.securityServer(),
                    text: Binding(
                        get: { localServer },
                        set: { next in
                            let trimmed = next.trimmingCharacters(in: .whitespacesAndNewlines)
                            localServer = trimmed
                            let seq = app.coreHost.nextOnboardingEditSeq()
                            lastServerEditSeq = seq
                            Task { await app.coreHost.onboardingCreateEdit(serverInput: trimmed, seq: seq) }
                        }
                    ),
                    placeholder: "https://",
                    keyboard: .URL
                )
            } else {
                GroupNote(L10n.securityIosRecoveryCodeConfirmedSavedOfflineContinueTheOriginalRequest())
            }
            InputField(
                L10n.securityIosSetupTokenIfRequired(),
                text: $setupToken,
                placeholder: L10n.securityIosSetupToken()
            )
            .privacySensitive()
            Btn(
                create.hasPendingCreate_p ? L10n.securityIosContinueCreatingAccount() : L10n.securityIosPrepareAccount(),
                kind: .primary,
                enabled: create.canSubmit && !create.busy
            ) {
                let srv = localServer
                let tok = setupToken
                Task { await app.coreHost.onboardingCreateSubmit(serverInput: srv, setupToken: tok) }
            }
        }
        .padding(16)
    }

    private func backupCodeStep(_ create: PBCreateAccountView) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            GroupLabel(L10n.securityIosSaveTheNewRecoveryCode())
            RecoveryCodeFigure(
                code: create.recoveryCode,
                saved: Binding(
                    get: { create.codeSavedChecked },
                    set: { checked in
                        Task { await app.coreHost.onboardingCreateEdit(codeSavedChecked: checked) }
                    }
                )
            )
            .privacySensitive()
            InputField(
                L10n.securityIosSetupTokenIfRequired(),
                text: $setupToken,
                placeholder: L10n.securityIosSetupToken()
            )
            .padding(.horizontal, 16)
            .privacySensitive()
            Btn(
                L10n.securityIosContinueCreatingAccount(),
                kind: .primary,
                enabled: create.canSubmit && !create.busy
            ) {
                let srv = create.serverInput
                let tok = setupToken
                let confirmed = create.codeSavedChecked
                Task {
                    await app.coreHost.onboardingCreateSubmit(
                        serverInput: srv,
                        setupToken: tok,
                        confirmCodeSaved: confirmed
                    )
                }
            }
            .padding(16)
        }
    }

    private func missingCodeAckStep(_ create: PBCreateAccountView) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            GroupBanner(L10n.securityIosThePreviouslyDisplayedRecoveryCodeCannotBeShownAgain(), tone: .warn)
            CheckRow(L10n.securityIosIUnderstandThereIsNoBackupReplaceTheCode(), isOn: $acknowledgeMissing)
                .padding(.horizontal, DS.Space.page)
                .padding(.vertical, 8)
            Btn(
                L10n.securityIosContinueCreatingAccount(),
                kind: .primary,
                enabled: acknowledgeMissing && create.canSubmit && !create.busy
            ) {
                Task { await app.coreHost.onboardingCreateSubmit() }
            }
            .padding(16)
        }
    }
}

struct EmergencyRecoveryScreen: View {
    @Environment(AppModel.self) private var app
    let vm: PBOnboardingViewModel
    @State private var localServer = ""
    @State private var lastServerEditSeq: UInt64 = 0
    @State private var oldCode = ""

    var body: some View {
        let rec = vm.recovery
        let inForm = rec.phase == .form || rec.phase == .unspecified
        let statusHint = rec.statusHintText.rendered()
        let backupStatus = rec.backupStatusText.rendered()
        Page(wall: .home, gray: true) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LargeTitle(L10n.securityRecoverManagementWithARecoveryCode())
                    LegacyRepairBanner(show: vm.showLegacyRepairBanner) {
                        Task { await app.coreHost.appRootDismissUpgradeNotice() }
                    }
                    GroupNote(iosAuthorityNotice)
                    if !rec.newRecoveryCode.isEmpty {
                        GroupLabel(L10n.securityIosSaveTheNewRecoveryCode())
                        RecoveryCodeFigure(
                            code: rec.newRecoveryCode,
                            saved: Binding(
                                get: { rec.codeSavedChecked },
                                set: { checked in
                                    Task { await app.coreHost.onboardingRecoveryEdit(codeSavedChecked: checked) }
                                }
                            )
                        )
                        .privacySensitive()
                        if rec.canConfirmCodeSaved {
                            Btn(L10n.securityISavedTheNewRecoveryCodeOffline(), kind: .secondary, enabled: !rec.busy) {
                                Task { await app.coreHost.onboardingRecoveryAction(.confirmCodeSaved) }
                            }
                            .padding(.horizontal, 16).padding(.bottom, 12)
                        }
                    }
                    if !backupStatus.isEmpty {
                        GroupNote(backupStatus)
                    }
                    if !statusHint.isEmpty {
                        if rec.statusTone == .warn || rec.statusTone == .error {
                            GroupBanner(statusHint, tone: rec.statusTone == .error ? .error : .warn)
                        } else {
                            GroupNote(statusHint)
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
                                        Task { await app.coreHost.onboardingRecoveryEdit(serverInput: trimmed, seq: seq) }
                                    }
                                ),
                                placeholder: "https://",
                                keyboard: .URL
                            )
                        }
                        if rec.needsOldCodeInput {
                            InputField(
                                L10n.securityIosCurrentRecoveryCode(),
                                text: $oldCode,
                                placeholder: L10n.securityRecoveryCode(),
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
                    .padding(16)
                    if rec.busy { LoadingRow() }
                    SecurityBanner(banner: rec.banner)
                        .padding(.horizontal, 16).padding(.top, 8)
                    if rec.showSetupReset {
                        Button(L10n.securityExitAndStartOver(), role: .destructive) {
                            Task { await app.coreHost.exitRequest(intent: .setupReset) }
                        }
                        .padding(16)
                    }
                    if vm.canBack {
                        TextAction(L10n.commonBack()) {
                            Task { await app.coreHost.onboardingSetMode(.entry) }
                        }
                        .padding(.horizontal, 16)
                    }
                }
                .frame(maxWidth: 480)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .onChange(of: rec.serverInput, initial: true) { _, next in
            if app.screens.settledOnboardingEditSeq >= lastServerEditSeq && localServer != next {
                localServer = next
            }
        }
    }

    private func runAction(_ kind: PBOnboardingRecoveryActionKind, rec: PBEmergencyRecoveryView) {
        if rec.needsOldCodeInput && kind == rec.primaryAction {
            let srv = localServer
            let code = oldCode.trimmingCharacters(in: .whitespacesAndNewlines)
            oldCode = ""
            Task { await app.coreHost.onboardingRecoveryAction(kind, serverInput: srv, oldCode: code) }
        } else {
            Task { await app.coreHost.onboardingRecoveryAction(kind) }
        }
    }
}
