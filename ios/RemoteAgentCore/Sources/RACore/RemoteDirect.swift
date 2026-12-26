import CryptoKit
import Foundation
import RAProto

/// Weak holder so executor callbacks created before actor initialization finish never leak `Remote`.
final class WeakRemote: @unchecked Sendable {
    private let lock = NSLock()
    private weak var stored: Remote?
    var remote: Remote? { get { lock.withLock { stored } } set { lock.withLock { stored = newValue } } }
}

extension Remote {
    public nonisolated func loadDirectPreferences() -> [String: Bool] {
        directPreferences.allEnabled(server: account.server, deviceId: account.deviceId)
    }

    public nonisolated func persistDirectPreference(_ machineId: String, enabled: Bool) throws {
        try directPreferences.setEnabled(server: account.server, deviceId: account.deviceId, machineId: machineId, enabled: enabled)
    }

    public nonisolated func detachDirectStreams() {
        directExecutor.detachAll()
    }

    @discardableResult
    public nonisolated func handleDirectSignalSend(_ eff: PBCoreDirectSignalSendEffect) -> Bool {
        directExecutor.signalSend(eff)
    }

    public nonisolated func handleDirectPcCreate(_ eff: PBCoreDirectPcCreateEffect) {
        directExecutor.pcCreate(eff)
    }

    public nonisolated func handleDirectPcDescribe(_ eff: PBCoreDirectPcDescribeEffect) async {
        await directExecutor.pcDescribe(eff)
    }

    public nonisolated func handleDirectPcSetRemote(_ eff: PBCoreDirectPcSetRemoteEffect) async {
        await directExecutor.pcSetRemote(eff)
    }

    public nonisolated func handleDirectPcAddCandidates(_ eff: PBCoreDirectPcAddCandidatesEffect) async {
        await directExecutor.pcAddCandidates(eff)
    }

    public nonisolated func handleDirectPcConfirm(_ eff: PBCoreDirectPcConfirmEffect) {
        directExecutor.pcConfirm(eff)
    }

    public nonisolated func handleDirectPcClose(_ eff: PBCoreDirectPcCloseEffect) {
        directExecutor.pcClose(eff)
    }

    public nonisolated func handleDirectPcSendProbe(_ eff: PBCoreDirectPcSendProbeEffect) {
        directExecutor.pcSendProbe(eff)
    }

    public nonisolated func handleTerminalRelaySend(_ eff: PBTerminalRelaySendEffect) {
        activeTerminals.handleRelaySend(eff)
    }

    public nonisolated func handleTerminalOpenSocket(_ eff: PBTerminalOpenSocketEffect) {
        activeTerminals.handleOpenSocket(eff)
    }

    public nonisolated func handleTerminalCloseSocket(_ eff: PBTerminalCloseSocketEffect) {
        activeTerminals.handleCloseSocket(eff)
    }

    public nonisolated func handleTerminalDeliverOutput(_ eff: PBTerminalDeliverOutputEffect) {
        activeTerminals.handleDeliverOutput(eff)
    }

    public nonisolated func handleTerminalStateChanged(_ eff: PBTerminalStateChangedEffect) {
        activeTerminals.handleStateChanged(eff)
    }

    public nonisolated func handleDirectDcReadStats(_ eff: PBCoreDirectDcReadStatsEffect) async {
        await directExecutor.dcReadStats(eff)
    }

    public nonisolated func handleDirectDcSendMessage(_ eff: PBCoreDirectDcSendMessageEffect) {
        directExecutor.dcSendMessage(eff)
    }

    public nonisolated func handleDirectDcCancelSend(_ eff: PBCoreDirectDcCancelSendEffect) {
        directExecutor.dcCancelSend(eff)
    }
}
