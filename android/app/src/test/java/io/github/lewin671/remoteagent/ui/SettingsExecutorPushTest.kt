package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.PEER_PROTOCOL_VERSION
import io.github.lewin671.remoteagent.core.proto.NotificationPermissionState
import io.github.lewin671.remoteagent.core.proto.PalettePreference
import io.github.lewin671.remoteagent.core.proto.PersistClientPrefsEffect
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.core.proto.SyncLifecycleKind
import io.github.lewin671.remoteagent.core.proto.ThemePreference
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.push.PushRegistration
import io.github.lewin671.remoteagent.push.PushSyncOutcome
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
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
    @get:org.junit.Rule val hangGuard = io.github.lewin671.remoteagent.hangGuard()

    @Test
    fun hydrateRollbackAndSyncPushSubscriptionDriveCoreWithoutWriteBackLoop() = runBlocking {
        val ctx = ApplicationProvider.getApplicationContext<Application>()
        val prefs = Prefs(ctx)
        prefs.clear()
        prefs.update { it.copy(notifyAttention = true, notifyTurnEnded = false, notifyScheduled = true, showContent = false) }

        val host = CoreHost(clock = { 10_000L }, monotonic = { 10_000L })
        host.sendTransportConfig(
            supported = false,
            account = "",
            protocolVersion = PEER_PROTOCOL_VERSION,
            serverHost = "",
            configuredStun = "",
        )
        val queue = Channel<PushWork>(Channel.UNLIMITED)
        val persistedEffects = CopyOnWriteArrayList<PersistClientPrefsEffect>()
        val syncCalls = CopyOnWriteArrayList<Triple<Boolean, Boolean, Boolean>>()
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
                n.notifyAttention && !n.notifyTurnEnded && n.notifyScheduled && !n.showContent &&
                    vm.appearance.theme != ThemePreference.THEME_PREFERENCE_UNSPECIFIED &&
                    vm.appearance.palette != PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED
            }
            val persistCountAfterHydrate = persistedEffects.size
            assertEquals("Hydrate must not emit write-back PersistClientPrefsEffect", 0, persistCountAfterHydrate)
            assertEquals("Hydrate must not invoke push sync", 0, syncCalls.size)

            // 1. Toggle turnEnded=true -> push sync fails (retryable=false) -> Core rolls back DataStore + ViewModel.
            nextSyncResults.addLast(
                PushSyncOutcome(
                    ok = false,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    errorDetail = "localized failure",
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
            assertTrue(
                "Push failure detail must flow into Core NotificationsView banner: ${afterFail.bannersList}",
                afterFail.bannersList.any { b ->
                    b.text.key == "settings.notifications_background_only_notice" &&
                        b.text.argsList.any { it.name == "problem" && it.textValue.literal == "localized failure" }
                },
            )
            assertEquals(listOf(Triple(true, true, true)), syncCalls)
            val afterToggleEffects = persistedEffects.drop(persistCountAfterHydrate)
            assertTrue(afterToggleEffects.any { it.pushApplyOpId > 0L })
            assertTrue(afterToggleEffects.any { it.pushApplyOpId == 0L && !it.notifyTurnEnded })

            // 2. SYNC_PUSH_SUBSCRIPTION succeeds -> updates Core to ACTIVE without emitting PersistClientPrefsEffect.
            val persistCountBeforeSync = persistedEffects.size
            nextSyncResults.addLast(
                PushSyncOutcome(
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

    @Test
    fun stopDuringInFlightPushApplyKeepsDataStoreChoiceWithoutRollback() = runBlocking {
        val ctx = ApplicationProvider.getApplicationContext<Application>()
        val prefs = Prefs(ctx)
        prefs.clear()
        prefs.update { it.copy(notifyAttention = true, notifyTurnEnded = false, notifyScheduled = true, showContent = false) }

        val host = CoreHost(clock = { 20_000L }, monotonic = { 20_000L })
        val queue = Channel<PushWork>(Channel.UNLIMITED)
        val registration = PushRegistration(this)
        val persistedEffects = CopyOnWriteArrayList<PersistClientPrefsEffect>()
        val inFlightStarted = CompletableDeferred<Unit>()
        var foreground = true
        var failRetryableNext = false
        val allowRetryableOutcome = CompletableDeferred<Unit>()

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
                isForeground = { foreground },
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
                syncPush = { _, _, _, _, _ ->
                    if (failRetryableNext) {
                        allowRetryableOutcome.await()
                        PushSyncOutcome(
                            ok = false,
                            supported = true,
                            permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                            pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                            errorDetail = "transient",
                            retryable = true,
                        )
                    } else {
                        registration.runOnce {
                            inFlightStarted.complete(Unit)
                            awaitCancellation()
                        }
                    }
                },
            )
        }

        try {
            host.openSettings()
            host.settingsView.first { vm ->
                val n = vm.notifications
                n.notifyAttention && !n.notifyTurnEnded && n.notifyScheduled && !n.showContent &&
                    vm.appearance.theme != ThemePreference.THEME_PREFERENCE_UNSPECIFIED &&
                    vm.appearance.palette != PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED
            }
            val persistCountAfterHydrate = persistedEffects.size
            assertEquals("Hydrate must not emit write-back PersistClientPrefsEffect", 0, persistCountAfterHydrate)

            // 1. User toggles turnEnded=true; while registration is in flight, app goes to background (Push.stop()).
            host.reportNotificationPrefs(notifyTurnEnded = true, applyPush = true)
            inFlightStarted.await()
            prefs.settings.first { it.notifyTurnEnded }

            foreground = false
            host.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_BACKGROUND)
            host.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_STOP)
            registration.stop()

            val afterStop = host.settingsView.first { vm ->
                vm.notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED
            }.notifications
            assertTrue("Core view must preserve user's notifyTurnEnded=true on stop()", afterStop.notifyTurnEnded)
            assertTrue("DataStore must NOT roll back notifyTurnEnded when stop() interrupts push apply", prefs.settings.first().notifyTurnEnded)
            assertFalse(
                "No revert PersistClientPrefsEffect(op_id=0) may be emitted on stop()",
                persistedEffects.drop(persistCountAfterHydrate).any { it.pushApplyOpId == 0L },
            )

            // 2. Retryable failure arriving right after foreground turns false must also preserve user's toggle.
            failRetryableNext = true
            val persistCountBeforeRetryable = persistedEffects.size
            host.reportNotificationPrefs(notifyScheduled = false, applyPush = true)
            host.settingsView.first { vm ->
                vm.notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_REGISTERING
            }
            allowRetryableOutcome.complete(Unit)
            val afterRetryable = host.settingsView.first { vm ->
                vm.notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED
            }.notifications
            assertFalse("Core view must keep notifyScheduled=false on retryable failure while !foreground", afterRetryable.notifyScheduled)
            assertFalse("DataStore must keep notifyScheduled=false on retryable failure even while !foreground", prefs.settings.first().notifyScheduled)
            assertFalse(
                "No revert PersistClientPrefsEffect(op_id=0) may be emitted on retryable failure",
                persistedEffects.drop(persistCountBeforeRetryable).any { it.pushApplyOpId == 0L },
            )
        } finally {
            registration.close()
            queue.close()
            loopJob.cancel()
            host.close()
            prefs.clear()
        }
    }
}
