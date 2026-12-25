package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.DiskReminderView
import io.github.lewin671.remoteagent.core.proto.DraftAppendTextAction
import io.github.lewin671.remoteagent.core.proto.DraftScope
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.MediaEvent

/*
 * The other places 电脑状态 and 磁盘保护 show (ui-spec B1, B3, B4): the cards at the top of the home, the card that
 * replaces a start failing for lack of space, and 让 Agent 帮我清理.
 */

/** The home's reminder cards (界面稿「主页提醒」): one per computer under 10 GB, the tightest first. */
@Composable
fun DiskReminderCards(reminders: List<DiskReminderView>, modifier: Modifier = Modifier) {
    if (reminders.isEmpty()) return
    val nav = LocalNav.current
    val sidePad = if (LocalSidebar.current) 8.dp else 16.dp
    Column(modifier.padding(horizontal = sidePad), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (c in reminders) androidx.compose.runtime.key(c.machineId) { DiskReminderCard(c) { nav.machineStatus(c.machineId) } }
    }
}

@Composable
fun DiskReminderCard(c: DiskReminderView, onOpen: () -> Unit) {
    val p = pal
    val circleBrush = if (c.critical) {
        Brush.verticalGradient(listOf(p.redFill, p.redFill))
    } else {
        Brush.verticalGradient(listOf(p.waitA, p.waitB))
    }
    Row(
        Modifier
            .fillMaxWidth()
            .clip(Radii.R22)
            .background(p.groupSurface())
            .then(if (LocalOnWhite.current) Modifier else Modifier.rim(p.dark, Radii.R22))
            .rowClickable(minHeight = 54.dp, onClick = onOpen)
            .padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(
            Modifier.size(28.dp).clip(androidx.compose.foundation.shape.CircleShape).background(circleBrush),
            contentAlignment = Alignment.Center,
        ) {
            Ic(Lucide.Exclamation, 24.dp, Color.White)
        }
        Column(Modifier.weight(1f)) {
            Text(uiText(c.title), style = ts(15.sp, FontWeight.SemiBold), color = p.ink)
            Text(uiText(c.detail), style = ts(13.5.sp), color = p.ink2)
        }
        Arrow(p.ink3, T.s15)
    }
}

/** 启动失败 for lack of space (界面稿「启动失败」): what it says, and the two ways on. [onRetry] null greys 重试. */
@Composable
fun DiskFullCard(onUsage: () -> Unit, onRetry: (() -> Unit)?, modifier: Modifier = Modifier) {
    val p = pal
    val copy = uiText()
    Column(modifier.fillMaxWidth().clip(Radii.R22).background(p.card)) {
        Column(Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp)) {
            Text(copy(UiMessages.machineStatusDiskFull()), style = ts(17.sp, FontWeight.SemiBold), color = p.ink)
            Text(copy(UiMessages.machineStatusLaunchFailedBody()), style = ts(15.sp, lineHeight = 1.45f), color = p.ink2, modifier = Modifier.padding(top = 3.dp, bottom = 14.dp))
        }
        Box(Modifier.fillMaxWidth().height(0.5.dp).background(p.hair))
        Row(Modifier.fillMaxWidth().heightIn(min = 46.dp)) {
            Box(Modifier.weight(1f).heightIn(min = 46.dp).clickable(role = Role.Button, onClick = onUsage).padding(horizontal = 8.dp), contentAlignment = Alignment.Center) {
                Text(copy(UiMessages.machineStatusViewUsage()), style = ts(17.sp), color = p.link, textAlign = TextAlign.Center)
            }
            Box(Modifier.width(0.5.dp).heightIn(min = 46.dp).background(p.hair))
            Box(
                Modifier.weight(1f).heightIn(min = 46.dp).alpha(if (onRetry != null) 1f else .45f)
                    .clickable(enabled = onRetry != null, role = Role.Button) { onRetry?.invoke() }.padding(horizontal = 8.dp),
                contentAlignment = Alignment.Center,
            ) { Text(copy(UiMessages.commonRetry()), style = ts(17.sp, FontWeight.SemiBold), color = p.link, textAlign = TextAlign.Center) }
        }
    }
}

/** The words of 让 Agent 帮我清理 for a computer with no project to start in yet, until the chooser's next new session. */
object CleanupDraft {
    private var pending: Pair<String, String>? = null

    fun hold(machine: String, prompt: String) {
        pending = machine to prompt
    }

    /** The held prompt if it is for [machine]; it is given out once. */
    fun take(machine: String): String? = pending?.takeIf { it.first == machine }?.also { pending = null }?.second

    fun clear() { pending = null }
}

/** Dispatches Core's DraftAppendTextAction so pending disk draft loads are preserved and deduplicated. */
internal fun Remote.appendDraftText(scope: DraftScope, machineId: String, text: String) {
    coreHost.dispatch(
        CoreEvent.newBuilder().setMedia(
            MediaEvent.newBuilder().setDraftAppendText(
                DraftAppendTextAction.newBuilder().setScope(scope).setMachineId(machineId).setText(text),
            ),
        ).build(),
    )
}
