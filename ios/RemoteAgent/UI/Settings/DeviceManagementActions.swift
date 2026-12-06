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
        let machineVM = machine && context.core.machineSettings.machineID == id ? context.core.machineSettings : nil
        let mgmt = machineVM?.hasManagement == true ? machineVM?.management : nil
        let clientVM = !machine && context.core.clientDetail.deviceID == id ? context.core.clientDetail : nil

        let canRemove = machine ? (mgmt?.canRemove ?? false) : (clientVM?.canRemove ?? false)
        let canRejoin = machine ? (mgmt?.canRejoin ?? false) : false
        let canDeleteRecords = machine ? (mgmt?.canDeleteRecords ?? false) : false
        let explanation = machine ? (mgmt?.explanationText.rendered() ?? "") : ""
        let removeLabel = machine
            ? L10n.settingsRemoveComputerEllipsis()
            : (clientVM?.removeLabel.rendered().or(L10n.securityRemoveDevice()) ?? L10n.securityRemoveDevice())
        let removeConfirmTitle = machine
            ? (mgmt?.removeConfirmTitle.rendered().or(L10n.securityRemoveDeviceDeviceManagement()) ?? L10n.securityRemoveDeviceDeviceManagement())
            : (clientVM?.removeConfirmTitle.rendered().or(L10n.securityRemoveDeviceDeviceManagement()) ?? L10n.securityRemoveDeviceDeviceManagement())
        let removeConfirmText = machine
            ? (mgmt?.removeConfirmText.rendered() ?? "")
            : (clientVM?.removeConfirmText.rendered() ?? "")
        let deleteConfirmTitle = mgmt?.deleteRecordsConfirmTitle.rendered().or(L10n.securityDeleteThisComputerSRecordsDeviceManagement())
            ?? L10n.securityDeleteThisComputerSRecordsDeviceManagement()
        let deleteConfirmText = mgmt?.deleteRecordsConfirmText.rendered().or(L10n.securityThisPermanentlyDeletesSessionsEventsAndImagesOnThe())
            ?? L10n.securityThisPermanentlyDeletesSessionsEventsAndImagesOnThe()

        let detailAction: PBDeviceManagementActionState? = if machine {
            machineVM?.hasDeviceAction == true ? machineVM?.deviceAction : nil
        } else {
            clientVM?.hasDeviceAction == true ? clientVM?.deviceAction : nil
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
        let hasActions = canRemove || canRejoin || canDeleteRecords
        if hasActions {
            GroupCard {
                if canRemove {
                    GRow(removeLabel, danger: true, enabled: !busy) { removing = true }
                }
                if canRejoin {
                    GRow(L10n.securityIosRejoinFromOriginalRecords(), chevron: true, enabled: !busy) {
                        nav.open(.addDevice(replacing: id))
                    }
                }
                if canDeleteRecords {
                    GRow(L10n.settingsDeleteComputerRecordsEllipsis(), danger: true, enabled: !busy) { deleting = true }
                }
            }
        } else if !explanation.isEmpty {
            GroupNote(explanation)
        }
        if !errorText.isEmpty { GroupBanner(errorText, tone: .error) }
        if !doneText.isEmpty { GroupBanner(doneText) }
        Color.clear.frame(height: 0)
            .task { await context.coreHost.openDevices() }
            .confirm(isPresented: $removing, title: removeConfirmTitle,
                text: removeConfirmText,
                confirm: L10n.commonRemove(), danger: true) {
                    let host = context.coreHost
                    let targetID = id
                    Task { await host.removeDevice(deviceID: targetID) }
                }
            .confirm(isPresented: $deleting, title: deleteConfirmTitle,
                text: deleteConfirmText,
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
