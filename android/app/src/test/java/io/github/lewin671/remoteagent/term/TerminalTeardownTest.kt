package io.github.lewin671.remoteagent.term

import io.github.lewin671.remoteagent.core.*
import io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame
import io.github.lewin671.remoteagent.core.proto.TerminalUiOp
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test

@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class TerminalTeardownTest {
    @get:org.junit.Rule(order = 0) val messages = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()

    private fun fakeTermConn(
        onInput: (ByteArray) -> Unit = {},
        onResize: (Int, Int, Boolean) -> Unit = { _, _, _ -> },
        onHistory: (String, String) -> Unit = { _, _ -> },
        onClose: () -> Unit = {},
        onConfirmRebuild: () -> Unit = {},
    ): TermConn = (TermConn::class.java.declaredConstructors.single().newInstance(
        onInput, onResize, onHistory, onClose,
    ) as TermConn).apply {
        TermConn::class.java.getDeclaredField("confirmRebuildAction").apply { isAccessible = true }.set(this, onConfirmRebuild)
    }

    private fun checkRelease(reconnect: Boolean) {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(RemoteState(conn = ConnState.ONLINE,
            machines = mapOf("machine" to MachineView("machine", true, 0)),
            sessions = mapOf("session" to SessionView("session", "machine"))))
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        val failure = IllegalStateException("injected terminal close")
        val connection = fakeTermConn(onClose = { throw failure })
        val field = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        field.set(terminal, connection)
        try {
            assertSame(failure, runCatching { if (reconnect) terminal.connect() else terminal.close() }.exceptionOrNull())
            assertNull("failed terminal kept in owner", field.get(terminal))
            assertTrue(runCatching { terminal.close() }.isSuccess)
        } finally { field.set(terminal, null); terminal.dispose(); scope.cancel(); remote.close() }
    }
    @Test fun closeDropsTheHandleBeforeInvokingItsCleanup() = checkRelease(false)
    @Test fun reconnectDropsTheOldHandleBeforeInvokingItsCleanup() = checkRelease(true)

    @Test fun mainPathChangesDoNotReplaceAnExistingTerminal() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        var closes = 0
        val connection = fakeTermConn(onClose = { closes++ })
        val field = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        field.set(terminal, connection)
        try {
            for (status in listOf(ConnState.OFFLINE, ConnState.CONNECTING, ConnState.ONLINE)) {
                remote.showForTest(RemoteState(conn = status))
                remote.coreHost.flushMailboxForTest()
                terminal.connectIfNeeded()
                assertSame(connection, field.get(terminal)); assertEquals(0, closes)
            }
        } finally { terminal.dispose(); scope.cancel(); remote.close() }
    }

    @Test fun terminalClosureAfterMainRecoveryStartsANewLeg() {
        val dispatcher = kotlinx.coroutines.test.StandardTestDispatcher()
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob() + dispatcher)
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        var closes = 0
        var typed = 0
        val connection = fakeTermConn(onInput = { typed++ }, onClose = { closes++ })
        val activeField = RemoteTerminal::class.java.getDeclaredField("active").apply { isAccessible = true }
        val ensureSubMethod = RemoteTerminal::class.java.getDeclaredMethod("ensureReopenSubscription").apply { isAccessible = true }
        val connField = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        val applyMethod = RemoteTerminal::class.java.getDeclaredMethod("apply", TerminalDeliveredFrame::class.java).apply { isAccessible = true }
        try {
            activeField.setBoolean(terminal, true)
            ensureSubMethod.invoke(terminal)
            connField.set(terminal, connection)
            applyMethod.invoke(terminal, TerminalDeliveredFrame.newBuilder().setClosed("late loss").build())
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_CONNECTING, terminal.ui.phase)
            assertEquals(0, typed)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun closeUnregistersReopenListenerAndPreventsReopen() {
        val dispatcher = kotlinx.coroutines.test.StandardTestDispatcher()
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob() + dispatcher)
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        val ensureSubMethod = RemoteTerminal::class.java.getDeclaredMethod("ensureReopenSubscription").apply { isAccessible = true }
        val unsubField = RemoteTerminal::class.java.getDeclaredField("unsubReopen").apply { isAccessible = true }
        val activeField = RemoteTerminal::class.java.getDeclaredField("active").apply { isAccessible = true }
        try {
            activeField.setBoolean(terminal, true)
            ensureSubMethod.invoke(terminal)
            assertNotNull("reopen listener must be registered while active", unsubField.get(terminal))
            terminal.close()
            remote.coreHost.flushMailboxForTest()
            assertNull("close must unregister reopen listener", unsubField.get(terminal))
            assertFalse("close must clear active flag", activeField.getBoolean(terminal))
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_PAUSED, terminal.ui.phase)
            assertNull(terminal.ui.detailsText)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun offlineReopenDoesNotReportPausedReason() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.networkChanged("none", available = false)
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        try {
            remote.coreHost.flushMailboxForTest()
            assertFalse("expected offline", terminal.ui.online)
            assertFalse("expected not waiting", terminal.ui.waiting)
            terminal.connect()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE, terminal.ui.phase)
            assertFalse(terminal.ui.actionEnabled)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun recoveringKeepsSessionShowsConnectingDisablesInputAndReconciledRestoresLive() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        val sentInputs = mutableListOf<String>()
        var closes = 0
        val connection = fakeTermConn(
            onInput = { sentInputs.add(it.decodeToString()) },
            onClose = { closes++ },
        )
        val connField = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        val applyMethod = RemoteTerminal::class.java.getDeclaredMethod("apply", TerminalDeliveredFrame::class.java).apply { isAccessible = true }
        try {
            connField.set(terminal, connection)
            applyMethod.invoke(
                terminal,
                TerminalDeliveredFrame.newBuilder()
                    .setSnapshot(
                        io.github.lewin671.remoteagent.core.proto.TerminalSnapshotFrame.newBuilder()
                            .setCols(80)
                            .setRows(24),
                    )
                    .build(),
            )
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)
            terminal.sendText("a")
            assertEquals(listOf("a"), sentInputs)

            terminal.handleRecovering()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING, terminal.ui.phase)
            assertEquals(0, closes)
            assertSame(connection, connField.get(terminal))
            terminal.sendText("blocked")
            assertEquals(listOf("a"), sentInputs)

            terminal.handleReconciled()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)
            assertEquals(0, closes)
            terminal.sendText("b")
            assertEquals(listOf("a", "b"), sentInputs)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun recoveringClosesImmediatelyWhenMainIsOfflinePastGrace() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.networkChanged("none", available = false)
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        var closes = 0
        val connection = fakeTermConn(onClose = { closes++ })
        val connField = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        val applyMethod = RemoteTerminal::class.java.getDeclaredMethod("apply", TerminalDeliveredFrame::class.java).apply { isAccessible = true }
        try {
            connField.set(terminal, connection)
            applyMethod.invoke(
                terminal,
                TerminalDeliveredFrame.newBuilder()
                    .setSnapshot(
                        io.github.lewin671.remoteagent.core.proto.TerminalSnapshotFrame.newBuilder()
                            .setCols(80)
                            .setRows(24),
                    )
                    .build(),
            )
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)

            terminal.handleRecovering()
            remote.coreHost.flushMailboxForTest()
            assertEquals(1, closes)
            assertNull(connField.get(terminal))
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE, terminal.ui.phase)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun recoveringDuringDisplayGraceKeepsSessionUntilReconciled() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(RemoteState(conn = ConnState.OFFLINE, displayGrace = true, reachabilityUnknown = false))
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        remote.coreHost.flushMailboxForTest()
        var closes = 0
        val sentInputs = mutableListOf<String>()
        val connection = fakeTermConn(
            onInput = { sentInputs.add(it.decodeToString()) },
            onClose = { closes++ },
        )
        val connField = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
        val applyMethod = RemoteTerminal::class.java.getDeclaredMethod("apply", TerminalDeliveredFrame::class.java).apply { isAccessible = true }
        try {
            connField.set(terminal, connection)
            applyMethod.invoke(
                terminal,
                TerminalDeliveredFrame.newBuilder()
                    .setSnapshot(
                        io.github.lewin671.remoteagent.core.proto.TerminalSnapshotFrame.newBuilder()
                            .setCols(80)
                            .setRows(24),
                    )
                    .build(),
            )
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)

            terminal.handleRecovering()
            remote.coreHost.flushMailboxForTest()
            assertEquals(0, closes)
            assertSame(connection, connField.get(terminal))
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING, terminal.ui.phase)
            terminal.sendText("ignored")
            assertTrue(sentInputs.isEmpty())

            terminal.handleReconciled()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)
            terminal.sendText("ok")
            assertEquals(listOf("ok"), sentInputs)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun offlineDisconnectPreservesConfirmRebuildCardUntilUserActs() {
        for (kind in listOf(TermConfirmKind.INPUT, TermConfirmKind.RESTART)) {
            val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
            remote.showForTest(
                RemoteState(
                    conn = ConnState.ONLINE,
                    machines = mapOf("machine" to MachineView("machine", true, 0)),
                    sessions = mapOf("session" to SessionView("session", "machine")),
                ),
            )
            val scope = CoroutineScope(SupervisorJob())
            val terminal = RemoteTerminal(remote, "session", scope)
            remote.coreHost.flushMailboxForTest()
            var closes = 0
            var confirmRebuilds = 0
            val connection = fakeTermConn(
                onClose = { closes++ },
                onConfirmRebuild = { confirmRebuilds++ },
            )
            val connField = RemoteTerminal::class.java.getDeclaredField("conn").apply { isAccessible = true }
            val confirmingField = RemoteTerminal::class.java.getDeclaredField("confirming").apply { isAccessible = true }
            val sendUiMethod = RemoteTerminal::class.java.getDeclaredMethod(
                "sendUi",
                TerminalUiOp::class.java,
                String::class.java,
                Int::class.javaPrimitiveType,
                Int::class.javaPrimitiveType,
                List::class.java,
            ).apply { isAccessible = true }
            try {
                connField.set(terminal, connection)
                confirmingField.setBoolean(terminal, true)
                sendUiMethod.invoke(
                    terminal,
                    if (kind == TermConfirmKind.RESTART) TerminalUiOp.TERMINAL_UI_OP_CONFIRM_RESTART else TerminalUiOp.TERMINAL_UI_OP_CONFIRM_INPUT,
                    "",
                    0,
                    0,
                    emptyList<ByteArray>(),
                )
                remote.coreHost.flushMailboxForTest()
                assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD, terminal.ui.phase)

                // Going offline must preserve ConfirmRebuild without closing the stream.
                remote.coreHost.syncLifecycle(io.github.lewin671.remoteagent.core.proto.SyncLifecycleKind.SYNC_LIFECYCLE_KIND_STOP)
                remote.coreHost.flushMailboxForTest()
                terminal.handleOffline()
                remote.coreHost.flushMailboxForTest()
                assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD, terminal.ui.phase)
                assertFalse(terminal.ui.actionEnabled)
                assertEquals(0, closes)
                assertSame(connection, connField.get(terminal))

                // Returning online must keep the confirm card intact instead of reconnecting over it.
                remote.coreHost.syncLifecycle(io.github.lewin671.remoteagent.core.proto.SyncLifecycleKind.SYNC_LIFECYCLE_KIND_START)
                remote.coreHost.flushMailboxForTest()
                terminal.connectIfNeeded()
                remote.coreHost.flushMailboxForTest()
                assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD, terminal.ui.phase)
                assertTrue(terminal.ui.actionEnabled)
                assertEquals(0, closes)

                // Confirming rebuild still reaches the underlying TermConn.
                terminal.confirmRebuild()
                assertEquals(1, confirmRebuilds)

                // Explicit close from confirm transitions to FAILED (non-retryable cancel).
                terminal.closeFromConfirm()
                remote.coreHost.flushMailboxForTest()
                assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_FAILED, terminal.ui.phase)
                assertEquals(1, closes)
            } finally {
                terminal.dispose(); scope.cancel(); remote.close()
            }
        }
    }

    @Test fun terminalFramesOverflowReportsBacklogReason() {
        val dispatcher = kotlinx.coroutines.test.StandardTestDispatcher()
        val dummySockets = okhttp3.WebSocket.Factory { req, _ ->
            object : okhttp3.WebSocket {
                override fun request() = req
                override fun queueSize() = 0L
                override fun send(text: String) = true
                override fun send(bytes: okio.ByteString) = true
                override fun close(code: Int, reason: String?) = true
                override fun cancel() {}
            }
        }
        val remote = Remote(
            Account("https://example.com", "fixture-device"),
            Api.defaultHttp(),
            socketFactory = dummySockets,
        )
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob() + dispatcher)
        val terminal = RemoteTerminal(remote, "session", scope)
        try {
            remote.coreHost.flushMailboxForTest()
            val origOpenSocket = remote.coreHost.onTerminalOpenSocket
            val origStateChanged = remote.coreHost.onTerminalStateChanged
            remote.coreHost.onTerminalStateChanged = {}
            terminal.connect()
            dispatcher.scheduler.runCurrent()
            remote.coreHost.flushMailboxForTest()
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            dispatcher.scheduler.runCurrent()
            val pendingField = Remote::class.java.getDeclaredField("pendingTerminalOpens").apply { isAccessible = true }
            @Suppress("UNCHECKED_CAST")
            val pendingMap = pendingField.get(remote) as java.util.concurrent.ConcurrentHashMap<Long, Any>
            val opId = pendingMap.keys.single()
            val streamId = "stream-overflow-1"
            origOpenSocket(
                io.github.lewin671.remoteagent.core.proto.TerminalOpenSocketEffect.newBuilder()
                    .setOpId(opId)
                    .setStreamId(streamId)
                    .setLegId(com.google.protobuf.ByteString.copyFromUtf8("leg-1"))
                    .build(),
            )
            origStateChanged(
                io.github.lewin671.remoteagent.core.proto.TerminalStateChangedEffect.newBuilder()
                    .setOpId(opId)
                    .setStreamId(streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            dispatcher.scheduler.runCurrent()
            remote.coreHost.onTerminalDeliverOutput(
                io.github.lewin671.remoteagent.core.proto.TerminalDeliverOutputEffect.newBuilder()
                    .setStreamId(streamId)
                    .addFrames(
                        TerminalDeliveredFrame.newBuilder().setSnapshot(
                            io.github.lewin671.remoteagent.core.proto.TerminalSnapshotFrame.newBuilder()
                                .setCols(80)
                                .setRows(24),
                        ),
                    )
                    .build(),
            )
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(50))
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_LIVE, terminal.ui.phase)
            val unsubField = RemoteTerminal::class.java.getDeclaredField("unsubReopen").apply { isAccessible = true }
            @Suppress("UNCHECKED_CAST")
            (unsubField.get(terminal) as? (() -> Unit))?.invoke()
            unsubField.set(terminal, null)

            val chunk = com.google.protobuf.ByteString.copyFrom(ByteArray(64 * 1024) { 'x'.code.toByte() })
            val batch = io.github.lewin671.remoteagent.core.proto.TerminalDeliverOutputEffect.newBuilder()
                .setStreamId(streamId)
            repeat(40) {
                batch.addFrames(TerminalDeliveredFrame.newBuilder().setOutput(chunk))
            }
            remote.coreHost.onTerminalDeliverOutput(batch.build())
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            remote.coreHost.flushMailboxForTest()

            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING, terminal.ui.phase)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun backgroundPauseAndForegroundResumePreservesUnsentDraftWhileManualReconnectClearsIt() {
        val dispatcher = kotlinx.coroutines.test.StandardTestDispatcher()
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob() + dispatcher)
        val terminal = RemoteTerminal(remote, "session", scope)
        try {
            remote.coreHost.flushMailboxForTest()
            val draft = "echo keep-me\n"
            terminal.receiveUnsentInputDrafts(listOf(draft.toByteArray(Charsets.UTF_8)))
            remote.coreHost.flushMailboxForTest()
            assertEquals(draft, terminal.ui.unsentDraftText)

            // ON_STOP pauses the terminal; unsent draft must stay intact.
            terminal.close()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_PAUSED, terminal.ui.phase)
            assertEquals(draft, terminal.ui.unsentDraftText)

            // ON_START resumes via connectIfNeeded(); must NOT send MANUAL_RECONNECT or wipe draft.
            terminal.connectIfNeeded()
            remote.coreHost.flushMailboxForTest()
            assertEquals(TerminalUiPhase.TERMINAL_UI_PHASE_CONNECTING, terminal.ui.phase)
            assertEquals("foreground resume must preserve unsent draft", draft, terminal.ui.unsentDraftText)

            // Explicit user manual reconnect clears the unsent draft.
            terminal.connect()
            remote.coreHost.flushMailboxForTest()
            assertEquals("", terminal.ui.unsentDraftText)
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun closedDuringInFlightOpenCancelsJobAndReopenReplacesHungJob() {
        val dispatcher = kotlinx.coroutines.test.StandardTestDispatcher()
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                machines = mapOf("machine" to MachineView("machine", true, 0)),
                sessions = mapOf("session" to SessionView("session", "machine")),
            ),
        )
        val scope = CoroutineScope(SupervisorJob() + dispatcher)
        val terminal = RemoteTerminal(remote, "session", scope)
        val jobField = RemoteTerminal::class.java.getDeclaredField("job").apply { isAccessible = true }
        val applyMethod = RemoteTerminal::class.java.getDeclaredMethod("apply", TerminalDeliveredFrame::class.java).apply { isAccessible = true }
        try {
            remote.coreHost.flushMailboxForTest()
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            // Simulate a hung open coroutine (job active, conn == null).
            val hungJob = scope.launch { kotlinx.coroutines.awaitCancellation() }
            jobField.set(terminal, hungJob)
            assertTrue(hungJob.isActive)

            // CLOSED frame during in-flight open must cancel and clear the job.
            applyMethod.invoke(terminal, TerminalDeliveredFrame.newBuilder().setClosed("early close").build())
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            remote.coreHost.flushMailboxForTest()
            assertTrue("CLOSED must cancel in-flight open job", hungJob.isCancelled)
            assertNull("CLOSED must clear job reference", jobField.get(terminal))

            // Simulate another hung open coroutine, then trigger Core reopen via manual reconnect:
            // ensureReopenSubscription must NOT block on job?.isActive when Core issues a reopen.
            val hungJob2 = scope.launch { kotlinx.coroutines.awaitCancellation() }
            jobField.set(terminal, hungJob2)
            assertTrue(hungJob2.isActive)
            remote.coreHost.sendTerminalStream(
                RemoteTerminal::class.java.getDeclaredField("terminalId").apply { isAccessible = true }.get(terminal) as String,
                io.github.lewin671.remoteagent.core.proto.TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
                false,
            )
            remote.coreHost.flushMailboxForTest()
            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idle()
            assertTrue("Core reopen must cancel hung open job", hungJob2.isCancelled)
            assertNotSame("Core reopen must replace hung job with a fresh attempt", hungJob2, jobField.get(terminal))
        } finally {
            terminal.dispose(); scope.cancel(); remote.close()
        }
    }

    @Test fun disposeClearsViewOnScreenAndCancelsQueuedMainCallbacks() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        val scope = CoroutineScope(SupervisorJob())
        val terminal = RemoteTerminal(remote, "session", scope)
        val mainField = RemoteTerminal::class.java.getDeclaredField("main").apply { isAccessible = true }
        val mainHandler = mainField.get(terminal) as android.os.Handler
        var screenUpdates = 0
        var queuedRan = false
        try {
            val context = org.robolectric.RuntimeEnvironment.getApplication()
            terminal.view = com.termux.view.TerminalView(context, null)
            terminal.onScreen = { screenUpdates++ }
            mainHandler.postDelayed({ queuedRan = true }, 5_000L)

            terminal.dispose()

            assertNull("dispose() must clear view reference", terminal.view)
            assertNull("dispose() must clear onScreen callback", terminal.onScreen)

            org.robolectric.Shadows.shadowOf(android.os.Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10))
            assertFalse("dispose() must cancel queued main-handler callbacks", queuedRan)

            // Post-dispose screen updates must be safe no-ops.
            val clientField = com.termux.terminal.TerminalSession::class.java.getDeclaredField("mClient").apply { isAccessible = true }
            (clientField.get(terminal.session) as com.termux.terminal.TerminalSessionClient).onTextChanged(terminal.session)
            assertEquals(0, screenUpdates)
        } finally {
            scope.cancel()
            remote.close()
        }
    }
}
