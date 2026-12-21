// Account security & recovery code rotation screens, driven strictly by Go `clientcore`'s
// `AccountSecurityViewModel` (Screen 53).
import RACore
import RAProto
import SwiftUI

var iosAuthorityNotice: String { L10n.securityIosTheIosAppHasNoBackgroundSecurityAlertsOpen() }

struct AccountSecurityScreen: View {
    @Environment(AppModel.self) private var app
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @State private var confirmDiscard = false
    @State private var confirmPublish = false
    @State private var removingUnreadyID: String?

    var body: some View {
        let vm = context.core.accountSecurity
        let removingUnready = removingUnreadyID.flatMap { id in
            vm.hasPqUpgrade ? vm.pqUpgrade.unreadyDevices.first { $0.deviceID == id && $0.canRemove } : nil
        }
        let showPending = !app.isDemo && vm.subpage == .pendingOp && vm.hasPendingOp_p
        let showRotate = !app.isDemo && vm.subpage == .rotateRecovery
        let showUpgradePq = !app.isDemo && vm.subpage == .upgradePq
        let inSubpage = showPending || showRotate || showUpgradePq
        let navTitle = showPending
            ? L10n.securityUnfinishedSecurityOperation()
            : (showRotate
                ? L10n.securityRecoveryCode()
                : (showUpgradePq ? L10n.securityPqUpgradeTitle() : L10n.securityAccountSecurity()))
        SettingsPage {
            if showPending {
                pendingOpBody(vm)
            } else if showRotate {
                RecoveryCodeContent(vm: vm, onRequestPublish: { confirmPublish = true })
            } else if showUpgradePq {
                upgradePqBody(vm)
            } else {
                overviewBody(vm)
            }
            if !showRotate {
                SecurityBanner(banner: vm.errorBanner) {
                    Task { await context.coreHost.accountSecurityAction(.refresh) }
                }
                .padding(.horizontal, 16).padding(.top, 8)
                let success = vm.successNotice.rendered()
                if !success.isEmpty {
                    GroupBanner(success)
                }
            }
        }
        .navBar(navTitle)
        .navigationBarBackButtonHidden(inSubpage)
        .toolbar {
            if inSubpage {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        Task { await context.coreHost.accountSecurityAction(.setSubpage, subpage: .overview) }
                    } label: {
                        SymbolImage("chevron.left", size: 22, color: DS.blue)
                    }
                    .accessibilityLabel(L10n.commonBack())
                }
            }
        }
        .task {
            await context.coreHost.openSettings()
            guard !app.isDemo else { return }
            await context.coreHost.accountSecurityOpen(subpage: .overview)
        }
        .onDisappear {
            guard !app.isDemo else { return }
            let host = context.coreHost
            Task { await host.accountSecurityClose() }
        }
        .confirm(
            isPresented: confirmDiscard,
            title: vm.pendingOp.discardConfirmTitle.rendered(),
            text: vm.pendingOp.discardConfirmBody.rendered(),
            confirm: vm.pendingOp.discardConfirmOk.rendered(),
            danger: true,
            busy: vm.busy,
            onCancel: { confirmDiscard = false },
            onConfirm: {
                confirmDiscard = false
                let ack = vm.pendingOp.discardRequiresConfirm
                Task { await context.coreHost.accountSecurityAction(.discardPending, flag: ack) }
            }
        )
        .confirm(
            isPresented: removingUnready != nil,
            title: removingUnready?.removeConfirmTitle.rendered() ?? "",
            text: removingUnready?.removeConfirmText.rendered() ?? "",
            confirm: removingUnready?.removeConfirmOk.rendered() ?? "",
            danger: true,
            busy: vm.busy,
            onCancel: { removingUnreadyID = nil },
            onConfirm: {
                guard let target = removingUnready else { return }
                removingUnreadyID = nil
                Task { await context.coreHost.accountSecurityAction(.removeUnreadyDevice, deviceID: target.deviceID) }
            }
        )
        .confirm(
            isPresented: confirmPublish,
            title: L10n.securityIosPublishNewRecoveryCode(),
            text: L10n.securityIosTheOldRecoveryCodeIsImmediatelyInvalidatedAndPending(),
            confirm: L10n.securityIosPublish(),
            busy: vm.busy,
            onCancel: { confirmPublish = false },
            onConfirm: {
                confirmPublish = false
                Task { await context.coreHost.accountSecurityAction(.publishRotation) }
            }
        )
    }

    private func bannerTone(_ tone: PBSecurityBannerTone) -> BannerTone {
        switch tone {
        case .error: .error
        case .warn: .warn
        case .unspecified, .info, .UNRECOGNIZED: .plain
        }
    }

    private func openRotateSubpage() {
        Task { await context.coreHost.accountSecurityAction(.setSubpage, subpage: .rotateRecovery) }
    }

    @ViewBuilder private func overviewBody(_ vm: PBAccountSecurityViewModel) -> some View {
        let isManager = app.isDemo ? context.core.settings.security.isManager : vm.isManager
        ForEach(Array(vm.overviewBanners.enumerated()), id: \.offset) { _, b in
            let act: (() -> Void)? = switch b.action {
            case .openRotateRecovery: { openRotateSubpage() }
            case .retryPendingRemove: { Task { await context.coreHost.accountSecurityAction(.retryPendingRemove) } }
            case .none, .UNRECOGNIZED: nil
            }
            GroupBanner(
                b.text.rendered(),
                tone: bannerTone(b.tone),
                action: act != nil ? b.actionLabel.rendered() : nil,
                onAction: act
            )
        }
        if vm.hasPendingOp_p {
            GroupCard {
                GRow(L10n.securityUnfinishedSecurityOperation(), chevron: true) {
                    Task { await context.coreHost.accountSecurityAction(.setSubpage, subpage: .pendingOp) }
                }
            }
        }
        let mgrText = app.isDemo
            ? (context.core.settings.security.isManager ? L10n.securityThisDevice() : context.core.settings.security.authorityName)
            : vm.managerDisplay.rendered().or(L10n.securityClient())
        let leaseText = vm.leaseExpiryText.rendered()
        GroupCard {
            GRow(L10n.securityCurrentManagingClient(), value: mgrText)
            GRow(L10n.securityRemoteControlExpiry(), value: leaseText)
            if isManager {
                GRow(
                    vm.busy ? L10n.securityIosRenewing() : L10n.securityRenewNow(),
                    action: true,
                    enabled: vm.canRenewNow && !vm.busy
                ) {
                    Task { await context.coreHost.accountSecurityAction(.renewLease) }
                }
            }
        }
        GroupNote(L10n.securityIosAutomaticallyRenewsWhenYouReturnToTheManagingClient())
        GroupNote(iosAuthorityNotice)
        let advice = vm.leaseRenewalAdvice.rendered()
        if !isManager && !advice.isEmpty {
            GroupNote(advice)
        }
        let showHandoff = !isManager && (vm.canOpenHandoff || (app.isDemo && context.core.settings.hasAccount_p && !context.core.settings.security.unlinked))
        if isManager || showHandoff {
            GroupCard {
                if isManager {
                    GRow(L10n.securityRecoveryCode(), chevron: true) {
                        if !app.isDemo { openRotateSubpage() }
                    }
                    GRow(L10n.securityTransferManagement(), chevron: true) { nav.open(.handoff) }
                } else {
                    GRow(L10n.securityTakeOverManagement(), chevron: true) { nav.open(.handoff) }
                }
            }
        }
        if !app.isDemo && vm.hasPqUpgrade && vm.pqUpgrade.visible {
            let pq = vm.pqUpgrade
            let progressValue = (!pq.upgraded && pq.totalCount > 0) ? "\(pq.readyCount)/\(pq.totalCount)" : ""
            let statusText = pq.statusText.rendered()
            GroupCard {
                GRow(L10n.securityPqUpgradeTitle(), value: progressValue)
                if !statusText.isEmpty {
                    PqCardNote(statusText)
                }
                if !pq.upgraded {
                    if !pq.unreadyDevices.isEmpty {
                        PqCardNote(pq.unreadySectionTitle.rendered(), heading: true)
                    }
                    ForEach(pq.unreadyDevices, id: \.deviceID) { dev in
                        if dev.canRemove {
                            // The whole row is the remove button, so VoiceOver reads the
                            // device, when it was last online and the action as one.
                            GRow(
                                dev.displayName.rendered(),
                                sub: dev.subtitle.rendered(),
                                value: L10n.commonRemove(),
                                enabled: !vm.busy,
                                valueColor: DS.red
                            ) {
                                removingUnreadyID = dev.deviceID
                            }
                        } else {
                            GRow(dev.displayName.rendered(), sub: dev.subtitle.rendered())
                        }
                    }
                    if !pq.readyDevices.isEmpty {
                        PqCardNote(pq.readySectionTitle.rendered(), heading: true)
                    }
                    ForEach(pq.readyDevices, id: \.deviceID) { dev in
                        GRow(dev.displayName.rendered(), sub: dev.subtitle.rendered())
                    }
                    if pq.canStartUpgrade {
                        GRow(L10n.securityPqUpgradeAction(), action: true, enabled: !vm.busy) {
                            Task { await context.coreHost.accountSecurityAction(.preparePqUpgrade) }
                        }
                    }
                }
            }
        }
    }

    @ViewBuilder private func upgradePqBody(_ vm: PBAccountSecurityViewModel) -> some View {
        GroupLabel(L10n.securityPqUpgradeTitle())
        if !vm.preparedCode.isEmpty {
            RecoveryCodeFigure(
                code: vm.preparedCode,
                saved: Binding(
                    get: { vm.codeSavedChecked },
                    set: { checked in
                        Task { await context.coreHost.accountSecurityAction(.setPqUpgradeSaved, flag: checked) }
                    }
                )
            )
            Btn(
                L10n.securityPqUpgradeConfirmPublish(),
                kind: .primary,
                enabled: vm.canPublishRotation && !vm.busy
            ) {
                Task { await context.coreHost.accountSecurityAction(.publishPqUpgrade) }
            }
            .padding(.horizontal, 16)
        } else {
            GroupNote(L10n.securityPqUpgradeReady())
        }
    }

    @ViewBuilder private func pendingOpBody(_ vm: PBAccountSecurityViewModel) -> some View {
        let op = vm.pendingOp
        GroupNote(op.description_p.rendered())
        Btn(op.continueLabel.rendered(), kind: .primary, enabled: op.canContinue) {
            Task { await context.coreHost.accountSecurityAction(.continuePending) }
        }
        .padding(16)
        if op.showDiscard {
            TextAction(op.discardLabel.rendered(), color: DS.red, enabled: op.discardEnabled) {
                if op.discardRequiresConfirm {
                    confirmDiscard = true
                } else {
                    Task { await context.coreHost.accountSecurityAction(.discardPending, flag: false) }
                }
            }
            .padding(.horizontal, 16)
        }
    }
}

struct RecoveryCodeFigure: View {
    let code: String
    @Binding var saved: Bool
    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(code).font(.footnote.monospaced()).ink(DS.ink).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading).padding(16)
                .background(DS.gbg, in: RoundedRectangle(cornerRadius: DS.Radius.small))
            Hint(L10n.securitySaveTheRecoveryCodeOfflineAnyoneWithItCan())
            Toggle(L10n.securityISavedTheNewRecoveryCodeOffline(), isOn: $saved).font(.body).ink(DS.ink).tint(DS.blue)
        }
        .padding(16)
    }
}

struct RecoveryCodeContent: View {
    @Environment(AppModel.self) private var app
    @Environment(AccountContext.self) private var context
    let vm: PBAccountSecurityViewModel
    let onRequestPublish: () -> Void

    var body: some View {
        let isManager = app.isDemo ? context.core.settings.security.isManager : vm.isManager
        let addHint = context.core.settings.addDeviceHint.rendered()
            .or(L10n.securityAddOnAuthority(name: context.core.settings.security.authorityName))
        if isManager {
            let notice = vm.rotationNotice.rendered()
            if !notice.isEmpty { GroupBanner(notice, tone: .warn) }
            GroupLabel(L10n.securityRecoveryCode())
            GroupNote(L10n.securityReplacingTheRecoveryCodeImmediatelyInvalidatesTheOldCode())
            if !app.isDemo {
                if !vm.preparedCode.isEmpty {
                    RecoveryCodeFigure(
                        code: vm.preparedCode,
                        saved: Binding(
                            get: { vm.codeSavedChecked },
                            set: { checked in
                                Task { await context.coreHost.accountSecurityAction(.setRotationSaved, flag: checked) }
                            }
                        )
                    )
                    Btn(
                        L10n.securitySavedPublishReplacement(),
                        kind: .primary,
                        enabled: vm.canPublishRotation && !vm.busy
                    ) {
                        onRequestPublish()
                    }
                    .padding(.horizontal, 16)
                } else {
                    Btn(
                        L10n.securityGenerateNewRecoveryCode(),
                        kind: .primary,
                        enabled: vm.canPrepareRotation && !vm.busy
                    ) {
                        Task { await context.coreHost.accountSecurityAction(.prepareRotation) }
                    }
                    .padding(16)
                }
                let success = vm.successNotice.rendered()
                if !success.isEmpty { GroupBanner(success) }
                SecurityBanner(banner: vm.errorBanner)
                    .padding(.horizontal, 16).padding(.top, 8)
            }
        } else {
            GroupNote(addHint)
        }
    }
}

/// A line of 13 muted text in the upgrade card: what the card says, or a list's heading.
private struct PqCardNote: View {
    private let text: String
    private let heading: Bool

    init(_ text: String, heading: Bool = false) {
        self.text = text
        self.heading = heading
    }

    var body: some View {
        Text(text).font(.subheadline).ink(DS.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 14).padding(.vertical, 10)
            .accessibilityAddTraits(heading ? .isHeader : [])
    }
}
