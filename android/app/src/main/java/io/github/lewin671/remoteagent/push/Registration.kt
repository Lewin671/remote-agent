package io.github.lewin671.remoteagent.push

import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.ui.sessionText
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.ensureActive
import kotlin.coroutines.coroutineContext

/** Whether push works, and what the user can do about it. */
data class PushStatus(val problem: String = "", val action: String = "")

internal data class PushAttempt(val status: PushStatus, val retry: Boolean = false)

/**
 * Single-attempt execution gate for FCM push registration.
 * Retry backoff (30s→300s) and scheduling live in `clientcore` (`TIMER_KIND_PUSH_RETRY`);
 * this gate only ensures at most one platform attempt runs at a time and cancels/blocks work
 * while backgrounded ([stop]) or removing an account ([close]).
 */
internal class PushRegistration(private val scope: CoroutineScope) {
    private val lock = Any()
    private var job: Job? = null
    private var closed = false

    suspend fun <T> runOnce(attempt: suspend () -> T): T? {
        val deferred = synchronized(lock) {
            if (closed) return null
            job?.cancel()
            scope.async { attempt() }.also { job = it }
        }
        return try {
            val result = deferred.await()
            coroutineContext.ensureActive()
            synchronized(lock) {
                if (closed) return null
                if (job === deferred) job = null
            }
            result
        } catch (e: CancellationException) {
            // Re-throw caller cancellation; return null if only this attempt was cancelled by stop()/close()/supersede.
            coroutineContext.ensureActive()
            null
        }
    }

    fun stop() {
        synchronized(lock) {
            job?.cancel()
            job = null
        }
    }

    /**
     * Stops, and refuses every request until [open]: the account is being
     * removed, and whatever still holds it (a network callback, a return to
     * the foreground, a new token) must not register it again.
     */
    fun close() {
        synchronized(lock) {
            closed = true
            job?.cancel()
            job = null
        }
    }

    /** An account is in use again. */
    fun open() {
        synchronized(lock) {
            closed = false
        }
    }
}

/** Inspect causes: Firebase wraps IO failures in ExecutionException. */
internal fun tokenFailure(error: Throwable): PushAttempt {
    val codes = generateSequence(error) { it.cause }.take(16).mapNotNull { it.message }.toSet()
    val permanent = codes.any { it in setOf("AUTHENTICATION_FAILED", "FIS_AUTH_ERROR", "INVALID_PARAMETERS") }
    val missing = "MISSING_INSTANCEID_SERVICE" in codes
    return when {
        missing -> PushAttempt(PushStatus(sessionText(UiMessages.notificationsAndroidGooglePlayServicesAreUnavailableInstallOrEnableThemThen()), sessionText(UiMessages.commonRetry())))
        permanent -> PushAttempt(PushStatus(sessionText(UiMessages.notificationsAndroidGooglePushRegistrationCouldNotBeVerifiedCheckGooglePlay()), sessionText(UiMessages.commonRetry())))
        else -> PushAttempt(PushStatus(sessionText(UiMessages.notificationsAndroidCannotReachGooglePushServicesRetryingAutomaticallyCheckYourNetwork()), sessionText(UiMessages.commonRetry())), retry = true)
    }
}
