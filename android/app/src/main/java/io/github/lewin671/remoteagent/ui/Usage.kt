package io.github.lewin671.remoteagent.ui

import android.graphics.Paint
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.FirstBaseline
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.MessageResolver
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.UsageAxisTickView
import io.github.lewin671.remoteagent.core.proto.UsageBannerView
import io.github.lewin671.remoteagent.core.proto.UsageBarBucketView
import io.github.lewin671.remoteagent.core.proto.UsageEmptyKind
import io.github.lewin671.remoteagent.core.proto.UsageHeroView
import io.github.lewin671.remoteagent.core.proto.UsageMetricStripView
import io.github.lewin671.remoteagent.core.proto.UsageSortColumn
import io.github.lewin671.remoteagent.core.proto.UsageViewModel
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.UsageRangePreset
import kotlinx.coroutines.launch
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import kotlin.math.max
import kotlin.math.roundToInt

private const val EN_DASH = "–"

@Composable
fun UsageScreen(
    machineId: String,
    focusAgent: Agent = Agent.AGENT_UNSPECIFIED,
    focusModel: String = "",
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val initialView = remember(remote, machineId, focusAgent, focusModel) {
        remote.coreHost.snapshotUsageView(
            machineId = machineId,
            focusAgent = focusAgent,
            focusModel = focusModel,
        )
    }
    val rawView by remote.usageView.collectAsState()
    val view = if (rawView.machineId == machineId) rawView else initialView

    LaunchedEffect(remote, machineId, focusAgent, focusModel) {
        remote.coreHost.openUsageScreen(
            machineId = machineId,
            focusAgent = focusAgent,
            focusModel = focusModel,
            applyFocus = true,
        )
    }
    DisposableEffect(remote, machineId) {
        onDispose { remote.coreHost.closeUsageScreen(machineId) }
    }

    UsageScreenContent(
        vm = view,
        onBack = nav.back,
        onSelectPreset = { preset ->
            remote.coreHost.openUsageScreen(
                machineId = machineId,
                focusAgent = focusAgent,
                focusModel = focusModel,
                preset = preset,
                applyFocus = false,
            )
        },
        onSelectCustomRange = { startMs, endMs ->
            remote.coreHost.openUsageScreen(
                machineId = machineId,
                focusAgent = focusAgent,
                focusModel = focusModel,
                preset = UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM,
                customStartMs = startMs,
                customEndMs = endMs,
                applyFocus = false,
            )
        },
        onSelectSort = { remote.coreHost.selectUsageSort(machineId, it) },
        onSelectSeries = { key, toggle -> remote.coreHost.selectUsageSeries(machineId, key, toggle) },
        onScrub = { idx, clear -> remote.coreHost.scrubUsage(machineId, idx, clear) },
        onRetry = { remote.coreHost.retryUsageScreen(machineId) },
    )
}

@Composable
fun UsageScreenContent(
    vm: UsageViewModel,
    onBack: () -> Unit = {},
    onSelectPreset: (UsageRangePreset) -> Unit = {},
    onSelectCustomRange: (Long, Long) -> Unit = { _, _ -> },
    onSelectSort: (UsageSortColumn) -> Unit = {},
    onSelectSeries: (String, Boolean) -> Unit = { _, _ -> },
    onScrub: (Int, Boolean) -> Unit = { _, _ -> },
    onRetry: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val preset = vm.preset

    var customPickerOpen by remember { mutableStateOf(false) }

    val subtitle = uiText(vm.subtitle)

    val ranges = listOf(
        UsageRangePreset.USAGE_RANGE_PRESET_TODAY to copy(UiMessages.usageRangeToday()),
        UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS to copy(UiMessages.usageRange7D()),
        UsageRangePreset.USAGE_RANGE_PRESET_THIRTY_DAYS to copy(UiMessages.usageRange30D()),
        UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM to copy(UiMessages.usageRangeCustom()),
    )
    val selectedRangeIdx = ranges.indexOfFirst { it.first == preset }

    val handleSelectRangeIdx: (Int) -> Unit = { idx ->
        val chosen = ranges[idx].first
        if (chosen != preset) onSelectPreset(chosen)
        if (chosen == UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM) customPickerOpen = true
    }

    BoxWithConstraints(Modifier.fillMaxSize().pageWall(WallKind.READ).testTag("usage-page")) {
        val isWide = maxWidth >= 900.dp

        Column(Modifier.fillMaxSize()) {
            if (isWide) {
                WideUsageToolbar(
                    title = copy(UiMessages.usageTitle()),
                    subtitle = subtitle,
                    onBack = onBack,
                    customDateText = if (preset == UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM) {
                        uiText(vm.customRangeText)
                    } else null,
                    onOpenCustomDate = { customPickerOpen = true },
                    rangeLabels = ranges.map { it.second },
                    selectedRangeIdx = selectedRangeIdx,
                    onSelectRangeIdx = handleSelectRangeIdx,
                )
            } else {
                PageBar(
                    title = copy(UiMessages.usageTitle()),
                    onBack = onBack,
                    subtitle = subtitle.ifEmpty { null },
                )
            }

            if (isWide && vm.found && vm.supported && vm.hasAnyUsage) {
                val leftScroll = rememberScrollState()
                val rightScroll = rememberScrollState()
                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                    Column(Modifier.widthIn(max = 1120.dp).fillMaxSize().padding(horizontal = 28.dp)) {
                        UsageBanners(vm.bannersList, onRetry, copy, Modifier.padding(top = 8.dp))
                        Row(
                            Modifier.weight(1f).fillMaxWidth().padding(top = 6.dp),
                            horizontalArrangement = Arrangement.spacedBy(48.dp),
                            verticalAlignment = Alignment.Top,
                        ) {
                            Column(
                                Modifier.weight(0.54f).widthIn(max = 600.dp)
                                    .scrollEdgeFades(leftScroll).verticalScroll(leftScroll)
                                    .padding(bottom = 22.dp),
                            ) {
                                UsageHeroBlock(
                                    vm = vm,
                                    isWide = true,
                                    copy = copy,
                                    onClearSeries = { onSelectSeries("", false) },
                                )
                                Spacer(Modifier.height(16.dp))
                                UsageChartsStack(
                                    vm = vm,
                                    isWide = true,
                                    copy = copy,
                                    onScrub = onScrub,
                                )
                            }
                            Column(
                                Modifier.weight(0.46f)
                                    .scrollEdgeFades(rightScroll).verticalScroll(rightScroll)
                                    .padding(top = 20.dp, bottom = 22.dp),
                            ) {
                                UsageModelTable(
                                    vm = vm,
                                    isWide = true,
                                    copy = copy,
                                    onSelectSort = onSelectSort,
                                    onSelectSeries = { key, _ -> onSelectSeries(key, true) },
                                )
                            }
                        }
                    }
                }
            } else {
                val scrollState = rememberScrollState()
                val scope = rememberCoroutineScope()
                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                    Column(
                        Modifier
                            .widthIn(max = 560.dp)
                            .fillMaxSize()
                            .scrollEdgeFades(scrollState).verticalScroll(scrollState),
                    ) {
                        Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp)) {
                            if (!isWide) {
                                Spacer(Modifier.height(6.dp))
                                Segmented(
                                    items = ranges.map { it.second },
                                    selected = selectedRangeIdx,
                                    onSelect = handleSelectRangeIdx,
                                    modifier = Modifier.fillMaxWidth(),
                                )
                                if (preset == UsageRangePreset.USAGE_RANGE_PRESET_CUSTOM) {
                                    Spacer(Modifier.height(8.dp))
                                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                                        UsageCustomRangeTrigger(
                                            text = uiText(vm.customRangeText),
                                            onClick = { customPickerOpen = true },
                                        )
                                    }
                                }
                            }

                            UsageBanners(vm.bannersList, onRetry, copy, Modifier.padding(top = 8.dp))

                            when (vm.emptyKind) {
                                UsageEmptyKind.USAGE_EMPTY_KIND_LOADING -> {
                                    if (vm.showSkeleton) UsageLoadingSkeleton()
                                }
                                UsageEmptyKind.USAGE_EMPTY_KIND_NOT_FOUND -> {
                                    PageNote(uiText(vm.emptyTitle).ifEmpty { copy(UiMessages.settingsAndroidThisComputerIsOutsideTheCurrentTrustedDirectoryCheckThe()) })
                                }
                                UsageEmptyKind.USAGE_EMPTY_KIND_UNSUPPORTED,
                                UsageEmptyKind.USAGE_EMPTY_KIND_OFFLINE_EMPTY,
                                UsageEmptyKind.USAGE_EMPTY_KIND_LOAD_ERROR,
                                UsageEmptyKind.USAGE_EMPTY_KIND_ALL_SOURCES_UNAVAILABLE -> {
                                    GroupCard(Modifier.padding(top = 12.dp), listOf {
                                        Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                            Text(uiText(vm.emptyTitle), style = if (wideWindow()) T.s15b else T.s17b, color = p.ink)
                                            Text(uiText(vm.emptyBody), style = if (wideWindow()) T.s13 else T.s15, color = p.ink2)
                                            if (vm.emptyCanRetry) PillButton(copy(UiMessages.commonRetry()), onRetry, Modifier.fillMaxWidth().padding(top = 8.dp), ButtonKind.INK)
                                        }
                                    })
                                }
                                UsageEmptyKind.USAGE_EMPTY_KIND_NO_RECORDS -> {
                                    UsageEmptyRecordsView(vm = vm, copy = copy)
                                }
                                else -> {
                                    if (vm.hasAnyUsage) {
                                        UsageHeroBlock(
                                            vm = vm,
                                            isWide = false,
                                            copy = copy,
                                            onClearSeries = { onSelectSeries("", false) },
                                        )
                                        Spacer(Modifier.height(16.dp))
                                        UsageChartsStack(
                                            vm = vm,
                                            isWide = false,
                                            copy = copy,
                                            onScrub = onScrub,
                                        )
                                    }
                                }
                            }
                        }

                        if (vm.found && vm.supported && vm.hasAnyUsage) {
                            Spacer(Modifier.height(22.dp))
                            UsageModelTable(
                                vm = vm,
                                isWide = false,
                                copy = copy,
                                onSelectSort = onSelectSort,
                                onSelectSeries = { key, selecting ->
                                    onSelectSeries(key, true)
                                    if (selecting) {
                                        scope.launch { scrollState.animateScrollTo(0) }
                                    }
                                },
                            )
                        }
                        Spacer(Modifier.height(24.dp))
                    }
                }
            }
        }
    }

    if (customPickerOpen) {
        UsageCustomRangeSheet(
            vm,
            onApply = { s, e ->
                customPickerOpen = false
                onSelectCustomRange(s, e)
            },
            onDismiss = { customPickerOpen = false },
        )
    }
}

@Composable
private fun WideUsageToolbar(
    title: String,
    subtitle: String,
    onBack: () -> Unit,
    customDateText: String?,
    onOpenCustomDate: () -> Unit,
    rangeLabels: List<String>,
    selectedRangeIdx: Int,
    onSelectRangeIdx: (Int) -> Unit,
) {
    val p = pal
    val backLabel = uiText(UiMessages.commonBack())
    Column(Modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth().height(56.dp).padding(horizontal = 20.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            GlassButton(Lucide.ChevronLeft, backLabel, onBack, compact = true)
            Text(title, style = T.s16b, color = p.ink, maxLines = 1)
            Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                if (subtitle.isNotEmpty()) {
                    Text(subtitle, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            if (customDateText != null) {
                UsageCustomRangeTrigger(text = customDateText, onClick = onOpenCustomDate)
            }
            Segmented(
                items = rangeLabels,
                selected = selectedRangeIdx,
                onSelect = onSelectRangeIdx,
                modifier = Modifier.width(300.dp),
            )
        }
    }
}

@Composable
private fun UsageCustomRangeTrigger(text: String, onClick: () -> Unit) {
    val p = pal
    Row(
        Modifier
            .height(32.dp)
            .clip(Radii.R6)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(text, style = T.s13.copy(fontWeight = platformWeight(FontWeight.Medium)).digits(), color = p.link, maxLines = 1)
        Ic(Lucide.ChevronDown, 14.dp, p.link)
    }
}

@Composable
private fun UsageBanners(
    banners: List<UsageBannerView>,
    onRetry: () -> Unit,
    copy: MessageResolver,
    modifier: Modifier = Modifier,
) {
    if (banners.isEmpty()) return
    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (banner in banners) {
            val text = uiText(banner.text)
            if (text.isEmpty()) continue
            Notice(
                text,
                tone = if (banner.isError) NoticeTone.ERROR else NoticeTone.PLAIN,
                action = if (banner.canRetry) copy(UiMessages.commonRetry()) else null,
                onAction = if (banner.canRetry) onRetry else null,
            )
        }
    }
}

@Composable
private fun UsageHeroBlock(
    vm: UsageViewModel,
    isWide: Boolean,
    copy: MessageResolver,
    onClearSeries: () -> Unit,
) {
    val p = pal
    val hero = if (vm.hasHero()) vm.hero else UsageHeroView.getDefaultInstance()
    val comp = if (hero.hasComposition()) hero.composition else null
    val fontScale = LocalDensity.current.fontScale
    val compRowHeight = (if (isWide) 18.dp else 17.dp) * fontScale
    val minCompHeight = compRowHeight * max(0, hero.periodCompositionRows) + 5.dp
    val topMargin = if (isWide) 14.dp else 18.dp
    // The five numbers grow with the text, until they and the total no longer fit beside each other.
    val compWidth = (if (isWide) 168.dp else 132.dp) * fontScale
    val stacked = fontScale >= 1.3f
    val bigSize = if (isWide) 52.sp else 44.sp

    Spacer(Modifier.height(topMargin))

    // Scope line
    Row(
        Modifier.fillMaxWidth().heightIn(min = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        when {
            hero.scrubbing -> {
                val bucketLabel = uiText(hero.scopeText)
                Text(
                    bucketLabel,
                    style = T.s12.copy(fontWeight = platformWeight(FontWeight.Medium)).digits(),
                    color = p.ink,
                    maxLines = 1,
                )
                if (hero.hasSelectedModel) {
                    val modelSuffix = "· " + hero.selectedModel
                    Text(
                        modelSuffix,
                        style = T.s12,
                        color = p.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.MiddleEllipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                }
            }
            hero.hasSelectedModel -> {
                AgentMark(hero.selectedAgent, size = 13.dp, tint = p.ink2, named = false)
                Text(
                    hero.selectedModel,
                    style = T.s12.copy(fontWeight = platformWeight(FontWeight.Medium)),
                    color = p.ink,
                    maxLines = 1,
                    overflow = TextOverflow.MiddleEllipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                Box(
                    Modifier
                        .size(18.dp)
                        .clip(CircleShape)
                        .background(p.sel)
                        .semantics { contentDescription = copy(UiMessages.usageScopeClearA11Y()) }
                        .clickable(
                            role = Role.Button,
                            onClick = onClearSeries,
                        ),
                    contentAlignment = Alignment.Center,
                ) {
                    Ic(Lucide.X, 10.dp, p.ink)
                }
            }
            else -> {
                Text(
                    uiText(hero.scopeText),
                    style = T.s12,
                    color = p.ink2,
                    maxLines = 1,
                )
            }
        }
    }

    Spacer(Modifier.height(2.dp))

    val total: @Composable (Modifier) -> Unit = { modifier ->
        Column(modifier) {
            UsageTotal(uiText(hero.totalTokensText), copy(UiMessages.usageKpiUnitTokens()), bigSize, p.ink)
            Spacer(Modifier.height(3.dp))
            Box(Modifier.heightIn(min = 17.dp * fontScale)) {
                val took = uiText(hero.sublineText)
                val compared = uiText(hero.deltaText)
                val style = ts(12.sp, lineHeight = 17f / 12f).digits()
                if (took.isNotEmpty() && compared.isNotEmpty()) {
                    OneLineOrTwo(AnnotatedString(took), AnnotatedString(compared), style, p.ink2, align = Alignment.Start)
                } else {
                    Text(took + compared, style = style, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
    val parts: @Composable (Modifier) -> Unit = { modifier ->
        Column(modifier.heightIn(min = minCompHeight).padding(top = 5.dp)) {
            if (comp != null) {
                val compTextSize = if (isWide) 12.5.sp else 12.sp
                val items = listOf(
                    Triple(copy(UiMessages.usageCompUncached()), uiText(comp.uncachedInputText), false),
                    Triple(copy(UiMessages.usageCompCacheRead()), uiText(comp.cacheReadText), false),
                    Triple(copy(UiMessages.usageCompCacheWrite()), uiText(comp.cacheWriteText), false),
                    Triple(copy(UiMessages.usageCompOutput()), uiText(comp.outputText), false),
                    Triple(copy(UiMessages.usageCompReasoningLabel()), uiText(comp.reasoningOutputText), true),
                ).filter { it.second.isNotEmpty() }
                items.forEach { (label, amountText, indent) ->
                    Row(
                        Modifier.fillMaxWidth().height(compRowHeight),
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(
                            label,
                            style = ts(compTextSize),
                            color = p.ink2,
                            modifier = Modifier.alignByBaseline().padding(start = if (indent) 10.dp else 0.dp),
                            maxLines = 1,
                        )
                        Text(
                            amountText,
                            style = ts(compTextSize, if (indent) FontWeight.Normal else FontWeight.Medium).digits(),
                            color = if (indent) p.ink2 else p.ink,
                            modifier = Modifier.alignByBaseline(),
                            maxLines = 1,
                        )
                    }
                }
            }
        }
    }

    if (stacked) {
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            total(Modifier.fillMaxWidth())
            parts(Modifier.fillMaxWidth())
        }
    } else {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.Top) {
            total(Modifier.weight(1f))
            parts(Modifier.width(compWidth))
        }
    }
}

/**
 * The total and its unit, smaller where they would not fit. Its line is as high, and its baseline where it is, whatever
 * the number: a Chinese unit brings the metrics of another font, and the number would move as a finger goes over the charts.
 */
@Composable
private fun UsageTotal(number: String, unit: String, size: TextUnit, color: Color) {
    val density = LocalDensity.current
    val measurer = rememberTextMeasurer()
    val numberStyle = ts(size, FontWeight.Bold, 1f).copy(letterSpacing = (-0.8).sp).digits()
    val unitStyle = ts(13.sp, FontWeight.Medium)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val gap = 5.dp
        val room = constraints.maxWidth - with(density) { gap.roundToPx() } - measurer.measure(unit, unitStyle, maxLines = 1, softWrap = false).size.width
        val natural = measurer.measure(number, numberStyle, maxLines = 1, softWrap = false).size.width
        val shown = if (natural > room) numberStyle.copy(fontSize = size * (room.coerceAtLeast(1) / natural.toFloat())) else numberStyle
        val lineHeight = with(density) { (size * 1.14f).roundToPx() }
        val baseline = with(density) { (size * 0.96f).roundToPx() }
        val onLine = Modifier.layout { measurable, constraints ->
            val text = measurable.measure(constraints)
            layout(text.width, lineHeight, mapOf(FirstBaseline to baseline)) { text.place(0, baseline - text[FirstBaseline]) }
        }
        Row {
            Text(number, style = shown, color = color, maxLines = 1, softWrap = false, modifier = Modifier.alignByBaseline().then(onLine))
            Text(unit, style = unitStyle, color = pal.ink2, maxLines = 1, softWrap = false, modifier = Modifier.padding(start = gap).alignByBaseline())
        }
    }
}

@Composable
private fun UsageEmptyRecordsView(
    vm: UsageViewModel,
    copy: MessageResolver,
) {
    val p = pal
    val ticks = if (vm.hasBarChart()) vm.barChart.ticksList else emptyList()
    Spacer(Modifier.height(18.dp))
    Text(uiText(vm.hero.scopeText), style = T.s12, color = p.ink2, maxLines = 1)
    Spacer(Modifier.height(2.dp))
    UsageTotal(uiText(vm.hero.totalTokensText), copy(UiMessages.usageKpiUnitTokens()), 44.sp, p.ink3)
    Spacer(Modifier.height(20.dp + 16.dp))
    Column(Modifier.fillMaxWidth()) {
        Box(Modifier.fillMaxWidth().height(108.dp), contentAlignment = Alignment.Center) {
            Text(uiText(vm.emptyTitle), style = T.s13, color = p.ink2)
        }
        Box(Modifier.fillMaxWidth().height(1.dp).background(p.faint))
        Spacer(Modifier.height(4.dp))
        UsageAxisRow(ticks = ticks)
    }
}

@Composable
private fun UsageChartsStack(
    vm: UsageViewModel,
    isWide: Boolean,
    copy: MessageResolver,
    onScrub: (Int, Boolean) -> Unit,
) {
    val p = pal
    val haptic = LocalHapticFeedback.current
    val density = LocalDensity.current
    val barH = if (isWide) 150.dp else 108.dp
    val stripH = if (isWide) 34.dp else 26.dp
    val topPadDp = 12.dp

    val barChart = if (vm.hasBarChart()) vm.barChart else null
    val buckets = barChart?.bucketsList ?: emptyList()
    val n = buckets.size
    val hero = if (vm.hasHero()) vm.hero else null
    val scrubbing = (hero?.scrubbing == true) && n > 0
    val scrubIdx = hero?.scrubBucketIndex ?: -1
    val hasSelected = hero?.hasSelectedModel == true

    val ticks = barChart?.ticksList ?: emptyList()

    val chartsA11y = uiText(vm.chartsA11YLabel)
    val maxLabel = if (barChart != null) uiText(barChart.yMaxText) else ""

    val labelStrokePaint = remember(p.base, density) {
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            style = Paint.Style.STROKE
            strokeWidth = with(density) { 4.dp.toPx() }
            strokeJoin = Paint.Join.ROUND
            color = p.base.toArgb()
            textSize = with(density) { 10.5.sp.toPx() }
            textAlign = Paint.Align.RIGHT
        }
    }
    val labelFillPaint = remember(p.ink2, density) {
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            style = Paint.Style.FILL
            color = p.ink2.toArgb()
            textSize = with(density) { 10.5.sp.toPx() }
            textAlign = Paint.Align.RIGHT
        }
    }

    Column(Modifier.fillMaxWidth().semantics { contentDescription = chartsA11y }) {
        Box(
            Modifier
                .fillMaxWidth()
                .pointerInput(n) {
                    if (n <= 0) return@pointerInput
                    val slop = viewConfiguration.touchSlop
                    awaitEachGesture {
                        val down = awaitFirstDown(requireUnconsumed = false)
                        val startPos = down.position
                        var active = false
                        var lastBucket = -1
                        try {
                            val early = withTimeoutOrNull(150L) {
                                while (true) {
                                    val ev = awaitPointerEvent()
                                    val change = ev.changes.firstOrNull { it.id == down.id } ?: ev.changes.firstOrNull()
                                    if (change == null || !change.pressed) return@withTimeoutOrNull "up"
                                    if ((change.position - startPos).getDistance() > slop) return@withTimeoutOrNull "moved"
                                }
                            }
                            if (early != null) return@awaitEachGesture
                            active = true
                            haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                            val wPx = size.width.coerceAtLeast(1)
                            val b0 = ((startPos.x / wPx.toFloat()) * n).toInt().coerceIn(0, n - 1)
                            lastBucket = b0
                            onScrub(b0, false)
                            while (true) {
                                val ev = awaitPointerEvent()
                                val change = ev.changes.firstOrNull { it.id == down.id } ?: ev.changes.firstOrNull()
                                if (change == null || !change.pressed) break
                                change.consume()
                                val next = ((change.position.x / wPx.toFloat()) * n).toInt().coerceIn(0, n - 1)
                                if (next != lastBucket) {
                                    lastBucket = next
                                    haptic.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                                    onScrub(next, false)
                                }
                            }
                        } finally {
                            if (active) onScrub(0, true)
                        }
                    }
                },
        ) {
            Column(Modifier.fillMaxWidth()) {
                // Bar chart
                Canvas(Modifier.fillMaxWidth().height(barH)) {
                    val w = size.width
                    val h = size.height
                    val topPx = topPadDp.toPx()
                    val innerH = (h - topPx).coerceAtLeast(1f)
                    val midY = topPx + innerH / 2f

                    drawLine(p.hair, Offset(0f, topPx), Offset(w, topPx), strokeWidth = 1.dp.toPx())
                    drawLine(p.hair, Offset(0f, midY), Offset(w, midY), strokeWidth = 1.dp.toPx())

                    val yMax = (barChart?.yMax ?: 0L).toDouble()
                    if (yMax > 0.0 && n > 0) {
                        val bw = w / n.toFloat()
                        val gap = (if (n > 26) 2.dp else 3.dp).toPx()
                        val barW = (bw - gap).coerceAtLeast(1f)
                        val minH = 1.5.dp.toPx()
                        val rx = CornerRadius(1.5.dp.toPx(), 1.5.dp.toPx())

                        buckets.forEachIndexed { i, b ->
                            val allTok = b.allTokens.toDouble()
                            if (allTok <= 0.0) return@forEachIndexed
                            val x = i * bw + gap / 2f
                            val allH = max(minH, ((allTok / yMax) * innerH).toFloat()).coerceAtMost(innerH)
                            val activeScrub = scrubbing && scrubIdx == i
                            // Strictly single uniform `p.data` for bars (never dual-opacity `data`);
                            // active scrubbed bar steps up to `p.ink`.
                            if (hasSelected) {
                                drawRoundRect(
                                    color = p.soft,
                                    topLeft = Offset(x, h - allH),
                                    size = Size(barW, allH),
                                    cornerRadius = rx,
                                )
                                val selTok = b.selectedTokens.toDouble()
                                if (selTok > 0.0) {
                                    val selH = max(minH, ((selTok / yMax) * innerH).toFloat()).coerceAtMost(innerH)
                                    drawRoundRect(
                                        color = if (activeScrub) p.ink else p.data,
                                        topLeft = Offset(x, h - selH),
                                        size = Size(barW, selH),
                                        cornerRadius = rx,
                                    )
                                }
                            } else {
                                drawRoundRect(
                                    color = if (activeScrub) p.ink else p.data,
                                    topLeft = Offset(x, h - allH),
                                    size = Size(barW, allH),
                                    cornerRadius = rx,
                                )
                            }
                        }

                        // Only the top label is drawn on the bars: a second number sitting over the
                        // bars at half height read as a second scale. The half-height line alone still
                        // gives a sense of proportion.
                        val labelOffset = 4.dp.toPx()
                        if (maxLabel.isNotEmpty()) {
                            drawIntoCanvas { canvas ->
                                val nc = canvas.nativeCanvas
                                nc.drawText(maxLabel, w, topPx - labelOffset, labelStrokePaint)
                                nc.drawText(maxLabel, w, topPx - labelOffset, labelFillPaint)
                            }
                        }
                    }

                    val baseY = h - 0.5.dp.toPx()
                    drawLine(p.faint, Offset(0f, baseY), Offset(w, baseY), strokeWidth = 1.dp.toPx())
                }

                // Strip 1: Cache Hit (`ink2`)
                UsageMetricStrip(
                    label = copy(UiMessages.usageStripCacheHit()),
                    unit = null,
                    strip = if (vm.hasCacheHitStrip()) vm.cacheHitStrip else null,
                    scrubbing = scrubbing,
                    scrubIdx = scrubIdx,
                    stripHeight = stripH,
                    noSampleA11y = copy(UiMessages.usageNoSampleA11Y()),
                )

                // Strip 2: Output Speed (`ink2`)
                UsageMetricStrip(
                    label = copy(UiMessages.usageStripSpeed()),
                    unit = copy(UiMessages.usageKpiUnitToks()),
                    strip = if (vm.hasOutputSpeedStrip()) vm.outputSpeedStrip else null,
                    scrubbing = scrubbing,
                    scrubIdx = scrubIdx,
                    stripHeight = stripH,
                    noSampleA11y = copy(UiMessages.usageNoSampleA11Y()),
                )

                // Strip 3: TTFT (`ink2`)
                UsageMetricStrip(
                    label = copy(UiMessages.usageStripTtft()),
                    unit = null,
                    strip = if (vm.hasTtftStrip()) vm.ttftStrip else null,
                    scrubbing = scrubbing,
                    scrubIdx = scrubIdx,
                    stripHeight = stripH,
                    noSampleA11y = copy(UiMessages.usageNoSampleA11Y()),
                )
            }

            if (scrubbing && scrubIdx in 0 until n) {
                Canvas(Modifier.matchParentSize()) {
                    val cx = ((scrubIdx + 0.5f) / n.toFloat()) * size.width
                    drawLine(p.ink2, Offset(cx, 0f), Offset(cx, size.height), strokeWidth = 1.dp.toPx())
                }
            }
        }

        Spacer(Modifier.height(4.dp))
        UsageAxisRow(ticks = ticks)
    }
}

@Composable
private fun UsageMetricStrip(
    label: String,
    unit: String?,
    strip: UsageMetricStripView?,
    scrubbing: Boolean,
    scrubIdx: Int,
    stripHeight: androidx.compose.ui.unit.Dp,
    noSampleA11y: String,
) {
    val p = pal
    val headHeight = 17.dp * LocalDensity.current.fontScale
    Spacer(Modifier.height(12.dp))
    if (strip == null || !strip.hasRange) {
        Row(Modifier.fillMaxWidth().height(headHeight), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(label, style = T.s12, color = p.ink2, modifier = Modifier.alignByBaseline())
            Text(EN_DASH, style = T.s13b, color = p.ink3, modifier = Modifier.alignByBaseline().semantics { contentDescription = noSampleA11y })
        }
        Spacer(Modifier.fillMaxWidth().height(stripHeight))
        return
    }

    val curStr = if (strip.hasValue) uiText(strip.currentValueText).ifEmpty { EN_DASH } else EN_DASH
    val minStr = uiText(strip.minValueText)
    val maxStr = uiText(strip.maxValueText)
    val showRange = strip.showRange && minStr.isNotEmpty() && maxStr.isNotEmpty()

    Row(Modifier.fillMaxWidth().height(headHeight), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(label, style = T.s12, color = p.ink2, maxLines = 1, modifier = Modifier.alignByBaseline())
        Text(
            curStr,
            style = T.s13b.copy(fontSize = 13.5.sp).digits(),
            color = if (strip.hasValue) p.ink else p.ink3,
            modifier = Modifier.alignByBaseline().then(if (strip.hasValue) Modifier else Modifier.semantics { contentDescription = noSampleA11y }),
            maxLines = 1,
        )
        if (strip.hasValue && unit != null) {
            Text(unit, style = T.s12, color = p.ink2, maxLines = 1, modifier = Modifier.alignByBaseline())
        }
        Spacer(Modifier.weight(1f))
        if (showRange) {
            val rangeText = listOf(minStr, maxStr).joinToString(" – ")
            Text(rangeText, style = T.s12.copy(fontSize = 11.sp).digits(), color = p.ink2, maxLines = 1, modifier = Modifier.alignByBaseline())
        }
    }

    Canvas(Modifier.fillMaxWidth().height(stripHeight)) {
        val w = size.width
        val h = size.height
        val pad = 3.dp.toPx()
        val innerH = (h - pad * 2f).coerceAtLeast(1f)
        val span = max(strip.scaleMax - strip.scaleMin, 1e-9)

        fun pointCoord(pts: List<io.github.lewin671.remoteagent.core.proto.UsageStripPointView>, i: Int): Offset? {
            if (i !in pts.indices || !pts[i].hasValue) return null
            val n = pts.size
            val x = ((i + 0.5f) / n.toFloat()) * w
            val y = h - pad - (((pts[i].value - strip.scaleMin) / span) * innerH).toFloat()
            return Offset(x, y)
        }

        fun drawSeries(
            pts: List<io.github.lewin671.remoteagent.core.proto.UsageStripPointView>,
            strokeColor: Color,
            strokeWidthPx: Float,
            drawDots: Boolean,
        ) {
            val n = pts.size
            if (n == 0) return
            val path = Path()
            var pen = false
            for (i in 0 until n) {
                val c = pointCoord(pts, i)
                if (c == null) {
                    pen = false
                    continue
                }
                val prev = pointCoord(pts, i - 1)
                val next = pointCoord(pts, i + 1)
                if (prev == null && next == null) {
                    if (drawDots) {
                        drawCircle(color = strokeColor, radius = 1.8.dp.toPx(), center = c)
                    }
                    pen = false
                    continue
                }
                if (!pen) path.moveTo(c.x, c.y) else path.lineTo(c.x, c.y)
                pen = true
            }
            if (!path.isEmpty) {
                drawPath(
                    path = path,
                    color = strokeColor,
                    style = Stroke(width = strokeWidthPx, cap = StrokeCap.Round, join = StrokeJoin.Round),
                )
            }
        }

        val hasSel = strip.selectedPointsList.isNotEmpty()
        if (hasSel) {
            drawSeries(strip.allPointsList, p.faint, 1.2.dp.toPx(), drawDots = false)
        }
        val frontPts = if (hasSel) strip.selectedPointsList else strip.allPointsList
        drawSeries(frontPts, p.ink2, 1.6.dp.toPx(), drawDots = true)

        val markOffset = if (scrubbing) {
            pointCoord(frontPts, scrubIdx)
        } else {
            pointCoord(frontPts, strip.lastValidIndex)
        }
        if (markOffset != null) {
            if (scrubbing) {
                drawCircle(color = p.base, radius = 3.dp.toPx(), center = markOffset)
                drawCircle(
                    color = p.ink,
                    radius = 3.dp.toPx(),
                    center = markOffset,
                    style = Stroke(width = 1.6.dp.toPx()),
                )
            } else {
                drawCircle(color = p.ink2, radius = 2.2.dp.toPx(), center = markOffset)
            }
        }
    }
}

@Composable
private fun UsageAxisRow(ticks: List<UsageAxisTickView>) {
    val p = pal
    Box(Modifier.fillMaxWidth().height(20.dp)) {
        ticks.forEach { tick ->
            Text(
                uiText(tick.label),
                style = T.s12.copy(fontSize = 10.5.sp).digits(),
                color = p.ink2,
                maxLines = 1,
                softWrap = false,
                modifier = Modifier.layout { measurable, constraints ->
                    val placeable = measurable.measure(constraints.copy(minWidth = 0))
                    val w = constraints.maxWidth
                    val anchor = ((tick.pct.toFloat() / 100f) * w).roundToInt()
                    val rawX = when {
                        tick.align < 0 -> anchor
                        tick.align > 0 -> anchor - placeable.width
                        else -> anchor - placeable.width / 2
                    }
                    val x = rawX.coerceIn(0, max(0, w - placeable.width))
                    layout(placeable.width, placeable.height) {
                        placeable.place(x, 4.dp.roundToPx())
                    }
                },
            )
        }
    }
}

@Composable
internal fun UsageModelTable(
    vm: UsageViewModel,
    isWide: Boolean,
    copy: MessageResolver = uiText(),
    onSelectSort: (UsageSortColumn) -> Unit = {},
    onSelectSeries: (String, Boolean) -> Unit = { _, _ -> },
) {
    val p = pal
    val sortBy = vm.sortBy
    val noSampleA11y = copy(UiMessages.usageNoSampleA11Y())
    val density = LocalDensity.current
    Column(Modifier.fillMaxWidth().testTag("usage-model-table")) {
        BoxWithConstraints {
            // The columns grow with the text up to 1.3, and only as far as the name and the bar before them keep 40.
            val room = maxWidth - (if (isWide) 32.dp else 64.dp) - 8.dp * 4 - 40.dp
            val fontScale = minOf(density.fontScale, 1.3f, (room / 198.dp).coerceAtLeast(1f))
            val colScale = fontScale.coerceAtLeast(1f)
            val tokensW = 62.dp * colScale
            val cacheW = 42.dp * colScale
            val speedW = 48.dp * colScale
            val ttftW = 44.dp * colScale
            val sortCols = listOf(
                UsageSortColumn.USAGE_SORT_COLUMN_TOKENS to tokensW,
                UsageSortColumn.USAGE_SORT_COLUMN_CACHE_HIT to cacheW,
                UsageSortColumn.USAGE_SORT_COLUMN_SPEED to speedW,
                UsageSortColumn.USAGE_SORT_COLUMN_TTFT to ttftW,
            )

            CompositionLocalProvider(LocalDensity provides Density(density.density, fontScale)) {
                Column {
                    // Table header horizontal inset matches data row content (32dp on phone = 16 + 6 + 10; 16dp on wide = 6 + 10)
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(horizontal = if (isWide) 16.dp else 32.dp)
                            .padding(bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Text(
                            copy(UiMessages.usageColModel()),
                            style = T.s12.copy(fontSize = 11.5.sp),
                            color = p.ink2,
                            modifier = Modifier.weight(1f),
                            maxLines = 1,
                        )
                        sortCols.forEachIndexed { idx, (col, w) ->
                            val headerText = if (idx < vm.sortHeaderTextsCount) uiText(vm.getSortHeaderTexts(idx)) else ""
                            SortHeaderCell(headerText, col, sortBy, w, onSelectSort)
                        }
                    }

                    val cardShape = if (isWide) Radii.R16 else Radii.R26
                    val rowShape = if (isWide) Radii.R10 else Radii.R20
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .padding(horizontal = if (isWide) 0.dp else 16.dp)
                            .clip(cardShape)
                            .background(p.groupSurface())
                            .rim(p.dark, cardShape)
                            .padding(6.dp),
                    ) {
                        vm.rowsList.forEachIndexed { idx, row ->
                            val prevSel = idx > 0 && vm.rowsList[idx - 1].selected
                            if (idx > 0 && !row.selected && !prevSel) {
                                Box(Modifier.fillMaxWidth().padding(horizontal = 10.dp).height(0.5.dp).background(p.hair))
                            }
                            Column(
                                Modifier
                                    .fillMaxWidth()
                                    .clip(rowShape)
                                    .background(if (row.selected) p.sel else Color.Transparent)
                                    .rowClickable(role = Role.Button, minHeight = 48.dp) {
                                        onSelectSeries(row.seriesKey, !row.selected)
                                    }
                                    .padding(start = 10.dp, end = 10.dp, top = 9.dp, bottom = 10.dp),
                            ) {
                                Row(
                                    Modifier.fillMaxWidth().heightIn(min = 18.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    AgentMark(row.agent, size = 13.dp, tint = p.ink2, named = false)
                                    Text(
                                        row.model,
                                        style = T.s13.copy(fontSize = 13.5.sp, fontWeight = platformWeight(FontWeight.Medium)),
                                        color = p.ink,
                                        maxLines = 1,
                                        overflow = TextOverflow.MiddleEllipsis,
                                        modifier = Modifier.weight(1f),
                                    )
                                    val deltaStr = uiText(row.deltaText)
                                    if (deltaStr.isNotEmpty()) {
                                        Text(deltaStr, style = T.s12.copy(fontSize = 11.5.sp).digits(), color = p.ink2, maxLines = 1)
                                    }
                                }

                                Spacer(Modifier.height(5.dp))

                                Row(
                                    Modifier.fillMaxWidth().heightIn(min = 17.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Box(
                                        Modifier
                                            .weight(1f)
                                            .height(3.dp)
                                            .clip(RoundedCornerShape(1.5.dp))
                                            .background(p.soft),
                                    ) {
                                        val frac = row.shareRatio.toFloat().coerceIn(0f, 1f)
                                        Box(
                                            Modifier
                                                .fillMaxHeight()
                                                .widthIn(min = 2.dp)
                                                .fillMaxWidth(frac)
                                                .clip(RoundedCornerShape(1.5.dp))
                                                .background(if (row.selected) p.ink else p.data),
                                        )
                                    }

                                    Text(
                                        uiText(row.totalTokensText),
                                        style = T.s13b.digits(),
                                        color = p.ink,
                                        textAlign = TextAlign.End,
                                        maxLines = 1,
                                        softWrap = false,
                                        modifier = Modifier.alignByBaseline().width(tokensW),
                                    )
                                    MetricCell(
                                        text = if (row.hasCacheHit) uiText(row.cacheHitText).ifEmpty { EN_DASH } else EN_DASH,
                                        hasValue = row.hasCacheHit,
                                        width = cacheW,
                                        noSampleA11y = noSampleA11y,
                                        modifier = Modifier.alignByBaseline(),
                                    )
                                    MetricCell(
                                        text = if (row.hasSpeed) uiText(row.speedText).ifEmpty { EN_DASH } else EN_DASH,
                                        hasValue = row.hasSpeed,
                                        width = speedW,
                                        noSampleA11y = noSampleA11y,
                                        modifier = Modifier.alignByBaseline(),
                                    )
                                    MetricCell(
                                        text = if (row.hasTtft) uiText(row.ttftText).ifEmpty { EN_DASH } else EN_DASH,
                                        hasValue = row.hasTtft,
                                        width = ttftW,
                                        noSampleA11y = noSampleA11y,
                                        modifier = Modifier.alignByBaseline(),
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        val noteInset = if (isWide) 8.dp else 24.dp
        Hint(copy(UiMessages.usageFooterNote()), inset = noteInset)
        if (vm.hasUnsupportedFootnote()) {
            val extra = uiText(vm.unsupportedFootnote)
            if (extra.isNotEmpty()) Hint(extra, inset = noteInset)
        }
    }
}

@Composable
private fun SortHeaderCell(
    headerText: String,
    column: UsageSortColumn,
    activeSort: UsageSortColumn,
    width: androidx.compose.ui.unit.Dp,
    onSelect: (UsageSortColumn) -> Unit,
) {
    val p = pal
    val active = activeSort == column
    Box(
        Modifier
            .width(width)
            .heightIn(min = 24.dp)
            .clickable(role = Role.Button) { onSelect(column) },
        contentAlignment = Alignment.CenterEnd,
    ) {
        Text(
            headerText,
            style = T.s12.copy(
                fontSize = 11.5.sp,
                fontWeight = if (active) platformWeight(FontWeight.SemiBold) else FontWeight.Normal,
            ),
            color = if (active) p.ink else p.ink2,
            textAlign = TextAlign.End,
            maxLines = 1,
            softWrap = false,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun MetricCell(
    text: String,
    hasValue: Boolean,
    width: androidx.compose.ui.unit.Dp,
    noSampleA11y: String,
    modifier: Modifier = Modifier,
) {
    val p = pal
    Text(
        text,
        style = T.s13.digits(),
        color = if (hasValue) p.ink else p.ink3,
        textAlign = TextAlign.End,
        maxLines = 1,
        softWrap = false,
        modifier = modifier.width(width).let { base ->
            if (hasValue) base else base.semantics { contentDescription = noSampleA11y }
        },
    )
}

@Composable
private fun UsageLoadingSkeleton() {
    val p = pal
    Box(
        Modifier.fillMaxWidth().padding(top = 16.dp).height(260.dp)
            .clip(Radii.R18)
            .background(p.card),
    )
}

/** 自定义: the first and the last day, each picked on the calendar from the days that can have numbers. */
@Composable
private fun UsageCustomRangeSheet(vm: UsageViewModel, onApply: (Long, Long) -> Unit, onDismiss: () -> Unit) {
    if (vm.minDayMs <= 0L || vm.maxDayMs < vm.minDayMs) return
    val copy = uiText()
    val zone = ZoneId.systemDefault()
    fun day(ms: Long): LocalDate = Instant.ofEpochMilli(ms).atZone(zone).toLocalDate()
    fun ms(day: LocalDate): Long = day.atStartOfDay(zone).toInstant().toEpochMilli()
    fun label(day: LocalDate) = copy(UiMessages.usageCustomRangeSingleDay(day = day.dayOfMonth, month = day.monthValue, year = day.year))
    val first = day(vm.minDayMs)
    val last = day(vm.maxDayMs)
    var start by remember { mutableStateOf((if (vm.customStartMs > 0L) day(vm.customStartMs) else first).coerceIn(first, last)) }
    var end by remember { mutableStateOf((if (vm.customEndMs > 0L) day(vm.customEndMs) else last).coerceIn(start, last)) }
    var pickingStart by remember { mutableStateOf(false) }
    var pickingEnd by remember { mutableStateOf(false) }

    Sheet(onDismiss) {
        SheetHead(copy(UiMessages.usageRangeCustom()), copy(UiMessages.commonDone()), { onApply(ms(start), ms(end)) })
        GroupCard(rows = listOf(
            { GRow(copy(UiMessages.usageCustomStartLabel()), label(start), { pickingStart = true }, chevron = true) },
            { GRow(copy(UiMessages.usageCustomEndLabel()), label(end), { pickingEnd = true }, chevron = true) },
        ))
        Hint(copy(UiMessages.usageCustomRangeLimitHint()))
    }
    if (pickingStart) DateDialog(start, { pickingStart = false }, within = first..last) {
        pickingStart = false
        start = it
        end = maxOf(end, it)
    }
    if (pickingEnd) DateDialog(end, { pickingEnd = false }, within = start..last) {
        pickingEnd = false
        end = it
    }
}
