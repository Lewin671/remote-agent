package io.github.lewin671.remoteagent.ui

import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Shader
import android.view.View
import androidx.compose.foundation.LocalIndication
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LocalRippleConfiguration
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.CacheDrawModifierNode
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ShaderBrush
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.node.DelegatingNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.platform.LocalView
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
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.sin

val LocalPalette = staticCompositionLocalOf { PalettesGenerated.monoLight }

val pal: PaletteTokens @Composable get() = LocalPalette.current

/** Set inside a bottom sheet so grouped lists step onto [PaletteTokens.group] above [PaletteTokens.sheet]. */
val LocalOnSheet = staticCompositionLocalOf { false }

/** Accessibility reduce-transparency toggle; defaults to [Motion.reduceTransparency] and can be overridden in tests. */
val LocalReduceTransparency = compositionLocalOf { Motion.reduceTransparency }

/**
 * The window an ancestor [WallBox] has already drawn a wall in, by its [LocalView]. A dialog inherits
 * this value but is a window of its own, so a page shown in one still draws its wall.
 */
val LocalWallWindow = compositionLocalOf<View?> { null }

/** Always-dark tokens for the active palette hue (used by terminal and full-screen media overlays). */
val PaletteTokens.darkTokens: PaletteTokens
    get() = if (dark) this else PalettesGenerated.resolve(id, dark = true)

/** Drawn on the sidebar or a popover, which in the light are as white as a card. */
val LocalOnWhite = compositionLocalOf { false }

/**
 * Grouped list / card surface: [PaletteTokens.group] inside a sheet, [PaletteTokens.card] on a page, and
 * [PaletteTokens.code] on the sidebar and popovers ([LocalOnWhite]).
 */
@Composable
internal fun PaletteTokens.groupSurface(): Color = when {
    LocalOnSheet.current -> group
    LocalOnWhite.current -> code
    else -> card
}

/** Floating glass surface: falls back to opaque [PaletteTokens.pop] when reduce-transparency is enabled. */
@Composable
internal fun PaletteTokens.glassSurface(): Color = if (LocalReduceTransparency.current) pop else glass

/**
 * Elevation shadows and the scrim under what is modal: the palette's own hue in the light, black in the dark, where any
 * other colour would shine on a black wall.
 */
val PaletteTokens.dropShadow: Color
    get() = if (dark) Color.Black.copy(alpha = 0.72f) else swatchB.copy(alpha = 0.30f)

val PaletteTokens.liftShadow: Color
    get() = if (dark) Color.Black.copy(alpha = 0.80f) else swatchB.copy(alpha = 0.36f)

val PaletteTokens.scrim: Color
    get() = if (dark) Color.Black.copy(alpha = 0.55f) else darkTokens.term.copy(alpha = 0.22f)

/** Which wall gradient a page paints at its root. */
enum class WallKind {
    /** Phone home, schedules list, settings root, and first-run onboarding screens. */
    HOME,
    /** Session and all second-level detail pages. */
    READ,
    /** Wide window (`>= 840dp`): drawn once across the entire window. */
    WIDE,
}

fun PaletteTokens.wallSpec(kind: WallKind): WallSpec = when (kind) {
    WallKind.HOME -> wallHome
    WallKind.READ -> wallRead
    WallKind.WIDE -> wallWide
}

/**
 * Process-wide singleton 128x128 Park-Miller grain bitmap and repeating [ShaderBrush].
 * Built once on first draw (64 KB) so pages never regenerate noise pixels per frame or per screen.
 */
internal object NoiseLayer {
    val bitmap: Bitmap by lazy {
        Bitmap.createBitmap(
            PaletteNoise.argbPixels(),
            PaletteNoise.SIZE,
            PaletteNoise.SIZE,
            Bitmap.Config.ARGB_8888,
        )
    }

    val brush: Brush by lazy {
        ShaderBrush(BitmapShader(bitmap, Shader.TileMode.REPEAT, Shader.TileMode.REPEAT))
    }
}

/**
 * Draws [spec] (angled linear gradient fall + scaled-canvas elliptical top radial light + cached
 * 128x128 [NoiseLayer] grain; a flat one is its colour and nothing else). Implemented as a [ModifierNodeElement] backed by
 * [CacheDrawModifierNode] so parent/child recompositions never allocate lambdas or invalidate the
 * cached [Brush] shaders — brushes rebuild strictly when `(size, density, spec)` changes.
 */
fun Modifier.wall(spec: WallSpec): Modifier =
    this then WallElement(spec)

private data class WallElement(
    val spec: WallSpec,
) : ModifierNodeElement<WallNode>() {
    override fun create(): WallNode = WallNode(spec)

    override fun update(node: WallNode) {
        node.update(spec)
    }
}

private class WallNode(
    private var spec: WallSpec,
) : DelegatingNode() {
    private val cacheNode = delegate(
        CacheDrawModifierNode {
            val cur = spec
            if (cur.flat) {
                val ground = cur.stops.first().color
                return@CacheDrawModifierNode onDrawBehind { drawRect(ground) }
            }
            val w = size.width
            val h = size.height

            val rad = Math.toRadians(cur.angleDeg.toDouble())
            val dx = sin(rad).toFloat()
            val dy = -cos(rad).toFloat()
            val halfLen = (abs(w * dx) + abs(h * dy)) * 0.5f
            val start = Offset(w * 0.5f - dx * halfLen, h * 0.5f - dy * halfLen)
            val end = Offset(w * 0.5f + dx * halfLen, h * 0.5f + dy * halfLen)
            val fallStops = Array(cur.stops.size) { i -> cur.stops[i].position to cur.stops[i].color }
            val fallBrush = Brush.linearGradient(colorStops = fallStops, start = start, end = end)

            val light = cur.light
            var lightBrush: Brush? = null
            var cx = 0f
            var cy = 0f
            var scaleY = 1f
            var lightTopLeft = Offset.Zero
            var lightSize = Size.Zero
            if (light != null && w > 0f && h > 0f) {
                val rx = light.radiusX.resolvePx(w, density)
                val ry = light.radiusY.resolvePx(h, density)
                if (rx > 0.5f && ry > 0.5f) {
                    cx = light.centerX.resolvePx(w, density)
                    cy = light.centerY.resolvePx(h, density)
                    scaleY = ry / rx
                    val invScaleY = rx / ry
                    val lightStops = Array(light.stops.size) { i -> light.stops[i].position to light.stops[i].color }
                    lightBrush = Brush.radialGradient(colorStops = lightStops, center = Offset.Zero, radius = rx)
                    lightTopLeft = Offset(-cx, -cy * invScaleY)
                    lightSize = Size(w, h * invScaleY)
                }
            }

            val noiseBrush = NoiseLayer.brush
            onDrawBehind {
                drawRect(fallBrush)
                val lb = lightBrush
                if (lb != null) {
                    withTransform({
                        translate(left = cx, top = cy)
                        scale(scaleX = 1f, scaleY = scaleY, pivot = Offset.Zero)
                    }) {
                        drawRect(brush = lb, topLeft = lightTopLeft, size = lightSize)
                    }
                }
                drawRect(noiseBrush)
            }
        },
    )

    fun update(newSpec: WallSpec) {
        if (spec != newSpec) {
            spec = newSpec
            cacheNode.invalidateDrawCache()
        }
    }
}

/**
 * Draws the page's [WallKind] once edge-to-edge unless an enclosing [WallBox] (such as a wide
 * window's single `wallWide` backdrop or `NavHost`'s route container) already painted it.
 * [contentInsets] keep the content, not the wall, clear of the system bars and cutouts.
 */
@Composable
fun WallBox(
    kind: WallKind,
    modifier: Modifier = Modifier,
    forceOwnWall: Boolean = false,
    contentInsets: WindowInsets = WindowInsets(0),
    content: @Composable BoxScope.() -> Unit,
) {
    val window = LocalView.current
    val alreadyDrawn = LocalWallWindow.current === window && !forceOwnWall
    val p = pal
    val effectiveMod = if (alreadyDrawn) modifier else modifier.wall(p.wallSpec(kind))
    CompositionLocalProvider(LocalWallWindow provides window) {
        Box(effectiveMod.windowInsetsPadding(contentInsets), content = content)
    }
}

/** Corner radii used across tiles, grouped cards, sheets, dialogs, and controls. */
object Radii {
    val R6 = RoundedCornerShape(6.dp)
    val R8 = RoundedCornerShape(8.dp)
    val R10 = RoundedCornerShape(10.dp)
    val R12 = RoundedCornerShape(12.dp)
    val R14 = RoundedCornerShape(14.dp)
    val R16 = RoundedCornerShape(16.dp)
    val R18 = RoundedCornerShape(18.dp)
    val R20 = RoundedCornerShape(20.dp)
    val R22 = RoundedCornerShape(22.dp)
    val R24 = RoundedCornerShape(24.dp)
    val R26 = RoundedCornerShape(26.dp)
    val R28 = RoundedCornerShape(28.dp)
    /** Top corners of a phone bottom sheet (`34dp`). */
    val sheet = RoundedCornerShape(topStart = 34.dp, topEnd = 34.dp)
    /** Top corners of the phone terminal panel (`26dp`, flush left/right/bottom). */
    val termPhone = RoundedCornerShape(topStart = 26.dp, topEnd = 26.dp)
    /** Half the height: buttons, glass capsules, segmented controls, tabs, bubbles. */
    val Pill = RoundedCornerShape(50)
}

private val centered = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None)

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

/** JetBrains Mono (SIL OFL 1.1) for code, paths and commands. */
val MonoFamily = FontFamily(
    Font(R.font.jetbrains_mono_regular, FontWeight.Normal),
    Font(R.font.jetbrains_mono_medium, FontWeight.Medium),
)

fun ts(size: TextUnit, weight: FontWeight = FontWeight.Normal, lineHeight: Float = 1.4f): TextStyle =
    TextStyle(fontFamily = UiFamily, fontSize = size, fontWeight = platformWeight(weight), lineHeight = (size.value * lineHeight).sp, lineHeightStyle = centered)

private fun mono(size: TextUnit, lineHeight: Float = 1.55f): TextStyle =
    TextStyle(fontFamily = MonoFamily, fontSize = size, lineHeight = (size.value * lineHeight).sp, lineHeightStyle = centered)

object T {
    /** Scope / first-level page title: 33 / 700, line-height 42. */
    val title = ts(33.sp, FontWeight.Bold, 42f / 33f).copy(letterSpacing = 0.16.sp)
    /** Empty state title (`24 / 600`) and single big numbers. */
    val h24 = ts(24.sp, FontWeight.SemiBold, 1.3f)
    val h22 = ts(22.sp, FontWeight.Bold, 1.3f).copy(letterSpacing = (-0.4).sp)
    val h20 = ts(20.sp, FontWeight.Bold, 1.3f).copy(letterSpacing = (-0.4).sp)
    /** Body, grouped rows, buttons, fields, sheet and dialog titles. */
    val s17 = ts(17.sp, lineHeight = 1.35f)
    val s17m = ts(17.sp, FontWeight.Medium, 1.35f)
    val s17b = ts(17.sp, FontWeight.SemiBold, 1.35f)
    /** Home subtitle (`16`), tile title (`16 / 600`), ended row (`16.5`). */
    val s16 = ts(16.sp, lineHeight = 22f / 16f)
    val s16b = ts(16.sp, FontWeight.SemiBold, 1.3f)
    val s15 = ts(15.sp, lineHeight = 1.4f)
    val s15b = ts(15.sp, FontWeight.SemiBold, 1.4f)
    /** Segmented control (`14 / 600`), ended group title (`14 / 600`), tool rows (`14`), tile status (`13.5`). */
    val s14 = ts(14.sp, lineHeight = 1.4f)
    val s14b = ts(14.sp, FontWeight.SemiBold, 1.4f)
    val s13 = ts(13.sp, lineHeight = 1.45f)
    val s13b = ts(13.sp, FontWeight.SemiBold, 1.45f)
    val s12 = ts(12.sp, lineHeight = 1.4f)
    val s12b = ts(12.sp, FontWeight.SemiBold, 1.4f)
    /** Bottom tab labels (`10.5 / 600`). */
    val s10 = ts(10.5.sp, FontWeight.SemiBold, 1.2f)
    /** Conversation prose (`17 / 1.55`). */
    val chat = ts(17.sp, lineHeight = 1.55f)
    val mono14 = mono(14.sp, 1.6f)
    val mono13 = mono(13.sp, 1.6f)
    val mono12 = mono(12.sp, 1.55f)
}

private val type = Typography(
    displayLarge = ts(52.sp, FontWeight.Medium, 1.15f).digits(),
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
fun OnDarkPaletteScope(content: @Composable () -> Unit) {
    CompositionLocalProvider(LocalPalette provides pal.darkTokens, content = content)
}

@Composable
fun RaTheme(
    mode: ThemeMode,
    palette: PaletteId = PaletteId.DEFAULT,
    content: @Composable () -> Unit,
) {
    val dark = when (mode) {
        ThemeMode.SYSTEM -> isSystemInDarkTheme()
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
    }
    RaTheme(PalettesGenerated.resolve(palette, dark), content)
}

fun syncTerminalColorScheme(p: PaletteTokens) {
    com.termux.terminal.TerminalColors.COLOR_SCHEME.applyPalette(
        TerminalPaletteGenerated.ansi16Argb(),
        TerminalPaletteGenerated.FOREGROUND_ARGB,
        p.term.toArgb(),
        TerminalPaletteGenerated.CURSOR_ARGB,
    )
}

fun syncTerminalSessionColors(session: com.termux.terminal.TerminalSession, p: PaletteTokens) {
    syncTerminalColorScheme(p)
    val colors = session.emulator?.mColors ?: return
    TerminalPaletteGenerated.ansi16Argb().copyInto(colors.mCurrentColors, 0, 0, 16)
    colors.mCurrentColors[com.termux.terminal.TextStyle.COLOR_INDEX_FOREGROUND] = TerminalPaletteGenerated.FOREGROUND_ARGB
    colors.mCurrentColors[com.termux.terminal.TextStyle.COLOR_INDEX_BACKGROUND] = p.term.toArgb()
    colors.mCurrentColors[com.termux.terminal.TextStyle.COLOR_INDEX_CURSOR] = TerminalPaletteGenerated.CURSOR_ARGB
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RaTheme(p: PaletteTokens, content: @Composable () -> Unit) {
    syncTerminalColorScheme(p)
    val base = if (p.dark) darkColorScheme() else lightColorScheme()
    val scheme = base.copy(
        primary = p.pri, onPrimary = p.priInk, primaryContainer = p.sel, onPrimaryContainer = p.ink,
        secondary = p.ink2, onSecondary = p.base, secondaryContainer = p.sel, onSecondaryContainer = p.ink,
        tertiary = p.link, onTertiary = p.base,
        background = p.base, onBackground = p.ink, surface = p.base, onSurface = p.ink,
        surfaceVariant = p.card, onSurfaceVariant = p.ink2, surfaceTint = Color.Transparent,
        outline = p.hair, outlineVariant = p.hair, error = p.red, onError = Color.White,
        surfaceBright = p.pop, surfaceDim = p.card, surfaceContainerLowest = p.base, surfaceContainerLow = p.card,
        surfaceContainer = p.card, surfaceContainerHigh = p.sheet, surfaceContainerHighest = p.pop,
        inverseSurface = p.ink, inverseOnSurface = p.base, scrim = p.scrim,
    )
    val selection = remember(p) { TextSelectionColors(handleColor = p.link, backgroundColor = p.link.copy(alpha = .28f)) }
    CompositionLocalProvider(
        LocalPalette provides p,
        LocalReduceTransparency provides Motion.reduceTransparency,
    ) {
        MaterialTheme(colorScheme = scheme, typography = type) {
            CompositionLocalProvider(
                LocalIndication provides NoIndication,
                LocalRippleConfiguration provides null,
                LocalTextSelectionColors provides selection,
                content = content,
            )
        }
    }
}
