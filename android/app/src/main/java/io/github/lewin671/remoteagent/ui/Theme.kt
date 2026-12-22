package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.LocalRippleConfiguration
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RippleConfiguration
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.R
import io.github.lewin671.remoteagent.data.ThemeMode

/**
 * The colour tokens of docs/design-system.md §2, one meaning each, with the
 * values of docs/design/client-v58.html (:root and [data-theme="dark"]). The
 * names are the design system's: `orange-ink` is [orangeInk], `btn-fg`
 * [btnFg], `tc-line` [tcLine], `glass-line` [glassLine]. Text to be read is
 * [ink] or [ink2] only; [ink3] and [faint] are for graphics.
 *
 * Two are not in the mockup's list but in its rules: [raised], the surface
 * one step above [gbg] (the groups inside a sheet, a dialog and the chosen
 * side of a segmented control in the dark), and [glassShadow] / [float],
 * the colours of the two shadows.
 */
@Immutable
data class Palette(
    /** The page. */
    val paper: Color,
    /** The grey surface on paper: cards, grouped lists, the list of what waits, code blocks, notices, sheets. */
    val gbg: Color,
    val ink: Color,
    val ink2: Color,
    val ink3: Color,
    val faint: Color,
    val sep: Color,
    val fill: Color,
    val fill2: Color,
    /** The ink button and its text. */
    val btn: Color,
    val btnFg: Color,
    val bubble: Color,
    val blue: Color,
    val orange: Color,
    val orangeInk: Color,
    val orangeSoft: Color,
    /** Online and switch-on graphics only; text uses [greenInk]. */
    val green: Color,
    val greenInk: Color,
    /** The middle of the memory-pressure scale (green to yellow to red); nowhere else. */
    val yellow: Color,
    val red: Color,
    /** The count badge on a tab: the fill, and the digits on it. */
    val badge: Color,
    val badgeFg: Color,
    /** Big blocks of data: rings, bars, the disk bar, the top of a ranking. */
    val data: Color,
    /** The one card that floats over the page (approval, question, plan), its thin edge, and the command slot sunk into it. */
    val tc: Color,
    val tcLine: Color,
    val cmd: Color,
    val term: Color,
    val glass: Color,
    val glassLine: Color,
    val glassShadow: Color,
    val float: Color,
    val raised: Color,
    /** The slider of a segmented control: lighter than every track it lies on. */
    val knob: Color,
    val dark: Boolean,
)

val LightPalette = Palette(
    paper = Color(0xFFFFFFFF), gbg = Color(0xFFF5F5F7), ink = Color(0xFF1D1D1F), ink2 = Color(0xFF6E6E73), ink3 = Color(0xFFA1A1A6),
    faint = Color(0xFFD2D2D7), sep = Color(0x17000000), fill = Color(0x0D000000), fill2 = Color(0x17000000),
    btn = Color(0xFF1D1D1F), btnFg = Color(0xFFFFFFFF), bubble = Color(0xFFF0F0F3),
    blue = Color(0xFF0A66E0), orange = Color(0xFFF26B00), orangeInk = Color(0xFFB85000), orangeSoft = Color(0xFFFFF2E6),
    green = Color(0xFF2FB84F), greenInk = Color(0xFF1F7A34), yellow = Color(0xFFFFCC00), red = Color(0xFFD92018),
    badge = Color(0xFFFF8A1F), badgeFg = Color(0xFF1D1D1F), data = Color(0xFF45454A),
    tc = Color(0xFFFFFFFF), tcLine = Color(0x14000000), cmd = Color(0xFFF5F5F7), term = Color(0xFF131315),
    glass = Color(0xB8FFFFFF), glassLine = Color(0x12000000), glassShadow = Color(0x1F000000), float = Color(0x2E000000),
    raised = Color(0xFFFFFFFF), knob = Color(0xFFFFFFFF), dark = false,
)

val DarkPalette = Palette(
    paper = Color(0xFF0C0C0E), gbg = Color(0xFF1C1C20), ink = Color(0xFFF5F5F7), ink2 = Color(0xFFA1A1A8), ink3 = Color(0xFF6E6E73),
    faint = Color(0xFF48484A), sep = Color(0x1AFFFFFF), fill = Color(0x12FFFFFF), fill2 = Color(0x21FFFFFF),
    btn = Color(0xFFF5F5F7), btnFg = Color(0xFF0C0C0E), bubble = Color(0xFF26262B),
    blue = Color(0xFF5AA9FF), orange = Color(0xFFFF9F2E), orangeInk = Color(0xFFFFB25C), orangeSoft = Color(0x24FF9F2E),
    green = Color(0xFF32D15D), greenInk = Color(0xFF4FDB78), yellow = Color(0xFFFFD60A), red = Color(0xFFFF5F55),
    badge = Color(0xFFFF9F2E), badgeFg = Color(0xFF1D1D1F), data = Color(0xFFC9C9CE),
    tc = Color(0xFF242429), tcLine = Color(0x17FFFFFF), cmd = Color(0xFF151518), term = Color(0xFF0D0D0F),
    glass = Color(0xAD222226), glassLine = Color(0x1FFFFFFF), glassShadow = Color(0x85000000), float = Color(0xA6000000),
    raised = Color(0xFF28282D), knob = Color(0xFF636366), dark = true,
)

val LocalPalette = staticCompositionLocalOf { LightPalette }

/** The theme's own palette, which a bottom sheet goes back to after a grouped page swapped it. */
val LocalBasePalette = staticCompositionLocalOf { LightPalette }

private val GroupedPaper = Color(0xFFF4F4F7)

/**
 * A page made of grouped lists (settings, a computer, quotas, projects, a task's details): in the
 * light theme grey ground with white cards, as a bottom sheet is. The dark theme is unchanged.
 * Everything below reads [pal], so no screen writes its own colours.
 */
@Composable
fun GroupedSurface(content: @Composable () -> Unit) {
    val p = pal
    val grouped = remember(p) { if (p.dark) p else p.copy(paper = GroupedPaper, gbg = Color.White) }
    CompositionLocalProvider(LocalPalette provides grouped, content = content)
}

/** Undoes [GroupedSurface] for what floats above the page: sheets and dialogs keep the theme's own surfaces. */
@Composable
fun BaseSurface(content: @Composable () -> Unit) {
    CompositionLocalProvider(LocalPalette provides LocalBasePalette.current, content = content)
}

val pal: Palette @Composable get() = LocalPalette.current

/** A card's ground where it lies: a step above the page, or above the sheet, which is itself `gbg`. */
@Composable
internal fun Palette.card(): Color = if (LocalOnSoft.current) raised else gbg

/**
 * What is drawn on the dark card (design-system §6 终端卡): the same in both
 * themes, since the card is.
 */
object CardColors {
    val text = Color(0xFFF5F5F7)
    /** Its second lines: rgba(245,245,247,.62). */
    val text2 = Color(0x9EF5F5F7)
    val orange = Color(0xFFFF9F2E)
    val link = Color(0xFF6CB4FF)
    /** The command in the command slot ([Palette.cmd]). */
    val cmdText = Color(0xFFE8E8ED)
    /** A failure on the card: the dark theme's red, which reads on the card in both. */
    val red = Color(0xFFFF5F55)
    /** The white button of the one thing to do, and the others on half-clear white. */
    val primary = Color(0xFFF5F5F7)
    val onPrimary = Color(0xFF000000)
    val secondary = Color(0x21FFFFFF)
    /** A field on the card, such as the reason for 不允许. */
    val field = Color(0x1AFFFFFF)
}

/** Corner radii (design-system §4): 5-tier phone ladder 6 / 12 / 18 / 24 / 28. */
object Radii {
    val R6 = RoundedCornerShape(6.dp)
    /** The icon block of a ranking or model row (30 x 30). */
    val R8 = RoundedCornerShape(8.dp)
    val R12 = RoundedCornerShape(12.dp)
    val R14 = R12
    val R16 = R12
    val R18 = RoundedCornerShape(18.dp)
    val R20 = R18
    val R22 = R18
    val R24 = RoundedCornerShape(24.dp)
    val R28 = RoundedCornerShape(28.dp)
    /** The top corners of a bottom sheet. */
    val sheet = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    /** Half the height: buttons, glass, segmented controls, tabs, bubbles. */
    val Pill = RoundedCornerShape(50)
}

/** The terminal keeps its own dark colors in either theme. */
object TermColors {
    val bg = Color(0xFF0D1117)
    val key = Color(0xFF2D333B)
    val fg = Color(0xFFE6EDF3)
    val tool = Color(0xFF8B949E)
    val link = Color(0xFF79C0FF)
    val line = Color(0xFF30363D)
}

private val centered = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None)

/**
 * The mockup's weights as they look on a Mac (design-system §3): Latin in
 * SF at the nominal weight, Chinese in PingFang, whose heaviest weight is
 * Semibold. Noto Sans CJK on Android draws each weight heavier than
 * PingFang, so a requested weight falls one step for Chinese, while
 * [UiFamily] registers each Inter file at that lowered weight so Latin keeps
 * the nominal one: 500 → 450, 600 → 500, 700 → 600.
 */
fun platformWeight(w: FontWeight): FontWeight = when {
    w >= FontWeight.Bold -> FontWeight.SemiBold
    w >= FontWeight.SemiBold -> FontWeight.Medium
    w >= FontWeight.Medium -> FontWeight(450)
    else -> w
}

/** Inter (SIL OFL 1.1, Latin subset) for Latin and digits; Chinese falls back to the system font. */
val UiFamily = FontFamily(
    Font(R.font.inter_regular, FontWeight.Normal),
    Font(R.font.inter_medium, FontWeight(450)),
    Font(R.font.inter_semibold, FontWeight.Medium),
    Font(R.font.inter_bold, FontWeight.SemiBold),
)

/** JetBrains Mono (SIL OFL 1.1) for code, paths and commands, instead of the system's DroidSansMono. */
val MonoFamily = FontFamily(
    Font(R.font.jetbrains_mono_regular, FontWeight.Normal),
    Font(R.font.jetbrains_mono_medium, FontWeight.Medium),
)

/** A size of design-system §3 at a line height of [lineHeight] times it. */
fun ts(size: TextUnit, weight: FontWeight = FontWeight.Normal, lineHeight: Float = 1.4f): TextStyle =
    TextStyle(fontFamily = UiFamily, fontSize = size, fontWeight = platformWeight(weight), lineHeight = (size.value * lineHeight).sp, lineHeightStyle = centered)

private fun mono(size: TextUnit, lineHeight: Float = 1.5f): TextStyle =
    TextStyle(fontFamily = MonoFamily, fontSize = size, lineHeight = (size.value * lineHeight).sp, lineHeightStyle = centered)

/**
 * The type scale of design-system §3, named by size: 34 / 22 / 20 / 17 / 15
 * / 13 / 12 / 10; `b` is 600, `m` 500 (as they look: [platformWeight]).
 */
object T {
    /** The sentence at the top of the home and the tasks page, a first-level page's title. */
    val title = ts(34.sp, FontWeight.Bold, 1.14f).copy(letterSpacing = (-1).sp)
    /** A whole-page state's title, an empty state's, a single big number. */
    val h22 = ts(22.sp, FontWeight.Bold, 1.3f).copy(letterSpacing = (-0.4).sp)
    /** A card's title: the dark card's, a computer's. */
    val h20 = ts(20.sp, FontWeight.Bold, 1.3f).copy(letterSpacing = (-0.4).sp)
    /** Body, a list's first line, buttons, fields, sheet and dialog titles. */
    val s17 = ts(17.sp, lineHeight = 1.35f)
    val s17m = ts(17.sp, FontWeight.Medium, 1.35f)
    val s17b = ts(17.sp, FontWeight.SemiBold, 1.35f)
    /** A list's second line, the home's group titles, text actions, small buttons. */
    val s15 = ts(15.sp, lineHeight = 1.4f)
    val s15b = ts(15.sp, FontWeight.SemiBold, 1.4f)
    /** Meta, times, notes, notices, tool lines, date groups. */
    val s13 = ts(13.sp, lineHeight = 1.45f)
    val s13b = ts(13.sp, FontWeight.SemiBold, 1.45f)
    /** The status line under a session's title, badge numbers. */
    val s12 = ts(12.sp, lineHeight = 1.4f)
    val s12b = ts(12.sp, FontWeight.SemiBold, 1.4f)
    /** Only the bottom tabs' labels. */
    val s10 = ts(10.sp, FontWeight.SemiBold, 1.2f)
    /** Conversation text until the session is redrawn on client-v58. */
    val chat = ts(17.sp, lineHeight = 1.55f)
    /** Code blocks, command blocks and tables. */
    val mono13 = mono(13.sp)
    val mono12 = mono(12.sp)
}

private val type = Typography(
    displaySmall = T.title,
    headlineSmall = T.h22,
    titleLarge = T.h20,
    titleMedium = T.s17b,
    titleSmall = T.s15b,
    bodyLarge = T.s17,
    bodyMedium = T.s15,
    bodySmall = T.s13,
    labelLarge = T.s15b,
    labelMedium = T.s13b,
    labelSmall = T.s12b,
)

@Composable
fun RaTheme(mode: ThemeMode, content: @Composable () -> Unit) {
    val dark = when (mode) {
        ThemeMode.SYSTEM -> isSystemInDarkTheme()
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
    }
    RaTheme(if (dark) DarkPalette else LightPalette, content)
}

/**
 * The tokens, and Material's slots filled from them so that a Material
 * component never brings its own tonal surfaces or dynamic colour; a press
 * shows in the text colour, not in a tint.
 */
@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)
@Composable
fun RaTheme(p: Palette, content: @Composable () -> Unit) {
    val base = if (p.dark) darkColorScheme() else lightColorScheme()
    val scheme = base.copy(
        primary = p.btn, onPrimary = p.btnFg, primaryContainer = p.fill2, onPrimaryContainer = p.ink,
        secondary = p.ink2, onSecondary = p.paper, secondaryContainer = p.fill2, onSecondaryContainer = p.ink,
        tertiary = p.blue, onTertiary = p.paper,
        background = p.paper, onBackground = p.ink, surface = p.paper, onSurface = p.ink,
        surfaceVariant = p.gbg, onSurfaceVariant = p.ink2, surfaceTint = Color.Transparent,
        outline = p.sep, outlineVariant = p.sep, error = p.red, onError = Color.White,
        surfaceBright = p.paper, surfaceDim = p.gbg, surfaceContainerLowest = p.paper, surfaceContainerLow = p.gbg,
        surfaceContainer = p.gbg, surfaceContainerHigh = p.gbg, surfaceContainerHighest = p.fill2,
        inverseSurface = p.ink, inverseOnSurface = p.paper, scrim = Color.Black,
    )
    val ripple = RippleConfiguration(color = p.ink)
    CompositionLocalProvider(LocalPalette provides p, LocalBasePalette provides p) {
        MaterialTheme(colorScheme = scheme, typography = type) {
            CompositionLocalProvider(LocalRippleConfiguration provides ripple, content = content)
        }
    }
}
