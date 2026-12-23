package io.github.lewin671.remoteagent.push

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import android.util.Log
import androidx.core.content.ContextCompat
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailabilityLight
import com.google.firebase.FirebaseApp
import com.google.firebase.messaging.FirebaseMessaging
import io.github.lewin671.remoteagent.R
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.NotificationPermissionState
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.proto.NotifyKind
import io.github.lewin671.remoteagent.proto.PushType
import io.github.lewin671.remoteagent.ui.sessionText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

internal data class PushSyncOutcome(
    val ok: Boolean,
    val supported: Boolean,
    val permission: NotificationPermissionState,
    val pushState: PushRegistrationState,
    val errorDetail: String = "",
    val retryable: Boolean = false,
    val systemFix: Boolean = false,
    val noAction: Boolean = false,
)

/**
 * Push notifications through FCM (architecture §15). The app registers its
 * FCM token with the server; pushes carry the daemon's content sealed with
 * the notify key, decrypted here in the background. Without a Firebase
 * configuration in the build, push is off and the app says so.
 */
object Push {
    const val CHANNEL_ATTENTION = "attention"
    const val CHANNEL_TURN = "turn"
    const val CHANNEL_SCHEDULED = "scheduled"
    private const val TAG = "remote-agent"

    private val registration by lazy { PushRegistration(RaApp.instance.scope) }

    fun stop() = registration.stop()

    /** The account is leaving: nothing registers until the next one is in use ([open]). */
    fun close() {
        registration.close()
    }

    fun open() {
        registration.open()
    }

    fun createChannels(context: Context, copy: io.github.lewin671.remoteagent.core.MessageResolver = { io.github.lewin671.remoteagent.ui.resolveUiMessage(context, it) }) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_ATTENTION, copy(UiMessages.settingsWhenINeedToAct()), NotificationManager.IMPORTANCE_HIGH).apply {
            description = copy(UiMessages.notificationsAndroidApprovalsQuestionsPlansAndTerminalPrompts())
            lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
        })
        nm.createNotificationChannel(NotificationChannel(CHANNEL_SCHEDULED, copy(UiMessages.settingsScheduledTaskResults()), NotificationManager.IMPORTANCE_DEFAULT).apply {
            lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
        })
        nm.createNotificationChannel(NotificationChannel(CHANNEL_TURN, copy(UiMessages.settingsWhenATurnEnds()), NotificationManager.IMPORTANCE_DEFAULT).apply {
            lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
        })
    }

    fun available(context: Context): Boolean = context.resources.getBoolean(R.bool.push_enabled) && FirebaseApp.getApps(context).isNotEmpty()

    fun permitted(context: Context): Boolean =
        Build.VERSION.SDK_INT < 33 || ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    /**
     * Whether to show the system's permission prompt now. Since Android 13 a fresh install starts
     * without the permission, so an app that never asks never registers. Phones where push cannot
     * work anyway are left alone.
     */
    internal fun shouldAsk(context: Context): Boolean =
        !permitted(context) && available(context) && gmsProblem(context) == null

    internal fun permissionState(context: Context, supported: Boolean): NotificationPermissionState {
        if (!supported) return NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_UNSUPPORTED
        return if (permitted(context)) {
            NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED
        } else {
            NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_DENIED
        }
    }

    internal fun gmsProblem(context: Context): String? {
        val gms = GoogleApiAvailabilityLight.getInstance().isGooglePlayServicesAvailable(context)
        if (gms == ConnectionResult.SUCCESS) return null
        return when (gms) {
            ConnectionResult.SERVICE_MISSING -> sessionText(UiMessages.notificationsAndroidGooglePlayServicesAreNotInstalledPushIsUnavailable())
            ConnectionResult.SERVICE_DISABLED -> sessionText(UiMessages.notificationsAndroidGooglePlayServicesAreDisabledPushIsUnavailable())
            ConnectionResult.SERVICE_VERSION_UPDATE_REQUIRED -> sessionText(UiMessages.notificationsAndroidGooglePlayServicesNeedAnUpdatePushIsUnavailable())
            ConnectionResult.SERVICE_UPDATING -> sessionText(UiMessages.notificationsAndroidGooglePlayServicesAreUpdatingBackgroundAlertsAreTemporarilyUnavailable())
            else -> sessionText(UiMessages.notificationsAndroidGooglePlayServicesAreUnavailablePushIsUnavailable())
        }
    }

    internal fun initialPushState(
        context: Context,
        supported: Boolean,
        permission: NotificationPermissionState,
        notifyAttention: Boolean,
        notifyTurnEnded: Boolean,
        notifyScheduled: Boolean,
    ): PushRegistrationState {
        if (!supported || permission != NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED) {
            return PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED
        }
        if (gmsProblem(context) != null) return PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED
        val anyEnabled = notifyAttention || notifyTurnEnded || notifyScheduled
        return if (anyEnabled) PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE else PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED
    }

    private suspend fun fcmToken(): String = suspendCancellableCoroutine { c ->
        FirebaseMessaging.getInstance().token.addOnCompleteListener { t ->
            if (!c.isActive) return@addOnCompleteListener
            if (t.isSuccessful) c.resume(t.result) else c.resumeWithException(t.exception ?: Exception("FCM token unavailable"))
        }
    }

    /**
     * Executes a single FCM registration attempt for the given notification preferences.
     * Retry backoff is owned by Core (`TIMER_KIND_PUSH_RETRY`); callers report the returned
     * [PushSyncOutcome] back via `CoreHost.reportPushPrefsApplied`.
     */
    internal suspend fun syncOnce(
        context: Context,
        remote: Remote,
        notifyAttention: Boolean,
        notifyTurnEnded: Boolean,
        notifyScheduled: Boolean,
        token: String? = null,
        autoRetryHint: Boolean = true,
    ): PushSyncOutcome? = registration.runOnce {
        attempt(context, remote, notifyAttention, notifyTurnEnded, notifyScheduled, token, autoRetryHint)
    }

    private suspend fun attempt(
        context: Context,
        remote: Remote,
        notifyAttention: Boolean,
        notifyTurnEnded: Boolean,
        notifyScheduled: Boolean,
        token: String?,
        autoRetryHint: Boolean,
    ): PushSyncOutcome {
        val supported = available(context)
        val permission = permissionState(context, supported)
        try {
            if (!supported) {
                return PushSyncOutcome(
                    ok = false,
                    supported = false,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_UNSUPPORTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED,
                    errorDetail = sessionText(UiMessages.notificationsAndroidBackgroundPushIsDisabledInThisBuild()),
                    noAction = true,
                )
            }
            val kinds = buildList {
                if (notifyAttention) add(NotifyKind.NOTIFY_KIND_ATTENTION)
                if (notifyTurnEnded) add(NotifyKind.NOTIFY_KIND_TURN_ENDED)
                add(NotifyKind.NOTIFY_KIND_SECURITY)
                if (notifyScheduled) add(NotifyKind.NOTIFY_KIND_SCHEDULED)
            }
            val gms = GoogleApiAvailabilityLight.getInstance().isGooglePlayServicesAvailable(context)
            val gmsErr = gmsProblem(context)
            if (gmsErr != null) {
                return PushSyncOutcome(
                    ok = false,
                    supported = true,
                    permission = permission,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    errorDetail = gmsErr,
                    retryable = gms == ConnectionResult.SERVICE_UPDATING,
                    systemFix = true,
                )
            }
            if (!permitted(context)) {
                return PushSyncOutcome(
                    ok = false,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_DENIED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED,
                )
            }
            val fcm = try {
                token ?: fcmToken()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val failure = tokenFailure(e)
                return PushSyncOutcome(
                    ok = false,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    errorDetail = failure.status.problem,
                    retryable = failure.retry,
                )
            }
            val enabled = remote.setPushTarget(PushType.PUSH_TYPE_FCM, fcm, kinds)

            // Only the length: the token identifies this phone to FCM.
            Log.i(TAG, "push registered, token length ${fcm.length}")
            return if (enabled) {
                val anyEnabled = notifyAttention || notifyTurnEnded || notifyScheduled
                PushSyncOutcome(
                    ok = true,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = if (anyEnabled) PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE else PushRegistrationState.PUSH_REGISTRATION_STATE_DISABLED,
                )
            } else {
                PushSyncOutcome(
                    ok = false,
                    supported = true,
                    permission = NotificationPermissionState.NOTIFICATION_PERMISSION_STATE_GRANTED,
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    errorDetail = sessionText(UiMessages.notificationsAndroidTheServerHasNotConfiguredFcmPushIsUnavailable()),
                    noAction = true,
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            val retry = e is java.io.IOException ||
                (e is io.github.lewin671.remoteagent.core.PushRpcException && e.retryable)
            val problem = when {
                retry && autoRetryHint -> sessionText(UiMessages.notificationsAndroidCouldNotSyncTheNotificationSubscriptionRetryingAutomatically())
                retry -> sessionText(UiMessages.notificationsAndroidCouldNotSyncTheNotificationSubscriptionRetry())
                else -> sessionText(UiMessages.notificationsAndroidTheServerCouldNotSaveTheNotificationSubscriptionRetry())
            }
            return PushSyncOutcome(
                ok = false,
                supported = true,
                permission = permission,
                pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                errorDetail = problem,
                retryable = retry,
            )
        }
    }

    /** What the banner's button does. */
    fun fix(context: Context, remote: Remote) {
        val gms = GoogleApiAvailabilityLight.getInstance()
        val code = gms.isGooglePlayServicesAvailable(context)
        if (available(context) && code != ConnectionResult.SUCCESS) {
            val intent = if (gms.isUserResolvableError(code)) gms.getErrorResolutionIntent(context, code, null) else null
            try {
                if (intent != null) context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                else remote.coreHost.reportNotificationPrefs(applyPush = true)
            } catch (e: ActivityNotFoundException) {
                remote.coreHost.reportPushPrefsApplied(
                    opId = 0L,
                    ok = false,
                    supported = true,
                    permission = permissionState(context, supported = true),
                    pushState = PushRegistrationState.PUSH_REGISTRATION_STATE_FAILED,
                    errorDetail = sessionText(UiMessages.notificationsAndroidInstallUpdateOrEnableGooglePlayServicesInSystemSettings()),
                )
            }
        } else if (!permitted(context)) {
            context.startActivity(
                Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        } else {
            remote.coreHost.reportNotificationPrefs(applyPush = true)
        }
    }
}
