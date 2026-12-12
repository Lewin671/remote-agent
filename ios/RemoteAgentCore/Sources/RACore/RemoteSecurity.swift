import Foundation
import RAProto
import SwiftProtobuf

extension Remote {
    // MARK: - Core Security Lifecycle & Workflows

    public func applySecurityTokenUpdated(_ eff: PBSecurityTokenUpdatedEffect) {
        if eff.cleared {
            securityStore.clearLoginToken(server: account.server, deviceId: account.deviceId)
            return
        }
        let saved = SavedLogin(token: eff.token, expiresMs: eff.expiresMs)
        securityStore.saveLoginToken(saved, server: account.server, deviceId: account.deviceId)
    }

    public func applySecurityStatusSnapshot(_ status: PBSecurityWorkflowStatus) async {
        if status.removed {
            securityStore.clearLoginToken(server: account.server, deviceId: account.deviceId)
        }
    }
}
