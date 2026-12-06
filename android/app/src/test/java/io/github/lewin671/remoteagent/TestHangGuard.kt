package io.github.lewin671.remoteagent

import androidx.compose.ui.test.junit4.ComposeTestRule
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import org.junit.rules.TestRule
import org.junit.runners.model.Statement
import org.robolectric.shadows.ShadowLooper

/**
 * Per-test hang guard (120 s) that runs the test on the caller thread so
 * Robolectric's main-Looper thread affinity stays intact. Distinct from a
 * wall-clock timing assertion: it only fires when a test waits forever,
 * interrupting the test thread and dumping its stack trace.
 */
fun hangGuard(timeoutSeconds: Long = 120L): TestRule = TestRule { base, description ->
    object : Statement() {
        override fun evaluate() {
            val testThread = Thread.currentThread()
            val timedOut = AtomicBoolean(false)
            val stuckTrace = AtomicReference("")
            val timer = Executors.newSingleThreadScheduledExecutor { r ->
                Thread(r, "test-hang-guard").apply { isDaemon = true }
            }
            // Keep interrupting once a second after the deadline: a test that swallows the
            // first interrupt (or teardown that waits again) must not hang forever.
            val future = timer.scheduleWithFixedDelay({
                if (timedOut.compareAndSet(false, true)) {
                    stuckTrace.set(testThread.stackTrace.joinToString("\n    at "))
                }
                testThread.interrupt()
            }, timeoutSeconds, 1, TimeUnit.SECONDS)
            try {
                base.evaluate()
                if (timedOut.get()) {
                    throw AssertionError(
                        "${description.displayName} hung for ${timeoutSeconds}s\n    at ${stuckTrace.get()}",
                    )
                }
            } catch (t: Throwable) {
                if (timedOut.get()) {
                    throw AssertionError(
                        "${description.displayName} hung for ${timeoutSeconds}s\n    at ${stuckTrace.get()}",
                        t,
                    )
                }
                throw t
            } finally {
                future.cancel(false)
                timer.shutdownNow()
                Thread.interrupted()
            }
        }
    }
}

/**
 * Pumps Compose's virtual clock and Android's main Looper until [condition] holds.
 * No short wall-clock cutoff: a real hang is caught by the class-level [hangGuard].
 */
fun awaitUiCondition(ui: ComposeTestRule, condition: () -> Boolean) {
    while (!condition()) {
        if (Thread.interrupted()) throw InterruptedException("Interrupted while awaiting UI condition")
        ui.mainClock.advanceTimeByFrame()
        ui.waitForIdle()
        ShadowLooper.idleMainLooper()
        if (!condition()) Thread.yield()
    }
}
