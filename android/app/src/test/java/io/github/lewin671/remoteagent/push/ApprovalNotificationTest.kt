package io.github.lewin671.remoteagent.push

import android.app.Application
import android.app.NotificationManager
import io.github.lewin671.remoteagent.MainActivity
import io.github.lewin671.remoteagent.core.proto.SecurityNotifyDisplay
import io.github.lewin671.remoteagent.core.proto.SessionApprovalDockView
import io.github.lewin671.remoteagent.core.proto.SessionCommandState
import io.github.lewin671.remoteagent.core.proto.SessionCommandStatus
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionDockView
import io.github.lewin671.remoteagent.core.proto.SessionTimelineView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.proto.NotifyKind
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class ApprovalNotificationTest {
    @get:org.junit.Rule
    val batchCResources = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()

    private fun sessionVm(
        loaded: Boolean,
        approvalId: String? = null,
        status: SessionCommandStatus = SessionCommandStatus.SESSION_COMMAND_STATUS_IDLE,
    ): SessionViewModel {
        val b = SessionViewModel.newBuilder()
            .setTimeline(SessionTimelineView.newBuilder().setLoaded(loaded))
        if (approvalId != null) {
            b.setDock(
                SessionDockView.newBuilder()
                    .setHasItem(true)
                    .setKind(SessionDockKind.SESSION_DOCK_KIND_APPROVAL)
                    .setApproval(SessionApprovalDockView.newBuilder().setApprovalId(approvalId))
                    .setCommand(SessionCommandState.newBuilder().setStatus(status)),
            )
        }
        return b.build()
    }

    @Test
    fun initialViewTimesOutWhenTimelineUnloadedAndOnlyDifferentApprovalPresent() = runBlocking {
        val flow = MutableStateFlow(sessionVm(loaded = false, approvalId = "other-approval"))
        val initial = awaitApprovalInitialView(flow, approvalId = "target-approval", timeoutMs = 80L)
        assertNull("Unloaded view with a different approval must not satisfy initial wait", initial)

        flow.value = sessionVm(loaded = false, approvalId = "target-approval")
        val matched = awaitApprovalInitialView(flow, approvalId = "target-approval", timeoutMs = 500L)
        assertNotNull("Matching approval satisfies initial wait even before full timeline load", matched)
    }

    @Test
    fun settlementDoesNotConfirmUnloadedAbsenceBeforePendingIsObserved() = runBlocking {
        // Starts unloaded without matching approval: must NOT immediately settle as confirmed.
        val flow = MutableStateFlow(sessionVm(loaded = false, approvalId = null))
        val waiter = async { awaitApprovalSettlement(flow, approvalId = "ap-1", timeoutMs = 500L) }
        delay(60L)
        assertEquals("Unloaded absence without observed pending must keep waiting", false, waiter.isCompleted)

        // Transitioning through PENDING and then disappearing confirms resolution.
        flow.value = sessionVm(loaded = false, approvalId = "ap-1", status = SessionCommandStatus.SESSION_COMMAND_STATUS_PENDING)
        delay(20L)
        assertEquals("PENDING state must keep waiting", false, waiter.isCompleted)

        flow.value = sessionVm(loaded = false, approvalId = null)
        val settled = waiter.await()
        assertNotNull("Removal after observing PENDING confirms settlement", settled)
        assertEquals(false, settled!!.hasMatchingApproval("ap-1"))
    }

    @Test
    fun settlementConfirmsImmediatelyWhenTimelineIsLoadedAndApprovalIsGone() = runBlocking {
        val flow = MutableStateFlow(sessionVm(loaded = true, approvalId = null))
        val settled = awaitApprovalSettlement(flow, approvalId = "ap-1", timeoutMs = 500L)
        assertNotNull(settled)
        assertEquals(true, settled!!.timeline.loaded)
        assertEquals(false, settled.hasMatchingApproval("ap-1"))
    }

    @Test
    fun collidingApprovalNotificationIdsKeepDistinctPendingIntentsAndExtras() {
        val context = RuntimeEnvironment.getApplication()
        Push.createChannels(context)
        val manager = context.getSystemService(NotificationManager::class.java)

        // "Aa" and "BB" share the exact same Java String.hashCode() (2112), forcing colliding nid values.
        val firstApproval = "Aa"
        val secondApproval = "BB"
        assertEquals(Notifier.id("sess-1", firstApproval), Notifier.id("sess-2", secondApproval))

        fun approvalDisplay(session: String, approval: String, canAllow: Boolean) =
            SecurityNotifyDisplay.newBuilder()
                .setValid(true)
                .setKind(NotifyKind.NOTIFY_KIND_ATTENTION)
                .setMachineId("m-1")
                .setSessionId(session)
                .setApprovalId(approval)
                .setSourceEventSeq(42L)
                .setDeadlineMs(System.currentTimeMillis() + 60_000L)
                .setCanAllow(canAllow)
                .setTitle(CoreText.newBuilder().setLiteral("Title-$approval"))
                .setBody(CoreText.newBuilder().setLiteral("Cmd-$approval"))
                .setFullGenericBody(CoreText.newBuilder().setKey("notifications.android_a_session_needs_your_attention"))
                .build()

        Notifier.show(context, "sess-1", NotifyKind.NOTIFY_KIND_ATTENTION, approvalDisplay("sess-1", firstApproval, canAllow = true), showContent = true)
        val firstNotif = shadowOf(manager).allNotifications.single()
        val firstContentIntent = shadowOf(firstNotif.contentIntent).savedIntent
        val firstDenyIntent = shadowOf(firstNotif.actions[0].actionIntent).savedIntent
        val firstAllowIntent = shadowOf(firstNotif.actions[1].actionIntent).savedIntent

        Notifier.show(context, "sess-2", NotifyKind.NOTIFY_KIND_ATTENTION, approvalDisplay("sess-2", secondApproval, canAllow = false), showContent = true)
        val secondNotif = shadowOf(manager).allNotifications.single()
        val secondContentIntent = shadowOf(secondNotif.contentIntent).savedIntent
        val secondDenyIntent = shadowOf(secondNotif.actions[0].actionIntent).savedIntent
        val secondViewFullIntent = shadowOf(secondNotif.actions[1].actionIntent).savedIntent

        // First notification's captured PendingIntents must still carry its own session/approval extras (never overwritten by the colliding second notification).
        assertEquals("sess-1", firstContentIntent.getStringExtra(MainActivity.EXTRA_SESSION))
        assertEquals(firstApproval, firstContentIntent.getStringExtra(Notifier.EXTRA_APPROVAL))
        assertEquals(firstApproval, firstDenyIntent.getStringExtra("approval"))
        assertEquals(false, firstDenyIntent.getBooleanExtra("allow", true))
        assertEquals(firstApproval, firstAllowIntent.getStringExtra("approval"))
        assertEquals(true, firstAllowIntent.getBooleanExtra("allow", false))

        assertEquals("sess-2", secondContentIntent.getStringExtra(MainActivity.EXTRA_SESSION))
        assertEquals(secondApproval, secondContentIntent.getStringExtra(Notifier.EXTRA_APPROVAL))
        assertEquals(secondApproval, secondDenyIntent.getStringExtra("approval"))
        assertEquals(false, secondDenyIntent.getBooleanExtra("allow", true))
        assertEquals("sess-2", secondViewFullIntent.getStringExtra(MainActivity.EXTRA_SESSION))
        assertEquals(secondApproval, secondViewFullIntent.getStringExtra(Notifier.EXTRA_APPROVAL))
    }
}
