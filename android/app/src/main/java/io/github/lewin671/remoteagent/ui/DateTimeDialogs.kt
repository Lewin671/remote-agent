package io.github.lewin671.remoteagent.ui

import android.content.res.Configuration
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerColors
import androidx.compose.material3.DatePickerDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SelectableDates
import androidx.compose.material3.TimePicker
import androidx.compose.material3.TimePickerDefaults
import androidx.compose.material3.TimePickerLayoutType
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.material3.rememberTimePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import java.time.Instant
import java.time.LocalDate
import java.time.LocalTime
import java.time.ZoneOffset
import java.util.Locale

/*
 * Picking a time of day or a day: Material's clock and calendar in the palette's colours, over the two
 * buttons of every other dialog. The system's own dialogs come in a grey and a green of theirs.
 */

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun TimeDialog(time: LocalTime, onDismiss: () -> Unit, onPick: (LocalTime) -> Unit) {
    val p = pal
    val state = rememberTimePickerState(time.hour, time.minute, is24Hour = true)
    val layout = TimePickerDefaults.layoutType()
    DialogCard(onDismiss, maxWidth = if (layout == TimePickerLayoutType.Horizontal) 552.dp else 340.dp) {
        Box(Modifier.weight(1f, fill = false).fillMaxWidth().verticalScrollFaded(), contentAlignment = Alignment.Center) {
            InAppLanguage {
                // The two boxes over the dial take their corners from the theme.
                MaterialTheme(shapes = MaterialTheme.shapes.copy(small = Radii.R14)) {
                    TimePicker(
                        state,
                        colors = TimePickerDefaults.colors(
                            clockDialColor = p.soft,
                            clockDialUnselectedContentColor = p.ink2,
                            // Only the part the dial is setting has a box: a fill and a fainter fill look the same in the light theme.
                            timeSelectorSelectedContainerColor = p.soft,
                            timeSelectorUnselectedContainerColor = Color.Transparent,
                            timeSelectorUnselectedContentColor = p.ink2,
                        ),
                        layoutType = layout,
                    )
                }
            }
        }
        PickerButtons(onDismiss) { onPick(LocalTime.of(state.hour, state.minute)) }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun DateDialog(date: LocalDate, onDismiss: () -> Unit, within: ClosedRange<LocalDate>? = null, onPick: (LocalDate) -> Unit) {
    // The calendar counts in days of UTC.
    fun day(ms: Long): LocalDate = Instant.ofEpochMilli(ms).atZone(ZoneOffset.UTC).toLocalDate()
    CalendarCard(onDismiss) {
        InAppLanguage {
            val year = LocalDate.now().year
            val state = rememberDatePickerState(
                initialSelectedDateMillis = date.atStartOfDay(ZoneOffset.UTC).toInstant().toEpochMilli(),
                yearRange = within?.let { it.start.year..it.endInclusive.year } ?: minOf(date.year, year)..maxOf(date.year, year + 10),
                selectableDates = object : SelectableDates {
                    override fun isSelectableDate(utcTimeMillis: Long) = within == null || day(utcTimeMillis) in within
                },
            )
            FitCalendar(Modifier.weight(1f, fill = false).verticalScrollFaded()) {
                DatePicker(state, title = null, headline = null, showModeToggle = false, colors = calendarColors())
            }
            PickerButtons(onDismiss, Modifier.padding(horizontal = 20.dp)) {
                onPick(state.selectedDateMillis?.let(::day) ?: date)
            }
        }
    }
}

/** Material lays its calendar out for this width. */
private val CalendarWidth = 360.dp

@Composable
private fun CalendarCard(onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) =
    DialogCard(onDismiss, maxWidth = CalendarWidth, margin = 16.dp, padding = PaddingValues(top = 8.dp, bottom = 20.dp), content = content)

/** On a screen narrower than [CalendarWidth] the same calendar drawn smaller, not one with its last column cut off. */
@Composable
private fun FitCalendar(modifier: Modifier, content: @Composable () -> Unit) {
    BoxWithConstraints(modifier) {
        val density = LocalDensity.current
        val fit = (maxWidth / CalendarWidth).coerceAtMost(1f)
        CompositionLocalProvider(LocalDensity provides Density(density.density * fit, density.fontScale), content = content)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun calendarColors(): DatePickerColors = DatePickerDefaults.colors(
    containerColor = pal.pop,
    weekdayContentColor = pal.ink2,
    navigationContentColor = pal.ink,
    todayContentColor = pal.link,
    todayDateBorderColor = Color.Transparent,
)

@Composable
private fun PickerButtons(onDismiss: () -> Unit, modifier: Modifier = Modifier, onDone: () -> Unit) {
    Btns(modifier.padding(top = 14.dp)) {
        PillButton(uiText(UiMessages.commonCancel()), onDismiss, Modifier.weight(1f))
        PillButton(uiText(UiMessages.commonDone()), onDone, Modifier.weight(1f), ButtonKind.INK)
    }
}

/** The names of months and days, and Material's own words, in the app's language rather than the phone's. */
@Composable
private fun InAppLanguage(content: @Composable () -> Unit) {
    val context = LocalContext.current
    val phone = LocalConfiguration.current
    val language = LocalMessageLocale.current
    val config = remember(phone, language) { Configuration(phone).apply { setLocale(Locale.forLanguageTag(language)) } }
    val localized = remember(context, config) { context.createConfigurationContext(config) }
    CompositionLocalProvider(LocalConfiguration provides config, LocalContext provides localized, content = content)
}
