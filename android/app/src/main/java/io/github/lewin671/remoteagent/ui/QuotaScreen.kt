package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.QuotaBannerSeverity
import io.github.lewin671.remoteagent.core.proto.QuotaRowView
import io.github.lewin671.remoteagent.core.proto.QuotaSectionState
import io.github.lewin671.remoteagent.core.proto.QuotaTone
import io.github.lewin671.remoteagent.core.proto.QuotaViewModel

/** One usage window rendered from Core's [QuotaRowView]. */
@Composable
private fun QuotaRowItem(r: QuotaRowView) {
    val p = pal
    val label = uiText(r.label)
    val left = uiText(r.remainingText)
    val reset = uiText(r.resetText)
    val clock = uiText(r.resetClockText)
    val footnote = uiText(r.footnote)
    val pool = uiText(r.poolName)
    Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(label, style = T.s15, color = p.ink)
                if (pool.isNotEmpty() && pool != label) {
                    Text(pool, style = T.s12, color = p.ink2)
                }
            }
            Text(
                left,
                style = T.s13,
                color = when (r.tone) {
                    QuotaTone.QUOTA_TONE_FULL -> p.red
                    QuotaTone.QUOTA_TONE_WARN -> p.orangeInk
                    QuotaTone.QUOTA_TONE_STALE -> p.faint
                    else -> p.ink2
                },
            )
        }
        if (r.hasPercent) {
            val fill = (r.remainingPercent / 100f).coerceIn(0f, 1f)
            Box(
                Modifier.padding(top = 6.dp)
                    .fillMaxWidth()
                    .height(6.dp)
                    .clip(RoundedCornerShape(3.dp))
                    .background(p.fill2),
            ) {
                Box(
                    Modifier.fillMaxWidth(fill)
                        .height(6.dp)
                        .clip(RoundedCornerShape(3.dp))
                        .background(
                            when (r.tone) {
                                QuotaTone.QUOTA_TONE_STALE -> p.faint
                                QuotaTone.QUOTA_TONE_NORMAL -> p.ink
                                QuotaTone.QUOTA_TONE_FULL -> p.red
                                else -> p.orange
                            },
                        ),
                )
            }
        }
        val sub = listOf(reset, clock, footnote).filter { it.isNotEmpty() }.joinToString(" · ")
        if (sub.isNotEmpty()) {
            Text(sub, style = T.s12, color = p.ink2, modifier = Modifier.padding(top = 8.dp))
        }
    }
}

/**
 * 账户额度: renders Core's [QuotaViewModel] directly for the requested computer.
 */
@Composable
fun QuotaScreen(id: String) {
    val remote = LocalRemote.current
    val initialView = remember(remote, id) { remote.coreHost.snapshotQuotaView(id) }
    val rawView by remote.quotaView.collectAsState()
    val view = if (rawView.machineId == id) rawView else initialView
    LaunchedEffect(id) { remote.coreHost.openQuota(id) }
    QuotaScreenContent(view)
}

@Composable
internal fun QuotaScreenContent(view: QuotaViewModel) {
    val copy = uiText()
    val p = pal
    val subtitle = if (view.found) {
        val conn = if (view.reachable) copy(UiMessages.settingsAndroidOnlineB90866()) else copy(UiMessages.settingsOffline())
        if (view.machineName.isNotEmpty()) "${view.machineName} · $conn" else conn
    } else null
    PageScaffold(
        copy(UiMessages.settingsAccountQuota()),
        subtitle = subtitle,
        readable = true,
    ) {
        if (!view.found) {
            PageNote(copy(UiMessages.settingsAndroidThisMachineHasBeenRemoved()))
            return@PageScaffold
        }
        Column(Modifier.verticalScrollFaded()) {
            val offlineNotice = uiText(view.offlineNotice)
            if (offlineNotice.isNotEmpty()) {
                Text(
                    offlineNotice,
                    style = T.s13,
                    color = p.orangeInk,
                    modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp),
                )
            }
            if (view.hasBanner()) {
                val bannerText = uiText(view.banner.message)
                if (bannerText.isNotEmpty()) {
                    val color = if (view.banner.severity == QuotaBannerSeverity.QUOTA_BANNER_SEVERITY_FULL) p.red else p.orangeInk
                    Text(
                        bannerText,
                        style = T.s13,
                        color = color,
                        modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 10.dp),
                    )
                }
            }
            val emptyTop = uiText(view.emptyText)
            if (view.sectionsList.isEmpty() && emptyTop.isNotEmpty()) {
                PageNote(emptyTop)
            }
            for (sec in view.sectionsList) {
                val emptyOrError = uiText(sec.emptyOrErrorText)
                val hint = uiText(sec.usageHint)
                if (sec.accountsList.isEmpty()) {
                    GLabel(sec.agentName)
                    if (sec.state == QuotaSectionState.QUOTA_SECTION_STATE_FAILED && emptyOrError.isNotEmpty()) {
                        Text(
                            emptyOrError,
                            style = T.s13,
                            color = p.red,
                            modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp),
                        )
                    } else if (emptyOrError.isNotEmpty() || hint.isNotEmpty()) {
                        Group(
                            rows = listOf {
                                Column(Modifier.padding(horizontal = 14.dp, vertical = 10.dp)) {
                                    if (emptyOrError.isNotEmpty()) {
                                        Text(emptyOrError, style = T.s15b, color = p.ink)
                                    }
                                    if (hint.isNotEmpty()) {
                                        Text(hint, style = T.s12, color = p.ink2)
                                    }
                                }
                            },
                        )
                    }
                    continue
                }
                for (acct in sec.accountsList) {
                    val acctErr = uiText(acct.errorText)
                    if (acctErr.isNotEmpty()) {
                        Text(
                            acctErr,
                            style = T.s13,
                            color = p.red,
                            modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp),
                        )
                    }
                    val headerBase = listOf(sec.agentName, acct.account, acct.plan).filter { it.isNotEmpty() }.joinToString(" · ")
                    if (acct.groupsList.isEmpty()) {
                        GLabel(headerBase + if (acct.lastRecord) copy(UiMessages.quotaLastReading()) else "")
                    } else {
                        for (wg in acct.groupsList) {
                            val wgTitle = uiText(wg.groupLabel).ifEmpty { headerBase + if (acct.lastRecord) copy(UiMessages.quotaLastReading()) else "" }
                            GLabel(wgTitle)
                            if (wg.rowsList.isNotEmpty()) {
                                Group(rows = wg.rowsList.map { r -> @Composable { QuotaRowItem(r) } })
                            }
                        }
                    }
                    val statusLine = uiText(acct.statusText)
                    val freshnessLine = uiText(acct.freshnessText)
                    if (freshnessLine.isNotEmpty()) {
                        Text(freshnessLine, style = T.s12, color = p.ink2, modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp))
                    }
                    if (statusLine.isNotEmpty()) {
                        Text(statusLine, style = T.s12, color = p.ink2, modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 10.dp))
                    }
                }
            }
            val footer = uiText(view.footerNote).ifEmpty { copy(UiMessages.settingsTimesAreShownInBeijingTimeQuotasBelongTo()) }
            Text(
                footer,
                style = T.s13,
                color = p.ink2,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
            )
        }
    }
}
