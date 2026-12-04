import RACore
import RAProto
import SwiftUI
import UIKit

/// 客户端 secondary screen: current client, paired clients, and unfinished pairings.
/// Computers have their own top-level section in Settings and do not appear here.
struct DevicesScreen: View {
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @State private var renaming: PBClientRowView?
    @State private var removing: PBClientRowView?
    @State private var initialRenameSuccessSeq: UInt64?
    @State private var renameSubmitToken: UUID?
    @State private var openDetailTask: Task<Void, Never>?

    /// Pulling down reads the device list again, while there is a server to ask.
    private func refresh(_ online: Bool) -> (@MainActor @Sendable () async -> Void)? {
        guard online else { return nil }
        let remote = context.remote
        return { await remote.refreshDevices() }
    }

    var body: some View {
        let vm = context.core.devices
        let remote = context.remote
        let subtitle = vm.clientCountText.rendered()
        let detail = context.core.clientDetail
        let renameID = renaming?.deviceID ?? ""
        let renameMatches = !renameID.isEmpty && detail.deviceID == renameID
        let renameSaving = renameSubmitToken != nil || (renameMatches && detail.renameSaving)
        let renameErr = (renameMatches && !renameSaving) ? detail.renameError.rendered() : ""
        let renameSuccessSeq = renameMatches ? detail.renameSuccessSeq : 0
        SettingsPage(refresh: refresh(vm.online)) {
            list(vm)
        }
        .navBar(L10n.settingsClientsTitle(), subtitle: subtitle.isEmpty ? nil : subtitle)
        .task(id: vm.online) {
            await context.coreHost.openDevices()
            if vm.online && !model.isDemo { await remote.refreshDevices() }
        }
        .inputAlert(
            isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } }),
            title: L10n.settingsClientName(),
            initial: renaming?.displayName ?? "",
            placeholder: renaming?.description_p ?? "",
            text: L10n.settingsIosLeaveBlankForTheDefaultName(),
            limit: detail.maxNameLength > 0 ? Int(detail.maxNameLength) : 40,
            running: renameSaving,
            error: renameErr
        ) { name in
            guard let id = renaming?.deviceID, renameSubmitToken == nil else { return }
            let token = UUID()
            renameSubmitToken = token
            let host = context.coreHost
            let core = context.core
            let pendingOpen = openDetailTask
            Task { @MainActor in
                defer {
                    if renameSubmitToken == token {
                        renameSubmitToken = nil
                    }
                }
                await pendingOpen?.value
                guard renameSubmitToken == token, renaming?.deviceID == id else { return }
                if core.clientDetail.deviceID != id {
                    await host.openClientDetail(deviceID: id)
                }
                guard renameSubmitToken == token, renaming?.deviceID == id else { return }
                if initialRenameSuccessSeq == nil {
                    initialRenameSuccessSeq = core.clientDetail.deviceID == id ? core.clientDetail.renameSuccessSeq : 0
                }
                await host.renameClient(deviceID: id, name: name)
            }
        }
        .onChange(of: renameID) { oldID, newID in
            initialRenameSuccessSeq = nil
            renameSubmitToken = nil
            openDetailTask?.cancel()
            openDetailTask = nil
            let host = context.coreHost
            if !oldID.isEmpty {
                Task { await host.clearClientRenameError(deviceID: oldID) }
            }
            if !newID.isEmpty {
                openDetailTask = Task {
                    await host.openClientDetail(deviceID: newID)
                    await host.clearClientRenameError(deviceID: newID)
                }
            }
        }
        .onChange(of: renameSuccessSeq) { _, newSeq in
            guard renaming != nil, shouldCloseAfterCommandSuccess(baseline: initialRenameSuccessSeq, current: newSeq) else { return }
            initialRenameSuccessSeq = newSeq
            Haptics.confirm()
            renaming = nil
        }
        .confirm(
            isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
            title: L10n.securityRemoveDeviceDeviceManagement(),
            text: removing?.pairingIncomplete == true
                ? L10n.securityAfterRemovingThisUnfinishedPairingGenerateANewCode()
                : L10n.securityIosAfterRemovalThisDeviceCanNoLongerOperateThe(),
            confirm: L10n.commonRemove(),
            danger: true
        ) {
            guard let target = removing else { return }
            removing = nil
            let host = context.coreHost
            let deviceID = target.deviceID
            Task { await host.removeDevice(deviceID: deviceID) }
        }
        .onDisappear {
            let host = context.coreHost
            Task { await host.clearDeviceAction() }
        }
        .onAppear {
            #if DEBUG
                if model.isDemo, SettingsDemo.state == "renaming" {
                    renaming = vm.clients.first(where: \.isSelf) ?? vm.clients.first
                }
            #endif
        }
    }

    @ViewBuilder private func list(_ vm: PBDevicesViewModel) -> some View {
        let err = vm.errorText.rendered()
        let actionBusy = vm.hasDeviceAction && vm.deviceAction.status == .busy
        let actionErr = (vm.hasDeviceAction && vm.deviceAction.status == .failed)
            ? vm.deviceAction.errorText.rendered()
            : ""
        if !err.isEmpty { GroupBanner(err, tone: .error) }
        if !actionErr.isEmpty { GroupBanner(actionErr, tone: .error) }

        let selfClients = vm.clients.filter(\.isSelf)
        let pairedClients = vm.clients.filter { !$0.isSelf }

        if !vm.unfinishedPairings.isEmpty {
            GroupLabel(L10n.settingsUnfinishedPairing())
            GroupCard(separatorLeading: 46) {
                ForEach(vm.unfinishedPairings, id: \.deviceID) { c in
                    ClientRow(
                        client: c,
                        onRemove: vm.isManager && !actionBusy ? { removing = c } : nil
                    )
                }
            }
            GroupNote(L10n.securityAfterRemovingThisUnfinishedPairingGenerateANewCode())
        }

        if !selfClients.isEmpty {
            GroupCard(separatorLeading: 46) {
                ForEach(selfClients, id: \.deviceID) { c in
                    ClientRow(
                        client: c,
                        onRename: vm.online ? { renaming = c } : nil
                    )
                }
            }
        }

        if !pairedClients.isEmpty {
            GroupLabel(L10n.settingsClientsGroupPaired())
            GroupCard(separatorLeading: 46) {
                ForEach(pairedClients, id: \.deviceID) { c in
                    ClientRow(
                        client: c,
                        onRemove: vm.isManager && !c.isSelf && !actionBusy ? { removing = c } : nil
                    )
                }
                if vm.canAddDevice {
                    GRow(L10n.settingsClientsAddClient(), action: true) {
                        nav.open(.addDevice())
                    }
                    .lead {
                        SymbolImage("plus", size: 17, color: DS.blue)
                            .frame(width: 22, alignment: .center)
                    }
                }
            }
        } else if vm.canAddDevice {
            GroupCard(separatorLeading: 46) {
                GRow(L10n.settingsClientsAddClient(), action: true) {
                    nav.open(.addDevice())
                }
                .lead {
                    SymbolImage("plus", size: 17, color: DS.blue)
                        .frame(width: 22, alignment: .center)
                }
            }
        }

        if !vm.canAddDevice {
            let hint = vm.addDeviceHint.rendered()
            if !hint.isEmpty { GroupNote(hint) }
        }

        GroupNote(L10n.settingsClientsFooterRedesign())
    }
}
