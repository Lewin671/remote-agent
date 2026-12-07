package io.github.lewin671.remoteagent.push

import android.app.Notification
import android.app.NotificationManager
import androidx.core.app.NotificationCompat
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SecurityNotifyDisplay
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.proto.NotifyKind
import io.github.lewin671.remoteagent.ui.messageTextForTest
import org.junit.Assert.assertEquals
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
}
