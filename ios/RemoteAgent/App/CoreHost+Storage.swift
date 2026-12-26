import Foundation
import RACore
import RAProto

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

    func showNewSession(projectKey: String) async {
        guard !closed else { return }
        screenRegistry.openNewSession(projectKey: projectKey)
        await dispatch { $0.navigation.newSessionOpen.projectKey = projectKey }
        await renderTargets([.newSession])
    }

    func hideNewSession(projectKey: String) async {
        guard !closed else { return }
        screenRegistry.closeNewSession(projectKey: projectKey)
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

    func reportRunningSendPref(_ mode: PBRunningSendPreference, hydrate: Bool = false) async {
        guard !closed else { return }
        await dispatch {
            $0.settings.setRunningSendPref = .with {
                $0.mode = mode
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
        screenRegistry.openDevices()
        await renderTargets([.devices])
    }

    func closeDevices() async {
        screenRegistry.closeDevices()
    }

    @discardableResult
    func openClientDetail(deviceID: String) async -> PBClientDetailViewModel? {
        guard !closed, !deviceID.isEmpty else { return nil }
        screenRegistry.openClientDetail(deviceID: deviceID)
        await renderTargets([.clientDetail])
        guard !closed, screenRegistry.activeClientDetailID == deviceID else { return nil }
        return try? client.view(PBCoreScreen.with {
            $0.clientDetail = .with { $0.deviceID = deviceID }
        }).clientDetail
    }

    func closeClientDetail(deviceID: String = "") async {
        screenRegistry.closeClientDetail(deviceID: deviceID)
    }

    func openQuota(machineID: String, filterAgent: PBAgent = .unspecified) async {
        guard !closed, !machineID.isEmpty else { return }
        screenRegistry.openQuota(machineID: machineID, filterAgent: filterAgent)
        await renderTargets([.quota])
    }

    func closeQuota(machineID: String = "") async {
        screenRegistry.closeQuota(machineID: machineID)
    }

    func openMachineSettings(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        screenRegistry.openMachineSettings(machineID: machineID)
        await dispatch { $0.settings.machineSettingsOpen.machineID = machineID }
        await renderTargets([.machineSettings])
    }

    func acquireMachineSettingsWatch(machineID: String) async -> UUID? {
        guard !closed, !machineID.isEmpty else { return nil }
        let token = screenRegistry.acquireMachineSettingsWatch(machineID: machineID)
        await dispatch { $0.settings.machineSettingsOpen.machineID = machineID }
        await renderTargets([.machineSettings])
        return token
    }

    func releaseMachineSettingsWatch(_ token: UUID?) async {
        guard let token else { return }
        screenRegistry.releaseMachineSettingsWatch(token)
    }

    func closeMachineSettings(machineID: String = "") async {
        screenRegistry.closeMachineSettings(machineID: machineID)
    }

    func hydrateUsageCache(machineID: String) async {
        guard !machineID.isEmpty, usageHydratedMachines.insert(machineID).inserted else { return }
        let legacyEntries = defaults.consumeLegacyUsageCache(machineID: machineID)
        if demoMode {
            for item in legacyEntries {
                await dispatch {
                    $0.settings.usageCacheLoaded = .with {
                        $0.machineID = machineID
                        $0.preset = item.preset
                        $0.rawSnapshot = item.raw
                    }
                }
            }
            return
        }
        let gen = accountGeneration
        enqueueCacheOp({ [weak self] executor in
            let stored = (try? await executor.readUsageCacheBlobs(machineID)) ?? []
            var merged = stored
            let storedPresets = Set(stored.map(\.preset))
            for legacy in legacyEntries where !storedPresets.contains(legacy.preset) {
                await executor.writeUsageCacheBlob(machineID, preset: legacy.preset, raw: legacy.raw)
                merged.append(legacy)
            }
            guard let self else { return }
            for item in merged {
                await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                    $0.settings.usageCacheLoaded = .with {
                        $0.machineID = machineID
                        $0.preset = item.preset
                        $0.rawSnapshot = item.raw
                    }
                })
            }
        }, onSkip: { [weak self] in
            guard let self, !legacyEntries.isEmpty else { return }
            Task {
                for item in legacyEntries {
                    await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                        $0.settings.usageCacheLoaded = .with {
                            $0.machineID = machineID
                            $0.preset = item.preset
                            $0.rawSnapshot = item.raw
                        }
                    })
                }
            }
        })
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
        screenRegistry.openUsage(machineID: machineID, focusAgent: focusAgent, focusModel: focusModel)
        await dispatchUsageScreenOpen(
            preset: preset,
            customStartMs: customStartMs,
            customEndMs: customEndMs,
            applyFocus: true
        )
    }

    func closeUsageScreen(machineID: String = "") async {
        screenRegistry.closeUsage(machineID: machineID)
        guard !closed else { return }
        await dispatch {
            $0.settings.usageScreenClose = .with {
                $0.machineID = machineID
            }
        }
    }

    func usageSelectRange(_ preset: PBUsageRangePreset) async {
        guard !closed, !screenRegistry.usageMachineID.isEmpty else { return }
        await dispatchUsageScreenOpen(
            preset: preset,
            customStartMs: 0,
            customEndMs: 0,
            applyFocus: false
        )
    }

    func usageSelectCustomDates(startMs: Int64, endMs: Int64) async {
        guard !closed, !screenRegistry.usageMachineID.isEmpty else { return }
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
        guard !screenRegistry.usageMachineID.isEmpty else { return }
        let machineID = screenRegistry.usageMachineID
        let fAgent = screenRegistry.usageFocusAgent
        let fModel = screenRegistry.usageFocusModel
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
        screenRegistry.openClientDetail(deviceID: deviceID)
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
        screenRegistry.manageSubscribers = max(0, screenRegistry.manageSubscribers + (active ? 1 : -1))
        if active {
            if let machineID {
                screenRegistry.activeManageMachineID = machineID
            }
            await renderTargets([.project])
        } else if screenRegistry.manageSubscribers == 0 {
            screenRegistry.activeManageMachineID = ""
        }
    }

    func selectProjectsMachine(_ machineID: String) async {
        guard !closed else { return }
        screenRegistry.activeManageMachineID = machineID
        await renderTargets([.project])
    }

    func acquireDirPicker(key: String) async -> UUID? {
        guard !closed, !key.isEmpty else { return nil }
        let token = UUID()
        screenRegistry.activeDirPickers[token] = key
        await renderTargets([.project])
        return token
    }

    func releaseDirPicker(_ token: UUID?) async {
        guard let token, let key = screenRegistry.activeDirPickers.removeValue(forKey: token) else { return }
        guard !closed else { return }
        if !screenRegistry.activeDirPickers.values.contains(key) {
            publishedViewBytes.removeValue(forKey: .dirPicker(key))
            let screens = self.screens
            let seq = nextRenderSeq()
            await MainActor.run {
                if screens.acceptRender(.dirPicker(key), seq: seq) {
                    _ = screens.dirPickers.removeValue(forKey: key)
                }
            }
        }
    }

    func openScheduleList(_ open: Bool = true) async {
        guard !closed else { return }
        screenRegistry.scheduleListOpen = open
        await dispatch { $0.schedules.scheduleListOpen = .with { $0.value = open } }
        if open {
            await renderTargets([.schedules])
        }
    }

    func openScheduleDetail(machineID: String, taskID: String) async {
        guard !closed, !machineID.isEmpty, !taskID.isEmpty else { return }
        screenRegistry.activeScheduleDetail = (machineID, taskID)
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
        if screenRegistry.activeScheduleDetail?.machineID == machineID && screenRegistry.activeScheduleDetail?.taskID == taskID {
            screenRegistry.activeScheduleDetail = nil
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
        screenRegistry.activeSubscreens.insert(.scheduleForm)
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
        let wasWatched = screenRegistry.scheduleStripWatches.values.contains(sid)
        screenRegistry.scheduleStripWatches[token] = sid
        if !wasWatched {
            await renderTargets([.scheduleSessionStrip])
        }
        return token
    }

    func releaseScheduleStripWatch(_ token: UUID?) async {
        guard let token, let sid = screenRegistry.scheduleStripWatches.removeValue(forKey: token) else { return }
        guard !closed else { return }
        if !screenRegistry.scheduleStripWatches.values.contains(sid) {
            publishedViewBytes.removeValue(forKey: .scheduleStrip(sid))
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
                screenRegistry.activeScheduleDetail = (n.machineID, n.taskID)
            } else if n.route == .formTiming {
                screenRegistry.activeSubscreens.insert(.scheduleForm)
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
            let mid = u.machineID
            let preset = u.preset
            let raw = u.rawSnapshot
            let gen = accountGeneration
            if !raw.isEmpty {
                enqueueCacheOp({ [weak self] executor in
                    await executor.writeUsageCacheBlob(mid, preset: preset, raw: raw)
                    guard let self else { return }
                    await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                        $0.settings.usageCacheWritten.machineID = mid
                    })
                }, onSkip: { [weak self] in
                    guard let self else { return }
                    Task {
                        await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                            $0.settings.usageCacheWritten.machineID = mid
                        })
                    }
                })
            } else if !closed {
                await dispatch { $0.settings.usageCacheWritten.machineID = mid }
            }
            return true

        case .usageCacheRequest(let u):
            guard !u.machineID.isEmpty else { return true }
            if u.deleteCache {
                usageHydratedMachines.remove(u.machineID)
                defaults.deleteUsageCache(machineID: u.machineID)
                if !demoMode {
                    let mid = u.machineID
                    enqueueCacheOp { executor in
                        await executor.deleteUsageCache(mid)
                    }
                }
            } else {
                await hydrateUsageCache(machineID: u.machineID)
            }
            return true

        case .syncPushSubscription:
            return true

        case .connectionQualityStore(let req):
            switch req.op {
            case 1:
                if demoMode {
                    if !closed {
                        await dispatch {
                            $0.settings.connectionQualityLoaded = .with { $0.payload = Data() }
                        }
                    }
                } else {
                    let gen = accountGeneration
                    cacheBridge.loadConnectionQualityOffActor { [weak self] payload in
                        guard let self else { return }
                        await self.dispatchIfAccountCurrent(gen, PBCoreEvent.with {
                            $0.settings.connectionQualityLoaded = .with { $0.payload = payload }
                        })
                    }
                }
            case 2:
                if !demoMode {
                    cacheBridge.saveConnectionQualityOffActor(req.payload)
                }
            case 3:
                if !demoMode {
                    cacheBridge.deleteConnectionQualityOffActor()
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
