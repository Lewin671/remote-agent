import RACore
import RAProto
import SwiftUI

struct DeviceManagementActions: View {
    let id: String
    let machine: Bool
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @State private var removing = false
    @State private var deleting = false

    var body: some View {
        let settings = context.core.settings
        let isManager = settings.security.isManager
        let incomplete = !machine && context.core.devices.unfinishedPairings.contains(where: { $0.deviceID == id })
        let present: Bool = if machine {
            settings.machines.first(where: { $0.machineID == id })?.inDeviceDirectory ?? false
        } else {
            incomplete
                || (context.core.clientDetail.deviceID == id
                    ? context.core.clientDetail.found
                    : context.core.devices.clients.contains(where: { $0.deviceID == id }))
        }
        let detailAction: PBDeviceManagementActionState? = if machine {
            (context.core.machineSettings.machineID == id && context.core.machineSettings.hasDeviceAction)
                ? context.core.machineSettings.deviceAction
                : nil
        } else {
            (context.core.clientDetail.deviceID == id && context.core.clientDetail.hasDeviceAction)
                ? context.core.clientDetail.deviceAction
                : nil
        }
        let globalAction: PBDeviceManagementActionState? = context.core.devices.hasDeviceAction
            ? context.core.devices.deviceAction
            : detailAction
        let actionState = detailAction ?? (globalAction?.deviceID == id ? globalAction : nil)
        let matchesThis = actionState?.deviceID == id
        let busy = globalAction?.status == .busy || detailAction?.status == .busy
        let errorText = (matchesThis && actionState?.status == .failed)
            ? (actionState?.errorText.rendered() ?? "")
            : ""
        let doneText: String = if matchesThis, let state = actionState, state.status == .succeeded {
            state.kind == .deleteMachineRecords
                ? L10n.securityIosComputerRecordsDeleted()
                : L10n.securityIosDeviceRemoved()
        } else {
            ""
        }
        let addHint = settings.addDeviceHint.rendered().or(L10n.securityAddOnAuthority(name: settings.security.authorityName))
        if isManager && id != context.me {
            GroupCard {
                if present {
                    GRow(
                        incomplete
                            ? L10n.securityRemoveUnfinishedPairing()
                            : (machine ? L10n.settingsRemoveComputerEllipsis() : L10n.securityRemoveDevice()),
                        danger: true,
                        enabled: !busy
                    ) { removing = true }
                } else if machine {
                    GRow(L10n.securityIosRejoinFromOriginalRecords(), chevron: true, enabled: !busy) {
                        nav.open(.addDevice(replacing: id))
                    }
                    GRow(L10n.settingsDeleteComputerRecordsEllipsis(), danger: true, enabled: !busy) { deleting = true }
                }
            }
            if !errorText.isEmpty { GroupBanner(errorText, tone: .error) }
            if !doneText.isEmpty { GroupBanner(doneText) }
        } else if !isManager { GroupNote(addHint) }
        Color.clear.frame(height: 0)
            .task { await context.coreHost.openDevices() }
            .confirm(isPresented: $removing, title: L10n.securityRemoveDeviceDeviceManagement(),
                text: incomplete
                    ? L10n.securityAfterRemovingThisUnfinishedPairingGenerateANewCode()
                    : L10n.securityIosAfterRemovalThisDeviceCanNoLongerOperateThe(),
                confirm: L10n.commonRemove(), danger: true) {
                    let host = context.coreHost
                    let targetID = id
                    Task { await host.removeDevice(deviceID: targetID) }
                }
            .confirm(isPresented: $deleting, title: L10n.securityIosDeleteThisComputerSRecords(),
                text: L10n.securityThisPermanentlyDeletesSessionsEventsAndImagesOnThe(),
                confirm: L10n.securityDeleteRecords(), danger: true) {
                    let host = context.coreHost
                    let targetID = id
                    Task { await host.deleteMachineRecords(machineID: targetID) }
                }
            .onChange(of: id) { oldID, _ in
                let host = context.coreHost
                Task { await host.clearDeviceAction(deviceID: oldID) }
            }
            .onDisappear {
                let host = context.coreHost
                let targetID = id
                Task { await host.clearDeviceAction(deviceID: targetID) }
            }
    }
}
