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
import io.github.lewin671.remoteagent.core.proto.QuotaTone
import io.github.lewin671.remoteagent.core.proto.QuotaViewModel

/** One usage window rendered from Core's [QuotaRowView]. */
@Composable
private fun QuotaRowItem(r: QuotaRowView) {
    val p = pal
    val label = uiText(r.label)
    val left = uiText(r.remainingText)
    val meta = uiText(r.metaText)
    Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(label, style = T.s15, color = p.ink, modifier = Modifier.weight(1f))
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
                                // The web's --bar-fg: ink at a quarter to a third, not the data-ink
                                // that rings, bars and the top of a ranking use.
                                QuotaTone.QUOTA_TONE_NORMAL -> p.ink.copy(alpha = if (p.dark) .32f else .30f)
                                QuotaTone.QUOTA_TONE_FULL -> p.red
                                else -> p.orange
                            },
                        ),
                )
            }
        }
        if (meta.isNotEmpty()) {
            Text(meta, style = T.s12, color = p.ink2, modifier = Modifier.padding(top = 8.dp))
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
    val subtitle = if (view.found) uiText(view.subtitle).ifEmpty { null } else null
    PageScaffold(
        copy(UiMessages.settingsAccountQuota()),
        subtitle = subtitle,
        readable = true,
    ) {
        if (!view.found) {
            PageNote(uiText(view.emptyText))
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
                for (acct in sec.accountsList) {
                    if (acct.groupsList.isEmpty()) {
                        GLabel(uiText(acct.headerText))
                        val title = uiText(acct.emptyTitle)
                        val detail = uiText(acct.emptyDetail)
                        if (title.isNotEmpty() || detail.isNotEmpty()) {
                            Group(
                                rows = listOf {
                                    Column(Modifier.padding(horizontal = 14.dp, vertical = 10.dp)) {
                                        if (title.isNotEmpty()) {
                                            Text(title, style = T.s15b, color = if (acct.emptyIsError) p.red else p.ink)
                                        }
                                        if (detail.isNotEmpty()) {
                                            Text(detail, style = T.s12, color = p.ink2)
                                        }
                                    }
                                },
                            )
                        }
                    } else {
                        val acctErr = uiText(acct.errorText)
                        for ((idx, wg) in acct.groupsList.withIndex()) {
                            GLabel(uiText(wg.headerText))
                            if (idx == 0 && acctErr.isNotEmpty()) {
                                Text(
                                    acctErr,
                                    style = T.s13,
                                    color = p.red,
                                    modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp),
                                )
                            }
                            if (wg.rowsList.isNotEmpty()) {
                                Group(rows = wg.rowsList.map { r -> @Composable { QuotaRowItem(r) } })
                            }
                        }
                    }
                    val freshnessLine = uiText(acct.freshnessText)
                    if (freshnessLine.isNotEmpty()) {
                        Text(freshnessLine, style = T.s12, color = p.ink2, modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 6.dp))
                    }
                    val statusLine = uiText(acct.statusText)
                    if (statusLine.isNotEmpty()) {
                        Text(statusLine, style = T.s12, color = p.ink2, modifier = Modifier.padding(start = 30.dp, end = 30.dp, bottom = 10.dp))
                    }
                }
            }
            val footer = uiText(view.footerNote)
            if (footer.isNotEmpty()) {
                Text(
                    footer,
                    style = T.s13,
                    color = p.ink2,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                )
            }
        }
    }
}
