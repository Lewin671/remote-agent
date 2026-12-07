package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages

import io.github.lewin671.remoteagent.core.Release
import io.github.lewin671.remoteagent.update.UpdateCheck
import io.github.lewin671.remoteagent.update.UpdateState
import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class UpdateTextTest {
    @get:org.junit.Rule val batchCResources = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()
    private val release = Release("0.29.0", 82, 4, "remote-agent-v0.29.0.apk", "0".repeat(64), 5_976_883, "")

    @Test
    fun onlyThisAppsPackageOfThePromisedVersionGoesToTheInstaller() {
        val id = "io.github.lewin671.remoteagent"
        assertNull(io.github.lewin671.remoteagent.update.Updater.packageMismatch(id, id, 82, release))
        // Another app's package would be installed next to this one, unsigned by us.
        assertEquals(messageTextForTest(UiMessages.settingsAndroidTheDownloadedPackageIsNotRemoteAgent()), io.github.lewin671.remoteagent.update.Updater.packageMismatch(id, "$id.evil", 82, release))
        assertEquals(messageTextForTest(UiMessages.settingsAndroidTheDownloadedPackageIsNotRemoteAgent()), io.github.lewin671.remoteagent.update.Updater.packageMismatch(id, null, 82, release))
        assertEquals(messageTextForTest(UiMessages.settingsAndroidTheDownloadedPackageDoesNotMatchTheReleaseInformation()), io.github.lewin671.remoteagent.update.Updater.packageMismatch(id, id, 81, release))
    }

    @Test fun pendingInstallWaitsForCheckingAndNeverSwitchesToAnotherRelease() {
        val ready = UpdateState.Ready(release, File("ready.apk"))
        assertNull(readyForInstall(ready, UpdateCheck(running = true), release.versionCode))
        assertEquals(ready, readyForInstall(ready, UpdateCheck(upToDate = true), release.versionCode))
        assertEquals(ready, readyForInstall(ready, UpdateCheck(error = "连接超时"), release.versionCode))
        assertNull(readyForInstall(UpdateState.Available(release.copy(versionCode = 83)), UpdateCheck(), release.versionCode))
        assertNull(readyForInstall(ready.copy(release = release.copy(versionCode = 83)), UpdateCheck(), release.versionCode))
    }

}
