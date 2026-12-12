package io.github.lewin671.remoteagent.push

import android.app.Notification
import android.app.NotificationManager
import androidx.core.app.NotificationCompat
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SecurityNotifyDisplay
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.proto.NotifyKind
import io.github.lewin671.remoteagent.ui.messageTextForTest
import android.content.Intent
import io.github.lewin671.remoteagent.BackgroundRemoteLeaseManager
import io.github.lewin671.remoteagent.MainActivity
import io.github.lewin671.remoteagent.parseLaunchMachineStatus
import io.github.lewin671.remoteagent.parseLaunchSessionTarget
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf

@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class DisplayTest {
    @get:org.junit.Rule val batchCResources = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()

    @Test
    fun contentOnlyWhenTurnedOnAndUnlocked() {
        assertEquals(Notifier.Display(false, false, NotificationCompat.VISIBILITY_PRIVATE), Notifier.display(false, true, false, 35))
        // Locked: generic, whatever the lock screen settings.
        assertEquals(Notifier.Display(false, false, NotificationCompat.VISIBILITY_PRIVATE), Notifier.display(true, true, true, 35))
        // Unlocked: content, hidden from the lock screen altogether.
        assertEquals(Notifier.Display(true, true, NotificationCompat.VISIBILITY_SECRET), Notifier.display(true, true, false, 35))
        // Below API 31 buttons cannot require unlocking, so there are none.
        assertEquals(Notifier.Display(true, false, NotificationCompat.VISIBILITY_SECRET), Notifier.display(true, true, false, 30))
        // showDetailedByDefault (scheduled / disk): detailed without showContent, never approval buttons.
        assertEquals(Notifier.Display(true, false, NotificationCompat.VISIBILITY_SECRET), Notifier.display(false, true, false, 35, showDetailedByDefault = true))
        assertEquals(Notifier.Display(false, false, NotificationCompat.VISIBILITY_PRIVATE), Notifier.display(true, true, true, 35, showDetailedByDefault = true))
    }

    @Test
    fun approvalNotificationActionFollowsCoreCanAllowAndShowsFullBigText() {
        val context = RuntimeEnvironment.getApplication()
        Push.createChannels(context)
        fun show(canAllow: Boolean, bigText: String): Notification {
            val display = SecurityNotifyDisplay.newBuilder()
                .setValid(true)
                .setKind(NotifyKind.NOTIFY_KIND_ATTENTION)
                .setMachineId("m1")
                .setSessionId("s1")
                .setApprovalId("ap-1")
                .setSourceEventSeq(7L)
                .setCanAllow(canAllow)
                .setTitle(CoreText.newBuilder().setLiteral("请求运行命令"))
                .setBody(CoreText.newBuilder().setLiteral("go test ./..."))
                .setBigText(CoreText.newBuilder().setLiteral(bigText))
                .setFullGenericBody(CoreText.newBuilder().setLiteral("需要确认"))
                .build()
            Notifier.show(context, "s1", NotifyKind.NOTIFY_KIND_ATTENTION, display, showContent = true,
                copy = { messageTextForTest(it, "zh-CN") })
            return shadowOf(context.getSystemService(NotificationManager::class.java)).allNotifications.last()
        }

        val allowNotif = show(canAllow = true, bigText = "Run Go tests\ngo test ./...")
        assertEquals(listOf("拒绝", "允许"), allowNotif.actions.map { it.title.toString() })
        assertEquals("Run Go tests\ngo test ./...", allowNotif.extras.getCharSequence(Notification.EXTRA_BIG_TEXT).toString())

        val viewFullNotif = show(canAllow = false, bigText = "line1\nline2\nline3\nline4\nline5")
        assertEquals(
            listOf("拒绝", messageTextForTest(UiMessages.notificationsAndroidViewFullText(), "zh-CN")),
            viewFullNotif.actions.map { it.title.toString() },
        )
        assertEquals("line1\nline2\nline3\nline4\nline5", viewFullNotif.extras.getCharSequence(Notification.EXTRA_BIG_TEXT).toString())
    }

    @Test
    fun approvalRecordPruningUsesWorkManagerTagAndPreservesConcurrentRecords() {
        assertEquals("approval-ap-1", approvalWorkTagForRecordKey("s1:ap-1"))
        assertEquals("approval-ap:with:colon", approvalWorkTagForRecordKey("s1:ap:with:colon"))
        assertNull(approvalWorkTagForRecordKey("malformed"))
        assertNull(approvalWorkTagForRecordKey("s1:"))

        val queriedTags = mutableListOf<String>()
        val stale = staleApprovalRecordKeys(
            keys = setOf("s1:current", "s2:running", "s3:finished", "broken-key", "s4:"),
            currentKey = "s1:current",
        ) { tag ->
            queriedTags += tag
            tag != "approval-running"
        }

        assertEquals(setOf("approval-running", "approval-finished"), queriedTags.toSet())
        assertEquals(setOf("s3:finished", "broken-key", "s4:"), stale.toSet())
    }

    @Test
    fun backgroundRemoteLeaseRefCountsConcurrentWorkersAndForegroundTransitions() {
        var starts = 0
        var stops = 0
        val target = Any()
        val mgr = BackgroundRemoteLeaseManager<Any>(
            start = { starts++ },
            stop = { stops++ },
        )

        // Two concurrent background workers: start on 0->1, stop only on 1->0.
        val lease1 = mgr.acquire(target)
        val lease2 = mgr.acquire(target)
        assertEquals(1, starts)
        assertEquals(0, stops)
        assertEquals(2, mgr.activeCount(target))

        lease1.release()
        lease1.release() // idempotent
        assertEquals(0, stops)
        assertEquals(1, mgr.activeCount(target))

        lease2.release()
        assertEquals(1, stops)
        assertEquals(0, mgr.activeCount(target))

        // Background worker active while transitioning to foreground: release must NOT stop.
        val lease3 = mgr.acquire(target)
        assertEquals(2, starts)
        mgr.setForeground(true)
        lease3.release()
        assertEquals(1, stops)

        // Foreground worker active while entering background: stop deferred until worker releases.
        val lease4 = mgr.acquire(target)
        assertEquals(2, starts)
        mgr.onForegroundStop({ target })
        assertEquals(1, stops)
        lease4.release()
        assertEquals(2, stops)

        // Detached target never triggers stop on late release.
        val lease5 = mgr.acquire(target)
        assertEquals(3, starts)
        mgr.detach(target)
        lease5.release()
        assertEquals(2, stops)
    }

    @Test
    fun launchIntentParsersRejectBlankInvalidExtrasAndPreserveValidIds() {
        val blankSession = Intent().putExtra(MainActivity.EXTRA_SESSION, "   ")
        assertNull(parseLaunchSessionTarget(blankSession))

        val traversalSession = Intent().putExtra(MainActivity.EXTRA_SESSION, "..")
        assertNull(parseLaunchSessionTarget(traversalSession))

        val controlMachine = Intent().putExtra(Notifier.EXTRA_MACHINE_STATUS, "m1\n/settings")
        assertNull(parseLaunchMachineStatus(controlMachine))

        val blankMachine = Intent().putExtra(Notifier.EXTRA_MACHINE_STATUS, "")
        assertNull(parseLaunchMachineStatus(blankMachine))

        val validWithBlankApproval = Intent()
            .putExtra(MainActivity.EXTRA_SESSION, "s/1?x=2")
            .putExtra(Notifier.EXTRA_APPROVAL, "   ")
        val parsed = parseLaunchSessionTarget(validWithBlankApproval)
        assertEquals("s/1?x=2", parsed?.sessionId)
        assertNull(parsed?.approvalId)

        val validWithApproval = Intent()
            .putExtra(MainActivity.EXTRA_SESSION, "s-1")
            .putExtra(Notifier.EXTRA_APPROVAL, "a/2")
            .putExtra(Notifier.EXTRA_SCHEDULED, true)
            .putExtra(Notifier.EXTRA_SCHEDULE_SEQ, 9L)
        val parsed2 = parseLaunchSessionTarget(validWithApproval)
        assertEquals("s-1", parsed2?.sessionId)
        assertEquals("a/2", parsed2?.approvalId)
        assertTrue(parsed2?.scheduled == true)
        assertEquals(9L, parsed2?.scheduleSeq)
    }
}
