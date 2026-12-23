package io.github.lewin671.remoteagent.push

import android.Manifest
import android.app.Application
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.app.ActivityOptionsCompat
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.data.Prefs
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AskPermissionTest {
    @get:Rule val ui = createComposeRule()

    /** Without the prompt a fresh install never gets the permission, and never registers for push. */
    @Test
    fun asksOncePerAccountAndRegistersOnlyWhenGranted() {
        val prefs = Prefs(ApplicationProvider.getApplicationContext())
        runBlocking { prefs.clear() }
        val asked = mutableListOf<Any?>()
        var answer = false
        val owner = object : ActivityResultRegistryOwner {
            override val activityResultRegistry = object : ActivityResultRegistry() {
                override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I, options: ActivityOptionsCompat?) {
                    asked += input
                    dispatchResult(requestCode, answer)
                }
            }
        }
        var granted = 0
        val account = mutableStateOf("first")
        ui.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                AskForNotifications(account.value, takeAsk = prefs::takeNotificationAsk, onGranted = { granted++ })
            }
        }
        ui.runOnIdle {
            assertEquals(listOf<Any?>(Manifest.permission.POST_NOTIFICATIONS), asked)
            assertEquals("declining must not register", 0, granted)
            account.value = "reopened"
        }
        ui.runOnIdle { assertEquals("the same account was asked again", 1, asked.size) }

        // Leaving the account clears its preferences: the next one is asked again.
        runBlocking { prefs.clear() }
        answer = true
        ui.runOnIdle { account.value = "second" }
        ui.runOnIdle {
            assertEquals(2, asked.size)
            assertEquals(1, granted)
        }
    }
}
