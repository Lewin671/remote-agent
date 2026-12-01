package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import io.github.lewin671.remoteagent.proto.UsageRangePreset
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import kotlin.math.round

internal const val CALENDAR_MONTH_HISTORY = 35
const val USAGE_RETENTION_DAYS = 90

internal val USAGE_CACHE_PRESETS = listOf(
    UsageRangePreset.USAGE_RANGE_PRESET_TODAY,
    UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS,
    UsageRangePreset.USAGE_RANGE_PRESET_THIRTY_DAYS,
)

interface HomeScopeStore {
    fun readToken(): String?
    fun writeToken(token: String)
    fun clear()
}

interface ScheduleSeenStore {
    fun load(machineId: String): List<ScheduleSeenToken>?
    fun save(machineId: String, tokens: List<ScheduleSeenToken>)
    fun delete(machineId: String)
}

data class UsageOpenParams(
    val preset: UsageRangePreset,
    val customStartMs: Long,
    val customEndMs: Long,
    val timezone: String,
    val tzOffsetMinutes: Int,
    val bucketBoundsMs: List<Long>,
    val prevStartMs: Long,
)

fun buildScheduleLocalContext(nowMs: Long, zone: ZoneId = ZoneId.systemDefault()): ScheduleLocalContextEvent {
    val today = Instant.ofEpochMilli(nowMs).atZone(zone).toLocalDate()
    val tomorrowStartMs = today.plusDays(1).atStartOfDay(zone).toInstant().toEpochMilli()
    val dayAfterTomorrowStartMs = today.plusDays(2).atStartOfDay(zone).toInstant().toEpochMilli()
    return ScheduleLocalContextEvent.newBuilder()
        .setLocalTimezone(zone.id)
        .setTomorrowStartMs(tomorrowStartMs)
        .setDayAfterTomorrowStartMs(dayAfterTomorrowStartMs)
        .build()
}

fun encodeHomeScopeToken(root: ByteArray, scopeKey: String): String =
    if (scopeKey.isEmpty()) "all"
    else "project:" + hmacSha256(deriveScopeKey(root, "home-scope"), scopeKey.toByteArray()).hex()

fun buildLocalCalendar(nowMs: Long, zone: ZoneId = ZoneId.systemDefault()): LocalCalendar {
    val today = Instant.ofEpochMilli(nowMs).atZone(zone).toLocalDate()
    val todayStartMs = today.atStartOfDay(zone).toInstant().toEpochMilli()
    val yesterdayStartMs = today.minusDays(1).atStartOfDay(zone).toInstant().toEpochMilli()
    val weekStartMs = today.minusDays(6).atStartOfDay(zone).toInstant().toEpochMilli()
    val firstOfMonth = today.withDayOfMonth(1)
    val b = LocalCalendar.newBuilder()
        .setNowMs(nowMs)
        .setTodayStartMs(todayStartMs)
        .setYesterdayStartMs(yesterdayStartMs)
        .setWeekStartMs(weekStartMs)
        .setNowYear(today.year)
    for (i in CALENDAR_MONTH_HISTORY downTo 0) {
        val m = firstOfMonth.minusMonths(i.toLong())
        val startMs = m.atStartOfDay(zone).toInstant().toEpochMilli()
        b.addMonths(
            MonthStart.newBuilder()
                .setYear(m.year)
                .setMonth(m.monthValue)
                .setStartMs(startMs),
        )
    }
    return b.build()
}

fun localTzOffsetMinutes(
    nowMs: Long = System.currentTimeMillis(),
    zoneId: ZoneId = ZoneId.systemDefault(),
): Int = zoneId.rules.getOffset(Instant.ofEpochMilli(nowMs)).totalSeconds / 60

fun clampUsageCustomRange(
    customStartMs: Long,
    customEndMs: Long,
    nowMs: Long = System.currentTimeMillis(),
    zoneId: ZoneId = ZoneId.systemDefault(),
): Pair<Long, Long> {
    val today = Instant.ofEpochMilli(nowMs).atZone(zoneId).toLocalDate()
    val todayStartMs = today.atStartOfDay(zoneId).toInstant().toEpochMilli()
    val minDayMs = today.minusDays((USAGE_RETENTION_DAYS - 1).toLong()).atStartOfDay(zoneId).toInstant().toEpochMilli()
    val sDate = if (customStartMs > 0L) Instant.ofEpochMilli(customStartMs).atZone(zoneId).toLocalDate() else today.minusDays(6)
    val eDate = if (customEndMs > 0L) Instant.ofEpochMilli(customEndMs).atZone(zoneId).toLocalDate() else today
    var sDayMs = sDate.atStartOfDay(zoneId).toInstant().toEpochMilli()
    var eDayMs = eDate.atStartOfDay(zoneId).toInstant().toEpochMilli()
    if (eDayMs < sDayMs) eDayMs = sDayMs
    if (sDayMs < minDayMs) sDayMs = minDayMs
    if (eDayMs > todayStartMs) eDayMs = todayStartMs
    if (eDayMs < sDayMs) sDayMs = eDayMs
    return sDayMs to eDayMs
}

fun buildUsageOpenParams(
    preset: UsageRangePreset,
    customStartMs: Long = 0L,
    customEndMs: Long = 0L,
    nowMs: Long = System.currentTimeMillis(),
    zoneId: ZoneId = ZoneId.systemDefault(),
): UsageOpenParams {
    val effectivePreset =
        if (preset == UsageRangePreset.USAGE_RANGE_PRESET_UNSPECIFIED) UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS
        else preset
    val today = Instant.ofEpochMilli(nowMs).atZone(zoneId).toLocalDate()
    var normCustomStart = 0L
    var normCustomEnd = 0L
    val startDay: LocalDate
    val endExclDay: LocalDate
    when (effectivePreset) {
        UsageRangePreset.USAGE_RANGE_PRESET_TODAY -> {
            startDay = today
            endExclDay = today.plusDays(1)
        }
        UsageRangePreset.USAGE_RANGE_PRESET_THIRTY_DAYS -> {
            startDay = today.minusDays(29)
            endExclDay = today.plusDays(1)
        }
        UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM -> {
            val (clampedStart, clampedEnd) = clampUsageCustomRange(customStartMs, customEndMs, nowMs, zoneId)
            normCustomStart = clampedStart
            normCustomEnd = clampedEnd
            startDay = Instant.ofEpochMilli(clampedStart).atZone(zoneId).toLocalDate()
            val endIncDay = Instant.ofEpochMilli(clampedEnd).atZone(zoneId).toLocalDate()
            endExclDay = endIncDay.plusDays(1)
        }
        else -> {
            startDay = today.minusDays(6)
            endExclDay = today.plusDays(1)
        }
    }
    var numDays = 0L
    var probe = startDay
    while (probe.isBefore(endExclDay) && numDays <= USAGE_RETENTION_DAYS + 2L) {
        numDays++
        probe = probe.plusDays(1)
    }
    fun dayStartMs(d: LocalDate): Long = d.atStartOfDay(zoneId).toInstant().toEpochMilli()
    val endExclMs = dayStartMs(endExclDay)
    val bounds = ArrayList<Long>()
    if (numDays <= 1L) {
        var cur = dayStartMs(startDay)
        while (cur < endExclMs) {
            bounds.add(cur)
            cur += 3_600_000L
        }
        bounds.add(endExclMs)
    } else if (numDays <= 7L) {
        var day = startDay
        while (day.isBefore(endExclDay)) {
            val dayMs = dayStartMs(day)
            val nextDay = day.plusDays(1)
            val nextMs = dayStartMs(nextDay)
            val span = nextMs - dayMs
            for (q in 0 until 4) {
                bounds.add(dayMs + round(span * q / 4.0).toLong())
            }
            day = nextDay
        }
        bounds.add(endExclMs)
    } else {
        var cur = startDay
        while (cur.isBefore(endExclDay)) {
            bounds.add(dayStartMs(cur))
            cur = cur.plusDays(1)
        }
        bounds.add(endExclMs)
    }
    val prevStartMs = dayStartMs(startDay.minusDays(numDays))
    return UsageOpenParams(
        preset = effectivePreset,
        customStartMs = normCustomStart,
        customEndMs = normCustomEnd,
        timezone = zoneId.id,
        tzOffsetMinutes = localTzOffsetMinutes(nowMs, zoneId),
        bucketBoundsMs = bounds,
        prevStartMs = prevStartMs,
    )
}

private inline val CoreHostStorageOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostStorageOps {
    // --- Screen Snapshots ---

    fun snapshotNewSessionView(projectKey: String): NewSessionViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_NEW_SESSION,
        host.newSessionSlot,
        matches = { projectKey.isNotEmpty() && it.projectKey == projectKey },
        screen = { Screen.newBuilder().setNewSession(NewSessionScreenRequest.newBuilder().setProjectKey(projectKey)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.NEW_SESSION) it.newSession else null },
    )

    fun snapshotSettingsView(): SettingsViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_SETTINGS,
        host.settingsSlot,
        screen = { Screen.newBuilder().setSettings(SettingsScreenRequest.getDefaultInstance()).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.SETTINGS) it.settings else null },
    )

    fun snapshotQuotaView(machineId: String, filterAgent: Agent = Agent.AGENT_UNSPECIFIED): QuotaViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_QUOTA,
        host.quotaSlot,
        matches = { machineId.isNotEmpty() && it.machineId == machineId && host.quotaFilterAgent == filterAgent },
        screen = { Screen.newBuilder().setQuota(QuotaScreenRequest.newBuilder().setMachineId(machineId).setFilterAgent(filterAgent)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.QUOTA) it.quota else null },
    )

    fun snapshotDevicesView(): DevicesViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_DEVICES,
        host.devicesSlot,
        screen = { Screen.newBuilder().setDevices(DevicesScreenRequest.getDefaultInstance()).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.DEVICES) it.devices else null },
    )

    fun snapshotClientDetailView(deviceId: String): ClientDetailViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL,
        host.clientDetailSlot,
        matches = { deviceId.isNotEmpty() && it.deviceId == deviceId },
        screen = { Screen.newBuilder().setClientDetail(ClientDetailScreenRequest.newBuilder().setDeviceId(deviceId)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.CLIENT_DETAIL) it.clientDetail else null },
    )

    fun snapshotUsageView(
        machineId: String,
        focusAgent: Agent = Agent.AGENT_UNSPECIFIED,
        focusModel: String = "",
        preset: UsageRangePreset = UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS,
        customStartMs: Long = 0L,
        customEndMs: Long = 0L,
    ): UsageViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_USAGE,
        host.usageSlot,
        matches = {
            machineId.isNotEmpty() &&
                it.machineId == machineId &&
                host.usageFocusAgent == focusAgent &&
                host.usageFocusModel == focusModel &&
                host.usagePreset == preset &&
                host.usageCustomStartMs == customStartMs &&
                host.usageCustomEndMs == customEndMs
        },
        screen = {
            Screen.newBuilder().setUsage(
                UsageScreenRequest.newBuilder()
                    .setMachineId(machineId)
                    .setFocusAgent(focusAgent)
                    .setFocusModel(focusModel)
                    .setPreset(preset)
                    .setCustomStartMs(customStartMs)
                    .setCustomEndMs(customEndMs),
            ).build()
        },
        extract = { if (it.viewCase == ViewModel.ViewCase.USAGE) it.usage else null },
    )

    fun snapshotScheduleDetailView(machineId: String, taskId: String): ScheduleDetailViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL,
        host.scheduleDetailSlot,
        matches = { machineId.isNotEmpty() && taskId.isNotEmpty() && it.machineId == machineId && it.taskId == taskId },
        screen = {
            Screen.newBuilder().setScheduleDetail(
                ScheduleDetailScreenRequest.newBuilder().setMachineId(machineId).setTaskId(taskId),
            ).build()
        },
        extract = { if (it.viewCase == ViewModel.ViewCase.SCHEDULE_DETAIL) it.scheduleDetail else null },
    )

    fun snapshotProjectView(manage: Boolean = true, machineId: String = "", projectKey: String = ""): ProjectViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_PROJECT,
        host.projectSlot,
        matches = {
            if (!manage) it.hasDetail() && it.detail.key == projectKey
            else it.hasManage() && it.manage.filterMachineId == machineId
        },
        screen = {
            Screen.newBuilder().setProject(
                ProjectScreenRequest.newBuilder()
                    .setProjectKey(projectKey)
                    .setManage(manage)
                    .setEndedLimit(CORE_ENDED_PAGE)
                    .setMachineId(machineId),
            ).build()
        },
        extract = { if (it.viewCase == ViewModel.ViewCase.PROJECT) it.project else null },
    )

    // --- Home, Project & NewSession Actions ---

    fun setHomeScope(scopeKey: String) = host.dispatchAction {
        host.homeEndedLimit = CORE_ENDED_PAGE
        host.sendOnWorker { setNavigation(NavigationEvent.newBuilder().setHomeSetScope(HomeSetScopeAction.newBuilder().setScopeKey(scopeKey))) }
    }

    fun setHomeFilter(query: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setHomeSetFilter(HomeSetFilterAction.newBuilder().setQuery(query))) }

    fun loadMoreHomeEnded(step: Int = CORE_ENDED_PAGE) = host.dispatchAction {
        host.homeEndedLimit += step
        host.sendOnWorker { setNavigation(NavigationEvent.newBuilder().setHomeLoadMoreEnded(HomeLoadMoreEndedAction.newBuilder().setStep(step))) }
    }

    fun retryHomeLoad() = host.send { setNavigation(NavigationEvent.newBuilder().setHomeRetryLoad(HomeRetryLoadAction.getDefaultInstance())) }

    fun selectHomeSession(sessionId: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setHomeSelectSession(HomeSelectSessionAction.newBuilder().setSessionId(sessionId))) }

    fun homeResolveApproval(
        sessionId: String,
        approvalId: String,
        allow: Boolean,
        always: Boolean = false,
        denyReason: String = "",
    ) = host.send {
        setNavigation(NavigationEvent.newBuilder().setHomeResolveApproval(
            HomeResolveApprovalAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setAllow(allow)
                .setAlways(always)
                .setDenyReason(denyReason),
        ))
    }

    fun homeEditApprovalDeny(sessionId: String, approvalId: String, denyingOpen: Boolean) = host.send {
        setNavigation(NavigationEvent.newBuilder().setHomeEditApprovalDeny(
            HomeEditApprovalDenyAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setDenyingOpen(denyingOpen),
        ))
    }

    fun homeAnswerQuestion(sessionId: String, questionId: String, optionNum: Int) = host.send {
        setNavigation(NavigationEvent.newBuilder().setHomeAnswerQuestion(
            HomeAnswerQuestionAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setOptionNum(optionNum),
        ))
    }

    fun homeRetryAttention(sessionId: String, itemId: String) = host.send {
        setNavigation(NavigationEvent.newBuilder().setHomeRetryAttention(
            HomeRetryAttentionAction.newBuilder()
                .setSessionId(sessionId)
                .setItemId(itemId),
        ))
    }

    fun homeAbandonAttention(sessionId: String, itemId: String) = host.send {
        setNavigation(NavigationEvent.newBuilder().setHomeAbandonAttention(
            HomeAbandonAttentionAction.newBuilder()
                .setSessionId(sessionId)
                .setItemId(itemId),
        ))
    }

    fun openManageProjects(machineId: String = "") = host.dispatchAction {
        host.projectMachineId = machineId
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_PROJECT)
    }

    fun setProjectSearch(query: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setProjectSetSearch(ProjectSetSearchAction.newBuilder().setQuery(query))) }

    fun toggleProjectPin(key: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setProjectTogglePin(ProjectKeyAction.newBuilder().setProjectKey(key))) }

    fun toggleProjectHide(key: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setProjectToggleHide(ProjectKeyAction.newBuilder().setProjectKey(key))) }

    fun addProject(path: String, pickerKey: String = "") = host.dispatchAction {
        host.newSessionProjectKey = path
        host.sendOnWorker {
            val b = ProjectAddAction.newBuilder().setPath(path)
            if (pickerKey.isNotEmpty()) b.setPickerKey(pickerKey)
            setNavigation(NavigationEvent.newBuilder().setProjectAdd(b))
        }
    }

    fun openDirPicker(pickerKey: String, machineId: String = "", path: String = "", forNewTask: Boolean = false) {
        require(pickerKey.isNotEmpty()) { "pickerKey must not be empty" }
        host.send {
            setNavigation(NavigationEvent.newBuilder().setProjectOpenDirPicker(
                DirPickerOpenAction.newBuilder()
                    .setPickerKey(pickerKey)
                    .setMachineId(machineId)
                    .setPath(path)
                    .setForNewTask(forNewTask),
            ))
        }
    }

    fun navigateDirPicker(pickerKey: String, machineId: String = "", path: String = "") {
        require(pickerKey.isNotEmpty()) { "pickerKey must not be empty" }
        host.send {
            setNavigation(NavigationEvent.newBuilder().setProjectDirNavigate(
                DirNavigateAction.newBuilder()
                    .setPickerKey(pickerKey)
                    .setMachineId(machineId)
                    .setPath(path),
            ))
        }
    }

    fun closeDirPicker(pickerKey: String) {
        require(pickerKey.isNotEmpty()) { "pickerKey must not be empty" }
        host.send { setNavigation(NavigationEvent.newBuilder().setProjectCloseDirPicker(DirPickerCloseAction.newBuilder().setPickerKey(pickerKey))) }
    }

    fun openNewSession(projectKey: String) = host.dispatchAction {
        if (projectKey.isNotEmpty()) host.newSessionProjectKey = projectKey
        host.sendOnWorker { setNavigation(NavigationEvent.newBuilder().setNewSessionOpen(NewSessionOpenAction.newBuilder().setProjectKey(projectKey))) }
    }

    fun closeNewSession(projectKey: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionClose(NewSessionCloseAction.newBuilder().setProjectKey(projectKey))) }

    fun selectNewSessionProject(projectKey: String) = host.dispatchAction {
        if (projectKey.isNotEmpty()) host.newSessionProjectKey = projectKey
        host.sendOnWorker { setNavigation(NavigationEvent.newBuilder().setNewSessionSelectProject(NewSessionSelectProjectAction.newBuilder().setProjectKey(projectKey))) }
    }

    fun selectNewSessionMachine(machineId: String) =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionSelectMachine(NewSessionSelectMachineAction.newBuilder().setMachineId(machineId))) }

    fun selectNewSessionAgent(agent: Agent) =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionSelectAgent(NewSessionSelectAgentAction.newBuilder().setAgent(agent))) }

    fun selectNewSessionModel(model: String, effort: String, standardContext: Boolean? = null, mode: ApprovalMode? = null) = host.send {
        val b = NewSessionSelectModelAction.newBuilder().setModel(model).setEffort(effort)
        standardContext?.let { b.setStandardContext(it) }
        mode?.let { b.setMode(it) }
        setNavigation(NavigationEvent.newBuilder().setNewSessionSelectModel(b))
    }

    fun retryNewSessionModels(projectKey: String = "") =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionRetryModels(NewSessionProjectAction.newBuilder().setProjectKey(projectKey))) }

    fun retryNewSessionSaveConfig(projectKey: String = "") =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionRetrySaveConfig(NewSessionProjectAction.newBuilder().setProjectKey(projectKey))) }

    fun submitNewSession(projectKey: String = "", autoModeSupported: Boolean = false) = host.send {
        setNavigation(NavigationEvent.newBuilder().setNewSessionSubmit(
            NewSessionSubmitAction.newBuilder()
                .setProjectKey(projectKey)
                .setAutoModeSupported(autoModeSupported),
        ))
    }

    fun abandonNewSessionStart(projectKey: String = "") =
        host.send { setNavigation(NavigationEvent.newBuilder().setNewSessionAbandonStart(NewSessionProjectAction.newBuilder().setProjectKey(projectKey))) }

    // --- Settings, Client Preferences, Quota, Usage & Schedule Actions ---

    fun openSettings() = host.dispatchAction {
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_SETTINGS)
    }

    fun openDevices() = host.dispatchAction {
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_DEVICES)
    }

    fun openClientDetail(deviceId: String) = host.dispatchAction {
        host.clientDetailId = deviceId
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL)
    }

    fun renameClient(deviceId: String, name: String) =
        host.send { setSettings(SettingsEvent.newBuilder().setUpdateClientName(UpdateClientNameEvent.newBuilder().setDeviceId(deviceId).setName(name))) }

    fun openQuota(machineId: String = "", filterAgent: Agent = Agent.AGENT_UNSPECIFIED) = host.dispatchAction {
        host.quotaMachineId = machineId
        host.quotaFilterAgent = filterAgent
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_QUOTA)
    }

    fun reportNotificationPrefs(
        supported: Boolean? = null,
        permission: NotificationPermissionState? = null,
        pushState: PushRegistrationState? = null,
        notifyAttention: Boolean? = null,
        notifyTurnEnded: Boolean? = null,
        notifyScheduled: Boolean? = null,
        showContent: Boolean? = null,
        errorDetail: String? = null,
    ) = host.send {
        val b = SetNotificationPrefEvent.newBuilder()
        supported?.let { b.setSupported(it) }
        permission?.let { b.setPermission(it) }
        pushState?.let { b.setPushState(it) }
        notifyAttention?.let { b.setNotifyAttention(it) }
        notifyTurnEnded?.let { b.setNotifyTurnEnded(it) }
        notifyScheduled?.let { b.setNotifyScheduled(it) }
        showContent?.let { b.setShowContent(it) }
        errorDetail?.let { b.setErrorDetail(it) }
        setSettings(SettingsEvent.newBuilder().setSetNotificationPref(b))
    }

    fun setAppearancePref(theme: ThemePreference) = host.send {
        setSettings(SettingsEvent.newBuilder().setSetAppearancePref(SetAppearancePrefEvent.newBuilder().setTheme(theme)))
    }

    fun reportClientUpdateState(event: ClientUpdateStateEvent) = host.send {
        setSettings(SettingsEvent.newBuilder().setClientUpdateState(event))
    }

    fun checkForUpdates() = host.send {
        setSettings(SettingsEvent.newBuilder().setCheckForUpdates(CheckForUpdatesEvent.getDefaultInstance()))
    }

    fun deliverUsageCacheWritten(machineId: String) = host.send {
        setSettings(SettingsEvent.newBuilder().setUsageCacheWritten(UsageCacheWrittenEvent.newBuilder().setMachineId(machineId)))
    }

    fun hydrateUsageCache(machineId: String) {
        if (machineId.isNotEmpty() && !host.closed.get()) host.onHydrateUsageCache(machineId)
    }

    fun deliverUsageCacheLoadedRaw(machineId: String, preset: UsageRangePreset, rawSnapshot: ByteArray) {
        if (machineId.isEmpty() || rawSnapshot.isEmpty() || host.closed.get()) return
        host.send {
            setSettings(SettingsEvent.newBuilder().setUsageCacheLoaded(
                UsageCacheLoadedEvent.newBuilder()
                    .setMachineId(machineId)
                    .setPreset(preset)
                    .setRawSnapshot(ByteString.copyFrom(rawSnapshot)),
            ))
        }
    }

    fun openUsageScreen(
        machineId: String,
        focusAgent: Agent = Agent.AGENT_UNSPECIFIED,
        focusModel: String = "",
        preset: UsageRangePreset = UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS,
        customStartMs: Long = 0L,
        customEndMs: Long = 0L,
        applyFocus: Boolean = false,
    ) = host.dispatchAction {
        if (machineId.isEmpty()) return@dispatchAction
        val params = buildUsageOpenParams(
            preset = preset,
            customStartMs = customStartMs,
            customEndMs = customEndMs,
            nowMs = host.clock(),
            zoneId = host.zone(),
        )
        host.usageMachineId = machineId
        host.usageFocusAgent = focusAgent
        host.usageFocusModel = focusModel
        host.usagePreset = params.preset
        host.usageCustomStartMs = params.customStartMs
        host.usageCustomEndMs = params.customEndMs
        host.sendOnWorker {
            setSettings(SettingsEvent.newBuilder().setUsageScreenOpen(
                UsageScreenOpenEvent.newBuilder()
                    .setMachineId(machineId)
                    .setPreset(params.preset)
                    .setCustomStartMs(params.customStartMs)
                    .setCustomEndMs(params.customEndMs)
                    .setTimezone(params.timezone)
                    .setTzOffsetMinutes(params.tzOffsetMinutes)
                    .addAllBucketBoundsMs(params.bucketBoundsMs)
                    .setPrevStartMs(params.prevStartMs)
                    .setApplyFocus(applyFocus)
                    .setFocusAgent(focusAgent)
                    .setFocusModel(focusModel),
            ))
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_USAGE)
    }

    fun selectUsageSort(machineId: String, sortBy: UsageSortColumn) {
        if (machineId.isEmpty()) return
        host.send {
            setSettings(SettingsEvent.newBuilder().setUsageScreenSelectSort(UsageScreenSelectSortEvent.newBuilder().setMachineId(machineId).setSortBy(sortBy)))
        }
    }

    fun selectUsageSeries(machineId: String, seriesKey: String, toggle: Boolean = true) {
        if (machineId.isEmpty()) return
        host.send {
            setSettings(SettingsEvent.newBuilder().setUsageScreenSelectSeries(
                UsageScreenSelectSeriesEvent.newBuilder()
                    .setMachineId(machineId)
                    .setSeriesKey(seriesKey)
                    .setToggle(toggle),
            ))
        }
    }

    fun scrubUsage(machineId: String, bucketIndex: Int, clear: Boolean = false) {
        if (machineId.isEmpty()) return
        host.send {
            setSettings(SettingsEvent.newBuilder().setUsageScreenScrub(
                UsageScreenScrubEvent.newBuilder()
                    .setMachineId(machineId)
                    .setBucketIndex(bucketIndex)
                    .setClear(clear),
            ))
        }
    }

    fun retryUsageScreen(machineId: String) {
        if (machineId.isEmpty()) return
        host.send { setSettings(SettingsEvent.newBuilder().setUsageScreenRetry(UsageScreenRetryEvent.newBuilder().setMachineId(machineId))) }
    }

    fun resolveNotificationTap(sessionId: String, scheduleSeq: Long = 0L) = host.send {
        setLifecycle(LifecycleEvent.newBuilder().setResolveNotificationTap(
            ResolveNotificationTapAction.newBuilder()
                .setSessionId(sessionId)
                .setScheduleSeq(scheduleSeq),
        ))
    }

    fun deliverScheduleCacheWritten(machineId: String) = host.send {
        setSchedules(ScheduleEvent.newBuilder().setScheduleCacheWritten(ScheduleCacheWrittenEvent.newBuilder().setMachineId(machineId)))
    }

    fun deliverScheduleCacheLoaded(
        opId: Long,
        machineId: String,
        resultJson: ByteArray = ByteArray(0),
        rawBlob: ByteArray = ByteArray(0),
        error: String = "",
    ) = host.send {
        setSchedules(ScheduleEvent.newBuilder().setScheduleCacheLoaded(
            ScheduleCacheLoadedEvent.newBuilder()
                .setOpId(opId)
                .setMachineId(machineId)
                .setResultJson(ByteString.copyFrom(resultJson))
                .setRawBlob(ByteString.copyFrom(rawBlob))
                .setError(error),
        ))
    }

    fun deliverScheduleSeenLoaded(
        machineId: String,
        tokens: List<ScheduleSeenToken> = emptyList(),
        found: Boolean = false,
        error: String = "",
    ) = host.send {
        setSchedules(ScheduleEvent.newBuilder().setScheduleSeenLoaded(
            ScheduleSeenLoadedEvent.newBuilder()
                .setMachineId(machineId)
                .addAllTokens(tokens)
                .setFound(found)
                .setError(error),
        ))
    }

    fun refreshSchedules(machineId: String = "") = host.send {
        setSchedules(ScheduleEvent.newBuilder().setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(machineId)))
    }

    fun setScheduleVisibleSession(sessionId: String) = host.send {
        setSchedules(ScheduleEvent.newBuilder().setScheduleSetVisibleSession(ScheduleStringAction.newBuilder().setValue(sessionId)))
    }

    fun openScheduleList(open: Boolean? = null) = host.send {
        val b = ScheduleBoolAction.newBuilder()
        open?.let { b.setValue(it) }
        setSchedules(ScheduleEvent.newBuilder().setScheduleListOpen(b))
    }

    fun selectScheduleTask(machineId: String, taskId: String) = host.dispatchAction {
        host.scheduleDetailMachineId = machineId
        host.scheduleDetailTaskId = taskId
        host.sendOnWorker {
            setSchedules(ScheduleEvent.newBuilder().setScheduleSelectTask(ScheduleTaskRef.newBuilder().setMachineId(machineId).setTaskId(taskId)))
        }
    }

    fun sendEvent(block: CoreEvent.Builder.() -> Unit) = host.send(block)

    fun sendSchedules(block: ScheduleEvent.Builder.() -> Unit) =
        host.send { setSchedules(ScheduleEvent.newBuilder().apply(block)) }

    fun openScheduleDetail(machineId: String, taskId: String) = host.dispatchAction {
        host.scheduleDetailMachineId = machineId
        host.scheduleDetailTaskId = taskId
        host.sendOnWorker { setSchedules(ScheduleEvent.newBuilder().setScheduleDetailOpen(ScheduleTaskRef.newBuilder().setMachineId(machineId).setTaskId(taskId))) }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL)
    }

    fun openScheduleForm(
        mode: ScheduleFormMode,
        machineId: String = "",
        taskId: String = "",
        sessionId: String = "",
        projectKey: String = "",
        localTimezone: String = host.zone().id,
    ) = host.dispatchAction {
        host.sendOnWorker {
            setSchedules(ScheduleEvent.newBuilder().setScheduleFormOpen(
                ScheduleFormOpenAction.newBuilder()
                    .setMode(mode)
                    .setMachineId(machineId)
                    .setTaskId(taskId)
                    .setSessionId(sessionId)
                    .setProjectKey(projectKey)
                    .setLocalTimezone(localTimezone),
            ))
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM)
    }
}

internal fun CoreHost.handleStorageEffect(effect: StorageEffect): Boolean {
    when (effect.effectCase) {
        StorageEffect.EffectCase.CACHE_READ -> onCacheRead(effect.cacheRead)
        StorageEffect.EffectCase.CACHE_WRITE -> onCacheWrite(effect.cacheWrite)
        StorageEffect.EffectCase.CACHE_DELETE -> onCacheDelete(effect.cacheDelete)
        StorageEffect.EffectCase.SAVE_HOME_SCOPE -> onSaveHomeScope(effect.saveHomeScope)
        StorageEffect.EffectCase.RENAME_CLIENT -> {
            _renameClientEvents.tryEmit(effect.renameClient)
            onRenameClient(effect.renameClient)
        }
        StorageEffect.EffectCase.CHECK_UPDATES -> onCheckUpdates(effect.checkUpdates)
        StorageEffect.EffectCase.PERSIST_CLIENT_PREFS -> onPersistClientPrefs(effect.persistClientPrefs)
        StorageEffect.EffectCase.SCHEDULE_READ_CACHE -> onScheduleReadCache(effect.scheduleReadCache)
        StorageEffect.EffectCase.SCHEDULE_WRITE_CACHE -> onScheduleWriteCache(effect.scheduleWriteCache)
        StorageEffect.EffectCase.SCHEDULE_DELETE_CACHE -> onScheduleDeleteCache(effect.scheduleDeleteCache)
        StorageEffect.EffectCase.SCHEDULE_LOAD_SEEN -> onScheduleLoadSeen(effect.scheduleLoadSeen)
        StorageEffect.EffectCase.SCHEDULE_SAVE_SEEN -> onScheduleSaveSeen(effect.scheduleSaveSeen)
        StorageEffect.EffectCase.SCHEDULE_DISMISS_NOTIFICATIONS ->
            onScheduleDismissNotifications(effect.scheduleDismissNotifications)
        StorageEffect.EffectCase.SCHEDULE_NAVIGATE -> {
            val nav = effect.scheduleNavigate
            if (nav.route == ScheduleNavigateRoute.SCHEDULE_NAVIGATE_ROUTE_DETAIL &&
                nav.machineId.isNotEmpty() && nav.taskId.isNotEmpty()
            ) {
                scheduleDetailMachineId = nav.machineId
                scheduleDetailTaskId = nav.taskId
            }
            _scheduleNavigationEvents.trySend(nav)
        }
        StorageEffect.EffectCase.USAGE_CACHE_WRITE -> onUsageCacheWrite(effect.usageCacheWrite)
        StorageEffect.EffectCase.USAGE_CACHE_REQUEST -> onUsageCacheRequest(effect.usageCacheRequest)
        StorageEffect.EffectCase.SYNC_PUSH_SUBSCRIPTION -> onSyncPushSubscription()
        StorageEffect.EffectCase.EFFECT_NOT_SET, null -> return false
    }
    return true
}
