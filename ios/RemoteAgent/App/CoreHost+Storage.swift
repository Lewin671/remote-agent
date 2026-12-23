import Foundation
import RACore
import RAProto

/// Local-only connection quality JSON file in `Library/Application Support/Diagnostics/connection-quality.json`,
/// sharing the diagnostics directory and privacy/backup attributes with `ChatStallFiles`.
struct ConnectionQualityFiles: Sendable {
    static let fileName = "connection-quality.json"
    let directory: URL
    var fileURL: URL { directory.appendingPathComponent(Self.fileName, isDirectory: false) }

    init(directory: URL = ChatStallFiles().directory) {
        self.directory = directory
    }

    func load() -> Data {
        (try? Data(contentsOf: fileURL)) ?? Data()
    }

    func save(_ payload: Data) throws {
        let manager = FileManager.default
        try manager.createDirectory(at: directory, withIntermediateDirectories: true)
        var excludedDir = directory
        var resources = URLResourceValues()
        resources.isExcludedFromBackup = true
        try excludedDir.setResourceValues(resources)
        #if os(iOS)
        try manager.setAttributes([.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication], ofItemAtPath: directory.path)
        try payload.write(to: fileURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        #else
        try payload.write(to: fileURL, options: .atomic)
        #endif
        var excludedFile = fileURL
        try excludedFile.setResourceValues(resources)
    }

    func delete() throws {
        try removeItemIfPresent(at: fileURL)
    }
}

struct ScopeDefaults: @unchecked Sendable {
    let raw: UserDefaults
    let scope: [String]
    init(_ raw: UserDefaults = .standard, scope: [String] = []) {
        self.raw = raw
        self.scope = scope
    }
    func homeScopeToken() -> String { raw.string(forKey: AccountDefaults.key("homeScopeToken")) ?? "" }
    func setHomeScopeToken(_ token: String) { raw.set(token, forKey: AccountDefaults.key("homeScopeToken")) }

    private func scheduleSeenKey(_ machineID: String) -> String {
        let arr = scope + [machineID]
        let encoded = (try? JSONEncoder().encode(arr)).flatMap { String(data: $0, encoding: .utf8) } ?? "[]"
        return AccountDefaults.key("scheduleSeen:" + encoded)
    }

    func loadScheduleSeen(machineID: String) -> [PBScheduleSeenToken]? {
        guard let list = raw.stringArray(forKey: scheduleSeenKey(machineID)) else { return nil }
        return list.compactMap { entry in
            guard let data = entry.data(using: .utf8),
                  let pair = try? JSONDecoder().decode([String].self, from: data),
                  pair.count >= 2
            else { return nil }
            return PBScheduleSeenToken.with {
                $0.taskID = pair[0]
                $0.runID = pair[1]
            }
        }
    }

    func saveScheduleSeen(machineID: String, tokens: [PBScheduleSeenToken]) {
        let encoded = tokens.compactMap { tok -> String? in
            guard let data = try? JSONEncoder().encode([tok.taskID, tok.runID]) else { return nil }
            return String(data: data, encoding: .utf8)
        }
        raw.set(encoded, forKey: scheduleSeenKey(machineID))
    }

    func deleteScheduleSeen(machineID: String) {
        raw.removeObject(forKey: scheduleSeenKey(machineID))
    }

    private func usageCacheKey(machineID: String, preset: PBUsageRangePreset) -> String {
        let arr = scope + [machineID, String(preset.rawValue)]
        let encoded = (try? JSONEncoder().encode(arr)).flatMap { String(data: $0, encoding: .utf8) } ?? "[]"
        return AccountDefaults.key("usageCache:" + encoded)
    }

    func loadUsageCache(machineID: String) -> [(preset: PBUsageRangePreset, raw: Data)] {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        return presets.compactMap { preset in
            guard let data = raw.data(forKey: usageCacheKey(machineID: machineID, preset: preset)), !data.isEmpty else { return nil }
            return (preset, data)
        }
    }

    func saveUsageCache(machineID: String, preset: PBUsageRangePreset, raw data: Data) {
        guard preset == .today || preset == .sevenDays || preset == .thirtyDays, !data.isEmpty else { return }
        raw.set(data, forKey: usageCacheKey(machineID: machineID, preset: preset))
    }

    func deleteUsageCache(machineID: String) {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        for preset in presets {
            raw.removeObject(forKey: usageCacheKey(machineID: machineID, preset: preset))
        }
    }
}

/// Single-consumer FIFO async queue whose baseline priority is `.utility` when nobody is
/// waiting, and dynamically escalates to the highest active `drain()` caller's priority
/// (restoring `.utility` once idle and all drainers return).
final class PriorityEscalatingSerialQueue: @unchecked Sendable {
    private let lock = NSLock()
    private var queue: [(@Sendable () async -> Void)?] = []
    private var head = 0
    private var pending = 0
    private var runningTask: Task<Void, Never>?
    private var waiters: [UUID: TaskPriority] = [:]
    #if DEBUG
    private var onDrainWaitForTesting: (@Sendable () -> Void)?
    #endif

    var hasPending: Bool {
        lock.withLock { pending > 0 }
    }

    private func effectivePriorityLocked() -> TaskPriority {
        var effective: TaskPriority = .utility
        for priority in waiters.values where priority > effective {
            effective = priority
        }
        return effective
    }

    func enqueue(_ op: @escaping @Sendable () async -> Void) {
        lock.withLock {
            pending += 1
            if runningTask == nil {
                let prio = effectivePriorityLocked()
                runningTask = Task.detached(priority: prio) { [self] in
                    await self.runOne(op)
                }
            } else {
                queue.append(op)
            }
        }
    }

    private func runOne(_ op: @escaping @Sendable () async -> Void) async {
        await op()
        lock.withLock {
            pending -= 1
            if head >= queue.count {
                queue.removeAll(keepingCapacity: true)
                head = 0
                pending = 0
                runningTask = nil
                return
            }
            let next = queue[head]!
            queue[head] = nil
            head += 1
            if head == queue.count {
                queue.removeAll(keepingCapacity: true)
                head = 0
            } else if head >= 32 && head * 2 >= queue.count {
                queue.removeFirst(head)
                head = 0
            }
            let prio = effectivePriorityLocked()
            runningTask = Task.detached(priority: prio) { [self] in
                await self.runOne(next)
            }
        }
    }

    func drain() async {
        let waiterID = UUID()
        let callerPriority = Task.currentPriority
        let (initialTask, hook): (Task<Void, Never>?, (@Sendable () -> Void)?) = lock.withLock {
            waiters[waiterID] = callerPriority
            #if DEBUG
            return (runningTask, onDrainWaitForTesting)
            #else
            return (runningTask, nil)
            #endif
        }
        defer {
            lock.withLock { _ = waiters.removeValue(forKey: waiterID) }
        }
        hook?()
        var current = initialTask
        while let task = current {
            await task.value
            current = lock.withLock { runningTask }
        }
    }

    #if DEBUG
    func setOnDrainWaitForTesting(_ hook: (@Sendable () -> Void)?) {
        lock.withLock { onDrainWaitForTesting = hook }
    }
    #endif
}

extension CoreHost {
    static func makeScheduleLocalContext(nowMs: Int64, timeZone: TimeZone = .current) -> PBScheduleLocalContextEvent {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = timeZone
        let now = Date(timeIntervalSince1970: Double(nowMs) / 1000)
        let today = cal.startOfDay(for: now)
        let tomorrow = cal.date(byAdding: .day, value: 1, to: today) ?? today
        let dayAfterTomorrow = cal.date(byAdding: .day, value: 2, to: today) ?? tomorrow
        return PBScheduleLocalContextEvent.with {
            $0.localTimezone = timeZone.identifier
            $0.tomorrowStartMs = Int64(tomorrow.timeIntervalSince1970 * 1000)
            $0.dayAfterTomorrowStartMs = Int64(dayAfterTomorrow.timeIntervalSince1970 * 1000)
        }
    }

    static func makeLocalCalendar(
        nowMs: Int64,
        monthHistory: Int = 0,
        dayHistory: Int = 0,
        timeZone: TimeZone = .current
    ) -> PBCoreLocalCalendar {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = timeZone
        let now = Date(timeIntervalSince1970: Double(nowMs) / 1000)
        let today = cal.startOfDay(for: now)
        let yesterday = cal.date(byAdding: .day, value: -1, to: today) ?? today
        // Rolling 7-day window (today + prior 6 days), matching clientcore/Web/Android.
        let weekStart = cal.date(byAdding: .day, value: -6, to: today) ?? today
        let nowYear = Int32(cal.component(.year, from: now))

        var months: [PBCoreMonthStart] = []
        if monthHistory > 0, let thisMonthStart = cal.date(from: cal.dateComponents([.year, .month], from: today)) {
            months.reserveCapacity(monthHistory)
            for i in stride(from: monthHistory - 1, through: 0, by: -1) {
                if let monthDate = cal.date(byAdding: .month, value: -i, to: thisMonthStart) {
                    let comps = cal.dateComponents([.year, .month], from: monthDate)
                    months.append(PBCoreMonthStart.with {
                        $0.year = Int32(comps.year ?? Int(nowYear))
                        $0.month = Int32(comps.month ?? 1)
                        $0.startMs = Int64(monthDate.timeIntervalSince1970 * 1000)
                    })
                }
            }
        }

        var dayStartsMs: [Int64] = []
        var tzTransitionAtMs: [Int64] = []
        var tzTransitionOffsets: [Int32] = []
        if dayHistory > 0 {
            dayStartsMs.reserveCapacity(dayHistory + 1)
            for off in -(dayHistory - 1)...1 {
                if let dayDate = cal.date(byAdding: .day, value: off, to: today) {
                    dayStartsMs.append(Int64(dayDate.timeIntervalSince1970 * 1000))
                }
            }
            if let firstMs = dayStartsMs.first, let lastMs = dayStartsMs.last {
                let startDate = Date(timeIntervalSince1970: Double(firstMs) / 1000)
                let endDate = Date(timeIntervalSince1970: Double(lastMs) / 1000)
                tzTransitionAtMs.append(firstMs)
                tzTransitionOffsets.append(Int32(timeZone.secondsFromGMT(for: startDate) / 60))
                var cur = startDate
                while let next = timeZone.nextDaylightSavingTimeTransition(after: cur), next > cur, next <= endDate {
                    tzTransitionAtMs.append(Int64(next.timeIntervalSince1970 * 1000))
                    tzTransitionOffsets.append(Int32(timeZone.secondsFromGMT(for: next) / 60))
                    cur = next
                }
            }
        }

        return PBCoreLocalCalendar.with {
            $0.nowMs = nowMs
            $0.todayStartMs = Int64(today.timeIntervalSince1970 * 1000)
            $0.yesterdayStartMs = Int64(yesterday.timeIntervalSince1970 * 1000)
            $0.weekStartMs = Int64(weekStart.timeIntervalSince1970 * 1000)
            $0.nowYear = nowYear
            $0.months = months
            $0.timezone = timeZone.identifier
            $0.tzOffsetMinutes = Int32(timeZone.secondsFromGMT(for: now) / 60)
            $0.hasTzOffset_p = true
            $0.dayStartsMs = dayStartsMs
            $0.tzTransitionAtMs = tzTransitionAtMs
            $0.tzTransitionOffsetMinutes = tzTransitionOffsets
        }
    }

    // MARK: - Home, Project, NewSession, Settings, Usage & Schedule Actions

    func showHome() async {
        guard !closed else { return }
        await dispatchClockUpdated()
        await renderTargets([.home, .connection])
    }

    func showProject(key: String) async {
        guard !closed else { return }
        activeProjectKey = key
        await renderTargets([.project, .newSession])
    }

    func showNewSession(projectKey: String) async {
        guard !closed else { return }
        activeNewSessionProjectKey = projectKey
        await dispatch { $0.navigation.newSessionOpen.projectKey = projectKey }
        await renderTargets([.newSession])
    }

    func hideNewSession(projectKey: String) async {
        guard !closed else { return }
        await dispatch { $0.navigation.newSessionClose.projectKey = projectKey }
    }

    func submitNewSession(projectKey: String, autoModeSupported: Bool) async {
        guard !closed else { return }
        await dispatch {
            $0.navigation.newSessionSubmit = .with {
                $0.projectKey = projectKey
                $0.autoModeSupported = autoModeSupported
            }
        }
    }

    func setNewSessionSwarm(projectKey: String, enabled: Bool) async {
        guard !closed else { return }
        await dispatch {
            $0.navigation.newSessionSetSwarm = .with {
                $0.projectKey = projectKey
                $0.enabled = enabled
            }
        }
    }

    func setPersistClientPrefsHandler(_ handler: @escaping @MainActor @Sendable (PBPersistClientPrefsEffect) -> Void) {
        onPersistClientPrefs = handler
    }

    func reportAppearancePref(_ theme: PBThemePreference, hydrate: Bool = false) async {
        guard !closed else { return }
        await dispatch {
            $0.settings.setAppearancePref = .with {
                $0.theme = theme
                $0.hydrate = hydrate
            }
        }
    }

    func reportPalettePref(_ palette: PBPalettePreference, hydrate: Bool = false) async {
        guard !closed else { return }
        await dispatch {
            $0.settings.setPalettePref = .with {
                $0.palette = palette
                $0.hydrate = hydrate
            }
        }
    }

    func reportNotificationPref(supported: Bool) async {
        guard !closed else { return }
        await dispatch { $0.settings.setNotificationPref.supported = supported }
    }

    func reportLocalStorage(
        loaded: Bool,
        pendingBytes: Int64 = 0,
        pendingLimitBytes: Int64 = 0,
        cacheBytes: Int64 = 0,
        cacheLimitBytes: Int64 = 0,
        receivedBytes: Int64 = 0,
        clearing: Bool = false,
        errorDetail: String = ""
    ) async {
        guard !closed else { return }
        await dispatch {
            $0.settings.reportLocalStorage = .with {
                $0.loaded = loaded
                $0.pendingBytes = pendingBytes
                $0.pendingLimitBytes = pendingLimitBytes
                $0.cacheBytes = cacheBytes
                $0.cacheLimitBytes = cacheLimitBytes
                $0.receivedBytes = receivedBytes
                $0.clearing = clearing
                $0.errorDetail = errorDetail
            }
        }
    }

    func openSettings() async {
        guard !closed else { return }
        await renderTargets([.settings])
    }

    func openDevices() async {
        guard !closed else { return }
        activeSubscreens.insert(.devices)
        await renderTargets([.devices])
    }

    @discardableResult
    func openClientDetail(deviceID: String) async -> PBClientDetailViewModel? {
        guard !closed, !deviceID.isEmpty else { return nil }
        activeClientDetailID = deviceID
        await renderTargets([.clientDetail])
        guard !closed, activeClientDetailID == deviceID else { return nil }
        return try? client.view(PBCoreScreen.with {
            $0.clientDetail = .with { $0.deviceID = deviceID }
        }).clientDetail
    }

    func openQuota(machineID: String, filterAgent: PBAgent = .unspecified) async {
        guard !closed, !machineID.isEmpty else { return }
        activeQuotaMachineID = machineID
        activeQuotaFilterAgent = filterAgent
        await renderTargets([.quota])
    }

    func openMachineSettings(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        activeMachineSettingsID = machineID
        await dispatch { $0.settings.machineSettingsOpen.machineID = machineID }
        await renderTargets([.machineSettings])
    }

    func hydrateUsageCache(machineID: String) async {
        guard !machineID.isEmpty, usageHydratedMachines.insert(machineID).inserted else { return }
        let entries = defaults.loadUsageCache(machineID: machineID)
        for item in entries {
            await dispatch {
                $0.settings.usageCacheLoaded = .with {
                    $0.machineID = machineID
                    $0.preset = item.preset
                    $0.rawSnapshot = item.raw
                }
            }
        }
    }

    func openUsageScreen(
        machineID: String,
        focusAgent: PBAgent = .unspecified,
        focusModel: String = "",
        preset: PBUsageRangePreset = .unspecified,
        customStartMs: Int64 = 0,
        customEndMs: Int64 = 0
    ) async {
        guard !closed, !machineID.isEmpty else { return }
        usageMachineID = machineID
        usageFocusAgent = focusAgent
        usageFocusModel = focusModel
        await dispatchUsageScreenOpen(
            preset: preset,
            customStartMs: customStartMs,
            customEndMs: customEndMs,
            applyFocus: true
        )
    }

    func closeUsageScreen(machineID: String = "") async {
        guard !closed else { return }
        await dispatch {
            $0.settings.usageScreenClose = .with {
                $0.machineID = machineID
            }
        }
    }

    func usageSelectRange(_ preset: PBUsageRangePreset) async {
        guard !closed, !usageMachineID.isEmpty else { return }
        await dispatchUsageScreenOpen(
            preset: preset,
            customStartMs: 0,
            customEndMs: 0,
            applyFocus: false
        )
    }

    func usageSelectCustomDates(startMs: Int64, endMs: Int64) async {
        guard !closed, !usageMachineID.isEmpty else { return }
        await dispatchUsageScreenOpen(
            preset: .custom,
            customStartMs: startMs,
            customEndMs: endMs,
            applyFocus: false
        )
    }

    func usageSelectSort(machineID: String, sortBy: PBCoreUsageSortColumn) async {
        guard !closed, !machineID.isEmpty else { return }
        await dispatch {
            $0.settings.usageScreenSelectSort = .with {
                $0.machineID = machineID
                $0.sortBy = sortBy
            }
        }
    }

    func usageSelectSeries(machineID: String, seriesKey: String, toggle: Bool = true) async {
        guard !closed, !machineID.isEmpty else { return }
        await dispatch {
            $0.settings.usageScreenSelectSeries = .with {
                $0.machineID = machineID
                $0.seriesKey = seriesKey
                $0.toggle = toggle
            }
        }
    }

    func usageScrub(machineID: String, bucketIndex: Int32, clear: Bool = false) async {
        guard !closed, !machineID.isEmpty else { return }
        await dispatch {
            $0.settings.usageScreenScrub = .with {
                $0.machineID = machineID
                $0.bucketIndex = bucketIndex
                $0.clear = clear
            }
        }
    }

    func retryUsageScreen(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        await dispatch { $0.settings.usageScreenRetry = .with { $0.machineID = machineID } }
    }

    func dispatchUsageScreenOpen(
        preset: PBUsageRangePreset,
        customStartMs: Int64,
        customEndMs: Int64,
        applyFocus: Bool
    ) async {
        guard !usageMachineID.isEmpty else { return }
        let machineID = usageMachineID
        let fAgent = usageFocusAgent
        let fModel = usageFocusModel
        await dispatch {
            $0.settings.usageScreenOpen = .with {
                $0.machineID = machineID
                $0.preset = preset
                $0.customStartMs = customStartMs
                $0.customEndMs = customEndMs
                $0.applyFocus = applyFocus
                $0.focusAgent = fAgent
                $0.focusModel = fModel
            }
        }
        await renderTargets([.usage])
    }

    func renameClient(deviceID: String, name: String, restoreDefault: Bool = false) async {
        guard !closed, !deviceID.isEmpty else { return }
        activeClientDetailID = deviceID
        await dispatch {
            $0.settings.updateClientName = .with {
                $0.deviceID = deviceID
                $0.name = name
                $0.restoreDefault = restoreDefault
            }
        }
    }

    func clearClientRenameError(deviceID: String = "") async {
        guard !closed else { return }
        await dispatch {
            $0.settings.updateClientName = .with {
                $0.deviceID = deviceID
                $0.clearError_p = true
            }
        }
    }

    func removeDevice(deviceID: String) async {
        guard !closed, !deviceID.isEmpty else { return }
        await dispatch {
            $0.settings.removeDevice = .with {
                $0.deviceID = deviceID
            }
        }
    }

    func deleteMachineRecords(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        await dispatch {
            $0.settings.deleteMachineRecords = .with {
                $0.machineID = machineID
            }
        }
    }

    func clearDeviceAction(deviceID: String = "") async {
        guard !closed else { return }
        await dispatch {
            $0.settings.clearDeviceAction_p = .with {
                $0.deviceID = deviceID
            }
        }
    }

    func setManageActive(_ active: Bool, machineID: String? = nil) async {
        guard !closed else { return }
        manageSubscribers = max(0, manageSubscribers + (active ? 1 : -1))
        if active {
            if let machineID {
                activeManageMachineID = machineID
            }
            await renderTargets([.project])
        } else if manageSubscribers == 0 {
            activeManageMachineID = ""
        }
    }

    func selectProjectsMachine(_ machineID: String) async {
        guard !closed else { return }
        activeManageMachineID = machineID
        await renderTargets([.project])
    }

    func acquireDirPicker(key: String) async -> UUID? {
        guard !closed, !key.isEmpty else { return nil }
        let token = UUID()
        activeDirPickers[token] = key
        await renderTargets([.project])
        return token
    }

    func releaseDirPicker(_ token: UUID?) async {
        guard let token, let key = activeDirPickers.removeValue(forKey: token) else { return }
        guard !closed else { return }
        if !activeDirPickers.values.contains(key) {
            let screens = self.screens
            let seq = nextRenderSeq()
            await MainActor.run {
                if screens.acceptRender(.dirPicker(key), seq: seq) {
                    _ = screens.dirPickers.removeValue(forKey: key)
                }
            }
        }
    }

    func homeEditApprovalDeny(sessionID: String, approvalID: String, denyingOpen: Bool) async {
        await editApprovalDeny(sessionID: sessionID, approvalID: approvalID, denyingOpen: denyingOpen, fromHome: true)
    }

    func homeResolveApproval(sessionID: String, approvalID: String, allow: Bool, always: Bool = false, denyReason: String = "") async {
        await dispatch {
            $0.navigation.homeResolveApproval = .with {
                $0.sessionID = sessionID
                $0.approvalID = approvalID
                $0.allow = allow
                $0.always = always
                $0.denyReason = denyReason
            }
        }
    }

    func homeAnswerQuestion(sessionID: String, questionID: String, optionNum: Int32) async {
        await dispatch {
            $0.navigation.homeAnswerQuestion = .with {
                $0.sessionID = sessionID
                $0.questionID = questionID
                $0.optionNum = optionNum
            }
        }
    }

    func homeRetryAttention(sessionID: String, itemID: String) async {
        await dispatch {
            $0.navigation.homeRetryAttention = .with {
                $0.sessionID = sessionID
                $0.itemID = itemID
            }
        }
    }

    func homeAbandonAttention(sessionID: String, itemID: String) async {
        await dispatch {
            $0.navigation.homeAbandonAttention = .with {
                $0.sessionID = sessionID
                $0.itemID = itemID
            }
        }
    }

    func openScheduleList(_ open: Bool = true) async {
        guard !closed else { return }
        await dispatch { $0.schedules.scheduleListOpen = .with { $0.value = open } }
        await renderTargets([.schedules])
    }

    func openScheduleDetail(machineID: String, taskID: String) async {
        guard !closed, !machineID.isEmpty, !taskID.isEmpty else { return }
        activeScheduleDetail = (machineID, taskID)
        await dispatch {
            $0.schedules.scheduleDetailOpen = .with {
                $0.machineID = machineID
                $0.taskID = taskID
            }
        }
        await renderTargets([.scheduleDetail])
    }

    func hideScheduleDetail(machineID: String, taskID: String) async {
        guard !closed, !machineID.isEmpty, !taskID.isEmpty else { return }
        await dispatch {
            $0.schedules.scheduleDetailHide = .with {
                $0.machineID = machineID
                $0.taskID = taskID
            }
        }
    }

    func closeScheduleDetail(machineID: String, taskID: String) async {
        guard !closed, !machineID.isEmpty, !taskID.isEmpty else { return }
        if activeScheduleDetail?.machineID == machineID && activeScheduleDetail?.taskID == taskID {
            activeScheduleDetail = nil
        }
        await dispatch {
            $0.schedules.scheduleDetailClose = .with {
                $0.machineID = machineID
                $0.taskID = taskID
            }
        }
    }

    func openScheduleForm(
        mode: PBScheduleFormMode,
        machineID: String = "",
        taskID: String = "",
        sessionID: String = "",
        projectKey: String = ""
    ) async {
        guard !closed else { return }
        activeSubscreens.insert(.scheduleForm)
        let tz = TimeZone.current.identifier
        await dispatch {
            $0.schedules.scheduleFormOpen = .with {
                $0.mode = mode
                $0.machineID = machineID
                $0.taskID = taskID
                $0.sessionID = sessionID
                $0.projectKey = projectKey
                $0.localTimezone = tz
            }
        }
        await renderTargets([.scheduleForm])
    }

    func acquireScheduleStripWatch(_ sid: String) async -> UUID? {
        guard !closed, !sid.isEmpty else { return nil }
        let token = UUID()
        let wasWatched = scheduleStripWatches.values.contains(sid)
        scheduleStripWatches[token] = sid
        if !wasWatched {
            await renderTargets([.scheduleSessionStrip])
        }
        return token
    }

    func releaseScheduleStripWatch(_ token: UUID?) async {
        guard let token, let sid = scheduleStripWatches.removeValue(forKey: token) else { return }
        guard !closed else { return }
        if !scheduleStripWatches.values.contains(sid) {
            let seq = nextRenderSeq()
            await MainActor.run { [screens, seq] in
                if screens.acceptRender(.scheduleStrip(sid), seq: seq) {
                    _ = screens.scheduleStrips.removeValue(forKey: sid)
                }
            }
        }
    }

    // MARK: - Storage, Cache, Schedule & Preferences Effect Handler

    func enqueueCacheOp(
        _ work: @escaping @Sendable (any CoreHostExecutor) async -> Void,
        onSkip: (@Sendable () -> Void)? = nil
    ) {
        guard let executor = self.executor else {
            onSkip?()
            return
        }
        cacheChain.run({
            await work(executor)
        }, onCancel: onSkip)
    }

    private func dispatchIfOpen(_ event: PBCoreEvent) async {
        guard !closed else { return }
        await dispatch(event)
    }

    private func dispatchIfAccountCurrent(_ gen: UInt64, _ event: PBCoreEvent) async {
        guard !closed, accountGeneration == gen else { return }
        await dispatch(event)
    }

    private func makeSkippedCacheReadReply(_ effect: PBCoreCacheReadEffect) -> PBCoreEvent? {
        var event = PBCoreEvent()
        switch effect.kind {
        case .bootstrap(let req):
            event.lifecycle.cacheBootstrapLoaded = .with {
                $0.opID = req.opID
                $0.error = "cache_cleared"
            }
            return event
        case .events(let req):
            event.lifecycle.cacheEventsLoaded = .with {
                $0.opID = req.opID
                $0.sessionID = req.sessionID
            }
            return event
        case nil:
            return nil
        }
    }

    func handleStorageEffect(_ eff: PBCoreStorageEffect, demoReplies: inout [PBCoreEvent]) async -> Bool {
        switch eff.effect {
        case .cacheRead(let r):
            guard !demoMode else { return true }
            let gen = accountGeneration
            let fallback = makeSkippedCacheReadReply(r)
            let onSkip: (@Sendable () -> Void)?
            if let fallback {
                onSkip = { [weak self] in
                    guard let self else { return }
                    Task {
                        await self.dispatchIfOpen(fallback)
                    }
                }
            } else {
                onSkip = nil
            }
            enqueueCacheOp({ [weak self] executor in
                let event = await executor.executeCacheRead(r)
                guard let self else { return }
                if await self.accountGeneration == gen {
                    await self.dispatchIfAccountCurrent(gen, event)
                } else if let fallback {
                    await self.dispatchIfOpen(fallback)
                }
            }, onSkip: onSkip)
            return true

        case .cacheWrite(let w):
            guard !demoMode else { return true }
            if case .setSessionOpen(let s)? = w.kind, s.open, !s.sessionID.isEmpty {
                executor?.pinSessionOpen(s.sessionID)
            }
            enqueueCacheOp { executor in
                await executor.executeCacheWrite(w)
            }
            return true

        case .cacheDelete(let d):
            guard !demoMode else { return true }
            let callback = self.onSessionRemoved
            enqueueCacheOp { executor in
                await executor.executeCacheDelete(d, onSessionRemoved: callback)
            }
            return true

        case .saveHomeScope(let s):
            defaults.setHomeScopeToken(s.scopeToken)
            return true

        case .scheduleReadCache(let r):
            #if DEBUG
            if demoMode {
                demoReplies.append(.with {
                    $0.schedules.scheduleCacheLoaded = .with {
                        $0.opID = r.opID
                        $0.machineID = r.machineID
                        if let data = demoSchedules[r.machineID] { $0.resultJson = data }
                    }
                })
                return true
            }
            #endif
            let gen = accountGeneration
            let fallback = PBCoreEvent.with {
                $0.schedules.scheduleCacheLoaded = .with {
                    $0.opID = r.opID
                    $0.machineID = r.machineID
                }
            }
            enqueueCacheOp({ [weak self] executor in
                var loaded = PBScheduleCacheLoadedEvent()
                loaded.opID = r.opID
                loaded.machineID = r.machineID
                do {
                    if let blob = try await executor.readScheduleCacheBlob(r.machineID), !blob.isEmpty {
                        loaded.rawBlob = blob
                    }
                } catch {
                    loaded.error = coreErrorDetail(error)
                }
                guard let self else { return }
                if await self.accountGeneration == gen {
                    await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                        $0.schedules.scheduleCacheLoaded = loaded
                    })
                } else {
                    await self.dispatchIfOpen(fallback)
                }
            }, onSkip: { [weak self] in
                guard let self else { return }
                Task {
                    await self.dispatchIfOpen(fallback)
                }
            })
            return true

        case .scheduleWriteCache(let w):
            guard !demoMode, !w.machineID.isEmpty, !w.blob.isEmpty else { return true }
            let mid = w.machineID
            let blob = w.blob
            let gen = accountGeneration
            enqueueCacheOp { [weak self] executor in
                await executor.writeScheduleCacheBlob(mid, blob: blob)
                guard let self else { return }
                await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                    $0.schedules.scheduleCacheWritten.machineID = mid
                })
            }
            return true

        case .scheduleDeleteCache(let d):
            guard !demoMode else { return true }
            let mid = d.machineID
            defaults.deleteScheduleSeen(machineID: mid)
            enqueueCacheOp { executor in
                await executor.deleteScheduleCache(mid)
            }
            return true

        case .scheduleLoadSeen(let l):
            #if DEBUG
            if demoMode {
                let toks = demoScheduleSeen[l.machineID]
                demoReplies.append(.with {
                    $0.schedules.scheduleSeenLoaded = .with {
                        $0.opID = l.opID
                        $0.machineID = l.machineID
                        $0.tokens = toks ?? []
                        $0.found = toks != nil
                    }
                })
                return true
            }
            #endif
            let loaded = defaults.loadScheduleSeen(machineID: l.machineID)
            await dispatch {
                $0.schedules.scheduleSeenLoaded = .with {
                    $0.opID = l.opID
                    $0.machineID = l.machineID
                    $0.tokens = loaded ?? []
                    $0.found = loaded != nil
                }
            }
            return true

        case .scheduleSaveSeen(let s):
            guard !demoMode else { return true }
            defaults.saveScheduleSeen(machineID: s.machineID, tokens: s.tokens)
            return true

        case .scheduleNavigate(let n):
            if n.route == .detail, !n.machineID.isEmpty, !n.taskID.isEmpty {
                activeScheduleDetail = (n.machineID, n.taskID)
            } else if n.route == .formTiming {
                activeSubscreens.insert(.scheduleForm)
                pendingRenderTargets.insert(.scheduleForm)
            }
            let handler = onScheduleNavigate
            await MainActor.run { handler(n) }
            return true

        case .scheduleDismissNotifications:
            return true

        case .checkUpdates:
            return true

        case .persistClientPrefs(let p):
            if let handler = onPersistClientPrefs {
                await MainActor.run { handler(p) }
            }
            return true

        case .usageCacheWrite(let u):
            guard !demoMode else { return true }
            if !u.rawSnapshot.isEmpty {
                defaults.saveUsageCache(machineID: u.machineID, preset: u.preset, raw: u.rawSnapshot)
            }
            if !closed {
                await dispatch { $0.settings.usageCacheWritten.machineID = u.machineID }
            }
            return true

        case .usageCacheRequest(let u):
            guard !u.machineID.isEmpty else { return true }
            if u.deleteCache {
                usageHydratedMachines.remove(u.machineID)
                defaults.deleteUsageCache(machineID: u.machineID)
            } else {
                await hydrateUsageCache(machineID: u.machineID)
            }
            return true

        case .syncPushSubscription:
            return true

        case .connectionQualityStore(let req):
            switch req.op {
            case 1:
                let payload = demoMode ? Data() : connQualityFiles.load()
                if !closed {
                    await dispatch {
                        $0.settings.connectionQualityLoaded = .with { $0.payload = payload }
                    }
                }
            case 2:
                if !demoMode {
                    try? connQualityFiles.save(req.payload)
                }
            case 3:
                if !demoMode {
                    try? connQualityFiles.delete()
                }
            default:
                break
            }
            return true

        default:
            return false
        }
    }
}
