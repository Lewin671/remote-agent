package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.LifecycleEvent
import io.github.lewin671.remoteagent.core.proto.MediaEvent
import io.github.lewin671.remoteagent.core.proto.NavigationEvent
import io.github.lewin671.remoteagent.core.proto.SecurityEvent
import io.github.lewin671.remoteagent.core.proto.SessionEvent
import io.github.lewin671.remoteagent.core.proto.SettingsEvent
import io.github.lewin671.remoteagent.core.proto.TransportEvent
import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.lewin671.remoteagent.core.proto.AttachmentConfigEvent
import io.github.lewin671.remoteagent.core.proto.CacheBootstrapLoadedEvent
import io.github.lewin671.remoteagent.core.proto.CacheEventsLoadedEvent
import io.github.lewin671.remoteagent.core.proto.CacheReadEffect
import io.github.lewin671.remoteagent.core.proto.ClearAccountCachesEffect
import io.github.lewin671.remoteagent.core.proto.CommandOutcomeEvent
import io.github.lewin671.remoteagent.core.proto.ConnCheckStartEvent
import io.github.lewin671.remoteagent.core.proto.ConnCheckStopEvent
import io.github.lewin671.remoteagent.core.proto.ConnProbeState
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.DispatchCommandEffect
import io.github.lewin671.remoteagent.core.proto.DraftOpenAction
import io.github.lewin671.remoteagent.core.proto.DraftSetTextAction
import io.github.lewin671.remoteagent.core.proto.Effect
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.MachinePollMode
import io.github.lewin671.remoteagent.core.proto.NavigateEffect
import io.github.lewin671.remoteagent.core.proto.NavigateRoute
import io.github.lewin671.remoteagent.core.proto.NewSessionOpenAction
import io.github.lewin671.remoteagent.core.proto.NewSessionSubmitAction
import io.github.lewin671.remoteagent.core.proto.OpenStreamEffect
import io.github.lewin671.remoteagent.core.proto.OutcomeSource
import io.github.lewin671.remoteagent.core.proto.ProjectKeyAction
import io.github.lewin671.remoteagent.core.proto.RelayRpcEffect
import io.github.lewin671.remoteagent.core.proto.RelayRpcMethod
import io.github.lewin671.remoteagent.core.proto.RelayRpcResultEvent
import io.github.lewin671.remoteagent.core.proto.DemoSecurity
import io.github.lewin671.remoteagent.core.proto.ScheduleMachinePollEffect
import io.github.lewin671.remoteagent.core.proto.ScreenTarget
import io.github.lewin671.remoteagent.core.proto.SecurityEffect
import io.github.lewin671.remoteagent.core.proto.SeedDemoWorldEvent
import io.github.lewin671.remoteagent.core.proto.SessionWatchEvent
import io.github.lewin671.remoteagent.core.proto.StreamCloseReason
import io.github.lewin671.remoteagent.core.proto.StreamClosedEvent
import io.github.lewin671.remoteagent.core.proto.StreamReadyEvent
import io.github.lewin671.remoteagent.core.proto.SyncLifecycleAction
import io.github.lewin671.remoteagent.core.proto.SyncLifecycleKind
import io.github.lewin671.remoteagent.core.proto.TimerFiredEvent
import io.github.lewin671.remoteagent.proto.AccountPrefsObject
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.AgentInfo
import io.github.lewin671.remoteagent.proto.AgentMessage
import io.github.lewin671.remoteagent.proto.Command
import io.github.lewin671.remoteagent.proto.CommandResult
import io.github.lewin671.remoteagent.proto.CreateSessionResponse
import io.github.lewin671.remoteagent.proto.DaemonSettings
import io.github.lewin671.remoteagent.proto.Event as WireEvent
import io.github.lewin671.remoteagent.proto.GetAccountPrefsResponse
import io.github.lewin671.remoteagent.proto.GetEventsResponse
import io.github.lewin671.remoteagent.proto.GetSettingsResponse
import io.github.lewin671.remoteagent.proto.ListDevicesResponse
import io.github.lewin671.remoteagent.proto.ListMachinesResponse
import io.github.lewin671.remoteagent.proto.ListModelsResponse
import io.github.lewin671.remoteagent.proto.ListRemoteSessionsResponse
import io.github.lewin671.remoteagent.proto.Machine
import io.github.lewin671.remoteagent.proto.MachineCapabilities
import io.github.lewin671.remoteagent.proto.MachineMeta
import io.github.lewin671.remoteagent.proto.ProjectPrefs
import io.github.lewin671.remoteagent.proto.ProjectSummary
import io.github.lewin671.remoteagent.proto.PutAccountPrefsRequest
import io.github.lewin671.remoteagent.proto.PutAccountPrefsResponse
import io.github.lewin671.remoteagent.proto.RemoteSession
import io.github.lewin671.remoteagent.proto.Session
import io.github.lewin671.remoteagent.proto.SessionStatus
import io.github.lewin671.remoteagent.proto.StoredEvent
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.ZoneId

class CoreHostSmokeTest {
    @get:org.junit.Rule val hangGuard = hangGuard()
    private val nowMs = 1_760_000_000_000L

    private fun host(clock: () -> Long = { nowMs }, mono: () -> Long = { 1_000L }): CoreHost =
        CoreHost(
            workerDispatcher = Dispatchers.Unconfined,
            clock = clock,
            monotonic = mono,
            zone = { ZoneId.of("UTC") },
        )

    @Test
    fun localCalendarPopulatesMonthsTimezoneAndDstDayStarts() {
        val cal = buildLocalCalendar(nowMs, ZoneId.of("UTC"), monthHistory = 36, dayHistory = 180)
        assertEquals(36, cal.monthsCount)
        assertEquals(2025, cal.monthsList.last().year)
        assertEquals(10, cal.monthsList.last().month)
        assertEquals("UTC", cal.timezone)
        assertEquals(0, cal.tzOffsetMinutes)
        assertTrue(cal.hasTzOffset)
        assertEquals(181, cal.dayStartsMsCount)
        assertEquals(cal.todayStartMs, cal.getDayStartsMs(179))

        val la = ZoneId.of("America/Los_Angeles")
        val dstNow = java.time.ZonedDateTime.of(2026, 3, 8, 12, 0, 0, 0, la).toInstant().toEpochMilli()
        val dstCal = buildLocalCalendar(dstNow, la, monthHistory = 2, dayHistory = 3)
        assertEquals("America/Los_Angeles", dstCal.timezone)
        assertEquals(-420, dstCal.tzOffsetMinutes)
        assertTrue(dstCal.hasTzOffset)
        assertEquals(4, dstCal.dayStartsMsCount)
        assertEquals(23L * 3_600_000L, dstCal.getDayStartsMs(3) - dstCal.getDayStartsMs(2))
    }

    @Test
    fun jniRoundTripAndSynchronousSnapshotGetters() {
        val h = host()
        var savedScope: String? = null
        h.onSaveHomeScope = { savedScope = it.scopeKey }

        val machineMeta = MachineMeta.newBuilder()
            .setHostname("Laptop")
            .setProtocolVersion(PEER_PROTOCOL_VERSION)
            .addProjects(ProjectSummary.newBuilder().setPath("/work/app"))
            .build()
        val sessionMeta = Session.newBuilder()
            .setId("s1")
            .setCwd("/work/app")
            .setTitle("Fix tests")
            .setAgent(Agent.AGENT_CODEX)
            .setStatus(SessionStatus.SESSION_STATUS_RUNNING)
            .setCreatedAt(Timestamp.newBuilder().setSeconds(nowMs / 1000 - 60))
            .build()
        try {
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .addMachines(
                                io.github.lewin671.remoteagent.core.proto.DemoMachine.newBuilder()
                                    .setMachineId("m1")
                                    .setOnline(true)
                                    .setLastSeenMs(nowMs)
                                    .setRawMeta(machineMeta.toByteString()),
                            )
                            .addSessions(
                                io.github.lewin671.remoteagent.core.proto.DemoSession.newBuilder()
                                    .setSessionId("s1")
                                    .setMachineId("m1")
                                    .setLastSeq(1L)
                                    .setUpdatedMs(nowMs - 10_000L)
                                    .setRawMeta(sessionMeta.toByteString()),
                            )
                            .setReplaceMachines(true)
                            .setReplaceSessions(true)
                            .setSecurity(
                                DemoSecurity.newBuilder()
                                    .setIsMember(true)
                                    .setSelfDeviceId("c1")
                                    .setAuthorityDeviceId("c1")
                                    .addTrustedMachineIds("m1")
                                    .setHeadEpoch(1L)
                                    .setLeaseEndMs(nowMs + 3_600_000L),
                            ),
                    ))
                    .build(),
            )
            h.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)
            assertEquals("Fix tests", h.homeView.value.runningList.single().title.literal)

            h.setHomeScope("/work/app")
            assertEquals("/work/app", savedScope)
            assertEquals("/work/app", h.homeView.value.scopeKey)

            // Synchronous snapshot getters populate first-frame ViewModels before async open/watch events run.
            val snapMachine = h.snapshotMachineSettingsView("m1")
            assertTrue("snapshotMachineSettingsView should find m1", snapMachine.found)
            assertEquals("m1", snapMachine.machineId)
            val snapNew = h.snapshotNewSessionView("/work/app")
            assertEquals("/work/app", snapNew.projectKey)
            val snapSession = h.currentSessionView("s1")
            assertTrue("currentSessionView should return populated header synchronously", snapSession?.header?.found == true)
        } finally {
            h.close()
        }
    }

    @Test
    fun initRunsOnSerialWorkerMailboxInsteadOfConstructorThread() = kotlinx.coroutines.runBlocking<Unit> {
        val callerThread = Thread.currentThread()
        val workerName = "corehost-init-serial-test"
        var workerThread: Thread? = null
        val executor = java.util.concurrent.Executors.newSingleThreadExecutor { r ->
            Thread(r, workerName).also { workerThread = it }
        }
        val dispatcher = executor.asCoroutineDispatcher()
        val clockThreads = java.util.concurrent.CopyOnWriteArrayList<Thread>()
        var h: CoreHost? = null
        try {
            val created = CoreHost(
                workerDispatcher = dispatcher,
                clock = {
                    clockThreads += Thread.currentThread()
                    nowMs
                },
                monotonic = { 1_000L },
                zone = { ZoneId.of("UTC") },
            )
            h = created
            // Constructor must not invoke clock() synchronously on caller thread.
            assertTrue(clockThreads.none { it === callerThread })

            created.dispatchAndWait(
                CoreEvent.newBuilder()
                    .setLifecycle(LifecycleEvent.newBuilder().setSyncLifecycle(
                        SyncLifecycleAction.newBuilder().setKind(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_STOP),
                    ))
                    .build(),
            )
            assertTrue("clockThreads empty after dispatchAndWait", clockThreads.isNotEmpty())
            // Compare threads, not names: with coroutine debug mode on (as under -ea), a
            // thread's name carries " @coroutine#N" while it runs a coroutine.
            assertTrue("clockThreads should only run on $workerName", clockThreads.all { it === workerThread })
            assertTrue("headline should be populated after init", created.homeView.value.hasHeadline())
        } finally {
            h?.close()
            dispatcher.close()
        }
    }

    @Test
    fun dirPickerWatchersStayIsolatedByPickerKey() = kotlinx.coroutines.runBlocking {
        val nowMs = 1_776_000_000_000L
        val h = CoreHost(
            workerDispatcher = Dispatchers.Unconfined,
            clock = { nowMs },
            zone = { ZoneId.of("UTC") },
        )
        try {
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .addMachines(
                                io.github.lewin671.remoteagent.core.proto.DemoMachine.newBuilder()
                                    .setMachineId("m1")
                                    .setOnline(true)
                                    .setRawMeta(
                                        MachineMeta.newBuilder()
                                            .setHostname("Mac Studio")
                                            .setHome("/Users/dev")
                                            .setProtocolVersion(PEER_PROTOCOL_VERSION)
                                            .build()
                                            .toByteString(),
                                    ),
                            )
                            .setSecurity(
                                DemoSecurity.newBuilder()
                                    .setIsMember(true)
                                    .setSelfDeviceId("c1")
                                    .setAuthorityDeviceId("c1")
                                    .addTrustedMachineIds("m1")
                                    .setHeadEpoch(1L)
                                    .setLeaseEndMs(nowMs + 3_600_000L),
                            ),
                    ))
                    .build(),
            )
            val manageFlow = h.watchDirPicker("manage")
            val scheduleFlow = h.watchDirPicker("schedule-form")
            var latestManage = io.github.lewin671.remoteagent.core.proto.DirPickerView.getDefaultInstance()
            var latestSchedule = io.github.lewin671.remoteagent.core.proto.DirPickerView.getDefaultInstance()
            val j1 = launch(Dispatchers.Unconfined) { manageFlow.collect { latestManage = it } }
            val j2 = launch(Dispatchers.Unconfined) { scheduleFlow.collect { latestSchedule = it } }
            try {
                h.openDirPicker("manage", machineId = "m1", path = "/Users/dev/a", forNewTask = false)
                assertTrue(latestManage.open)
                assertEquals("manage", latestManage.pickerKey)
                org.junit.Assert.assertFalse(latestSchedule.open)

                h.openDirPicker("schedule-form", machineId = "m1", path = "/Users/dev/b", forNewTask = true)
                assertTrue(latestSchedule.open)
                assertEquals("schedule-form", latestSchedule.pickerKey)
                assertTrue(latestSchedule.forNewTask)
                org.junit.Assert.assertFalse(latestManage.forNewTask)

                h.closeDirPicker("manage")
                org.junit.Assert.assertFalse(latestManage.open)
                assertTrue(latestSchedule.open)
            } finally {
                j1.cancel()
                j2.cancel()
            }
        } finally {
            h.close()
        }
    }

    @Test
    fun lazySubscreensSkipUnsubscribedRendersAndRefreshOnFirstSubscribe() = runBlocking<Unit> {
        val nowMs = 1_700_000_000_000L
        val h = CoreHost(clock = { nowMs }, monotonic = { 10_000L })
        try {
            h.dispatchAndWait(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .setSecurity(
                                DemoSecurity.newBuilder()
                                    .setIsMember(true)
                                    .setSelfDeviceId("c1")
                                    .setAuthorityDeviceId("c1")
                                    .addTrustedMachineIds("m1")
                                    .setHeadEpoch(1L)
                                    .setLeaseEndMs(nowMs + 3_600_000L),
                            ),
                    ))
                    .build(),
            )
            // With 0 subscribers, RenderEffect for lazy sub-screens (e.g. DEVICES) must skip FFI rendering.
            assertFalse(h.devicesView.value.isManager)
            assertEquals(0L, h.devicesView.value.leaseEndMs)

            // Subscribing for the first time must proactively refresh and deliver the up-to-date ViewModel.
            val devicesVm = h.devicesView.first { it.isManager }
            assertEquals(nowMs + 3_600_000L, devicesVm.leaseEndMs)
        } finally {
            h.close()
        }
    }

    @Test
    fun runOnWorkerBlockingSerializesAfterInitAndIsReentrant() {
        val h = CoreHost(clock = { nowMs }, monotonic = { 10_000L }, initialLocale = "en")
        try {
            // Executes on the background mailbox worker strictly after CoreHost.init completes,
            // and supports nested re-entrant calls without deadlocking.
            val result = h.runOnWorkerBlocking {
                val inner = h.runOnWorkerBlocking { "nested-ok" }
                // Init dispatched locale + initial screen refreshes before this block ran.
                assertTrue(h.connectionView.value.hasServerDetails())
                inner
            }
            assertEquals("nested-ok", result)
            h.flushMailboxBlocking()
        } finally {
            h.close()
        }
    }

    /** A screen the core cannot build must not end the worker loop, which would take the app down. */
    @Test
    fun coreErrorKeepsWorkerAlive() {
        val h = CoreHost(clock = { nowMs }, monotonic = { 10_000L })
        try {
            val view = h.runOnWorkerBlocking {
                h.viewOnWorker(io.github.lewin671.remoteagent.core.proto.Screen.getDefaultInstance())
            }
            assertEquals(null, view)
            assertEquals("alive", h.runOnWorkerBlocking { "alive" })
        } finally {
            h.close()
        }
    }

    @Test
    fun runOnWorkerBlockingUnblocksOnCloseAndFailsAfterClose() {
        val h = CoreHost(clock = { nowMs }, monotonic = { 10_000L })
        val workerEntered = java.util.concurrent.CountDownLatch(1)
        val releaseWorker = java.util.concurrent.CountDownLatch(1)
        val barrierError = java.util.concurrent.atomic.AtomicReference<Throwable?>()
        val callerDone = java.util.concurrent.CountDownLatch(1)
        try {
            // Occupy the single mailbox worker so a queued barrier blocks waiting for it.
            // Anti-hang protection comes from the class-level hangGuard rule; no short wall-clock
            // timeouts are used here so slow machines cannot release early or fail spuriously.
            h.onCheckUpdates = {
                workerEntered.countDown()
                releaseWorker.await()
            }
            h.checkForUpdates()
            workerEntered.await()

            val caller = Thread {
                try {
                    h.runOnWorkerBlocking { "unreachable" }
                } catch (t: Throwable) {
                    barrierError.set(t)
                } finally {
                    callerDone.countDown()
                }
            }
            caller.start()

            // Wait on explicit barrier registration rather than thread state or wall clock.
            while (h.pendingWorkerBarriersForTest() < 1) {
                Thread.yield()
            }

            // Closing the host must immediately fail the waiting barrier rather than hanging.
            h.close()
            callerDone.await()
            assertTrue(
                "expected IllegalStateException on close, got ${barrierError.get()}",
                barrierError.get() is IllegalStateException,
            )

            // Subsequent barrier calls after close fail/return immediately.
            assertTrue(runCatching { h.runOnWorkerBlocking { Unit } }.exceptionOrNull() is IllegalStateException)
            h.flushMailboxBlocking()
        } finally {
            releaseWorker.countDown()
            h.close()
        }
    }

    @Test
    fun clearRemoteCallbacksResetsTerminalCallbacks() {
        val h = host()
        try {
            var hits = 0
            h.onTerminalRelaySend = { hits++ }
            h.onTerminalOpenSocket = { hits++ }
            h.onTerminalCloseSocket = { hits++ }
            h.onTerminalDeliverOutput = { hits++ }
            h.onTerminalStateChanged = { hits++ }
            h.onDirectDcSendMessage = { hits++ }
            h.onDirectDcCancelSend = { hits++ }
            h.onDispatchCommand = { hits++ }

            h.clearRemoteCallbacks()

            h.onTerminalRelaySend(io.github.lewin671.remoteagent.core.proto.TerminalRelaySendEffect.getDefaultInstance())
            h.onTerminalOpenSocket(io.github.lewin671.remoteagent.core.proto.TerminalOpenSocketEffect.getDefaultInstance())
            h.onTerminalCloseSocket(io.github.lewin671.remoteagent.core.proto.TerminalCloseSocketEffect.getDefaultInstance())
            h.onTerminalDeliverOutput(io.github.lewin671.remoteagent.core.proto.TerminalDeliverOutputEffect.getDefaultInstance())
            h.onTerminalStateChanged(io.github.lewin671.remoteagent.core.proto.TerminalStateChangedEffect.getDefaultInstance())
            h.onDirectDcSendMessage(io.github.lewin671.remoteagent.core.proto.DirectDcSendMessageEffect.getDefaultInstance())
            h.onDirectDcCancelSend(io.github.lewin671.remoteagent.core.proto.DirectDcCancelSendEffect.getDefaultInstance())
            assertEquals(null, h.onDispatchCommand)
            assertEquals(0, hits)
        } finally {
            h.close()
        }
    }

    @Test
    fun coreHostWiresShellRequirementsCalendarIntoUsageView() {
        val h = host()
        try {
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .addMachines(
                                io.github.lewin671.remoteagent.core.proto.DemoMachine.newBuilder()
                                    .setMachineId("m1")
                                    .setOnline(true)
                                    .setRawMeta(
                                        MachineMeta.newBuilder()
                                            .setHostname("Mac Studio")
                                            .setProtocolVersion(PEER_PROTOCOL_VERSION)
                                            .setCapabilities(MachineCapabilities.newBuilder().setUsageStats(true))
                                            .build()
                                            .toByteString(),
                                    ),
                            )
                            .setSecurity(
                                DemoSecurity.newBuilder()
                                    .setIsMember(true)
                                    .setSelfDeviceId("c1")
                                    .setAuthorityDeviceId("c1")
                                    .addTrustedMachineIds("m1")
                                    .setHeadEpoch(1L)
                                    .setLeaseEndMs(nowMs + 3_600_000L),
                            ),
                    ))
                    .build(),
            )
            // openUsageScreen relies on the shell_requirements-sized LocalCalendar dispatched on init.
            h.openUsageScreen(machineId = "m1")
            val vm = h.snapshotUsageView(machineId = "m1")
            assertTrue("expected Core-computed minDayMs", vm.minDayMs > 0L)
            assertTrue("expected Core-computed maxDayMs >= minDayMs", vm.maxDayMs > vm.minDayMs)
        } finally {
            h.close()
        }
    }

    @Test
    fun clearRemoteCallbacksAndLogoutEffectsCancelMachinePollTimers() {
        val h = host()
        try {
            h.scheduleMachinePoll(
                ScheduleMachinePollEffect.newBuilder()
                    .setMachineId("m1")
                    .setDelayMs(60_000L)
                    .setGeneration(1L)
                    .build(),
            )
            val job1 = synchronized(h.machinePollTimers) { h.machinePollTimers["m1"] }
            assertNotNull(job1)
            assertTrue(job1!!.isActive)

            h.clearRemoteCallbacks()
            assertTrue(job1.isCancelled)
            assertTrue(synchronized(h.machinePollTimers) { h.machinePollTimers.isEmpty() })

            h.scheduleMachinePoll(
                ScheduleMachinePollEffect.newBuilder()
                    .setMachineId("m2")
                    .setDelayMs(60_000L)
                    .setGeneration(2L)
                    .build(),
            )
            val job2 = synchronized(h.machinePollTimers) { h.machinePollTimers["m2"] }
            assertNotNull(job2)
            assertTrue(job2!!.isActive)

            h.handleSecurityEffect(
                Effect.newBuilder()
                    .setSecurity(
                        SecurityEffect.newBuilder()
                            .setClearAccountCaches(ClearAccountCachesEffect.newBuilder().setOpId(1L)),
                    )
                    .build(),
            )
            assertTrue(job2.isCancelled)
            assertTrue(synchronized(h.machinePollTimers) { h.machinePollTimers.isEmpty() })
        } finally {
            h.close()
        }
    }

    @Test
    fun releasingLiveMachineStatusWatchClearsMachineStatusId() {
        val h = host()
        try {
            h.watchMachineStatus("w1", "m1", true, MachinePollMode.MACHINE_POLL_MODE_LIVE)
            h.watchMachineStatus("w2", "m1", true, MachinePollMode.MACHINE_POLL_MODE_LIVE)
            h.flushMailboxBlocking()
            assertEquals("m1", h.machineStatusId)

            h.watchMachineStatus("w1", "m1", false, MachinePollMode.MACHINE_POLL_MODE_LIVE)
            h.flushMailboxBlocking()
            assertEquals("m1", h.machineStatusId)

            h.watchMachineStatus("w2", "m1", false, MachinePollMode.MACHINE_POLL_MODE_LIVE)
            h.flushMailboxBlocking()
            assertEquals("", h.machineStatusId)
        } finally {
            h.close()
        }
    }

    @Test
    fun openStreamLegMapsPlatformCloseEventsToStructuredReason() = runBlocking {
        data class Case(
            val name: String,
            val trigger: (okhttp3.WebSocket, okhttp3.WebSocketListener) -> Unit,
            val wantReason: StreamCloseReason,
            val wantCode: Int,
        )
        val cases = listOf(
            Case("policy_1008", { ws, l -> l.onClosed(ws, 1008, "auth failed") }, StreamCloseReason.STREAM_CLOSE_REASON_POLICY_VIOLATION, 1008),
            Case("normal_1000", { ws, l -> l.onClosed(ws, 1000, "") }, StreamCloseReason.STREAM_CLOSE_REASON_DISCONNECTED, 1000),
            Case("dns_unresolved", { ws, l -> l.onFailure(ws, java.net.UnknownHostException("no dns"), null) }, StreamCloseReason.STREAM_CLOSE_REASON_UNRESOLVED_HOST, 0),
            Case("socket_timeout", { ws, l -> l.onFailure(ws, java.net.SocketTimeoutException("read timed out"), null) }, StreamCloseReason.STREAM_CLOSE_REASON_TIMEOUT, 0),
            Case("transport_error", { ws, l -> l.onFailure(ws, java.io.IOException("reset"), null) }, StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR, 0),
            Case("oversized_frame", { ws, l -> l.onMessage(ws, okio.ByteString.of(*ByteArray(2 * 1024 * 1024 + 1))) }, StreamCloseReason.STREAM_CLOSE_REASON_BACKLOG_OVERFLOW, 0),
            Case("byte_backlog_overflow", { ws, l ->
                val chunk = okio.ByteString.of(*ByteArray(2 * 1024 * 1024))
                repeat(17) { l.onMessage(ws, chunk) }
            }, StreamCloseReason.STREAM_CLOSE_REASON_BACKLOG_OVERFLOW, 0),
        )
        val h = host()
        var triggerFn: ((okhttp3.WebSocket, okhttp3.WebSocketListener) -> Unit)? = null
        val factory = okhttp3.WebSocket.Factory { req, listener ->
            object : okhttp3.WebSocket {
                override fun request() = req
                override fun queueSize() = 0L
                override fun send(text: String) = true
                override fun send(bytes: okio.ByteString) = true
                override fun close(code: Int, reason: String?) = true
                override fun cancel() {}
            }.also { ws -> triggerFn?.invoke(ws, listener) }
        }
        val remote = Remote(
            account = Account(server = "https://example.com", deviceId = "dev-1", accountId = "acct-1"),
            http = okhttp3.OkHttpClient(),
            socketFactory = factory,
            sharedCoreHost = h,
        )
        try {
            for ((idx, tc) in cases.withIndex()) {
                val closed = kotlinx.coroutines.CompletableDeferred<StreamClosedEvent>()
                triggerFn = tc.trigger
                remote.openStreamLeg(
                    legId = (idx + 1).toLong(),
                    helloFrame = byteArrayOf(1),
                    onRawFrame = { _, _ -> },
                    onClosed = { closed.complete(it) },
                )
                // The platform event fires inside newWebSocket, before openStreamLeg returns:
                // the leg must still report its close.
                val ev = closed.await()
                assertEquals(tc.name, tc.wantReason, ev.reason)
                assertEquals(tc.name, tc.wantCode, ev.wsCloseCode)
            }
        } finally {
            remote.close()
            h.close()
        }
    }

    @Test
    fun openStreamLegRejectsEmptyHelloAndStaleOnOpen() = runBlocking {
        val sentFrames = java.util.concurrent.CopyOnWriteArrayList<ByteArray>()
        val canceledSockets = java.util.concurrent.atomic.AtomicInteger(0)
        val listeners = java.util.concurrent.CopyOnWriteArrayList<Pair<okhttp3.WebSocket, okhttp3.WebSocketListener>>()
        val factory = okhttp3.WebSocket.Factory { req, listener ->
            object : okhttp3.WebSocket {
                override fun request() = req
                override fun queueSize() = 0L
                override fun send(text: String) = true
                override fun send(bytes: okio.ByteString): Boolean {
                    sentFrames.add(bytes.toByteArray())
                    return true
                }
                override fun close(code: Int, reason: String?) = true
                override fun cancel() { canceledSockets.incrementAndGet() }
            }.also { ws -> listeners.add(ws to listener) }
        }
        val h = host()
        val remote = Remote(
            account = Account(server = "https://example.com", deviceId = "dev-1", accountId = "acct-1"),
            http = okhttp3.OkHttpClient(),
            socketFactory = factory,
            sharedCoreHost = h,
        )
        try {
            // 1. Empty helloFrame reports TRANSPORT_ERROR without opening a socket.
            val emptyClosed = kotlinx.coroutines.CompletableDeferred<StreamClosedEvent>()
            remote.openStreamLeg(
                legId = 1L,
                helloFrame = ByteArray(0),
                onRawFrame = { _, _ -> },
                onClosed = { emptyClosed.complete(it) },
            )
            val emptyEv = emptyClosed.await()
            assertEquals(StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR, emptyEv.reason)
            assertTrue("empty hello must not open WebSocket", listeners.isEmpty())

            // 2. Late onOpen on a superseded leg must cancel that socket without sending hello.
            remote.openStreamLeg(legId = 2L, helloFrame = byteArrayOf(0x02), onRawFrame = { _, _ -> }, onClosed = {})
            remote.openStreamLeg(legId = 3L, helloFrame = byteArrayOf(0x03), onRawFrame = { _, _ -> }, onClosed = {})
            assertEquals(2, listeners.size)
            val (staleWs, staleListener) = listeners[0]
            val cancelsBefore = canceledSockets.get()
            val fakeResp = okhttp3.Response.Builder()
                .request(staleWs.request())
                .protocol(okhttp3.Protocol.HTTP_1_1)
                .code(101)
                .message("Switching Protocols")
                .build()
            staleListener.onOpen(staleWs, fakeResp)
            assertTrue("stale socket must be cancelled on late onOpen", canceledSockets.get() > cancelsBefore)
            assertTrue("stale socket must not send helloFrame", sentFrames.isEmpty())

            // 3. Active leg sends hello on onOpen, then close() rejects late onOpen on any new/closed leg.
            val (liveWs, liveListener) = listeners[1]
            liveListener.onOpen(liveWs, fakeResp)
            assertEquals(1, sentFrames.size)
            assertEquals(0x03.toByte(), sentFrames[0][0])

            remote.close()
            val cancelsAfterClose = canceledSockets.get()
            liveListener.onOpen(liveWs, fakeResp)
            assertTrue("closed remote must cancel socket on late onOpen", canceledSockets.get() > cancelsAfterClose)
            assertEquals(1, sentFrames.size)
        } finally {
            remote.close()
            h.close()
        }
    }

    @Test
    fun oneShotUiEventsBufferUntilCollected() = runBlocking {
        val h = host()
        try {
            val nav = NavigateEffect.newBuilder().setRoute(NavigateRoute.NAVIGATE_ROUTE_SESSION).setSessionId("s-buf").build()
            val cleanup = io.github.lewin671.remoteagent.core.proto.PrepareCleanupSessionEffect.newBuilder().setMachineId("m-buf").build()
            val restoreA = io.github.lewin671.remoteagent.core.proto.SessionRestoreComposerEffect.newBuilder().setSessionId("s-buf").build()
            val restoreB = io.github.lewin671.remoteagent.core.proto.SessionRestoreComposerEffect.newBuilder().setSessionId("s-other").build()
            h._navigationEvents.trySend(nav)
            h._prepareCleanupEvents.trySend(cleanup)
            h.emitRestoreComposer(restoreA)
            h.emitRestoreComposer(restoreB)

            assertEquals("s-buf", h.navigationEvents.first().sessionId)
            assertEquals("m-buf", h.prepareCleanupEvents.first().machineId)
            assertEquals("s-other", h.restoreComposerEvents("s-other").first().sessionId)
            assertEquals("s-buf", h.restoreComposerEvents("s-buf").first().sessionId)
        } finally {
            h.close()
        }
    }

    @Test
    fun runCatchingCancellableRethrowsCancellationException() {
        var threwCancellation = false
        try {
            runCatchingCancellable<Unit> { throw kotlinx.coroutines.CancellationException("stop") }
        } catch (_: kotlinx.coroutines.CancellationException) {
            threwCancellation = true
        }
        assertTrue("CancellationException must not be swallowed", threwCancellation)
        val failed = runCatchingCancellable<Unit> { throw IllegalStateException("boom") }
        assertTrue(failed.isFailure)
    }

    @Test
    fun closeAbortsInFlightDispatchAndWaitAndPendingRequests() = runBlocking {
        val h = CoreHost(clock = { nowMs }, monotonic = { 1_000L }, zone = { ZoneId.of("UTC") })
        val workerBlocked = java.util.concurrent.CountDownLatch(1)
        val releaseWorker = java.util.concurrent.CountDownLatch(1)
        try {
            h.dispatchAction {
                workerBlocked.countDown()
                releaseWorker.await(5, java.util.concurrent.TimeUnit.SECONDS)
            }
            assertTrue(workerBlocked.await(5, java.util.concurrent.TimeUnit.SECONDS))

            val waitDeferred = this.async(kotlinx.coroutines.Dispatchers.IO) {
                runCatching { h.dispatchAndWait(CoreEvent.getDefaultInstance()) }.exceptionOrNull()
            }
            val imgDeferred = this.async(kotlinx.coroutines.Dispatchers.IO) {
                runCatching { h.fetchSessionImage(sessionId = "s1", imageId = "i1") }.exceptionOrNull()
            }
            val pushDeferred = this.async(kotlinx.coroutines.Dispatchers.IO) {
                runCatching { h.pushRpc { setTarget = false } }.exceptionOrNull()
            }

            // Wait until all three requests have registered before closing.
            kotlinx.coroutines.withTimeout(5_000) {
                while (
                    h.pendingWorkerBarriersForTest() == 0 ||
                    h.pendingImageFetches.isEmpty() ||
                    h.pendingPushRpcs.isEmpty()
                ) {
                    kotlinx.coroutines.yield()
                }
            }

            h.close()
            releaseWorker.countDown()

            val waitErr = kotlinx.coroutines.withTimeout(5_000) { waitDeferred.await() }
            val imgErr = kotlinx.coroutines.withTimeout(5_000) { imgDeferred.await() }
            val pushErr = kotlinx.coroutines.withTimeout(5_000) { pushDeferred.await() }
            assertTrue("dispatchAndWait must fail cleanly on close: $waitErr", waitErr is IllegalStateException)
            assertTrue("fetchSessionImage must fail cleanly on close: $imgErr", imgErr is CommandException)
            assertTrue("pushRpc must fail cleanly on close: $pushErr", pushErr is IllegalStateException)
            assertEquals(0, h.pendingWorkerBarriersForTest())
        } finally {
            releaseWorker.countDown()
            h.close()
        }
    }

    @Test
    fun zeroDelayTimersFireDeterministicallyAndCloseLeaksNoExternalScopeJobs() = runBlocking {
        val extScope = kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.SupervisorJob() + Dispatchers.Unconfined)
        val h = CoreHost(
            workerDispatcher = Dispatchers.Unconfined,
            externalScope = extScope,
            clock = { nowMs },
            monotonic = { 1_000L },
            zone = { ZoneId.of("UTC") },
        )
        try {
            h.scheduleTimer(
                io.github.lewin671.remoteagent.core.proto.ScheduleTimerEffect.newBuilder()
                    .setTimerId(42L)
                    .setDelayMs(0L)
                    .setKey("zero-delay")
                    .build(),
            )
            h.flushMailboxForTest()
            assertEquals("Zero-delay timer must fire and remove itself cleanly", 0, h.activeTimerCountForTest())

            h.scheduleMachinePoll(
                ScheduleMachinePollEffect.newBuilder()
                    .setMachineId("m-zero")
                    .setGeneration(1L)
                    .setDelayMs(0L)
                    .build(),
            )
            h.flushMailboxForTest()
            assertEquals("Zero-delay machine poll timer must fire and remove itself cleanly", 0, h.activeMachinePollTimerCountForTest())

            // Close and attempt to schedule delayed timers on the shared externalScope -> must NOT leak jobs.
            h.close()
            h.scheduleTimer(
                io.github.lewin671.remoteagent.core.proto.ScheduleTimerEffect.newBuilder()
                    .setTimerId(99L)
                    .setDelayMs(60_000L)
                    .setKey("after-close")
                    .build(),
            )
            h.scheduleMachinePoll(
                ScheduleMachinePollEffect.newBuilder()
                    .setMachineId("m-after-close")
                    .setGeneration(2L)
                    .setDelayMs(60_000L)
                    .build(),
            )
            assertEquals(0, h.activeTimerCountForTest())
            assertEquals(0, h.activeMachinePollTimerCountForTest())
            val activeChildren = extScope.coroutineContext[kotlinx.coroutines.Job]!!.children.count { it.isActive }
            assertEquals("Closed CoreHost must leave zero active timer jobs on external scope", 0, activeChildren)
        } finally {
            h.close()
            extScope.coroutineContext[kotlinx.coroutines.Job]?.cancel()
        }
    }

    @Test
    fun watchSessionComputesViewOnWorkerThreadOnlyAndNeverDuplicatesOnCallerThread() = runBlocking {
        val workerExecutor = java.util.concurrent.Executors.newSingleThreadExecutor { r ->
            Thread(r, "core-host-test-worker")
        }
        val workerDispatcher = workerExecutor.asCoroutineDispatcher()
        val h = CoreHost(
            workerDispatcher = workerDispatcher,
            clock = { nowMs },
            monotonic = { 1_000L },
            zone = { ZoneId.of("UTC") },
        )
        try {
            val machineMeta = MachineMeta.newBuilder()
                .setHostname("Laptop")
                .setProtocolVersion(PEER_PROTOCOL_VERSION)
                .build()
            val sessionMeta = Session.newBuilder()
                .setId("s1")
                .setCwd("/work/app")
                .setTitle("Fix tests")
                .setAgent(Agent.AGENT_CODEX)
                .setStatus(SessionStatus.SESSION_STATUS_RUNNING)
                .setCreatedAt(Timestamp.newBuilder().setSeconds(nowMs / 1000 - 60))
                .build()
            h.dispatchAndWait(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .addMachines(
                                io.github.lewin671.remoteagent.core.proto.DemoMachine.newBuilder()
                                    .setMachineId("m1")
                                    .setOnline(true)
                                    .setLastSeenMs(nowMs)
                                    .setRawMeta(machineMeta.toByteString()),
                            )
                            .addSessions(
                                io.github.lewin671.remoteagent.core.proto.DemoSession.newBuilder()
                                    .setSessionId("s1")
                                    .setMachineId("m1")
                                    .setLastSeq(1L)
                                    .setUpdatedMs(nowMs)
                                    .setRawMeta(sessionMeta.toByteString()),
                            ),
                    ))
                    .build(),
            )

            val callerThread = Thread.currentThread()
            val sessionViewCalls = java.util.Collections.synchronizedList(mutableListOf<Thread>())
            h.onViewCallForTest = { screen, thread ->
                if (screen.screenCase == io.github.lewin671.remoteagent.core.proto.Screen.ScreenCase.SESSION) {
                    sessionViewCalls += thread
                }
            }

            // Cached read before watch must NOT invoke core.view() on caller thread.
            assertEquals(null, h.cachedSessionView("s1"))
            assertEquals(0, sessionViewCalls.size)

            // Watching the session populates the view on the worker thread without blocking the caller thread on core.view().
            val vm = kotlinx.coroutines.withTimeout(5_000L) {
                h.watchSession("s1").first { it.header.found }
            }
            assertEquals("Fix tests", vm.header.title.literal)
            assertTrue("Expected at least one worker session view call", sessionViewCalls.isNotEmpty())
            assertEquals("Expected single coalesced worker view call, got ${sessionViewCalls.size}", 1, sessionViewCalls.size)
            assertTrue(
                "Session core.view() must run on worker thread, not caller thread",
                sessionViewCalls.none { it === callerThread },
            )
        } finally {
            h.onViewCallForTest = null
            h.close()
            workerExecutor.shutdownNow()
        }
    }
}
