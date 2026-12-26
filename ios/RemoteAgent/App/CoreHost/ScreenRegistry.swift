import Foundation
import RAProto

/// Owns all active screen subscriptions, watch tokens, and lazy-render gating state
/// inside `CoreHost` so closed screens release their subscriptions deterministically.
struct ScreenRegistry {
    struct SessionWatchEntry {
        let token: UUID
        let sessionID: String
        var window: PBSessionWindowRequest
    }

    var activeNewSessionProjectKey = ""
    var activeManageMachineID = ""
    var manageSubscribers = 0
    var activeMachineStatusID = ""
    var liveMachineWatchers: [(token: UUID, machineID: String)] = []
    var activeMachineSettingsID = ""
    var machineSettingsWatchers: [(token: UUID, machineID: String)] = []
    var activeQuotaMachineID = ""
    var activeQuotaFilterAgent: PBAgent = .unspecified
    var activeClientDetailID = ""
    var usageMachineID = ""
    var usageFocusAgent: PBAgent = .unspecified
    var usageFocusModel = ""
    var sessionWatches: [UUID: SessionWatchEntry] = [:]
    var sessionWatchOrder: [UUID] = []
    var activeScheduleDetail: (machineID: String, taskID: String)?
    var scheduleStripWatches: [UUID: String] = [:]
    var activeDirPickers: [UUID: String] = [:]
    var activeDirectDiagnosticsID = ""
    var activeSubscreens: Set<PBCoreScreenTarget> = []
    var accountDeletionOpen = false
    /// Starts `true` so headless/demo tests that never invoke `openScheduleList(false)` still receive
    /// initial `.schedules` updates; `MainView` passes `false` while viewing `.session` / `.schedule`.
    var scheduleListOpen = true

    func shouldRenderLazy(_ target: PBCoreScreenTarget, active: Bool, fromRender: Bool) -> Bool {
        !(fromRender && !active)
    }

    mutating func openNewSession(projectKey: String) {
        activeNewSessionProjectKey = projectKey
    }

    mutating func closeNewSession(projectKey: String) {
        if projectKey.isEmpty || activeNewSessionProjectKey == projectKey {
            activeNewSessionProjectKey = ""
        }
    }

    mutating func openMachineSettings(machineID: String) {
        activeMachineSettingsID = machineID
    }

    mutating func acquireMachineSettingsWatch(machineID: String) -> UUID {
        let token = UUID()
        machineSettingsWatchers.append((token: token, machineID: machineID))
        activeMachineSettingsID = machineID
        return token
    }

    mutating func releaseMachineSettingsWatch(_ token: UUID) {
        if let idx = machineSettingsWatchers.firstIndex(where: { $0.token == token }) {
            machineSettingsWatchers.remove(at: idx)
        }
        activeMachineSettingsID = machineSettingsWatchers.last?.machineID ?? ""
    }

    mutating func closeMachineSettings(machineID: String = "") {
        if !machineSettingsWatchers.isEmpty {
            activeMachineSettingsID = machineSettingsWatchers.last?.machineID ?? ""
            return
        }
        if machineID.isEmpty || activeMachineSettingsID == machineID {
            activeMachineSettingsID = ""
        }
    }

    mutating func openQuota(machineID: String, filterAgent: PBAgent) {
        activeQuotaMachineID = machineID
        activeQuotaFilterAgent = filterAgent
    }

    mutating func closeQuota(machineID: String = "") {
        if machineID.isEmpty || activeQuotaMachineID == machineID {
            activeQuotaMachineID = ""
            activeQuotaFilterAgent = .unspecified
        }
    }

    mutating func openClientDetail(deviceID: String) {
        activeClientDetailID = deviceID
    }

    mutating func closeClientDetail(deviceID: String = "") {
        if deviceID.isEmpty || activeClientDetailID == deviceID {
            activeClientDetailID = ""
        }
    }

    mutating func openDevices() {
        activeSubscreens.insert(.devices)
    }

    mutating func closeDevices() {
        activeSubscreens.remove(.devices)
    }

    mutating func openHandoff() {
        activeSubscreens.insert(.handoff)
    }

    mutating func closeHandoff() {
        activeSubscreens.remove(.handoff)
    }

    mutating func openUsage(machineID: String, focusAgent: PBAgent, focusModel: String) {
        usageMachineID = machineID
        usageFocusAgent = focusAgent
        usageFocusModel = focusModel
    }

    mutating func closeUsage(machineID: String = "") {
        if machineID.isEmpty || usageMachineID == machineID {
            usageMachineID = ""
            usageFocusAgent = .unspecified
            usageFocusModel = ""
        }
    }

    func effectiveSessionWindow(for sid: String) -> PBSessionWindowRequest? {
        let entries = sessionWatchOrder.compactMap { sessionWatches[$0] }.filter { $0.sessionID == sid }
        guard !entries.isEmpty else { return nil }
        var merged = PBSessionWindowRequest()
        var maxLimit: Int32 = 0
        var expanded: [String] = []
        var seenExpanded = Set<String>()
        for entry in entries {
            let w = entry.window
            if w.limit > maxLimit { maxLimit = w.limit }
            if w.beforeSeq > 0 { merged.beforeSeq = w.beforeSeq }
            if w.aroundSeq > 0 { merged.aroundSeq = w.aroundSeq }
            if w.revealSeq > 0 { merged.revealSeq = w.revealSeq }
            if !w.revealRunID.isEmpty { merged.revealRunID = w.revealRunID }
            for gid in w.expandedGroupIds where seenExpanded.insert(gid).inserted {
                expanded.append(gid)
            }
        }
        merged.limit = maxLimit
        merged.expandedGroupIds = expanded
        return merged
    }

    mutating func reset() {
        accountDeletionOpen = false
        sessionWatches.removeAll()
        sessionWatchOrder.removeAll()
        scheduleStripWatches.removeAll()
        activeDirPickers.removeAll()
        activeNewSessionProjectKey = ""
        activeManageMachineID = ""
        manageSubscribers = 0
        activeMachineStatusID = ""
        liveMachineWatchers.removeAll()
        activeMachineSettingsID = ""
        machineSettingsWatchers.removeAll()
        activeQuotaMachineID = ""
        activeQuotaFilterAgent = .unspecified
        activeClientDetailID = ""
        usageMachineID = ""
        usageFocusAgent = .unspecified
        usageFocusModel = ""
        activeScheduleDetail = nil
        activeDirectDiagnosticsID = ""
        activeSubscreens.removeAll()
        scheduleListOpen = true
    }
}
