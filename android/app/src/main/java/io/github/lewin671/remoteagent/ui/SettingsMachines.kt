package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.MachineAlertKind
import io.github.lewin671.remoteagent.core.proto.MachineCardAppearance
import io.github.lewin671.remoteagent.core.proto.MachineCardMetaIcon
import io.github.lewin671.remoteagent.core.proto.MachineListCardView
import io.github.lewin671.remoteagent.core.proto.MachineStatusDot
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel

/**
 * Settings Group 1 `电脑` (Plan B): standalone device cards (R24 on phone, R14 2-column grid on wide screens)
 * with full-width 4 dp CLI quota bars, orange-soft embedded alert strips, and a standalone `＋ 添加设备` row.
 */
@Composable
internal fun MachinesGroup(
    vm: SettingsViewModel,
    onDevice: (String) -> Unit = {},
    onPair: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    SectionLabel(copy(UiMessages.settingsSectionComputers()), trailing = uiText(vm.machineCountText))
    if (vm.machinesList.isEmpty()) {
        val emptyTitle = uiText(vm.emptyMachinesText).ifEmpty { copy(UiMessages.settingsEmptyComputersTitle()) }
        val emptyBody = uiText(vm.emptyMachinesBody)
        Column(
            Modifier.fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
                .clip(if (wide) RoundedCornerShape(14.dp) else Radii.R24)
                .background(p.gbg)
                .padding(horizontal = 18.dp, vertical = 20.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Box(Modifier.size(20.dp), contentAlignment = Alignment.Center) {
                    Ic(Lucide.Laptop, 20.dp, p.ink2)
                }
                Text(emptyTitle, style = T.s17b, color = p.ink)
            }
            if (emptyBody.isNotEmpty()) {
                Text(emptyBody, style = T.s13, color = p.ink2)
            } else if (!vm.canAddDevice) {
                val addHint = uiText(vm.addDeviceHint)
                if (addHint.isNotEmpty()) {
                    Text(addHint, style = T.s13, color = p.ink2)
                }
            }
            if (!vm.machinesLoading && vm.canAddDevice) {
                Row(
                    Modifier.padding(top = 8.dp)
                        .heightIn(min = if (wide) 36.dp else 44.dp)
                        .clip(if (wide) RoundedCornerShape(8.dp) else Radii.R12)
                        .background(p.btn)
                        .clickable(role = Role.Button, onClick = onPair)
                        .padding(horizontal = 18.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Ic(Lucide.Plus, 17.dp, p.btnFg)
                    Text(
                        copy(UiMessages.settingsAddFirstComputer()),
                        style = T.s15b,
                        color = p.btnFg,
                    )
                }
            }
        }
        return
    }

    if (wide && vm.machinesList.size >= 2) {
        Column(
            Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 10.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            for (pair in vm.machinesList.chunked(2)) {
                Row(
                    Modifier.fillMaxWidth().height(IntrinsicSize.Max),
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    MachineCard(
                        m = pair[0],
                        wide = true,
                        modifier = Modifier.weight(1f).fillMaxHeight(),
                        onClick = { onDevice(pair[0].machineId) },
                    )
                    if (pair.size > 1) {
                        MachineCard(
                            m = pair[1],
                            wide = true,
                            modifier = Modifier.weight(1f).fillMaxHeight(),
                            onClick = { onDevice(pair[1].machineId) },
                        )
                    } else {
                        Spacer(Modifier.weight(1f))
                    }
                }
            }
        }
    } else {
        Column(
            Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 10.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            for (m in vm.machinesList) {
                MachineCard(m = m, wide = wide) { onDevice(m.machineId) }
            }
        }
    }

    if (vm.canAddDevice) {
        Row(
            Modifier.fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
                .heightIn(min = if (wide) 44.dp else 50.dp)
                .clip(if (wide) RoundedCornerShape(14.dp) else Radii.R18)
                .background(p.gbg)
                .clickable(role = Role.Button, onClick = onPair)
                .padding(horizontal = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.Center,
        ) {
            Ic(Lucide.Plus, 18.dp, p.blue)
            Spacer(Modifier.width(6.dp))
            Text(
                copy(UiMessages.settingsAddDeviceItem()),
                style = if (wide) T.s15b else T.s17b,
                color = p.blue,
            )
        }
    } else {
        val addHint = uiText(vm.addDeviceHint)
        if (addHint.isNotEmpty()) Hint(addHint, Modifier.padding(bottom = 8.dp), inset = 32.dp)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun MachineCard(
    m: MachineListCardView,
    wide: Boolean = false,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val p = pal
    val isRemoved = m.appearance == MachineCardAppearance.MACHINE_CARD_APPEARANCE_REMOVED
    val isDimmed = isRemoved || m.appearance == MachineCardAppearance.MACHINE_CARD_APPEARANCE_OFFLINE || m.dimmed
    val shape = if (wide) RoundedCornerShape(14.dp) else Radii.R24
    val useOutline = !wide && isDimmed
    val tagA11y = if (m.hasDisambiguatorA11Y()) uiText(m.disambiguatorA11Y) else ""
    val segments = m.metaSegmentsList.mapNotNull { seg ->
        val txt = uiText(seg.text)
        if (txt.isEmpty()) null else seg.icon to txt
    }
    val nameStyle = when {
        wide && isDimmed -> T.s15b
        wide -> T.s17b
        isDimmed -> T.s17b
        else -> T.h20
    }
    val cardMod = modifier
        .fillMaxWidth()
        .clip(shape)
        .then(
            if (useOutline) Modifier.border(1.dp, p.sep, shape)
            else Modifier.background(p.gbg),
        )
        .clickable(onClick = onClick)
        .padding(
            horizontal = if (wide) 16.dp else 18.dp,
            vertical = if (wide || isDimmed) 14.dp else 16.dp,
        )

    Column(cardMod) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    m.name,
                    style = nameStyle,
                    color = if (isDimmed) p.ink2 else p.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (m.disambiguator.isNotEmpty()) {
                    DisambiguatorTag(m.disambiguator, a11y = tagA11y)
                }
            }
            Ic(Lucide.ChevronRight, 16.dp, p.ink3)
        }

        if (m.statusDot != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED || segments.isNotEmpty()) {
            FlowRow(
                Modifier.fillMaxWidth().padding(top = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                if (m.statusDot != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED) {
                    StatusDotView(m.statusDot, size = 8.dp)
                }
                segments.forEachIndexed { idx, (icon, txt) ->
                    if (idx > 0 && m.metaSeparator.isNotEmpty()) {
                        Text(m.metaSeparator, style = T.s13, color = p.ink2)
                    }
                    if (icon == MachineCardMetaIcon.MACHINE_CARD_META_ICON_DIRECT) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                        ) {
                            Ic(Lucide.Zap, 12.dp, p.ink2)
                            Text(txt, style = T.s13, color = p.ink2, maxLines = 1)
                        }
                    } else {
                        Text(txt, style = T.s13, color = p.ink2)
                    }
                }
            }
        }

        for (alert in m.alertsList) {
            val alertText = uiText(alert.text)
            if (alertText.isEmpty()) continue
            Row(
                Modifier.fillMaxWidth()
                    .padding(top = 12.dp)
                    .clip(if (wide) RoundedCornerShape(8.dp) else Radii.R12)
                    .background(p.orangeSoft)
                    .padding(
                        horizontal = if (wide) 10.dp else 12.dp,
                        vertical = if (wide) 7.dp else 8.dp,
                    ),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (alert.kind == MachineAlertKind.MACHINE_ALERT_KIND_DISK_LOW) {
                    Ic(Lucide.HardDrive, 14.dp, p.orangeInk)
                }
                Text(alertText, style = T.s13b, color = p.orangeInk)
            }
        }

        if (m.quotaItemsList.isNotEmpty()) {
            Column(
                Modifier.fillMaxWidth().padding(top = 14.dp),
                verticalArrangement = Arrangement.spacedBy(11.dp),
            ) {
                val barNormal = p.ink.copy(alpha = if (p.dark) 0.32f else 0.30f)
                val cliStyle = if (wide) ts(13.sp, FontWeight.Medium, 1.3f) else ts(14.sp, FontWeight.Medium, 1.3f)
                for (q in m.quotaItemsList) {
                    val valStr = uiText(q.valueText)
                    val frac = q.remainingPercent.coerceIn(0, 100) / 100f
                    Column(Modifier.fillMaxWidth()) {
                        Row(
                            Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Row(
                                Modifier.weight(1f),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                AgentMark(q.agent, style = T.s15, tint = p.ink, named = true, scale = 0.93f)
                                Text(
                                    q.agentName,
                                    style = cliStyle,
                                    color = p.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            Text(
                                valStr,
                                style = if (q.warn) T.s13b else T.s13,
                                color = if (q.warn) p.orangeInk else p.ink2,
                                maxLines = 1,
                            )
                        }
                        Box(
                            Modifier.fillMaxWidth()
                                .padding(top = 6.dp)
                                .height(4.dp)
                                .clip(RoundedCornerShape(2.dp))
                                .background(p.fill2),
                        ) {
                            if (frac > 0f) {
                                Box(
                                    Modifier.fillMaxWidth(frac)
                                        .fillMaxHeight()
                                        .clip(RoundedCornerShape(2.dp))
                                        .background(if (q.warn) p.orange else barNormal),
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
