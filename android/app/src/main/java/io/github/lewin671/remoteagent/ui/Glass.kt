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
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.ClipOp
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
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
 * Glass, thin highlight rims and zero-seam alpha fade masks (`design.md` §1.6, §2, §6, §10).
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

/** 0.5dp angled specular highlight border (`home.html` `.g::after`). */
fun Modifier.rim(dark: Boolean, shape: Shape): Modifier =
    border(0.5.dp, if (dark) DarkRimBrush else LightRimBrush, shape)

/**
 * Soft drop shadow strictly clipped **outside** [shape] (`ClipOp.Difference`, `answers.md` #16):
 * translucent `glass` surfaces never show grey shadow bleed inside their interior on hardware GPUs
 * (such as Pixel 3), and opaque white `tileOn` tiles cast a clean soft drop shadow underneath.
 */
fun Modifier.outerShadow(
    color: Color,
    elevation: Dp,
    shape: Shape,
    yOffsetFactor: Float = 0.36f,
): Modifier = if (elevation <= 0.dp || color.alpha <= 0f) {
    this
} else {
    this then OuterShadowElement(color, elevation, shape, yOffsetFactor)
}

private data class OuterShadowElement(
    val color: Color,
    val elevation: Dp,
    val shape: Shape,
    val yOffsetFactor: Float,
) : ModifierNodeElement<OuterShadowNode>() {
    override fun create(): OuterShadowNode = OuterShadowNode(color, elevation, shape, yOffsetFactor)

    override fun update(node: OuterShadowNode) {
        node.update(color, elevation, shape, yOffsetFactor)
    }
}

private class OuterShadowNode(
    private var color: Color,
    private var elevation: Dp,
    private var shape: Shape,
    private var yOffsetFactor: Float,
) : DelegatingNode() {
    private val cacheNode = delegate(
        CacheDrawModifierNode {
            val outline = shape.createOutline(size, layoutDirection, this)
            val clipOutlinePath = Path().apply { addOutline(outline) }
            val blurPx = elevation.toPx().coerceAtLeast(1f)
            val dy = blurPx * yOffsetFactor
            val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
                style = Paint.Style.FILL
                this.color = this@OuterShadowNode.color.toArgb()
                maskFilter = BlurMaskFilter(blurPx, BlurMaskFilter.Blur.NORMAL)
            }
            val androidPath = clipOutlinePath.asAndroidPath()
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

    fun update(newColor: Color, newElevation: Dp, newShape: Shape, newOffset: Float) {
        if (color != newColor || elevation != newElevation || shape != newShape || yOffsetFactor != newOffset) {
            color = newColor
            elevation = newElevation
            shape = newShape
            yOffsetFactor = newOffset
            cacheNode.invalidateDrawCache()
        }
    }
}

/**
 * Floating glass surface in [shape]: translucent `glass` (or opaque `pop` when [reduceTransparency]
 * is active) with a 0.5dp specular highlight rim and outer-only same-hue drop shadow. [dark] forces
 * the active palette's dark tokens (e.g. on the always-dark terminal).
 */
fun Modifier.glass(
    p: PaletteTokens,
    shape: Shape,
    dark: Boolean = false,
    reduceTransparency: Boolean = Motion.reduceTransparency,
): Modifier {
    val tp = if (dark) p.darkTokens else p
    val fill = if (reduceTransparency) tp.pop else tp.glass
    return outerShadow(tp.dropShadow.copy(alpha = if (tp.dark) 0.48f else 0.24f), GlassElevation, shape)
        .clip(shape)
        .background(fill)
        .rim(tp.dark, shape)
}

/** Outer-only drop shadow for elevated floating surfaces (primary FAB, white running tiles, dock card, menus, dialogs). */
fun Modifier.floating(p: PaletteTokens, shape: Shape, enabled: Boolean = true, elevation: Dp = FloatElevation): Modifier =
    if (enabled) {
        outerShadow(p.liftShadow.copy(alpha = if (p.dark) 0.54f else 0.28f), elevation, shape)
    } else {
        this
    }

/**
 * Round glass/soft button (`44dp` visual circle on phone or `34dp` when [compact] on wide windows,
 * always inside a `>= 48dp` touch target on phone or `>= 44dp` on compact wide bars, `0.96f` press
 * scale): back `<`, `⋯`, gear, search.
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
    val touchSize = if (compact) 44.dp else 48.dp
    val iconSize = if (compact) 19.dp else 22.dp
    Box(
        modifier
            .scaleClickable(shape = CircleShape, minTouchSize = touchSize, onClick = onClick)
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
 * Icon-only round button inside a glass sidebar (`home.html` `.g2`, `answers.md` #12):
 * no resting circular fill and no highlight rim so the sidebar stays one continuous glass sheet,
 * while preserving the `>= 40dp` touch area and `0.96f` press feedback.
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
            .scaleClickable(shape = CircleShape, minTouchSize = 40.dp, onClick = onClick)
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

/** A glass capsule (`>= 48dp` touch height, `0.96f` press scale when interactive). */
@Composable
fun GlassCapsule(
    onClick: (() -> Unit)?,
    modifier: Modifier = Modifier,
    onClickLabel: String? = null,
    content: @Composable RowScope.() -> Unit,
) {
    val p = pal
    val reduce = LocalReduceTransparency.current
    val interactive = if (onClick != null) {
        Modifier.scaleClickable(shape = Radii.Pill, minTouchSize = 48.dp, onClickLabel = onClickLabel, onClick = onClick)
    } else {
        Modifier.heightIn(min = 44.dp)
    }
    Row(
        modifier
            .then(interactive)
            .glass(p, Radii.Pill, reduceTransparency = reduce)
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

private class EdgeAlphaMaskNode(
    private var topClear: Dp,
    private var topFade: Dp,
    private var bottomClear: Dp,
    private var bottomFade: Dp,
) : DelegatingNode() {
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
                Brush.verticalGradient(
                    0f to Color.Black,
                    1f to Color.Transparent,
                    startY = tc,
                    endY = topEnd,
                )
            } else null
            val botBrush = if (bf > 0f && botSolidStart > botStart) {
                Brush.verticalGradient(
                    0f to Color.Transparent,
                    1f to Color.Black,
                    startY = botStart,
                    endY = botSolidStart,
                )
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
                val topFull = Brush.verticalGradient(0f to Color.Black, 1f to Color.Transparent, startY = 0f, endY = depth)
                val botFull = Brush.verticalGradient(0f to Color.Transparent, 1f to Color.Black, startY = size.height - depth, endY = size.height)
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
