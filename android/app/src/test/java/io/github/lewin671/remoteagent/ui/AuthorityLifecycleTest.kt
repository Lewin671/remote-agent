package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.compose.LocalLifecycleOwner
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AuthorityLifecycleTest {
    @get:Rule val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule val ui = createComposeRule()

    @Test
    fun initialPairingStartsInForegroundOnceAndRetainsConsentOnResume() {
        val owner =
            object : LifecycleOwner {
                val registry = LifecycleRegistry(this)
                override val lifecycle: Lifecycle
                    get() = registry
            }
        var starts = 0
        ui.runOnUiThread { owner.registry.currentState = Lifecycle.State.CREATED }
        ui.setContent {
            CompositionLocalProvider(LocalLifecycleOwner provides owner) {
                AuthorityStartEffect(Unit) { starts++ }
            }
        }
        ui.runOnIdle { assertEquals("pairing started before its foreground scope", 0, starts) }
        ui.runOnIdle { owner.registry.currentState = Lifecycle.State.STARTED }
        ui.runOnIdle { assertEquals(1, starts) }
        ui.runOnIdle { owner.registry.currentState = Lifecycle.State.CREATED }
        ui.runOnIdle { owner.registry.currentState = Lifecycle.State.STARTED }
        ui.runOnIdle { assertEquals("resuming replaced the original pairing", 1, starts) }
    }
}
