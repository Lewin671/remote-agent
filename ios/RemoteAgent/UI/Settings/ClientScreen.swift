import RACore
import RAProto
import SwiftUI

/// A client's details (Android's ClientScreen): its name for the whole
/// account, what it runs on, when it was last used, and removing it.
struct ClientScreen: View {
    let id: String
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @State private var editing = false
    @State private var initialRenameSuccessSeq: UInt64?

    /// Pulling down reads the device list again, while there is a server to ask.
    private func refresh(_ online: Bool) -> (@MainActor @Sendable () async -> Void)? {
        guard online else { return nil }
        let remote = context.remote
        return { await remote.refreshDevices() }
    }

    var body: some View {
        let vm = context.core.clientDetail.deviceID == id ? context.core.clientDetail : PBClientDetailViewModel()
        let online = context.core.settings.online
        let renameSaving = vm.renameSaving
        let renameErr = renameSaving ? "" : vm.renameError.rendered()
        let renameSuccessSeq = vm.renameSuccessSeq
        let actionSeq = vm.management.action.succeededSeq
        let actionDone = vm.management.action.succeededText.rendered()
        SettingsPage(refresh: refresh(online)) {
            if !vm.found {
                if !actionDone.isEmpty {
                    GroupBanner(actionDone)
                } else {
                    let empty = vm.emptyText.rendered()
                    if !empty.isEmpty { PageNote(empty) }
                }
            } else {
                details(vm, renameSaving: renameSaving, renameErr: renameErr)
            }
        }
        .navBar(
            vm.displayName,
            subtitle: !vm.found ? nil : vm.roleLabel.rendered()
        )
        .onDeviceActionSucceeded(id: id, seq: actionSeq) { nav.back() }
        .task(id: id) {
            await context.coreHost.openClientDetail(deviceID: id)
            if online && !model.isDemo { await context.remote.refreshDevices() }
        }
        .inputAlert(
            isPresented: $editing,
            title: L10n.settingsClientName(),
            initial: vm.customName,
            placeholder: vm.defaultName,
            text: L10n.settingsIosLeaveBlankForTheDefaultName(),
            limit: vm.maxNameLength > 0 ? Int(vm.maxNameLength) : 40,
            running: renameSaving,
            error: renameErr
        ) { name in
            if initialRenameSuccessSeq == nil { initialRenameSuccessSeq = renameSuccessSeq }
            let host = context.coreHost
            let deviceID = id
            Task { await host.renameClient(deviceID: deviceID, name: name) }
        }
        .onChange(of: editing) { _, _ in
            initialRenameSuccessSeq = nil
            let host = context.coreHost
            let deviceID = id
            Task { await host.clearClientRenameError(deviceID: deviceID) }
        }
        .onChange(of: renameSuccessSeq) { _, newSeq in
            guard editing, shouldCloseAfterCommandSuccess(baseline: initialRenameSuccessSeq, current: newSeq) else { return }
            initialRenameSuccessSeq = newSeq
            Haptics.confirm()
            editing = false
        }
        .onChange(of: id) { oldID, _ in
            initialRenameSuccessSeq = nil
            let host = context.coreHost
            Task { await host.clearClientRenameError(deviceID: oldID) }
        }
        .onDisappear {
            let host = context.coreHost
            let deviceID = id
            Task { await host.clearClientRenameError(deviceID: deviceID) }
        }

        // What 保存 in the name dialog, 恢复默认名称 and 移除 in the confirmation do (debug builds).
        .debugSignal("client.rename") {
            let host = context.coreHost
            let deviceID = id
            Task { await host.renameClient(deviceID: deviceID, name: L10n.settingsIosNameSetInSettings()) }
        }
        .debugSignal("client.reset") {
            let host = context.coreHost
            let deviceID = id
            Task { await host.renameClient(deviceID: deviceID, name: "", restoreDefault: true) }
        }
        .onAppear {
            #if DEBUG
                if model.isDemo, SettingsDemo.state == "renaming" { editing = true }
            #endif
        }
    }

    @ViewBuilder private func details(_ vm: PBClientDetailViewModel, renameSaving: Bool, renameErr: String) -> some View {
        GroupLabel(vm.pairingIncomplete ? vm.roleLabel.rendered().or(L10n.settingsUnfinishedPairing()) : L10n.securityClient())
        GroupCard {
            if !vm.pairingIncomplete {
                GRow(
                    L10n.settingsName(),
                    value: renameSaving ? L10n.commonIosSaving() : vm.customName.or(L10n.settingsUnnamed()),
                    chevron: vm.canRename,
                    enabled: vm.canRename && !renameSaving
                ) { if vm.canRename { editing = true } }
            }
            if vm.canRestoreDefault {
                GRow(
                    L10n.settingsRestoreDefaultName(), value: vm.defaultName, action: true,
                    enabled: vm.canRename && !renameSaving
                ) {
                    let host = context.coreHost
                    let deviceID = id
                    Task { await host.renameClient(deviceID: deviceID, name: "", restoreDefault: true) }
                }
            }
            if !vm.description_p.isEmpty {
                GRow(L10n.settingsIosType(), value: vm.description_p)
            }
            GRow(L10n.settingsLastUsed(), value: vm.lastUsedText.rendered().or(L10n.settingsNoRecord()))
            if vm.hasAddedText {
                let added = vm.addedText.rendered()
                if !added.isEmpty {
                    GRow(L10n.settingsAdded(), value: added)
                }
            }
            GRow(L10n.settingsDeviceId(), value: vm.shortID)
        }
        if !editing && !renameErr.isEmpty {
            GroupBanner(renameErr, tone: .error)
        }
        let hint = vm.pairingIncomplete
            ? L10n.securityAfterRemovingThisUnfinishedPairingGenerateANewCode()
            : vm.managementHint.rendered()
        if !hint.isEmpty {
            GroupNote(hint)
        }

        if vm.showExitAction {
            GroupCard {
                GRow(L10n.settingsIosExitAndDeleteLocalKeysFromSettings(), chevron: true) { nav.open(.settings) }
            }
        } else {
            DeviceManagementActions(id: id, machine: false)
        }
    }
}
