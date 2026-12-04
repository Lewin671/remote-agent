package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.proto.NotificationPermissionState
import io.github.lewin671.remoteagent.core.proto.PersistClientPrefsEffect
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.push.PushStatus
import io.github.lewin671.remoteagent.push.PushSyncOutcome
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class SettingsExecutorPushTest {

    @Test
    fun hydrateRollbackAndSyncPushSubscriptionDriveCoreWithoutWriteBackLoop() = runBlocking {
        val ctx = ApplicationProvider.getApplicationContext<Application>()
        val prefs = Prefs(ctx)
        prefs.clear()
        prefs.update { it.copy(notifyAttention = true, notifyTurnEnded = false, notifyScheduled = true, showContent = false) }

        val host = CoreHost(clock = { 10_000L }, monotonic = { 10_000L })
        val queue = Channel<PushWork>(Channel.UNLIMITED)
        val persistedEffects = mutableListOf<PersistClientPrefsEffect>()
        val syncCalls = mutableListOf<Triple<Boolean, Boolean, Boolean>>()
        val nextSyncResults = ArrayDeque<PushSyncOutcome>()
        var syncSettled = CompletableDeferred<Unit>()

        host.onPersistClientPrefs = { eff ->
            persistedEffects += eff
            queue.trySend(PushWork.Persist(eff))
        }
        host.onSyncPushSubscription = {
            queue.trySend(PushWork.Sync())
        }

        val loopJob = launch {
            SettingsExecutor.runPushPrefsLoop(
                core = host,
                prefs = prefs,
                queue = queue,
                isForeground = { true },
                snapshotEnv = { s ->
                    PushEnvSnapshot(
                        supported = true,
                        permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                        pushState = if (s.notifyAttention || s.notifyTurnEnded || s.notifyScheduled) {
                            PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE
                        } else {
                            PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED
                        },
                    )
                },
                syncPush = { attention, turnEnded, scheduled, _, _ ->
                    syncCalls += Triple(attention, turnEnded, scheduled)
                    val out = nextSyncResults.removeFirst()
                    syncSettled.complete(Unit)
                    out
                },
            )
        }

        try {
            host.openSettings()
            host.settingsView.first { vm ->
                val n = vm.notifications
                n.notifyAttention && !n.notifyTurnEnded && n.notifyScheduled && !n.showContent
            }
            assertEquals("Hydrate must not invoke push sync", 0, syncCalls.size)

            // 1. Toggle turnEnded=true -> push sync fails (retryable=false) -> Core rolls back DataStore + ViewModel.
            nextSyncResults.addLast(
                PushSyncOutcome(
                    status = PushStatus(problem = "localized failure", action = "Retry"),
                    ok = false,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    retryable = false,
                ),
            )
            syncSettled = CompletableDeferred()
            host.reportNotificationPrefs(notifyTurnEnded = true)
            syncSettled.await()

            val afterFail = host.settingsView.first { vm ->
                !vm.notifications.notifyTurnEnded &&
                    vm.notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED
            }.notifications
            prefs.settings.first { !it.notifyTurnEnded }
            assertFalse(afterFail.notifyTurnEnded)
            assertEquals(PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED, afterFail.pushState)
            assertEquals("Localized push status must never leak into Core errorDetail", "", afterFail.errorDetail)
            assertEquals(listOf(Triple(true, true, true)), syncCalls)
            assertTrue(persistedEffects.any { it.pushApplyOpId > 0L })
            assertTrue(persistedEffects.any { it.pushApplyOpId == 0L && !it.notifyTurnEnded })

            // 2. SYNC_PUSH_SUBSCRIPTION succeeds -> updates Core to ACTIVE without emitting PersistClientPrefsEffect.
            val persistCountBeforeSync = persistedEffects.size
            nextSyncResults.addLast(
                PushSyncOutcome(
                    status = PushStatus(),
                    ok = true,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE,
                    retryable = false,
                ),
            )
            syncSettled = CompletableDeferred()
            host.onSyncPushSubscription()
            syncSettled.await()

            host.settingsView.first { vm ->
                vm.notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE
            }
            assertEquals(
                "SYNC_PUSH_SUBSCRIPTION success must not trigger PersistClientPrefsEffect write-back",
                persistCountBeforeSync,
                persistedEffects.size,
            )
            assertEquals(listOf(Triple(true, true, true), Triple(true, false, true)), syncCalls)

            // 3. Explicit apply_push=true (Push.fix Retry) allocates push_apply_op_id and commits on ok=true.
            nextSyncResults.addLast(
                PushSyncOutcome(
                    status = PushStatus(),
                    ok = true,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE,
                    retryable = false,
                ),
            )
            syncSettled = CompletableDeferred()
            host.reportNotificationPrefs(applyPush = true)
            syncSettled.await()
            assertEquals(3, syncCalls.size)
            assertTrue(persistedEffects.last().pushApplyOpId > 0L)
        } finally {
            queue.close()
            loopJob.cancel()
            host.close()
            prefs.clear()
        }
    }
}
