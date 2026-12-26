package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.ScheduleZones
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ScheduleEvent
import io.github.lewin671.remoteagent.core.proto.ScheduleFormUpdateTimingAction
import io.github.lewin671.remoteagent.core.proto.ScheduleIntervalUnit
import io.github.lewin671.remoteagent.core.proto.ScheduleMutationRef
import io.github.lewin671.remoteagent.core.proto.ScheduleMutationView
import io.github.lewin671.remoteagent.core.proto.ScheduleTimingDraftView
import io.github.lewin671.remoteagent.core.proto.ScheduleTimingEnd
import io.github.lewin671.remoteagent.core.proto.ScheduleTimingKind
import java.time.LocalDate
import java.time.LocalTime
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale

@Composable
internal fun ScheduleTimeSheet(
    draft: ScheduleTimingDraftView,
    mutation: ScheduleMutationView = ScheduleMutationView.getDefaultInstance(),
    formKey: String = "",
    enabled: Boolean = true,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onApplied: () -> Unit = {},
    close: () -> Unit = {},
) {
    val copy = uiText()
    fun update(build: ScheduleFormUpdateTimingAction.Builder.() -> Unit) = onEvent {
        setScheduleFormUpdateTiming(ScheduleFormUpdateTimingAction.newBuilder().setFormKey(formKey).apply(build))
    }
    val (intervalInput, onInterval) = rememberDraftTextState(formKey, draft.interval, 0) { next -> update { setInterval(next) } }
    val (countInput, onCount) = rememberDraftTextState(formKey, draft.count, 0) { next -> update { setCount(next) } }
    // Its edits are sent by [changeZone], with the end date they move.
    val (zoneInput, onZone) = rememberDraftTextState(formKey, draft.zone, 0) {}
    var atDirty by remember(formKey) { mutableStateOf(false) }
    var untilDirty by remember(formKey) { mutableStateOf(false) }
    var lastValidOnceDate by remember(formKey) { mutableStateOf("") }
    var lastValidOnceTime by remember(formKey) { mutableStateOf("") }
    var lastValidUntilDate by remember(formKey) { mutableStateOf("") }
    var initialAppliedSeq by remember(formKey) { mutableStateOf(draft.appliedSeq) }
    var pickingTime by remember { mutableStateOf(false) }
    var pickingDate by remember { mutableStateOf(false) }
    var pickingUntil by remember { mutableStateOf(false) }

    LaunchedEffect(draft.atMs) { if (draft.atMs > 0L) atDirty = false }
    LaunchedEffect(draft.appliedSeq) {
        if (draft.appliedSeq > initialAppliedSeq) {
            initialAppliedSeq = draft.appliedSeq
            onApplied()
        }
    }
    fun pickedOrToday(date: String) = runCatching { LocalDate.parse(date) }.getOrElse { LocalDate.now() }

    val effectiveZone = zoneInput.trim()
    val display = ScheduleZones.resolveDisplayedTiming(
        isOnce = draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE,
        draftDate = draft.date,
        draftTime = draft.time,
        draftAtMs = draft.atMs,
        atDirty = atDirty,
        lastValidOnceDate = lastValidOnceDate,
        lastValidOnceTime = lastValidOnceTime,
        draftUntilDate = draft.untilDate,
        draftUntilMs = draft.untilMs,
        untilDirty = untilDirty,
        lastValidUntilDate = lastValidUntilDate,
        zoneInput = zoneInput,
    )
    LaunchedEffect(display.formattedOnce) {
        display.formattedOnce?.let { (d, t) ->
            lastValidOnceDate = d
            lastValidOnceTime = t
        }
    }
    LaunchedEffect(display.formattedUntil) {
        display.formattedUntil?.let { lastValidUntilDate = it }
    }
    val displayedOnceDate = display.onceDate
    val displayedOnceTime = display.onceTime
    val displayedUntilDate = display.untilDate

    fun changeZone(nextRaw: String) {
        onZone(nextRaw)
        val change = ScheduleZones.resolveZoneChange(
            hasEndDate = draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE,
            nextZoneRaw = nextRaw,
            currentZone = draft.zone,
            draftUntilMs = draft.untilMs,
            displayedUntilDate = displayedUntilDate,
            untilDefaultTime = draft.untilDefaultTime,
            untilDefaultSecond = draft.untilDefaultSecond,
        )
        if (change.convertedUntilDate != null) untilDirty = false
        update {
            setZone(change.nextZone)
            change.anchorMs?.let { setUntilMs(it) }
            change.convertedUntilDate?.let { setUntilDate(it) }
        }
    }

    val kindSegs = listOf(
        ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE,
        ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY,
        ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY,
        ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL,
    )
    val unitSegs = listOf(
        ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_MINUTES,
        ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_HOURS,
        ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_DAYS,
        ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_SECONDS,
    )
    val endSegs = listOf(
        ScheduleTimingEnd.SCHEDULE_TIMING_END_NEVER,
        ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT,
        ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE,
    )
    val busy = mutation.busy
    val sheetEnabled = enabled && !busy

    fun applyNow() {
        if (!draft.timingDoneEnabled) return
        val res = ScheduleZones.resolveTimingApply(
            isOnce = draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE,
            hasEndDate = draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE,
            zoneInput = zoneInput,
            draftZone = draft.zone,
            draftAtMs = draft.atMs,
            atDirty = atDirty,
            displayedOnceDate = displayedOnceDate,
            displayedOnceTime = displayedOnceTime,
            draftUntilMs = draft.untilMs,
            untilDirty = untilDirty,
            displayedUntilDate = displayedUntilDate,
            untilDefaultTime = draft.untilDefaultTime,
            untilDefaultSecond = draft.untilDefaultSecond,
        )
        update {
            setExpectedRevision(draft.timingRevision)
            if (res.zone != draft.zone) setZone(res.zone)
            if (draft.showTimezone) setZoneValid(res.zoneValid)
            res.resolvedAtMs?.let { setAtMs(it) }
            setAtDstGap(res.atDstGap)
            res.resolvedUntilDate?.let { setUntilDate(it) }
            res.resolvedUntilMs?.let { setUntilMs(it) }
            setUntilDstGap(res.untilDstGap)
            setApply(true)
            if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL) setInterval(intervalInput)
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT) setCount(countInput)
        }
    }

    val localeTag = LocalMessageLocale.current
    val days = remember(localeTag) {
        DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM).withLocale(Locale.forLanguageTag(localeTag))
    }
    // 2026-12-25 is how the core keeps a day, not how anyone writes one.
    fun inWords(date: String) = runCatching { LocalDate.parse(date).format(days) }.getOrDefault(date)
    val timeRow = @Composable {
        ScheduleSetting(copy(UiMessages.scheduleTime()), displayedOnceTime, sheetEnabled) { pickingTime = true }
    }
    val kindRows = buildList<@Composable () -> Unit> {
        when (draft.kind) {
            ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE -> {
                add { ScheduleSetting(copy(UiMessages.scheduleAndroidDate()), inWords(displayedOnceDate), sheetEnabled) { pickingDate = true } }
                add(timeRow)
            }
            ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL -> {
                add {
                    val units = listOf(copy(UiMessages.scheduleMinutes()), copy(UiMessages.scheduleHours()), copy(UiMessages.scheduleDays()), copy(UiMessages.scheduleSeconds()))
                    ScheduleEntry(
                        copy(UiMessages.scheduleEvery()),
                        intervalInput,
                        sheetEnabled,
                        number = true,
                        end = {
                            MenuValue(copy(UiMessages.scheduleUnit()), units, unitSegs.indexOf(draft.unit).coerceAtLeast(0), sheetEnabled) { idx -> update { setUnit(unitSegs[idx]) } }
                        },
                        onChange = onInterval,
                    )
                }
            }
            else -> {
                add(timeRow)
                if (draft.showJitter && draft.jitterOptionsCount > 0) add {
                    val delays = draft.jitterOptionsList
                    MenuRow(uiText(draft.jitterLabel), delays.map { uiText(it.label) }, delays.indexOfFirst { it.selected }.coerceAtLeast(0), sheetEnabled) { idx ->
                        update { setJitterMinutes(delays[idx].minutes) }
                    }
                }
                if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY) add {
                    ToggleRow(copy(UiMessages.scheduleWeekdaysOnly()), "", draft.workdays, sheetEnabled) { update { setWorkdays(it) } }
                }
            }
        }
    }
    val endRows = buildList<@Composable () -> Unit> {
        if (draft.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE) {
            add {
                val ends = listOf(copy(UiMessages.scheduleNever()), copy(UiMessages.scheduleAfterARunCount()), copy(UiMessages.scheduleEndDate()))
                MenuRow(copy(UiMessages.sessionEnd()), ends, endSegs.indexOf(draft.end).coerceAtLeast(0), sheetEnabled) { idx -> update { setEnd(endSegs[idx]) } }
            }
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT) add {
                ScheduleEntry(copy(UiMessages.scheduleCount()), countInput, sheetEnabled, number = true, onChange = onCount)
            }
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE) add {
                ScheduleSetting(copy(UiMessages.scheduleEndDate()), inWords(displayedUntilDate), sheetEnabled) { pickingUntil = true }
            }
        }
        if (draft.showTimezone) add { ScheduleEntry(copy(UiMessages.scheduleTimeZone()), zoneInput, sheetEnabled) { changeZone(it) } }
    }

    Sheet(close, canDismiss = !busy, dirty = draft.dirty) {
        SheetHead(copy(UiMessages.scheduleWhen()), uiText(draft.doneLabel), ::applyNow, actionEnabled = draft.timingDoneEnabled)
        if (draft.showMutation) ScheduleMutationBanner(mutation, ScheduleMutationRef.newBuilder().setFormKey(formKey).build(), onEvent, Modifier.fillMaxWidth().padding(bottom = 12.dp))
        if (draft.timingError.isCoreTextNotEmpty()) Notice(uiText(draft.timingError), Modifier.padding(bottom = 12.dp), tone = NoticeTone.ERROR)
        SegPick(
            listOf(copy(UiMessages.scheduleOnceSchedules()), copy(UiMessages.scheduleDaily()), copy(UiMessages.scheduleWeeklyOn()), copy(UiMessages.scheduleEvery())),
            kindSegs.indexOf(draft.kind),
            sheetEnabled,
            fill = true,
        ) { idx -> update { setKind(kindSegs[idx]) } }
        if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY) WeekdayPicker(draft.weekdaysList.toSet(), sheetEnabled, Modifier.padding(top = 12.dp)) { days ->
            update { setReplaceWeekdays(true).addAllWeekdays(days) }
        }
        GroupCard(Modifier.padding(top = 12.dp), kindRows)
        // What the time asked for means: how much later a run may start, how short an interval may be.
        val timeNote = if (draft.showJitter) uiText(draft.jitterHint) else if (draft.showIntervalHint) uiText(draft.intervalHint) else ""
        if (timeNote.isNotEmpty()) Hint(timeNote)
        if (endRows.isNotEmpty()) GroupCard(Modifier.padding(top = if (timeNote.isEmpty()) 12.dp else 20.dp), endRows)
        Hint(copy(UiMessages.scheduleTasksDoNotRunWhileTheComputerSleepsOr()))
    }
    if (pickingTime) TimeDialog(runCatching { LocalTime.parse(displayedOnceTime) }.getOrElse { LocalTime.of(8, 0) }, { pickingTime = false }) { t ->
        pickingTime = false
        val next = "%02d:%02d".format(t.hour, t.minute)
        val once = draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE
        if (once) atDirty = true
        update {
            if (once && displayedOnceDate.isNotEmpty()) setDate(displayedOnceDate)
            setTime(next)
        }
    }
    if (pickingDate) DateDialog(pickedOrToday(displayedOnceDate), { pickingDate = false }) { d ->
        pickingDate = false
        atDirty = true
        update {
            setDate(d.toString())
            if (displayedOnceTime.isNotEmpty()) setTime(displayedOnceTime)
        }
    }
    if (pickingUntil) DateDialog(pickedOrToday(displayedUntilDate), { pickingUntil = false }) { d ->
        pickingUntil = false
        untilDirty = true
        val res = ScheduleZones.resolveWall(d.toString(), draft.untilDefaultTime, draft.untilDefaultSecond, effectiveZone)
        update {
            setUntilDate(d.toString())
            setUntilMs(res.ms ?: 0L)
        }
    }
}

/** A row to type in: its name, then what is typed in a `soft` pill at the end, and [end] after it. A tap anywhere on the row starts typing. */
@Composable
private fun ScheduleEntry(label: String, value: String, enabled: Boolean, number: Boolean = false, end: (@Composable () -> Unit)? = null, onChange: (String) -> Unit) {
    val p = pal
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 54.dp
    val style = if (wide) T.s15 else T.s16
    val focus = remember { FocusRequester() }
    Row(
        Modifier.fillMaxWidth().heightIn(min = rowHeight)
            .rowClickable(enabled = enabled, minHeight = rowHeight) { focus.requestFocus() }
            .disabledAlpha(enabled).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(label, style = if (wide) T.s15 else T.s17, color = p.ink)
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterEnd) {
            Box(Modifier.widthIn(min = 72.dp).heightIn(min = 34.dp).clip(Radii.Pill).background(p.soft).padding(horizontal = 12.dp, vertical = 5.dp), contentAlignment = Alignment.Center) {
                // Not drawn: it makes the pill as wide as what is typed, with room for the cursor.
                Text(value, Modifier.padding(horizontal = 2.dp).clearAndSetSemantics {}, style = style, color = Color.Transparent, maxLines = 1)
                BasicTextField(
                    value,
                    onChange,
                    Modifier.matchParentSize().focusRequester(focus).semantics { contentDescription = label },
                    enabled = enabled,
                    textStyle = style.copy(color = p.ink, textAlign = TextAlign.Center),
                    cursorBrush = SolidColor(p.link),
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = if (number) KeyboardType.Number else KeyboardType.Ascii, imeAction = ImeAction.Done),
                )
            }
        }
        end?.invoke()
    }
}

/** The days a weekly task runs on: any number of the seven, on the same track as a segmented control. */
@Composable
private fun WeekdayPicker(days: Set<Int>, enabled: Boolean, modifier: Modifier = Modifier, onPick: (List<Int>) -> Unit) {
    val p = pal
    val names = listOf(UiMessages.scheduleMon(), UiMessages.scheduleTue(), UiMessages.scheduleWed(), UiMessages.scheduleThu(), UiMessages.scheduleFri(), UiMessages.scheduleSat(), UiMessages.scheduleSun())
    Row(modifier.fillMaxWidth().disabledAlpha(enabled).clip(Radii.Pill).background(p.soft).padding(3.dp)) {
        names.forEachIndexed { i, name ->
            val day = i + 1
            val on = day in days
            Box(
                Modifier.weight(1f).heightIn(min = 44.dp).clip(Radii.Pill).background(if (on) p.segOn else Color.Transparent)
                    .toggleable(on, enabled = enabled, role = Role.Checkbox) { onPick((if (on) days - day else days + day).sorted()) },
                contentAlignment = Alignment.Center,
            ) { Text(uiText(name), style = T.s14b, color = if (on) p.ink else p.ink2, maxLines = 1) }
        }
    }
}
