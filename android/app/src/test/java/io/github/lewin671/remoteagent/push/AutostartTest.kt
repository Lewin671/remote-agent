package io.github.lewin671.remoteagent.push

import android.app.AppOpsManager
import android.app.Application
import android.os.Process
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowBuild

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AutostartTest {
    /** A failed lookup answers "not off", so losing the hidden method would hide the notice for good. */
    @Test
    fun readsTheSwitchOnXiaomiPhonesOnly() {
        val context = ApplicationProvider.getApplicationContext<Application>()
        val ops = shadowOf(context.getSystemService(AppOpsManager::class.java))
        for ((maker, mode, off) in listOf(
            Triple("Xiaomi", AppOpsManager.MODE_IGNORED, true),
            Triple("Xiaomi", AppOpsManager.MODE_ALLOWED, false),
            Triple("Google", AppOpsManager.MODE_IGNORED, false),
        )) {
            ShadowBuild.setManufacturer(maker)
            ops.setMode(Autostart.OP_AUTO_START, Process.myUid(), context.packageName, mode)
            assertEquals("$maker mode=$mode", off, Autostart.isOff(context))
        }
    }
}
