package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.agentName
import io.github.lewin671.remoteagent.core.proto.AttentionRowView
import io.github.lewin671.remoteagent.core.proto.EndedRowView
import io.github.lewin671.remoteagent.core.proto.SessionDisplayStatus
import io.github.lewin671.remoteagent.core.proto.SessionRowView
import io.github.lewin671.remoteagent.proto.Agent

/*
 * Plain-text ended rows on phone Home and compact CLI-badged rows inside the 292dp wide sidebar.
 */

internal fun statusMarkKind(status: SessionDisplayStatus, offlineAsIdle: Boolean = true): MarkKind? = when (status) {
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_APPROVAL,
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_QUESTION,
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_PLAN,
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_POPUP -> MarkKind.WAITING
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_STARTING,
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_RUNNING -> MarkKind.RUNNING
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_IDLE -> MarkKind.IDLE
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_OFFLINE,
    SessionDisplayStatus.SESSION_DISPLAY_STATUS_UNLINKED -> if (offlineAsIdle) MarkKind.IDLE else null
    else -> null
}

/** Whether a list row is rendered inside the wide window's 292dp floating sidebar. */
val LocalSidebar = compositionLocalOf { false }

private val SidebarRowInset = 8.dp

/**
 * Leading CLI icon circle (`30dp` on phone tiles, `28dp` in the wide sidebar, `26dp` on the session dock).
 *
 * - [CliBadgeTone.WAITING]: orange `waitA -> waitB` gradient circle, white CLI mark.
 * - [CliBadgeTone.RUNNING_ON_WHITE]: `goA -> goB` gradient circle, white CLI mark (used on white `tileOn` tiles and light-mode sidebar running rows).
 * - [CliBadgeTone.RUNNING_SIDEBAR_DARK]: white `tileOn` circle, `onInk` CLI mark (dark-mode sidebar running rows, `.sr.on .ic`).
 * - [CliBadgeTone.IDLE]: `soft` circle, `ink` (or `ink2` when [muted]) CLI mark.
 */
internal enum class CliBadgeTone {
    WAITING,
    RUNNING_ON_WHITE,
    RUNNING_SIDEBAR_DARK,
    IDLE,
}

@Composable
internal fun CliCircleBadge(
    cli: Agent,
    tone: CliBadgeTone,
    size: Dp = 30.dp,
    iconSize: Dp = 16.dp,
    muted: Boolean = false,
) {
    val p = pal
    val circleMod = when (tone) {
        CliBadgeTone.WAITING ->
            Modifier.background(Brush.verticalGradient(listOf(p.waitA, p.waitB)))
        CliBadgeTone.RUNNING_ON_WHITE ->
            Modifier.background(Brush.verticalGradient(listOf(p.goA, p.goB)))
        CliBadgeTone.RUNNING_SIDEBAR_DARK ->
            Modifier.background(p.tileOn)
        CliBadgeTone.IDLE ->
            Modifier.background(p.soft)
    }
    val tint = when (tone) {
        CliBadgeTone.WAITING, CliBadgeTone.RUNNING_ON_WHITE -> Color.White
        CliBadgeTone.RUNNING_SIDEBAR_DARK -> p.goB
        CliBadgeTone.IDLE -> if (muted) p.ink2 else p.ink
    }
    Box(
        Modifier.size(size).clip(CircleShape).then(circleMod),
        contentAlignment = Alignment.Center,
    ) {
        val mark = AgentMarks.of(cli)
        if (mark != null) {
            Ic(mark, iconSize, tint)
        } else {
            when (tone) {
                CliBadgeTone.WAITING -> Ic(Lucide.Exclamation, size * (24f / 28f), tint)
                CliBadgeTone.RUNNING_ON_WHITE, CliBadgeTone.RUNNING_SIDEBAR_DARK -> Spinner(tint, size = iconSize - 1.dp)
                CliBadgeTone.IDLE -> Ic(Lucide.Terminal, iconSize, tint)
            }
        }
    }
}

/**
 * Wide sidebar live/running/idle session row:
 * `minHeight = 52dp`, radius `10dp`, `28dp` CLI circle, `15sp / 600` title, `13sp` second line, `12sp` right time.
 */
@Composable
fun SessionRow(
    r: SessionRowView,
    last: Boolean = false,
    onLongClick: (() -> Unit)? = null,
    onClick: () -> Unit,
) {
    val p = pal
    val copy = uiText()
    val title = uiText(r.title)
    val time = uiText(r.time)
    val secondText = uiText(r.secondLine)
    val hasAgent = r.agent != Agent.AGENT_UNSPECIFIED && r.agent != Agent.UNRECOGNIZED
    val metaText = uiText(r.metaLine)
    val selected = LocalSelectedSession.current == r.sessionId
    val isRunning = r.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_RUNNING ||
        r.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_STARTING
    val isWaiting = statusMarkKind(r.status) == MarkKind.WAITING
    val isOffline = r.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_OFFLINE ||
        r.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_UNLINKED
    val badgeTone = when {
        isWaiting -> CliBadgeTone.WAITING
        isRunning && p.dark -> CliBadgeTone.RUNNING_SIDEBAR_DARK
        isRunning -> CliBadgeTone.RUNNING_ON_WHITE
        else -> CliBadgeTone.IDLE
    }
    val spoken = listOf(
        title,
        time,
        secondText,
        if (hasAgent) agentName(r.agent, copy = copy) else "",
        metaText,
    ).filter { it.isNotEmpty() }.joinToString("，")

    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = if (LocalSidebar.current) SidebarRowInset else 16.dp)
            .clip(Radii.R10)
            .then(if (selected) Modifier.background(p.sel) else Modifier)
            .then(
                if (onLongClick != null) {
                    Modifier.scaleCombinedClickable(shape = Radii.R10, minTouchSize = 52.dp, onLongClick = onLongClick, onClick = onClick)
                } else {
                    Modifier.rowClickable(minHeight = 52.dp, onClick = onClick)
                },
            )
            .semantics(mergeDescendants = true) { contentDescription = spoken; if (selected) this.selected = true }
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        CliCircleBadge(r.agent, badgeTone, size = 28.dp, iconSize = 15.dp, muted = isOffline)
        Column(Modifier.weight(1f)) {
            Text(
                title,
                style = T.s15b,
                color = p.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val sub = secondText.ifEmpty { metaText }
            if (sub.isNotEmpty()) {
                Text(
                    sub,
                    style = T.s13,
                    color = if (selected) p.ink.copy(alpha = 0.90f) else p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (time.isNotEmpty()) {
            Text(
                time,
                style = T.s12.digits(),
                color = p.ink2,
                maxLines = 1,
                modifier = Modifier.align(Alignment.Top).padding(top = 3.dp),
            )
        }
    }
}

/**
 * Wide sidebar waiting/attention row:
 * `28dp` orange `wait` CLI circle (or muted `soft` circle while disconnected), `15sp / 600` title,
 * `13sp` `secondLine` (or `kindText · detail`), `12sp` time.
 */
@Composable
fun PendingRow(
    r: AttentionRowView,
    first: Boolean = true,
    last: Boolean = true,
    underCard: Boolean = false,
    onLongClick: (() -> Unit)? = null,
    onClick: () -> Unit,
) {
    val p = pal
    val title = uiText(r.title)
    val kind = uiText(r.kindText)
    val detail = uiText(r.detail)
    val second = uiText(r.secondLine)
    val time = uiText(r.time)
    val selected = LocalSelectedSession.current == r.sessionId
    val fallbackSecond = buildAnnotatedString {
        if (kind.isNotEmpty()) {
            withStyle(SpanStyle(color = p.ink2, fontWeight = platformWeight(FontWeight.SemiBold))) { append(kind) }
            if (detail.isNotEmpty()) append(" · $detail")
        } else {
            append(detail)
        }
    }
    val spoken = listOf(title, second.ifEmpty { fallbackSecond.text }, time)
        .filter { it.isNotEmpty() }
        .joinToString("，")

    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = if (LocalSidebar.current) SidebarRowInset else 16.dp)
            .clip(Radii.R10)
            .then(if (selected) Modifier.background(p.sel) else Modifier)
            .then(
                if (onLongClick != null) {
                    Modifier.scaleCombinedClickable(shape = Radii.R10, minTouchSize = 52.dp, onLongClick = onLongClick, onClick = onClick)
                } else {
                    Modifier.rowClickable(minHeight = 52.dp, onClick = onClick)
                },
            )
            .semantics(mergeDescendants = true) { contentDescription = spoken; if (selected) this.selected = true }
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        val badgeTone = if (r.disconnected) CliBadgeTone.IDLE else CliBadgeTone.WAITING
        CliCircleBadge(r.cli, badgeTone, size = 28.dp, iconSize = 15.dp, muted = r.disconnected)
        Column(Modifier.weight(1f)) {
            Text(title, style = T.s15b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (second.isNotEmpty()) {
                Text(
                    second,
                    style = T.s13,
                    color = if (selected) p.ink.copy(alpha = 0.90f) else p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            } else if (fallbackSecond.isNotEmpty()) {
                Text(
                    fallbackSecond,
                    style = T.s13,
                    color = p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (time.isNotEmpty()) {
            Text(
                time,
                style = T.s12.digits(),
                color = p.ink2,
                maxLines = 1,
                modifier = Modifier.align(Alignment.Top).padding(top = 3.dp),
            )
        }
    }
}

/**
 * Plain-text ended session row:
 * - On Phone Home (`!LocalSidebar.current`): sits directly on `wallHome` with **no card and no dividers**,
 *   `24dp` left/right padding, `45dp` visual height (`>= 48dp` touch target), `16.5sp` title + `14.5sp` time.
 * - In Wide Sidebar (`LocalSidebar.current`): `34dp` compact row (`.ed`) with `sel` highlight when selected,
 *   `14sp` title + `12sp` time.
 */
@Composable
fun EndedRow(
    r: EndedRowView,
    last: Boolean = false,
    onClick: () -> Unit,
) {
    val p = pal
    val sidebar = LocalSidebar.current
    val title = uiText(r.title)
    val right = uiText(r.right)
    val selected = LocalSelectedSession.current == r.sessionId
    val spoken = listOf(title, right).filter { it.isNotEmpty() }.joinToString("，")

    if (sidebar) {
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = SidebarRowInset)
                .clip(Radii.R8)
                .then(if (selected) Modifier.background(p.sel) else Modifier)
                .rowClickable(minHeight = 36.dp, onClick = onClick)
                .semantics(mergeDescendants = true) { contentDescription = spoken; if (selected) this.selected = true }
                .padding(horizontal = 10.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(title, style = T.s14, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            if (right.isNotEmpty()) {
                Text(right, style = T.s12.digits(), color = p.ink2, maxLines = 1)
            }
        }
        return
    }

    val titleStyle = ts(16.5.sp, lineHeight = 1.35f)
    val timeStyle = ts(14.5.sp, lineHeight = 1.35f).digits()
    if (LocalDensity.current.fontScale >= 1.8f && right.isNotEmpty()) {
        Column(
            Modifier
                .fillMaxWidth()
                .rowClickable(minHeight = 48.dp, onClick = onClick)
                .semantics(mergeDescendants = true) { contentDescription = spoken }
                .padding(horizontal = 24.dp, vertical = 8.dp),
        ) {
            Text(title, style = titleStyle, color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(right, style = timeStyle, color = p.ink2, maxLines = 1, modifier = Modifier.align(Alignment.End))
        }
        return
    }

    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .rowClickable(minHeight = 48.dp, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = spoken }
            .padding(horizontal = 24.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            title,
            style = titleStyle,
            color = p.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        if (right.isNotEmpty()) {
            Text(
                right,
                style = timeStyle,
                color = p.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.widthIn(max = 160.dp),
            )
        }
    }
}

/**
 * A title with a time at its right, 13 ink2 (retained for schedule rows).
 */
@Composable
internal fun TitleAndTime(
    title: String,
    time: String,
    style: androidx.compose.ui.text.TextStyle,
    color: Color = pal.ink,
    repeats: Boolean = false,
) {
    val p = pal
    val repSize = if (LocalSidebar.current) 12.dp else 14.dp
    val name: @Composable (Modifier) -> Unit = { modifier ->
        Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
            Text(title, style = style, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            if (repeats) Ic(Lucide.Repeat, repSize, p.ink2, contentDescription = uiText(UiMessages.scheduleRepeats()))
        }
    }
    if (LocalDensity.current.fontScale >= 1.8f && time.isNotEmpty()) {
        Column(Modifier.fillMaxWidth()) {
            name(Modifier)
            Text(time, style = T.s13, color = p.ink2, maxLines = 1, modifier = Modifier.align(Alignment.End))
        }
        return
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        name(Modifier.weight(1f))
        if (time.isNotEmpty()) Text(time, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 160.dp))
    }
}

/** The shape of a row of a grouped list that is drawn a row at a time: its corners only where the list's are. */
fun groupShape(first: Boolean, last: Boolean, radius: Int = 22): RoundedCornerShape {
    val top = if (first) radius.dp else 0.dp
    val bottom = if (last) radius.dp else 0.dp
    return RoundedCornerShape(top, top, bottom, bottom)
}

/** Plain footer line at the bottom of an ended list (`14.5sp`, `link` when clickable, else `ink2`). */
@Composable
fun ListMore(text: String, onClick: (() -> Unit)?, modifier: Modifier = Modifier) {
    val p = pal
    val padH = if (LocalSidebar.current) 18.dp else 24.dp
    Row(
        modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .then(if (onClick != null) Modifier.rowClickable(minHeight = 48.dp, onClick = onClick) else Modifier)
            .padding(horizontal = padH, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = if (LocalSidebar.current) T.s13 else T.s15, color = if (onClick != null) p.link else p.ink2)
    }
}
