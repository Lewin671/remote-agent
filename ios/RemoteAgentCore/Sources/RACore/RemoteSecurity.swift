import Foundation
import RAProto
import SwiftProtobuf

extension Remote {
    // MARK: - Core Security Lifecycle & Workflows

    func emitSecurityCoreEvent(_ ev: PBCoreEvent) async {
        guard !closed else { return }
        if let onCore = hostHooks?.onCoreEvent {
            await onCore(ev)
        }
    }

    public func setSecurityForeground(_ foreground: Bool) async {
        await emitSecurityCoreEvent(PBCoreEvent.with {
            $0.security.securityForeground = .with { $0.foreground = foreground }
        })
    }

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
