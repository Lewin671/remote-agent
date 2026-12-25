package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.PEER_PROTOCOL_VERSION
import io.github.lewin671.remoteagent.core.Release
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.proto.ClientUpdateStateEvent
import io.github.lewin671.remoteagent.core.proto.NotificationPermissionState
import io.github.lewin671.remoteagent.core.proto.PalettePreference
import io.github.lewin671.remoteagent.core.proto.PersistClientPrefsEffect
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.core.proto.RunningSendPreference
import io.github.lewin671.remoteagent.core.proto.ThemePreference
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.data.RunningSendMode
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
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

internal data class PushEnvSnapshot(
    val supported: Boolean,
    val permission: NotificationPermissionState,
    val pushState: PushRegistrationState,
    val errorDetail: String = "",
    val systemFix: Boolean = false,
)

internal sealed interface PushWork {
    data class Persist(val eff: PersistClientPrefsEffect) : PushWork
    data class Sync(val token: String? = null) : PushWork
}

/**
 * Bridges Core's Settings / Update / Prefs / Push effects to Android executors
 * ([Prefs], [Push], [Updater]) for the active [Remote].
 */
object SettingsExecutor {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var activeJob: Job? = null
    private var attachedCore: CoreHost? = null
    private var pushQueue: Channel<PushWork>? = null

    fun attach(app: RaApp, remote: Remote) {
        detach()
        val core = remote.coreHost
        attachedCore = core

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
            errorDetail = initEnv.errorDetail,
            hydrate = true,
            systemFix = initEnv.systemFix,
        )
        core.setAppearancePref(toThemePreference(initial.theme), hydrate = true)
        core.setPalettePref(toPalettePreference(initial.palette), hydrate = true)
        core.setRunningSendPref(initial.runningSendMode.toRunningSendPreference(), hydrate = true)

        for (work in queue) {
            when (work) {
                is PushWork.Persist -> {
                    val eff = work.eff
                    val before = prefs.settings.first()
                    // Core emits UNSPECIFIED before prefs hydrate; never clobber the user's saved choices.
                    val nextTheme = if (eff.theme == ThemePreference.THEME_PREFERENCE_UNSPECIFIED) before.theme else eff.theme.toThemeMode()
                    val nextPalette = if (eff.palette == PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED) before.palette else eff.palette.toPaletteId()
                    val nextRunningSend = if (eff.runningSendMode == RunningSendPreference.RUNNING_SEND_PREFERENCE_UNSPECIFIED) {
                        before.runningSendMode
                    } else {
                        eff.runningSendMode.toRunningSendMode()
                    }
                    val next = before.copy(
                        notifyAttention = eff.notifyAttention,
                        notifyTurnEnded = eff.notifyTurnEnded,
                        notifyScheduled = eff.notifyScheduled,
                        showContent = eff.showContent,
                        theme = nextTheme,
                        palette = nextPalette,
                        runningSendMode = nextRunningSend,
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
                        val env = if (outcome == null) snapshotEnv(next) else null
                        core.reportPushPrefsApplied(
                            opId = eff.pushApplyOpId,
                            ok = outcome?.ok ?: false,
                            supported = outcome?.supported ?: env!!.supported,
                            permission = outcome?.permission ?: env!!.permission,
                            pushState = outcome?.pushState ?: PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                            errorDetail = outcome?.errorDetail ?: env!!.errorDetail,
                            retryable = outcome?.retryable ?: true,
                            systemFix = outcome?.systemFix ?: env!!.systemFix,
                            noAction = outcome?.noAction ?: false,
                        )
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
                            errorDetail = outcome.errorDetail,
                            retryable = outcome.retryable && fg,
                            systemFix = outcome.systemFix,
                            noAction = outcome.noAction,
                        )
                    }
                }
            }
        }
    }

    private fun readPushEnv(app: RaApp, settings: AppSettings): PushEnvSnapshot {
        val supported = Push.available(app)
        val permission = Push.permissionState(app, supported)
        val gmsErr = if (supported) Push.gmsProblem(app) else null
        val pushState = Push.initialPushState(
            context = app,
            supported = supported,
            permission = permission,
            notifyAttention = settings.notifyAttention,
            notifyTurnEnded = settings.notifyTurnEnded,
            notifyScheduled = settings.notifyScheduled,
        )
        return PushEnvSnapshot(
            supported = supported,
            permission = permission,
            pushState = pushState,
            errorDetail = gmsErr.orEmpty(),
            systemFix = gmsErr != null,
        )
    }

    internal fun buildUpdateStateEvent(app: RaApp, state: UpdateState, check: UpdateCheck): ClientUpdateStateEvent {
        val b = ClientUpdateStateEvent.newBuilder()
            .setCurrentVersion(app.versionName)
            .setProtocolVersion(PEER_PROTOCOL_VERSION)
            .setChecking(check.running)
            .setCheckUpToDate(check.upToDate)
        fun fillRelease(r: Release) {
            b.setAvailableVersion(r.version)
                .setAvailableVersionCode(r.versionCode)
                .setAvailableProtocolVersion(r.protocol)
                .setTotalBytes(r.size)
        }
        when (state) {
            is UpdateState.Unknown -> Unit
            is UpdateState.Latest -> b.setLatest(true)
            is UpdateState.Available -> fillRelease(state.release)
            is UpdateState.Downloading -> {
                fillRelease(state.release)
                b.setDownloading(true).setDownloadedBytes(state.done)
            }
            is UpdateState.Ready -> {
                fillRelease(state.release)
                b.setDownloadedVersion(state.release.version)
            }
            is UpdateState.DownloadFailed -> {
                fillRelease(state.release)
                b.setDownloadError(state.error)
            }
        }
        if (check.error != null) b.setErrorMessage(check.error)
        return b.build()
    }
}

internal fun toThemePreference(mode: ThemeMode): ThemePreference = when (mode) {
    ThemeMode.SYSTEM -> ThemePreference.THEME_PREFERENCE_AUTO
    ThemeMode.LIGHT -> ThemePreference.THEME_PREFERENCE_LIGHT
    ThemeMode.DARK -> ThemePreference.THEME_PREFERENCE_DARK
}

internal fun ThemePreference.toThemeMode(): ThemeMode = when (this) {
    ThemePreference.THEME_PREFERENCE_LIGHT -> ThemeMode.LIGHT
    ThemePreference.THEME_PREFERENCE_DARK -> ThemeMode.DARK
    else -> ThemeMode.SYSTEM
}

internal fun toPalettePreference(palette: PaletteId): PalettePreference = when (palette) {
    PaletteId.MONO -> PalettePreference.PALETTE_PREFERENCE_MONO
    PaletteId.NAVY -> PalettePreference.PALETTE_PREFERENCE_NAVY
    PaletteId.TEAL -> PalettePreference.PALETTE_PREFERENCE_TEAL
    PaletteId.GREEN -> PalettePreference.PALETTE_PREFERENCE_GREEN
    PaletteId.WINE -> PalettePreference.PALETTE_PREFERENCE_WINE
}

internal fun PalettePreference.toPaletteId(): PaletteId = when (this) {
    PalettePreference.PALETTE_PREFERENCE_NAVY -> PaletteId.NAVY
    PalettePreference.PALETTE_PREFERENCE_TEAL -> PaletteId.TEAL
    PalettePreference.PALETTE_PREFERENCE_GREEN -> PaletteId.GREEN
    PalettePreference.PALETTE_PREFERENCE_WINE -> PaletteId.WINE
    else -> PaletteId.DEFAULT
}

private fun RunningSendMode.toRunningSendPreference(): RunningSendPreference = when (this) {
    RunningSendMode.QUEUE -> RunningSendPreference.RUNNING_SEND_PREFERENCE_QUEUE
    RunningSendMode.STEER -> RunningSendPreference.RUNNING_SEND_PREFERENCE_STEER
}

private fun RunningSendPreference.toRunningSendMode(): RunningSendMode = when (this) {
    RunningSendPreference.RUNNING_SEND_PREFERENCE_QUEUE -> RunningSendMode.QUEUE
    else -> RunningSendMode.STEER
}
