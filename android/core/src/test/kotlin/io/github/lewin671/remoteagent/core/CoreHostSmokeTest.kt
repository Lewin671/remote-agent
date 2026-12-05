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
import kotlinx.coroutines.withTimeout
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
    fun m2LifecycleListsDisconnectReconnectCatchupAndNewSessionRoundTrip() {
        var now = nowMs
        var mono = 1_000L
        val h = host(clock = { now }, mono = { mono })

        var savedScope: String? = null
        val cacheReads = ArrayList<CacheReadEffect>()
        val streams = ArrayList<OpenStreamEffect>()
        val cmds = ArrayList<DispatchCommandEffect>()
        val navigated = ArrayList<NavigateEffect>()
        val navJob = kotlinx.coroutines.CoroutineScope(Dispatchers.Unconfined).launch {
            h.navigationEvents.collect { navigated += it }
        }

        h.onSaveHomeScope = { savedScope = it.scopeKey }
        h.onCacheRead = { cacheReads += it }
        h.onOpenStream = { streams += it }
        h.onDispatchCommand = { cmds += it }

        val machineMeta = MachineMeta.newBuilder()
            .setHostname("Laptop")
            .setProtocolVersion(PEER_PROTOCOL_VERSION)
            .setCapabilities(MachineCapabilities.newBuilder().setFileUpload(true))
            .addAgents(AgentInfo.newBuilder().setAgent(Agent.AGENT_CODEX))
            .addProjects(ProjectSummary.newBuilder().setPath("/work/app"))
            .build()
        val sessionMeta = Session.newBuilder()
            .setId("s1")
            .setCwd("/work/app")
            .setTitle("Fix tests")
            .setAgent(Agent.AGENT_CODEX)
            .setStatus(SessionStatus.SESSION_STATUS_RUNNING)
            .setCreatedAt(Timestamp.newBuilder().setSeconds(now / 1000 - 60))
            .build()
        val sessionEvent1 = WireEvent.newBuilder()
            .setSeq(1L)
            .setAgentMessage(AgentMessage.newBuilder().setText("catchup reply"))
            .build()

        fun drainFakeTransport() {
            while (cacheReads.isNotEmpty() || streams.isNotEmpty()) {
                while (cacheReads.isNotEmpty()) {
                    val cr = cacheReads.removeAt(0)
                    when (cr.kindCase) {
                        CacheReadEffect.KindCase.BOOTSTRAP -> h.dispatchOnWorker(
                            CoreEvent.newBuilder()
                                .setLifecycle(LifecycleEvent.newBuilder().setCacheBootstrapLoaded(CacheBootstrapLoadedEvent.newBuilder().setOpId(cr.bootstrap.opId)))
                                .build(),
                        )
                        CacheReadEffect.KindCase.EVENTS -> h.dispatchOnWorker(
                            CoreEvent.newBuilder()
                                .setLifecycle(LifecycleEvent.newBuilder().setCacheEventsLoaded(
                                    CacheEventsLoadedEvent.newBuilder()
                                        .setOpId(cr.events.opId)
                                        .setSessionId(cr.events.sessionId),
                                ))
                                .build(),
                        )
                        else -> {}
                    }
                }
                while (streams.isNotEmpty()) {
                    val st = streams.removeAt(0)
                    h.dispatchOnWorker(
                        CoreEvent.newBuilder()
                            .setTransport(TransportEvent.newBuilder().setStreamReady(
                                StreamReadyEvent.newBuilder()
                                    .setLegId(st.legId)
                                    .setServerTimeMs(now),
                            ))
                            .build(),
                    )
                }
            }
        }

        try {
            // 1. Start -> Connected -> Lists -> Home rows
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setSecurity(SecurityEvent.newBuilder().setSeedDemoWorld(
                        SeedDemoWorldEvent.newBuilder()
                            .addMachines(
                                io.github.lewin671.remoteagent.core.proto.DemoMachine.newBuilder()
                                    .setMachineId("m1")
                                    .setOnline(true)
                                    .setLastSeenMs(now)
                                    .setRawMeta(machineMeta.toByteString()),
                            )
                            .addSessions(
                                io.github.lewin671.remoteagent.core.proto.DemoSession.newBuilder()
                                    .setSessionId("s1")
                                    .setMachineId("m1")
                                    .setLastSeq(1L)
                                    .setUpdatedMs(now - 10_000L)
                                    .setRawMeta(sessionMeta.toByteString()),
                            )
                            .addSessionEvents(
                                io.github.lewin671.remoteagent.core.proto.DemoSessionEvents.newBuilder()
                                    .setSessionId("s1")
                                    .addRawEvents(sessionEvent1.toByteString())
                                    .setReplace(true),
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
                                    .setLeaseEndMs(now + 3_600_000L)
                                    .setNetworkGeneration(1L),
                            ),
                    ))
                    .build(),
            )
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setLifecycle(LifecycleEvent.newBuilder().setSyncLifecycle(SyncLifecycleAction.newBuilder().setKind(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_START)))
                    .build(),
            )
            drainFakeTransport()
            h.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)

            val home = h.homeView.value
            assertEquals(CoreConnState.CONN_STATE_CONNECTED, home.connection.state)
            assertEquals(1, home.runningCount)
            assertEquals("s1", home.runningList.single().sessionId)
            assertEquals("Fix tests", home.runningList.single().title.literal)

            // 2. Scope & Project Pin round-trip via AccountPrefs PUT
            h.setHomeScope("/work/app")
            drainFakeTransport()
            assertEquals("/work/app", savedScope)
            assertEquals("/work/app", h.homeView.value.scopeKey)

            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setNavigation(NavigationEvent.newBuilder().setProjectTogglePin(ProjectKeyAction.newBuilder().setProjectKey("/work/app")))
                    .build(),
            )
            drainFakeTransport()
            h.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_PROJECT)
            assertTrue(h.projectView.value.manage.listing.pinnedCount == 1)

            // 3. Disconnect & reconnect catchup for a watched session
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setSession(SessionEvent.newBuilder().setSessionWatch(SessionWatchEvent.newBuilder().setSessionId("s1").setWatched(true)))
                    .build(),
            )
            drainFakeTransport()
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setTransport(TransportEvent.newBuilder().setStreamClosed(StreamClosedEvent.newBuilder().setLegId(1L).setReason(StreamCloseReason.STREAM_CLOSE_REASON_DISCONNECTED).setDiagnosticDetail("drop")))
                    .build(),
            )
            h.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)
            assertEquals(CoreConnState.CONN_STATE_RECONNECTING, h.homeView.value.connection.state)

            now += 2_000L
            mono += 2_000L
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setLifecycle(LifecycleEvent.newBuilder().setSyncLifecycle(SyncLifecycleAction.newBuilder().setKind(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_RECONNECT_NOW)))
                    .build(),
            )
            drainFakeTransport()
            h.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)
            assertEquals(CoreConnState.CONN_STATE_CONNECTED, h.homeView.value.connection.state)

            // 4. NewSession open + Core draft text + submit -> Navigate
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setMedia(MediaEvent.newBuilder().setAttachmentConfig(AttachmentConfigEvent.newBuilder().setPersistDrafts(false).setPersistOutbox(false).setScanStorage(false)))
                    .build(),
            )
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setNavigation(NavigationEvent.newBuilder().setNewSessionOpen(NewSessionOpenAction.newBuilder().setProjectKey("/work/app")))
                    .build(),
            )
            val draftScope = newSessionDraftScope("/work/app")
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setMedia(MediaEvent.newBuilder().setDraftOpen(DraftOpenAction.newBuilder().setScope(draftScope).setMachineId("m1")))
                    .build(),
            )
            while (cmds.isNotEmpty()) {
                val dc = cmds.removeAt(0)
                val parsed = Command.parseFrom(dc.commandBytes)
                val res = when {
                    parsed.hasListModels() -> CommandResult.newBuilder()
                        .setOutcome("executed")
                        .setReason("ok")
                        .setResultAvailable(true)
                        .setListModels(ListModelsResponse.getDefaultInstance())
                        .build()
                    parsed.hasGetSettings() -> CommandResult.newBuilder()
                        .setOutcome("executed")
                        .setReason("ok")
                        .setResultAvailable(true)
                        .setGetSettings(GetSettingsResponse.newBuilder().setSettings(DaemonSettings.getDefaultInstance()))
                        .build()
                    else -> null
                }
                if (res != null) {
                    h.dispatchOnWorker(
                        CoreEvent.newBuilder()
                            .setTransport(TransportEvent.newBuilder().setCommandOutcome(
                                CommandOutcomeEvent.newBuilder()
                                    .setRequestId(dc.requestId)
                                    .setAttemptId(dc.attemptId)
                                    .setSource(OutcomeSource.OUTCOME_SOURCE_DAEMON)
                                    .setAttemptBound(true)
                                    .setSigned(true)
                                    .setHashesMatch(true)
                                    .setOuterMatchesInner(true)
                                    .setOuterOutcome("executed")
                                    .setOuterReason("ok")
                                    .setRawResult(res.toByteString()),
                            ))
                            .build(),
                    )
                }
            }
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setMedia(MediaEvent.newBuilder().setDraftSetText(DraftSetTextAction.newBuilder().setScope(draftScope).setText("hello")))
                    .build(),
            )
            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setNavigation(NavigationEvent.newBuilder().setNewSessionSubmit(
                        NewSessionSubmitAction.newBuilder()
                            .setProjectKey("/work/app")
                            .setAutoModeSupported(true),
                    ))
                    .build(),
            )
            val createCmd = cmds.single { Command.parseFrom(it.commandBytes).hasCreateSession() }
            val createdReq = Command.parseFrom(createCmd.commandBytes).createSession
            assertEquals("hello", createdReq.prompt)

            h.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setTransport(TransportEvent.newBuilder().setCommandOutcome(
                        CommandOutcomeEvent.newBuilder()
                            .setRequestId(createCmd.requestId)
                            .setAttemptId(createCmd.attemptId)
                            .setSource(OutcomeSource.OUTCOME_SOURCE_DAEMON)
                            .setAttemptBound(true)
                            .setSigned(true)
                            .setHashesMatch(true)
                            .setOuterMatchesInner(true)
                            .setOuterOutcome("executed")
                            .setOuterReason("ok")
                            .setRawResult(
                                CommandResult.newBuilder()
                                    .setOutcome("executed")
                                    .setReason("ok")
                                    .setResultAvailable(true)
                                    .setCreateSession(
                                        CreateSessionResponse.newBuilder()
                                            .setSession(
                                                Session.newBuilder()
                                                    .setId("s-created")
                                                    .setCwd("/work/app")
                                                    .setAgent(Agent.AGENT_CODEX),
                                            ),
                                    )
                                    .build()
                                    .toByteString(),
                            ),
                    ))
                    .build(),
            )
            assertTrue(navigated.any { it.route == NavigateRoute.NAVIGATE_ROUTE_SESSION && it.sessionId == "s-created" })

            // Synchronous snapshot getters populate first-frame ViewModels before async open/watch events run.
            val snapMachine = h.snapshotMachineSettingsView("m1")
            assertTrue("snapshotMachineSettingsView should find m1", snapMachine.found)
            assertEquals("m1", snapMachine.machineId)
            val snapNew = h.snapshotNewSessionView("/work/app")
            assertEquals("/work/app", snapNew.projectKey)
            val snapSession = h.currentSessionView("s1")
            assertTrue("currentSessionView should return populated header synchronously", snapSession?.header?.found == true)
        } finally {
            navJob.cancel()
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
            val devicesVm = withTimeout(5_000L) {
                h.devicesView.first { it.isManager }
            }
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
    fun coreHostWiresShellRequirementsCalendarUsageIntentAndHomeEndedPagination() {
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
            // Initial HomeViewModel gets Core's default endedLimit (30) when request sends 0;
            // loadMoreHomeEnded() dispatches HomeLoadMoreEndedAction and Core increments endedLimit.
            assertEquals(30, h.homeView.value.endedLimit)
            h.loadMoreHomeEnded()
            assertEquals(60, h.homeView.value.endedLimit)

            // openUsageScreen sends user intent only; Core computes window bounds from
            // the shell_requirements-sized LocalCalendar dispatched on init.
            h.openUsageScreen(machineId = "m1")
            val vm = h.snapshotUsageView(machineId = "m1")
            assertEquals(io.github.lewin671.remoteagent.proto.UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS, vm.preset)
            assertTrue("expected Core-computed minDayMs", vm.minDayMs > 0L)
            assertTrue("expected Core-computed maxDayMs >= minDayMs", vm.maxDayMs > vm.minDayMs)
        } finally {
            h.close()
        }
    }

    @Test
    fun coreHostDispatchesP4AScreenActionsWithCoreHandling() {
        val h = host()
        val seen = mutableListOf<CoreEvent>()
        h.debugEventObserverForTest = { seen += it }
        try {
            h.renameClient("self-1", "Pixel 9")
            h.renameClient("self-1", "", restoreDefault = true)
            h.clearClientRenameError("self-1")
            h.removeDevice("dev-2")
            h.deleteMachineRecords("mac-1")
            h.clearDeviceAction("mac-1")
            h.deleteAccount()
            h.deleteAccount(clearError = true)

            val rename = seen.first { it.settings.eventCase == SettingsEvent.EventCase.UPDATE_CLIENT_NAME && !it.settings.updateClientName.restoreDefault && !it.settings.updateClientName.clearError }.settings.updateClientName
            assertEquals("self-1", rename.deviceId)
            assertEquals("Pixel 9", rename.name)

            val restore = seen.first { it.settings.eventCase == SettingsEvent.EventCase.UPDATE_CLIENT_NAME && it.settings.updateClientName.restoreDefault }.settings.updateClientName
            assertEquals("self-1", restore.deviceId)

            val clearRename = seen.first { it.settings.eventCase == SettingsEvent.EventCase.UPDATE_CLIENT_NAME && it.settings.updateClientName.clearError }.settings.updateClientName
            assertEquals("self-1", clearRename.deviceId)

            val rm = seen.first { it.settings.eventCase == SettingsEvent.EventCase.REMOVE_DEVICE }.settings.removeDevice
            assertEquals("dev-2", rm.deviceId)

            val delRec = seen.first { it.settings.eventCase == SettingsEvent.EventCase.DELETE_MACHINE_RECORDS }.settings.deleteMachineRecords
            assertEquals("mac-1", delRec.machineId)

            val clearAct = seen.first { it.settings.eventCase == SettingsEvent.EventCase.CLEAR_DEVICE_ACTION }.settings.clearDeviceAction
            assertEquals("mac-1", clearAct.deviceId)

            val delAcc = seen.filter { it.security.eventCase == SecurityEvent.EventCase.DELETE_ACCOUNT }.map { it.security.deleteAccount }
            assertEquals(listOf(false, true), delAcc.map { it.clearError })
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
}
