package io.github.lewin671.remoteagent.ui

import android.graphics.BlurMaskFilter
import android.graphics.Paint
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.CacheDrawModifierNode
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.ClipOp
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.addOutline
import androidx.compose.ui.graphics.asAndroidPath
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.node.DelegatingNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/*
 * Glass, thin highlight rims and zero-seam alpha fade masks.
 *
 * Compose does not blur behind a composable: scrolling content fades to transparent through a
 * lightweight alpha mask (`BlendMode.DstOut`, cached brushes, offscreen layer active only when
 * needed), and floating glass pieces sit over the revealed wall gradient with a 0.5dp specular rim.
 * When accessibility reduce-transparency is enabled, glass switches to opaque `pop`.
 */

private val GlassElevation = 8.dp
val FloatElevation = 16.dp

private val DarkRimBrush = Brush.linearGradient(
    0.00f to Color.White.copy(alpha = 0.50f),
    0.32f to Color.White.copy(alpha = 0.13f),
    0.68f to Color.White.copy(alpha = 0.06f),
    1.00f to Color.White.copy(alpha = 0.20f),
)

private val LightRimBrush = Brush.linearGradient(
    0.00f to Color.White,
    0.32f to Color.White.copy(alpha = 0.75f),
    0.68f to Color.White.copy(alpha = 0.50f),
    1.00f to Color.White.copy(alpha = 0.95f),
)

/** 0.5dp angled specular highlight border. */
fun Modifier.rim(dark: Boolean, shape: Shape): Modifier =
    border(0.5.dp, if (dark) DarkRimBrush else LightRimBrush, shape)

/**
 * Soft drop shadow strictly clipped **outside** [shape] (`ClipOp.Difference`):
 * translucent `glass` surfaces never show grey shadow bleed inside their interior on hardware GPUs
 * (such as Pixel 3), and opaque white `tileOn` tiles cast a clean soft drop shadow underneath.
 */
private fun insetCorner(r: CornerRadius, insetPx: Float): CornerRadius =
    CornerRadius((r.x - insetPx).coerceAtLeast(0f), (r.y - insetPx).coerceAtLeast(0f))

private fun buildCasterPath(outline: Outline, size: Size, insetPx: Float): Path {
    if (insetPx <= 0f) return Path().apply { addOutline(outline) }
    val clamped = insetPx.coerceAtMost(minOf(size.width, size.height) * 0.35f)
    return Path().apply {
        when (outline) {
            is Outline.Rounded -> {
                val rr = outline.roundRect
                addRoundRect(
                    RoundRect(
                        left = rr.left + clamped,
                        top = rr.top + clamped,
                        right = rr.right - clamped,
                        bottom = rr.bottom - clamped,
                        topLeftCornerRadius = insetCorner(rr.topLeftCornerRadius, clamped),
                        topRightCornerRadius = insetCorner(rr.topRightCornerRadius, clamped),
                        bottomRightCornerRadius = insetCorner(rr.bottomRightCornerRadius, clamped),
                        bottomLeftCornerRadius = insetCorner(rr.bottomLeftCornerRadius, clamped),
                    ),
                )
            }
            is Outline.Rectangle -> {
                val r = outline.rect
                addRect(Rect(r.left + clamped, r.top + clamped, r.right - clamped, r.bottom - clamped))
            }
            is Outline.Generic -> addPath(outline.path)
        }
    }
}

/**
 * Soft drop shadow inset by [inset], blurred by [blurRadius], shifted down by [offsetY], and
 * strictly clipped outside [shape] (`ClipOp.Difference`) so translucent glass never bleeds grey
 * inside its interior and elevated tiles cast shadow underneath without side/top dark halos.
 */
fun Modifier.outerShadow(
    color: Color,
    blurRadius: Dp,
    shape: Shape,
    offsetY: Dp = blurRadius,
    inset: Dp = 0.dp,
): Modifier = if (android.os.Build.VERSION.SDK_INT < 28 || blurRadius <= 0.dp || color.alpha <= 0f) {
    this
} else {
    this then OuterShadowElement(color, blurRadius, offsetY, inset, shape)
}

private data class OuterShadowElement(
    val color: Color,
    val blurRadius: Dp,
    val offsetY: Dp,
    val inset: Dp,
    val shape: Shape,
) : ModifierNodeElement<OuterShadowNode>() {
    override fun create(): OuterShadowNode = OuterShadowNode(color, blurRadius, offsetY, inset, shape)

    override fun update(node: OuterShadowNode) {
        node.update(color, blurRadius, offsetY, inset, shape)
    }
}

private class OuterShadowNode(
    private var color: Color,
    private var blurRadius: Dp,
    private var offsetY: Dp,
    private var inset: Dp,
    private var shape: Shape,
) : DelegatingNode() {
    private val cacheNode = delegate(
        CacheDrawModifierNode {
            val outline = shape.createOutline(size, layoutDirection, this)
            val clipOutlinePath = Path().apply { addOutline(outline) }
            val casterPath = buildCasterPath(outline, size, inset.toPx())
            val blurPx = blurRadius.toPx().coerceAtLeast(1f)
            val dy = offsetY.toPx()
            val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
                style = Paint.Style.FILL
                this.color = this@OuterShadowNode.color.toArgb()
                maskFilter = BlurMaskFilter(blurPx, BlurMaskFilter.Blur.NORMAL)
            }
            val androidPath = casterPath.asAndroidPath()
            onDrawBehind {
                clipPath(clipOutlinePath, ClipOp.Difference) {
                    drawIntoCanvas { canvas ->
                        val nc = canvas.nativeCanvas
                        val checkpoint = nc.save()
                        nc.translate(0f, dy)
                        nc.drawPath(androidPath, paint)
                        nc.restoreToCount(checkpoint)
                    }
                }
            }
        },
    )

    fun update(newColor: Color, newBlur: Dp, newOffsetY: Dp, newInset: Dp, newShape: Shape) {
        if (color != newColor || blurRadius != newBlur || offsetY != newOffsetY || inset != newInset || shape != newShape) {
            color = newColor
            blurRadius = newBlur
            offsetY = newOffsetY
            inset = newInset
            shape = newShape
            cacheNode.invalidateDrawCache()
        }
    }
}

/**
 * Floating glass surface in [shape]: translucent `glass` with a 0.5dp specular highlight rim and
 * outer-only same-hue drop shadow. [solid] fills it with opaque `pop` instead, when the system asks
 * for less transparency and wherever text scrolls under it, which Android cannot blur.
 */
fun Modifier.glass(
    p: PaletteTokens,
    shape: Shape,
    dark: Boolean = false,
    solid: Boolean = Motion.reduceTransparency,
): Modifier {
    val tp = if (dark) p.darkTokens else p
    val fill = if (solid) tp.pop else tp.glass
    return outerShadow(
        color = tp.dropShadow.copy(alpha = if (tp.dark) 0.55f else 0.42f),
        blurRadius = 20.dp,
        offsetY = 18.dp,
        inset = if (tp.dark) 18.dp else 20.dp,
        shape = shape,
    )
        .clip(shape)
        .background(fill)
        .rim(tp.dark, shape)
}

/** Concentrated lift shadow underneath white running tiles and primary FABs. */
fun Modifier.liftShadow(p: PaletteTokens, shape: Shape, enabled: Boolean = true): Modifier =
    if (enabled) {
        outerShadow(
            color = p.liftShadow.copy(alpha = if (p.dark) 0.70f else 0.50f),
            blurRadius = if (p.dark) 14.dp else 13.dp,
            offsetY = if (p.dark) 14.dp else 12.dp,
            inset = if (p.dark) 16.dp else 14.dp,
            shape = shape,
        )
    } else {
        this
    }

/** Outer-only drop shadow for elevated floating surfaces (dock card, sidebar, menus, dialogs). */
fun Modifier.floating(p: PaletteTokens, shape: Shape, enabled: Boolean = true): Modifier =
    if (enabled) {
        outerShadow(
            color = p.dropShadow.copy(alpha = if (p.dark) 0.55f else 0.42f),
            blurRadius = 20.dp,
            offsetY = 18.dp,
            inset = if (p.dark) 18.dp else 20.dp,
            shape = shape,
        )
    } else {
        this
    }

/**
 * Round glass/soft button (`44dp` visual circle on phone or `34dp` when [compact] on wide windows,
 * always inside a `>= 48dp` touch target, `0.96f` press scale): back `<`, `⋯`, gear, search.
 */
@Composable
fun GlassButton(
    icon: ImageVector,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    dot: Boolean = false,
    dark: Boolean = false,
    compact: Boolean = false,
) {
    val p = if (dark) pal.darkTokens else pal
    val reduce = LocalReduceTransparency.current
    val fill = when {
        reduce -> p.pop
        p.dark -> p.soft
        else -> p.glass
    }
    val visualSize = if (compact) 34.dp else 44.dp
    val iconSize = if (compact) 19.dp else 22.dp
    Box(
        modifier
            .scaleClickable(shape = CircleShape, minTouchSize = 48.dp, onClick = onClick)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier
                .size(visualSize)
                .clip(CircleShape)
                .background(fill)
                .rim(p.dark, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Ic(icon, iconSize, p.ink)
            if (dot) {
                Box(
                    Modifier
                        .align(Alignment.TopEnd)
                        .padding(top = if (compact) 6.dp else 9.dp, end = if (compact) 6.dp else 9.dp)
                        .size(7.dp)
                        .clip(CircleShape)
                        .background(p.waitB),
                )
            }
        }
    }
}

/**
 * Icon-only round button inside a glass sidebar:
 * no resting circular fill and no highlight rim so the sidebar stays one continuous glass sheet,
 * while preserving a `>= 48dp` touch area and `0.96f` press feedback.
 */
@Composable
fun SidebarIconButton(
    icon: ImageVector,
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val p = pal
    Box(
        modifier
            .scaleClickable(shape = CircleShape, minTouchSize = 48.dp, onClick = onClick)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier.size(34.dp).clip(CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Ic(icon, 19.dp, p.ink)
        }
    }
}

/** A capsule floating over the conversation (`>= 48dp` touch height, `0.96f` press scale when interactive). */
@Composable
fun GlassCapsule(
    onClick: (() -> Unit)?,
    modifier: Modifier = Modifier,
    onClickLabel: String? = null,
    content: @Composable RowScope.() -> Unit,
) {
    val p = pal
    val interactive = if (onClick != null) {
        Modifier.scaleClickable(shape = Radii.Pill, minTouchSize = 48.dp, onClickLabel = onClickLabel, onClick = onClick)
    } else {
        Modifier.heightIn(min = 44.dp)
    }
    Row(
        modifier
            .then(interactive)
            .glass(p, Radii.Pill, solid = true)
            .padding(start = 12.dp, end = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        content = content,
    )
}

private val OffscreenLayerBlock: androidx.compose.ui.graphics.GraphicsLayerScope.() -> Unit = {
    compositingStrategy = CompositingStrategy.Offscreen
}

/**
 * Alpha fade mask for content scrolling behind floating top/bottom chrome: erases `[0, topClear)`
 * and `[H - bottomClear, H]` and smoothly fades across [topFade] / [bottomFade] using cached
 * `BlendMode.DstOut` gradients, revealing the underlying [WallSpec] without any colour seam.
 * Backed by a [ModifierNodeElement] so recompositions never rebuild the gradient brushes.
 */
fun Modifier.edgeAlphaMask(
    topClear: Dp = 0.dp,
    topFade: Dp = 0.dp,
    bottomClear: Dp = 0.dp,
    bottomFade: Dp = 0.dp,
): Modifier = if (topClear <= 0.dp && topFade <= 0.dp && bottomClear <= 0.dp && bottomFade <= 0.dp) {
    this
} else {
    this
        .graphicsLayer(OffscreenLayerBlock)
        .then(EdgeAlphaMaskElement(topClear, topFade, bottomClear, bottomFade))
}

private data class EdgeAlphaMaskElement(
    val topClear: Dp,
    val topFade: Dp,
    val bottomClear: Dp,
    val bottomFade: Dp,
) : ModifierNodeElement<EdgeAlphaMaskNode>() {
    override fun create(): EdgeAlphaMaskNode = EdgeAlphaMaskNode(topClear, topFade, bottomClear, bottomFade)

    override fun update(node: EdgeAlphaMaskNode) {
        node.update(topClear, topFade, bottomClear, bottomFade)
    }
}

internal class EdgeAlphaMaskNode(
    private var topClear: Dp,
    private var topFade: Dp,
    private var bottomClear: Dp,
    private var bottomFade: Dp,
) : DelegatingNode() {
    companion object {
        /**
         * Shared 5-segment ease-in-out opacity curve (`0% / 20% / 40% / 60% / 80% / 100%` from the
         * fade start inside content -> remaining opacities `1 / 0.90 / 0.65 / 0.35 / 0.10 / 0`).
         * Expressed as `BlendMode.DstOut` erase alphas (`1 - opacity`).
         */
        internal val FADE_OPACITIES = floatArrayOf(1f, 0.90f, 0.65f, 0.35f, 0.10f, 0f)

        internal fun topEraseBrush(startY: Float, endY: Float): Brush = Brush.verticalGradient(
            0.0f to Color.Black,
            0.2f to Color.Black.copy(alpha = 0.90f),
            0.4f to Color.Black.copy(alpha = 0.65f),
            0.6f to Color.Black.copy(alpha = 0.35f),
            0.8f to Color.Black.copy(alpha = 0.10f),
            1.0f to Color.Transparent,
            startY = startY,
            endY = endY,
        )

        internal fun bottomEraseBrush(startY: Float, endY: Float): Brush = Brush.verticalGradient(
            0.0f to Color.Transparent,
            0.2f to Color.Black.copy(alpha = 0.10f),
            0.4f to Color.Black.copy(alpha = 0.35f),
            0.6f to Color.Black.copy(alpha = 0.65f),
            0.8f to Color.Black.copy(alpha = 0.90f),
            1.0f to Color.Black,
            startY = startY,
            endY = endY,
        )
    }

    private val cacheNode = delegate(
        CacheDrawModifierNode {
            val tc = topClear.toPx().coerceAtLeast(0f)
            val tf = topFade.toPx().coerceAtLeast(0f)
            val bc = bottomClear.toPx().coerceAtLeast(0f)
            val bf = bottomFade.toPx().coerceAtLeast(0f)
            val topEnd = (tc + tf).coerceAtMost(size.height)
            val botStart = (size.height - bc - bf).coerceAtLeast(0f)
            val botSolidStart = (size.height - bc).coerceAtLeast(0f)
            val topBrush = if (tf > 0f && topEnd > tc) {
                topEraseBrush(startY = tc, endY = topEnd)
            } else null
            val botBrush = if (bf > 0f && botSolidStart > botStart) {
                bottomEraseBrush(startY = botStart, endY = botSolidStart)
            } else null
            onDrawWithContent {
                drawContent()
                if (tc > 0f) {
                    drawRect(Color.Black, topLeft = Offset.Zero, size = Size(size.width, tc.coerceAtMost(size.height)), blendMode = BlendMode.DstOut)
                }
                if (topBrush != null) {
                    drawRect(topBrush, topLeft = Offset(0f, tc), size = Size(size.width, topEnd - tc), blendMode = BlendMode.DstOut)
                }
                if (botBrush != null) {
                    drawRect(botBrush, topLeft = Offset(0f, botStart), size = Size(size.width, botSolidStart - botStart), blendMode = BlendMode.DstOut)
                }
                if (bc > 0f && size.height > botSolidStart) {
                    drawRect(Color.Black, topLeft = Offset(0f, botSolidStart), size = Size(size.width, size.height - botSolidStart), blendMode = BlendMode.DstOut)
                }
            }
        },
    )

    fun update(newTopClear: Dp, newTopFade: Dp, newBottomClear: Dp, newBottomFade: Dp) {
        if (topClear != newTopClear || topFade != newTopFade || bottomClear != newBottomClear || bottomFade != newBottomFade) {
            topClear = newTopClear
            topFade = newTopFade
            bottomClear = newBottomClear
            bottomFade = newBottomFade
            cacheNode.invalidateDrawCache()
        }
    }
}

/** Window-insets-aware alpha mask for first-level pages whose content scrolls behind system bars and floating glass. */
@Composable
fun Modifier.shellScrollMask(topExtra: Dp, bottomExtra: Dp, topFade: Dp = 28.dp, bottomFade: Dp = 56.dp): Modifier {
    val topInset = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val bottomInset = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    return edgeAlphaMask(
        topClear = if (topExtra > 0.dp) topInset + topExtra else 0.dp,
        topFade = if (topExtra > 0.dp) topFade else 0.dp,
        bottomClear = if (bottomExtra > 0.dp) bottomInset + bottomExtra else 0.dp,
        bottomFade = if (bottomExtra > 0.dp) bottomFade else 0.dp,
    )
}

/** Greys a disabled control to 40% while keeping its token colours. */
fun Modifier.disabledAlpha(enabled: Boolean, alpha: Float = .4f): Modifier = if (enabled) this else alpha(alpha)

private val ScrollFadeDepth = 24.dp

/**
 * Dynamic scroll-edge alpha fade: allocates an offscreen layer ONLY while [before] or [after] is
 * positive, fading scrolled-past edges into true transparency over the page wall or sheet surface.
 */
fun Modifier.scrollEdgeFades(before: () -> Float, after: () -> Float): Modifier =
    this
        .graphicsLayer {
            compositingStrategy = if (before() > 0.5f || after() > 0.5f) {
                CompositingStrategy.Offscreen
            } else {
                CompositingStrategy.Auto
            }
        }
        .then(ScrollEdgeFadesElement(before, after))

private class ScrollEdgeFadesElement(
    val before: () -> Float,
    val after: () -> Float,
) : ModifierNodeElement<ScrollEdgeFadesNode>() {
    override fun create(): ScrollEdgeFadesNode = ScrollEdgeFadesNode(before, after)

    override fun update(node: ScrollEdgeFadesNode) {
        node.before = before
        node.after = after
    }

    override fun equals(other: Any?): Boolean = other is ScrollEdgeFadesElement && other.before === before && other.after === after

    override fun hashCode(): Int = 31 * before.hashCode() + after.hashCode()
}

private class ScrollEdgeFadesNode(
    var before: () -> Float,
    var after: () -> Float,
) : DelegatingNode() {
    init {
        delegate(
            CacheDrawModifierNode {
                val depth = ScrollFadeDepth.toPx()
                val topFull = EdgeAlphaMaskNode.topEraseBrush(startY = 0f, endY = depth)
                val botFull = EdgeAlphaMaskNode.bottomEraseBrush(startY = size.height - depth, endY = size.height)
                onDrawWithContent {
                    drawContent()
                    val topAlpha = (before() / depth).coerceIn(0f, 1f)
                    if (topAlpha > 0f && size.height > depth) {
                        drawRect(
                            brush = topFull,
                            topLeft = Offset.Zero,
                            size = Size(size.width, depth),
                            alpha = topAlpha,
                            blendMode = BlendMode.DstOut,
                        )
                    }
                    val botAlpha = (after() / depth).coerceIn(0f, 1f)
                    if (botAlpha > 0f && size.height > depth) {
                        drawRect(
                            brush = botFull,
                            topLeft = Offset(0f, size.height - depth),
                            size = Size(size.width, depth),
                            alpha = botAlpha,
                            blendMode = BlendMode.DstOut,
                        )
                    }
                }
            },
        )
    }
}

fun Modifier.scrollEdgeFades(state: ScrollState): Modifier =
    scrollEdgeFades({ state.value.toFloat() }, { (state.maxValue - state.value).toFloat() })

fun Modifier.scrollEdgeFades(state: LazyListState): Modifier =
    scrollEdgeFades({ if (state.canScrollBackward) 1e6f else 0f }, { if (state.canScrollForward) 1e6f else 0f })

fun Modifier.verticalScrollFaded(): Modifier = composed {
    val state = rememberScrollState()
    scrollEdgeFades(state).verticalScroll(state)
}
