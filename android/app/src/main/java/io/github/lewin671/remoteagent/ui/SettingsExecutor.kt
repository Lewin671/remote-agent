package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.PEER_PROTOCOL_VERSION
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.proto.ClientUpdateStateEvent
import io.github.lewin671.remoteagent.core.proto.NotificationPermissionState
import io.github.lewin671.remoteagent.core.proto.PersistClientPrefsEffect
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.core.proto.ThemePreference
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.data.Settings as AppSettings
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.push.Push
import io.github.lewin671.remoteagent.push.PushSyncOutcome
import io.github.lewin671.remoteagent.update.UpdateCheck
import io.github.lewin671.remoteagent.update.UpdateState
import io.github.lewin671.remoteagent.update.Updater
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

/** State of an in-flight or failed client rename effect for [ClientScreen]. */
data class RenameClientUiState(
    val savingDeviceId: String? = null,
    val error: String = "",
)

internal data class PushEnvSnapshot(
    val supported: Boolean,
    val permission: NotificationPermissionState,
    val pushState: PushRegistrationState,
)

internal sealed interface PushWork {
    data class Persist(val eff: PersistClientPrefsEffect) : PushWork
    data class Sync(val token: String? = null) : PushWork
}

/**
 * Bridges Core's Settings / Update / Prefs / Push / Client Rename effects to Android executors
 * ([Prefs], [Push], [Updater], [Remote.renameDevice]) for the active [Remote].
 */
object SettingsExecutor {
    private val _renameState = MutableStateFlow(RenameClientUiState())
    val renameState: StateFlow<RenameClientUiState> = _renameState.asStateFlow()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var activeJob: Job? = null
    private var attachedCore: CoreHost? = null
    private var pushQueue: Channel<PushWork>? = null

    fun attach(app: RaApp, remote: Remote) {
        detach()
        val core = remote.coreHost
        attachedCore = core
        _renameState.value = RenameClientUiState()

        core.onCheckUpdates = {
            Updater.check(app, manual = true)
        }

        val queue = Channel<PushWork>(Channel.UNLIMITED)
        pushQueue = queue

        core.onPersistClientPrefs = { eff ->
            queue.trySend(PushWork.Persist(eff))
        }
        core.onSyncPushSubscription = {
            queue.trySend(PushWork.Sync())
        }

        activeJob = scope.launch {
            launch {
                runPushPrefsLoop(
                    core = core,
                    prefs = app.prefs,
                    queue = queue,
                    isForeground = { app.isForeground },
                    snapshotEnv = { settings -> readPushEnv(app, settings) },
                    syncPush = { a, t, s, tok, retryHint -> Push.syncOnce(app, remote, a, t, s, tok, retryHint) },
                )
            }

            launch {
                core.renameClientEvents.collect { eff ->
                    _renameState.value = RenameClientUiState(savingDeviceId = eff.deviceId, error = "")
                    try {
                        remote.renameDevice(eff.deviceId, eff.name)
                        _renameState.value = RenameClientUiState()
                    } catch (e: kotlinx.coroutines.CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        _renameState.value = RenameClientUiState(error = displayError(e))
                    }
                }
            }

            launch {
                combine(Updater.state, Updater.checking) { state, check -> state to check }
                    .collect { (state, check) ->
                        core.reportClientUpdateState(buildUpdateStateEvent(app, state, check))
                    }
            }
        }
    }

    /** Enqueues a single-shot FCM token sync (e.g. from [FirebaseMessagingService.onNewToken]). */
    fun syncPushToken(token: String) {
        pushQueue?.trySend(PushWork.Sync(token))
    }

    fun detach() {
        attachedCore?.let { core ->
            core.onCheckUpdates = {}
            core.onPersistClientPrefs = {}
            core.onSyncPushSubscription = {}
        }
        attachedCore = null
        pushQueue?.close()
        pushQueue = null
        activeJob?.cancel()
        activeJob = null
        _renameState.value = RenameClientUiState()
    }

    fun clearRenameError() {
        if (_renameState.value.error.isNotEmpty()) {
            _renameState.value = _renameState.value.copy(error = "")
        }
    }

    internal suspend fun runPushPrefsLoop(
        core: CoreHost,
        prefs: Prefs,
        queue: Channel<PushWork>,
        isForeground: () -> Boolean,
        snapshotEnv: (AppSettings) -> PushEnvSnapshot,
        syncPush: suspend (notifyAttention: Boolean, notifyTurnEnded: Boolean, notifyScheduled: Boolean, token: String?, autoRetryHint: Boolean) -> PushSyncOutcome?,
    ) {
        val initial = prefs.settings.first()
        val initEnv = snapshotEnv(initial)
        // Hydrate notifications first so subsequent setAppearancePref does not bounce
        // Core's default notification toggles back into DataStore.
        core.reportNotificationPrefs(
            supported = initEnv.supported,
            permission = initEnv.permission,
            pushState = initEnv.pushState,
            notifyAttention = initial.notifyAttention,
            notifyTurnEnded = initial.notifyTurnEnded,
            notifyScheduled = initial.notifyScheduled,
            showContent = initial.showContent,
            errorDetail = "",
            hydrate = true,
        )
        core.setAppearancePref(initial.theme.toThemePreference())

        for (work in queue) {
            when (work) {
                is PushWork.Persist -> {
                    val eff = work.eff
                    val before = prefs.settings.first()
                    // Core emits UNSPECIFIED before setAppearancePref arrives; never clobber the user's saved theme.
                    val nextTheme = if (eff.theme == ThemePreference.THEME_PREFERENCE_UNSPECIFIED) before.theme else eff.theme.toThemeMode()
                    val next = before.copy(
                        notifyAttention = eff.notifyAttention,
                        notifyTurnEnded = eff.notifyTurnEnded,
                        notifyScheduled = eff.notifyScheduled,
                        showContent = eff.showContent,
                        theme = nextTheme,
                    )
                    if (next != before) {
                        prefs.update { next }
                    }
                    if (eff.pushApplyOpId > 0L) {
                        val fg = isForeground()
                        val outcome = syncPush(
                            eff.notifyAttention,
                            eff.notifyTurnEnded,
                            eff.notifyScheduled,
                            null,
                            fg,
                        )
                        if (outcome != null) {
                            core.reportPushPrefsApplied(
                                opId = eff.pushApplyOpId,
                                ok = outcome.ok,
                                supported = outcome.supported,
                                permission = outcome.permission,
                                pushState = outcome.pushState,
                                errorDetail = "",
                                retryable = outcome.retryable && fg,
                            )
                        } else {
                            val env = snapshotEnv(next)
                            core.reportPushPrefsApplied(
                                opId = eff.pushApplyOpId,
                                ok = false,
                                supported = env.supported,
                                permission = env.permission,
                                pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                                errorDetail = "",
                                retryable = false,
                            )
                        }
                    }
                }
                is PushWork.Sync -> {
                    val current = prefs.settings.first()
                    val fg = isForeground()
                    val outcome = syncPush(
                        current.notifyAttention,
                        current.notifyTurnEnded,
                        current.notifyScheduled,
                        work.token,
                        fg,
                    )
                    if (outcome != null) {
                        core.reportPushPrefsApplied(
                            opId = 0L,
                            ok = outcome.ok,
                            supported = outcome.supported,
                            permission = outcome.permission,
                            pushState = outcome.pushState,
                            errorDetail = "",
                            retryable = outcome.retryable && fg,
                        )
                    }
                }
            }
        }
    }

    private fun readPushEnv(app: RaApp, settings: AppSettings): PushEnvSnapshot {
        val supported = Push.available(app)
        val permission = Push.permissionState(app, supported)
        val pushState = Push.initialPushState(
            context = app,
            supported = supported,
            permission = permission,
            notifyAttention = settings.notifyAttention,
            notifyTurnEnded = settings.notifyTurnEnded,
            notifyScheduled = settings.notifyScheduled,
        )
        return PushEnvSnapshot(supported = supported, permission = permission, pushState = pushState)
    }

    private fun buildUpdateStateEvent(app: RaApp, state: UpdateState, check: UpdateCheck): ClientUpdateStateEvent {
        val b = ClientUpdateStateEvent.newBuilder()
            .setCurrentVersion(app.versionName)
            .setProtocolVersion(PEER_PROTOCOL_VERSION)
            .setChannel(if (Updater.enabled(app)) "stable" else "dev")
            .setChecking(check.running)
        when (state) {
            is UpdateState.Available -> b.setAvailableVersion(state.release.version)
            is UpdateState.Downloading -> {
                b.setAvailableVersion(state.release.version)
                val total = state.release.size
                val pct = if (total > 0L) ((state.done * 100.0) / total).roundToInt().coerceIn(0, 100) else 0
                b.setDownloadProgressPercent(pct)
            }
            is UpdateState.Ready -> {
                b.setAvailableVersion(state.release.version)
                b.setDownloadedVersion(state.release.version)
            }
            is UpdateState.DownloadFailed -> {
                b.setAvailableVersion(state.release.version)
                b.setErrorMessage(state.error)
            }
            is UpdateState.Latest, UpdateState.Unknown -> {}
        }
        if (check.error != null) b.setErrorMessage(check.error)
        return b.build()
    }
}

private fun ThemeMode.toThemePreference(): ThemePreference = when (this) {
    ThemeMode.SYSTEM -> ThemePreference.THEME_PREFERENCE_AUTO
    ThemeMode.LIGHT -> ThemePreference.THEME_PREFERENCE_LIGHT
    ThemeMode.DARK -> ThemePreference.THEME_PREFERENCE_DARK
}

private fun ThemePreference.toThemeMode(): ThemeMode = when (this) {
    ThemePreference.THEME_PREFERENCE_LIGHT -> ThemeMode.LIGHT
    ThemePreference.THEME_PREFERENCE_DARK -> ThemeMode.DARK
    else -> ThemeMode.SYSTEM
}
