import Foundation
import RACore
import RAProto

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
        return "ra-schedule-seen:" + encoded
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
        #if DEBUG
        let (initialTask, hook): (Task<Void, Never>?, (@Sendable () -> Void)?) = lock.withLock {
            waiters[waiterID] = callerPriority
            return (runningTask, onDrainWaitForTesting)
        }
        #else
        let initialTask: Task<Void, Never>? = lock.withLock {
            waiters[waiterID] = callerPriority
            return runningTask
        }
        #endif
        defer {
            lock.withLock { _ = waiters.removeValue(forKey: waiterID) }
        }
        #if DEBUG
        hook?()
        #endif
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
    static let usageRetentionDays = 90

    struct UsageOpenParams: Equatable, Sendable {
        let preset: PBUsageRangePreset
        let customStartMs: Int64
        let customEndMs: Int64
        let timezone: String
        let tzOffsetMinutes: Int32
        let bucketBoundsMs: [Int64]
        let prevStartMs: Int64
    }

    nonisolated static func clampUsageCustomRange(
        startMs: Int64,
        endMs: Int64,
        nowMs: Int64 = Int64(Date().timeIntervalSince1970 * 1000)
    ) -> (startMs: Int64, endMs: Int64) {
        let cal = Calendar.current
        let nowDate = Date(timeIntervalSince1970: Double(nowMs) / 1000.0)
        let todayStartDate = cal.startOfDay(for: nowDate)
        let minDayDate = cal.date(byAdding: .day, value: -(usageRetentionDays - 1), to: todayStartDate) ?? todayStartDate
        let defaultStartDate = cal.date(byAdding: .day, value: -6, to: todayStartDate) ?? todayStartDate
        let rawStartDate = startMs > 0 ? cal.startOfDay(for: Date(timeIntervalSince1970: Double(startMs) / 1000.0)) : defaultStartDate
        let rawEndDate = endMs > 0 ? cal.startOfDay(for: Date(timeIntervalSince1970: Double(endMs) / 1000.0)) : todayStartDate
        var sDay = rawStartDate
        var eDay = rawEndDate < sDay ? sDay : rawEndDate
        if sDay < minDayDate { sDay = minDayDate }
        if eDay > todayStartDate { eDay = todayStartDate }
        if eDay < sDay { sDay = eDay }
        return (
            Int64(sDay.timeIntervalSince1970 * 1000),
            Int64(eDay.timeIntervalSince1970 * 1000)
        )
    }

    nonisolated static func buildUsageOpenParams(
        preset: PBUsageRangePreset,
        customStartMs: Int64 = 0,
        customEndMs: Int64 = 0,
        nowMs: Int64 = Int64(Date().timeIntervalSince1970 * 1000)
    ) -> UsageOpenParams {
        let cal = Calendar.current
        let tz = TimeZone.current
        let effectivePreset = preset == .unspecified ? .sevenDays : preset
        let nowDate = Date(timeIntervalSince1970: Double(nowMs) / 1000.0)
        let todayStartDate = cal.startOfDay(for: nowDate)
        let tomorrowStartDate = cal.date(byAdding: .day, value: 1, to: todayStartDate) ?? todayStartDate.addingTimeInterval(86_400)

        let startDayDate: Date
        let endExclDate: Date
        var normCustomStart: Int64 = 0
        var normCustomEnd: Int64 = 0

        switch effectivePreset {
        case .today:
            startDayDate = todayStartDate
            endExclDate = tomorrowStartDate
        case .thirtyDays:
            startDayDate = cal.date(byAdding: .day, value: -29, to: todayStartDate) ?? todayStartDate
            endExclDate = tomorrowStartDate
        case .custom:
            let clamped = clampUsageCustomRange(startMs: customStartMs, endMs: customEndMs, nowMs: nowMs)
            normCustomStart = clamped.startMs
            normCustomEnd = clamped.endMs
            startDayDate = cal.startOfDay(for: Date(timeIntervalSince1970: Double(clamped.startMs) / 1000.0))
            let endIncDate = cal.startOfDay(for: Date(timeIntervalSince1970: Double(clamped.endMs) / 1000.0))
            endExclDate = cal.date(byAdding: .day, value: 1, to: endIncDate) ?? endIncDate.addingTimeInterval(86_400)
        default:
            startDayDate = cal.date(byAdding: .day, value: -6, to: todayStartDate) ?? todayStartDate
            endExclDate = tomorrowStartDate
        }

        var numDays = 0
        var cursor = startDayDate
        while cursor < endExclDate && numDays <= usageRetentionDays + 2 {
            numDays += 1
            guard let next = cal.date(byAdding: .day, value: 1, to: cursor), next > cursor else { break }
            cursor = next
        }

        var bounds: [Int64] = []
        if numDays <= 1 {
            let startMs = Int64(startDayDate.timeIntervalSince1970 * 1000)
            let endMs = Int64(endExclDate.timeIntervalSince1970 * 1000)
            var cur = startMs
            while cur < endMs {
                bounds.append(cur)
                cur += 3_600_000
            }
            bounds.append(endMs)
        } else if numDays <= 7 {
            var day = startDayDate
            while day < endExclDate {
                guard let nextDay = cal.date(byAdding: .day, value: 1, to: day), nextDay > day else { break }
                let dayMs = day.timeIntervalSince1970 * 1000.0
                let spanMs = nextDay.timeIntervalSince1970 * 1000.0 - dayMs
                for q in 0..<4 {
                    bounds.append(Int64((dayMs + (spanMs * Double(q)) / 4.0).rounded()))
                }
                day = nextDay
            }
            bounds.append(Int64(endExclDate.timeIntervalSince1970 * 1000))
        } else {
            var day = startDayDate
            while day < endExclDate {
                bounds.append(Int64(day.timeIntervalSince1970 * 1000))
                guard let nextDay = cal.date(byAdding: .day, value: 1, to: day), nextDay > day else { break }
                day = nextDay
            }
            bounds.append(Int64(endExclDate.timeIntervalSince1970 * 1000))
        }

        let prevStartDate = cal.date(byAdding: .day, value: -max(1, numDays), to: startDayDate) ?? startDayDate
        return UsageOpenParams(
            preset: effectivePreset,
            customStartMs: normCustomStart,
            customEndMs: normCustomEnd,
            timezone: tz.identifier,
            tzOffsetMinutes: Int32(tz.secondsFromGMT(for: nowDate) / 60),
            bucketBoundsMs: bounds,
            prevStartMs: Int64(prevStartDate.timeIntervalSince1970 * 1000)
        )
    }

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

    static func makeLocalCalendar(nowMs: Int64) -> PBCoreLocalCalendar {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = .current
        cal.firstWeekday = 2 // Monday-start week matching clientcore
        let now = Date(timeIntervalSince1970: Double(nowMs) / 1000)
        let today = cal.startOfDay(for: now)
        let yesterday = cal.date(byAdding: .day, value: -1, to: today) ?? today
        let weekComponents = cal.dateComponents([.yearForWeekOfYear, .weekOfYear], from: today)
        let weekStart = cal.date(from: weekComponents) ?? today
        let nowYear = Int32(cal.component(.year, from: now))

        var months: [PBCoreMonthStart] = []
        months.reserveCapacity(50)
        if let thisMonthStart = cal.date(from: cal.dateComponents([.year, .month], from: today)) {
            for offset in -48...1 {
                if let monthDate = cal.date(byAdding: .month, value: offset, to: thisMonthStart) {
                    let comps = cal.dateComponents([.year, .month], from: monthDate)
                    months.append(PBCoreMonthStart.with {
                        $0.year = Int32(comps.year ?? Int(nowYear))
                        $0.month = Int32(comps.month ?? 1)
                        $0.startMs = Int64(monthDate.timeIntervalSince1970 * 1000)
                    })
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

    func setPersistClientPrefsHandler(_ handler: @escaping @MainActor @Sendable (PBPersistClientPrefsEffect) -> Void) {
        onPersistClientPrefs = handler
    }

    func reportAppearancePref(_ theme: PBThemePreference) async {
        guard !closed else { return }
        await dispatch { $0.settings.setAppearancePref.theme = theme }
    }

    func reportNotificationPref(supported: Bool) async {
        guard !closed else { return }
        await dispatch { $0.settings.setNotificationPref.supported = supported }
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

    func openClientDetail(deviceID: String) async {
        guard !closed, !deviceID.isEmpty else { return }
        activeClientDetailID = deviceID
        await renderTargets([.clientDetail])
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
        preset: PBUsageRangePreset? = nil,
        customStartMs: Int64? = nil,
        customEndMs: Int64? = nil
    ) async {
        guard !closed, !machineID.isEmpty else { return }
        let switchingMachine = usageMachineID != machineID
        usageMachineID = machineID
        usageFocusAgent = focusAgent
        usageFocusModel = focusModel
        if let preset {
            usagePreset = preset == .unspecified ? .sevenDays : preset
        } else if switchingMachine {
            usagePreset = .sevenDays
        }
        if let customStartMs { usageCustomStartMs = customStartMs }
        if let customEndMs { usageCustomEndMs = customEndMs }
        await dispatchUsageScreenOpen(applyFocus: true)
    }

    func usageSelectRange(_ preset: PBUsageRangePreset) async {
        guard !closed, !usageMachineID.isEmpty else { return }
        let next = preset == .unspecified ? .sevenDays : preset
        usagePreset = next
        if next == .custom {
            let clamped = Self.clampUsageCustomRange(startMs: usageCustomStartMs, endMs: usageCustomEndMs, nowMs: clock())
            usageCustomStartMs = clamped.startMs
            usageCustomEndMs = clamped.endMs
        }
        await dispatchUsageScreenOpen(applyFocus: false)
    }

    func usageSelectCustomDates(startMs: Int64, endMs: Int64) async {
        guard !closed, !usageMachineID.isEmpty else { return }
        let clamped = Self.clampUsageCustomRange(startMs: startMs, endMs: endMs, nowMs: clock())
        usagePreset = .custom
        usageCustomStartMs = clamped.startMs
        usageCustomEndMs = clamped.endMs
        await dispatchUsageScreenOpen(applyFocus: false)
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

    func dispatchUsageScreenOpen(applyFocus: Bool) async {
        guard !usageMachineID.isEmpty else { return }
        let params = Self.buildUsageOpenParams(
            preset: usagePreset,
            customStartMs: usageCustomStartMs,
            customEndMs: usageCustomEndMs,
            nowMs: clock()
        )
        let machineID = usageMachineID
        let fAgent = usageFocusAgent
        let fModel = usageFocusModel
        await dispatch {
            $0.settings.usageScreenOpen = .with {
                $0.machineID = machineID
                $0.preset = params.preset
                $0.customStartMs = params.customStartMs
                $0.customEndMs = params.customEndMs
                $0.timezone = params.timezone
                $0.tzOffsetMinutes = params.tzOffsetMinutes
                $0.bucketBoundsMs = params.bucketBoundsMs
                $0.prevStartMs = params.prevStartMs
                $0.applyFocus = applyFocus
                $0.focusAgent = fAgent
                $0.focusModel = fModel
            }
        }
        await renderTargets([.usage])
    }

    func renameClient(deviceID: String, name: String, restoreDefault: Bool = false) async throws {
        guard !closed else { throw CoreClientError.unavailable }
        var envelope = PBCoreEvent()
        envelope.settings.updateClientName = .with {
            $0.deviceID = deviceID
            $0.name = name
            $0.restoreDefault = restoreDefault
        }
        envelope.nowMs = clock()
        envelope.monoMs = monoClock()
        if envelope.randomIds.isEmpty && !randomIdPool.isEmpty {
            envelope.randomIds = randomIdPool
            randomIdPool.removeAll(keepingCapacity: true)
        }
        if envelope.unitFloats.isEmpty && !unitFloatPool.isEmpty {
            envelope.unitFloats = unitFloatPool
            unitFloatPool.removeAll(keepingCapacity: true)
        }
        replenishEntropy(minIds: 8, minFloats: 8)
        let batch = try client.dispatch(envelope)
        var renameEffect: PBRenameClientEffect?
        var remaining: [PBCoreEffect] = []
        for eff in batch.effects {
            if case .storage(let s)? = eff.domain, case .renameClient(let r)? = s.effect {
                renameEffect = r
            } else {
                remaining.append(eff)
            }
        }
        enqueueSharedFileStorageEffects(remaining)
        enqueueDraftStorageEffects(remaining)
        await handleEffects(remaining)
        if let r = renameEffect {
            try await executor?.renameDevice(r.deviceID, name: r.name)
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
        await dispatch {
            $0.navigation.homeEditApprovalDeny = .with {
                $0.sessionID = sessionID
                $0.approvalID = approvalID
                $0.denyingOpen = denyingOpen
            }
        }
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
        activeScheduleFormKey = ""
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

    func enqueueCacheOp(_ work: @escaping @Sendable (any CoreHostExecutor) async -> Void) {
        guard let executor = self.executor else { return }
        let previous = cacheChain
        cacheChain = Task {
            await previous?.value
            guard !Task.isCancelled else { return }
            await work(executor)
        }
    }

    func handleStorageEffect(_ eff: PBCoreStorageEffect, demoReplies: inout [PBCoreEvent]) async -> Bool {
        switch eff.effect {
        case .cacheRead(let r):
            guard !demoMode, let exec = executor else { return true }
            spawnIO { host in
                let event = await exec.executeCacheRead(r)
                await host.dispatch(event)
            }
            return true

        case .cacheWrite(let w):
            guard !demoMode else { return true }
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
            let token = encodeScopeToken(scopeKey: s.scopeKey, hmacKey: scopeHmacKey)
            defaults.setHomeScopeToken(token)
            return true

        case .scheduleReadCache(let r):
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
            guard let exec = executor else { return true }
            spawnIO { host in
                let blob = await exec.readScheduleCacheBlob(r.machineID)
                await host.dispatch {
                    $0.schedules.scheduleCacheLoaded = .with {
                        $0.opID = r.opID
                        $0.machineID = r.machineID
                        if let blob, !blob.isEmpty { $0.rawBlob = blob }
                    }
                }
            }
            return true

        case .scheduleWriteCache(let w):
            guard !demoMode, !w.machineID.isEmpty, !w.blob.isEmpty else { return true }
            let mid = w.machineID
            let blob = w.blob
            enqueueCacheOp { [weak self] executor in
                await executor.writeScheduleCacheBlob(mid, blob: blob)
                guard let self else { return }
                await self.dispatch { $0.schedules.scheduleCacheWritten.machineID = mid }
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
            if demoMode {
                let toks = demoScheduleSeen[l.machineID]
                demoReplies.append(.with {
                    $0.schedules.scheduleSeenLoaded = .with {
                        $0.machineID = l.machineID
                        $0.tokens = toks ?? []
                        $0.found = toks != nil
                    }
                })
                return true
            }
            let loaded = defaults.loadScheduleSeen(machineID: l.machineID)
            await dispatch {
                $0.schedules.scheduleSeenLoaded = .with {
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
            }
            let handler = onScheduleNavigate
            await MainActor.run { handler(n) }
            return true

        case .scheduleDismissNotifications:
            return true

        case .renameClient(let r):
            guard let exec = executor else { return true }
            spawnIO { _ in
                try? await exec.renameDevice(r.deviceID, name: r.name)
            }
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

        default:
            return false
        }
    }
}
