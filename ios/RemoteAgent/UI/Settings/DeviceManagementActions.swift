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
        let mgmt: PBDeviceManagementActionsView? = if machine {
            context.core.machineSettings.machineID == id && context.core.machineSettings.hasManagement
                ? context.core.machineSettings.management : nil
        } else {
            context.core.clientDetail.deviceID == id && context.core.clientDetail.hasManagement
                ? context.core.clientDetail.management : nil
        }

        let canRemove = mgmt?.canRemove ?? false
        let canRejoin = mgmt?.canRejoin ?? false
        let canDeleteRecords = mgmt?.canDeleteRecords ?? false
        let explanation = mgmt?.explanationText.rendered() ?? ""
        let busy = mgmt?.action.busy ?? false
        let errorText = mgmt?.action.errorText.rendered() ?? ""
        let doneText = mgmt?.action.succeededText.rendered() ?? ""

        if canRemove || canRejoin || canDeleteRecords {
            GroupCard {
                if canRemove {
                    GRow(mgmt?.removeLabel.rendered() ?? "", danger: true, enabled: !busy) { removing = true }
                }
                if canRejoin {
                    GRow(mgmt?.rejoinLabel.rendered() ?? "", chevron: true, enabled: !busy) {
                        nav.open(.addDevice(replacing: id))
                    }
                }
                if canDeleteRecords {
                    GRow(mgmt?.deleteRecordsLabel.rendered() ?? "", danger: true, enabled: !busy) { deleting = true }
                }
            }
        } else if !explanation.isEmpty {
            GroupNote(explanation)
        }
        if !errorText.isEmpty { GroupBanner(errorText, tone: .error) }
        if !doneText.isEmpty { GroupBanner(doneText) }
        Color.clear.frame(height: 0)
            .confirm(isPresented: $removing, title: mgmt?.removeConfirmTitle.rendered() ?? "",
                text: mgmt?.removeConfirmText.rendered() ?? "",
                confirm: mgmt?.removeConfirmOk.rendered() ?? "", danger: true) {
                    let host = context.coreHost
                    let targetID = id
                    Task { await host.removeDevice(deviceID: targetID) }
                }
            .confirm(isPresented: $deleting, title: mgmt?.deleteRecordsConfirmTitle.rendered() ?? "",
                text: mgmt?.deleteRecordsConfirmText.rendered() ?? "",
                confirm: mgmt?.deleteRecordsConfirmOk.rendered() ?? "", danger: true) {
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
