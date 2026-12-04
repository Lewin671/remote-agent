package io.github.lewin671.remoteagent.push

import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.ui.messageTextForTest
import java.io.IOException
import java.util.concurrent.ExecutionException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.*
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class RegistrationTest {
    @get:org.junit.Rule val batchCResources = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()

    @Test fun wrappedGoogleFailureHasAnActionableMessageAndRetryFlag() {
        val failure = tokenFailure(IOException(ExecutionException(IOException("SERVICE_NOT_AVAILABLE"))))
        assertTrue(failure.retry)
        assertTrue(failure.status.problem.contains("Google"))
        assertFalse(failure.status.problem.contains("java."))
        assertEquals(messageTextForTest(UiMessages.commonRetry()), failure.status.action)
        assertFalse(tokenFailure(ExecutionException(IOException("AUTHENTICATION_FAILED"))).retry)
        assertFalse(tokenFailure(IOException("MISSING_INSTANCEID_SERVICE")).retry)
    }

    @Test fun singleAttemptRunsOnceAndStopCancelsInFlightWork() = runTest {
        val registration = PushRegistration(backgroundScope)
        var attempts = 0
        val res = registration.runOnce {
            attempts++
            tokenFailure(IOException("SERVICE_NOT_AVAILABLE"))
        }
        assertEquals(1, attempts)
        assertNotNull(res)
        assertTrue(res!!.retry)

        val cancelled = CompletableDeferred<Unit>()
        val inFlight = async {
            registration.runOnce {
                try {
                    awaitCancellation()
                } finally {
                    cancelled.complete(Unit)
                }
            }
        }
        runCurrent()
        registration.stop()
        runCurrent()
        assertTrue(cancelled.isCompleted)
        assertNull(inFlight.await())
    }

    @Test fun anAccountBeingRemovedIsNotRegisteredAgainUntilAnotherIsInUse() = runTest {
        val registration = PushRegistration(backgroundScope)
        val cancelled = CompletableDeferred<Unit>()
        val inFlight = async {
            registration.runOnce {
                try {
                    awaitCancellation()
                } finally {
                    cancelled.complete(Unit)
                }
            }
        }
        runCurrent()
        // Logout: what was on its way stops, and a network callback or a return to the foreground meanwhile starts nothing.
        registration.close()
        runCurrent()
        assertTrue(cancelled.isCompleted)
        assertNull(inFlight.await())

        var attempts = 0
        assertNull(registration.runOnce { attempts++; PushAttempt(PushStatus()) })
        assertEquals(0, attempts)

        // The next account registers as usual.
        registration.open()
        assertNotNull(registration.runOnce { attempts++; PushAttempt(PushStatus()) })
        assertEquals(1, attempts)
    }
}
