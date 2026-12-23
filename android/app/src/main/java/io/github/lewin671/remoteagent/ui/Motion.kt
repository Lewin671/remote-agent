package io.github.lewin671.remoteagent.ui

import android.app.UiModeManager
import android.content.Context
import android.database.ContentObserver
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.HapticFeedbackConstants
import android.view.View
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.FiniteAnimationSpec
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.IndicationNodeFactory
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.InteractionSource
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.PressInteraction
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawOutline
import androidx.compose.ui.graphics.drawscope.ContentDrawScope
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.node.DelegatableNode
import androidx.compose.ui.node.DrawModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.invalidateDraw
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

/**
 * Motion and press feedback:
 *
 * - [FAST] 120 ms: press feedback, colour and icon changes, a line or tool row fading in
 * - [BASE] 200 ms: an element appearing or going, a height or state change
 * - [SLOW] 280 ms: a whole screen coming or going (sheet, page)
 *
 * Material ripple is replaced globally by [NoIndication]: tiles, round buttons and capsules shrink
 * to [PRESS_SCALE] (`0.96f`) while pressed (or tint with `sel` when [reduced]); rows fill with `sel`.
 */
object Motion {
    const val FAST = 120
    const val BASE = 200
    const val SLOW = 280

    val Decelerate = CubicBezierEasing(.2f, .8f, .2f, 1f)
    val Accelerate = CubicBezierEasing(.42f, 0f, 1f, 1f)

    const val BUBBLE_RISE_DP = 8
    const val DOCK_RISE_DP = 12
    const val PRESS_SCALE = 0.96f

    /** The system's animations are off or reduced: no motion, only short fades / tint feedback. */
    var reduced by mutableStateOf(false)
        private set

    /** Accessibility reduce-transparency / high-contrast mode: glass falls back to opaque `pop`. */
    var reduceTransparency by mutableStateOf(false)
        private set

    private fun fadeMs(ms: Int) = if (reduced) minOf(ms, FAST) else ms

    fun <T> enter(ms: Int = BASE): FiniteAnimationSpec<T> = if (reduced) snap() else tween(ms, easing = Decelerate)

    fun <T> exit(ms: Int = BASE): FiniteAnimationSpec<T> = if (reduced) snap() else tween((ms * 0.8f).toInt(), easing = Accelerate)

    fun fadeInSpec(ms: Int = BASE): FiniteAnimationSpec<Float> = tween(fadeMs(ms), easing = Decelerate)

    fun fadeOutSpec(ms: Int = BASE): FiniteAnimationSpec<Float> = tween(fadeMs((ms * 0.8f).toInt()), easing = Accelerate)

    fun appear(ms: Int = BASE, riseDp: Int = 0, grow: Boolean = false): EnterTransition {
        var t: EnterTransition = fadeIn(fadeInSpec(ms))
        if (!reduced && riseDp > 0) t += slideInVertically(tween(ms, easing = Decelerate)) { (riseDp * pixel).toInt() }
        if (!reduced && grow) t += expandVertically(tween(ms, easing = Decelerate), Alignment.Top)
        return t
    }

    fun vanish(ms: Int = BASE, shrink: Boolean = true): ExitTransition {
        var t: ExitTransition = fadeOut(fadeOutSpec(ms))
        if (!reduced && shrink) t += shrinkVertically(tween((ms * 0.8f).toInt(), easing = Accelerate), Alignment.Top)
        return t
    }

    private var pixel = 3f

    fun observe(context: Context) {
        pixel = context.resources.displayMetrics.density
        val resolver = context.contentResolver
        fun read() {
            reduced = Settings.Global.getFloat(resolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
            val sysReduce = runCatching {
                Settings.System.getInt(resolver, "accessibility_reduce_transparency", 0) == 1
            }.getOrDefault(false)
            val highText = runCatching {
                Settings.Secure.getInt(resolver, "high_text_contrast_enabled", 0) == 1
            }.getOrDefault(false)
            val highUiContrast = if (Build.VERSION.SDK_INT >= 34) {
                runCatching {
                    (context.getSystemService(UiModeManager::class.java)?.contrast ?: 0f) >= 0.5f
                }.getOrDefault(false)
            } else false
            reduceTransparency = sysReduce || highText || highUiContrast
        }
        read()
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) = read()
        }
        runCatching {
            resolver.registerContentObserver(
                Settings.Global.getUriFor(Settings.Global.ANIMATOR_DURATION_SCALE),
                false,
                observer,
            )
            resolver.registerContentObserver(
                Settings.System.getUriFor("accessibility_reduce_transparency"),
                false,
                observer,
            )
            resolver.registerContentObserver(
                Settings.Secure.getUriFor("high_text_contrast_enabled"),
                false,
                observer,
            )
        }
    }

    fun tap(view: View) {
        view.performHapticFeedback(HapticFeedbackConstants.CONTEXT_CLICK)
    }
}

/** Global no-op indication that suppresses Material water ripples everywhere. */
object NoIndication : IndicationNodeFactory {
    override fun create(interactionSource: InteractionSource): DelegatableNode = NoIndicationNode()
    override fun hashCode(): Int = -1
    override fun equals(other: Any?): Boolean = other === this
}

private class NoIndicationNode : Modifier.Node(), DrawModifierNode {
    override fun ContentDrawScope.draw() {
        drawContent()
    }
}

/** Row press feedback: fills the row's background with `sel` while pressed, with no ripple or scale. */
data class RowSelIndication(val color: Color) : IndicationNodeFactory {
    override fun create(interactionSource: InteractionSource): DelegatableNode =
        RowSelIndicationNode(interactionSource, color)
}

private class RowSelIndicationNode(
    private val interactionSource: InteractionSource,
    private val color: Color,
) : Modifier.Node(), DrawModifierNode {
    private var pressed = false

    override fun onAttach() {
        coroutineScope.launch {
            var presses = 0
            interactionSource.interactions.collect { interaction ->
                when (interaction) {
                    is PressInteraction.Press -> presses++
                    is PressInteraction.Release, is PressInteraction.Cancel -> presses = (presses - 1).coerceAtLeast(0)
                }
                val next = presses > 0
                if (next != pressed) {
                    pressed = next
                    invalidateDraw()
                }
            }
        }
    }

    override fun ContentDrawScope.draw() {
        if (pressed) drawRect(color)
        drawContent()
    }
}

/**
 * Tile / round button / capsule press feedback: shrinks to [Motion.PRESS_SCALE] (`0.96f`) while
 * pressed and eases back on release; when [Motion.reduced] is true, draws [selColor] clipped to
 * [shape] without scaling.
 */
fun Modifier.pressScale(
    interactionSource: InteractionSource,
    shape: Shape,
    selColor: Color,
    enabled: Boolean = true,
): Modifier = if (!enabled) this else this.then(PressScaleElement(interactionSource, shape, selColor))

private data class PressScaleElement(
    val interactionSource: InteractionSource,
    val shape: Shape,
    val selColor: Color,
) : ModifierNodeElement<PressScaleNode>() {
    override fun create(): PressScaleNode = PressScaleNode(interactionSource, shape, selColor)
    override fun update(node: PressScaleNode) {
        node.update(interactionSource, shape, selColor)
    }
    override fun InspectorInfo.inspectableProperties() {
        name = "pressScale"
    }
}

private class PressScaleNode(
    private var interactionSource: InteractionSource,
    private var shape: Shape,
    private var selColor: Color,
) : Modifier.Node(), DrawModifierNode {
    private val scaleAnim = Animatable(1f)
    private var pressed = false
    private var collectJob: kotlinx.coroutines.Job? = null

    override fun onAttach() {
        startCollecting()
    }

    fun update(nextSource: InteractionSource, nextShape: Shape, nextColor: Color) {
        val sourceChanged = nextSource != interactionSource
        interactionSource = nextSource
        shape = nextShape
        selColor = nextColor
        if (sourceChanged && isAttached) {
            pressed = false
            startCollecting()
        }
        invalidateDraw()
    }

    private fun startCollecting() {
        collectJob?.cancel()
        val src = interactionSource
        collectJob = coroutineScope.launch {
            var presses = 0
            src.interactions.collect { interaction ->
                when (interaction) {
                    is PressInteraction.Press -> presses++
                    is PressInteraction.Release, is PressInteraction.Cancel -> presses = (presses - 1).coerceAtLeast(0)
                }
                val next = presses > 0
                if (next != pressed) {
                    pressed = next
                    if (Motion.reduced) {
                        if (scaleAnim.value != 1f) scaleAnim.snapTo(1f)
                        invalidateDraw()
                    } else {
                        val target = if (next) Motion.PRESS_SCALE else 1f
                        launch {
                            scaleAnim.animateTo(
                                target,
                                tween(Motion.FAST, easing = Motion.Decelerate),
                            ) {
                                invalidateDraw()
                            }
                        }
                    }
                }
            }
        }
    }

    override fun ContentDrawScope.draw() {
        val s = if (Motion.reduced) 1f else scaleAnim.value
        if (s != 1f) {
            scale(s, s) {
                this@draw.drawContent()
            }
        } else {
            drawContent()
            if (pressed && Motion.reduced) {
                val outline = shape.createOutline(size, layoutDirection, this)
                drawOutline(outline, selColor)
            }
        }
    }
}

/** Press-scaled clickable for round buttons, capsules, pills and tiles; guarantees a >= 48dp touch area by default. */
@Composable
fun Modifier.scaleClickable(
    enabled: Boolean = true,
    shape: Shape = Radii.Pill,
    minTouchSize: Dp = 48.dp,
    onClickLabel: String? = null,
    role: Role? = Role.Button,
    onClick: () -> Unit,
): Modifier {
    val interactionSource = remember { MutableInteractionSource() }
    val sel = pal.sel
    return this
        .then(if (minTouchSize > 0.dp) Modifier.defaultMinSize(minWidth = minTouchSize, minHeight = minTouchSize) else Modifier)
        .pressScale(interactionSource, shape, sel, enabled = enabled)
        .clickable(
            interactionSource = interactionSource,
            indication = null,
            enabled = enabled,
            onClickLabel = onClickLabel,
            role = role,
            onClick = onClick,
        )
}

/** Press-scaled combined clickable (tap + long press) for session/schedule tiles. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun Modifier.scaleCombinedClickable(
    enabled: Boolean = true,
    shape: Shape = Radii.R26,
    minTouchSize: Dp = 48.dp,
    onClickLabel: String? = null,
    onLongClickLabel: String? = null,
    role: Role? = Role.Button,
    onLongClick: (() -> Unit)? = null,
    onClick: () -> Unit,
): Modifier {
    val interactionSource = remember { MutableInteractionSource() }
    val sel = pal.sel
    return this
        .then(if (minTouchSize > 0.dp) Modifier.defaultMinSize(minWidth = minTouchSize, minHeight = minTouchSize) else Modifier)
        .pressScale(interactionSource, shape, sel, enabled = enabled)
        .combinedClickable(
            interactionSource = interactionSource,
            indication = null,
            enabled = enabled,
            onClickLabel = onClickLabel,
            onLongClickLabel = onLongClickLabel,
            role = role,
            onLongClick = onLongClick,
            onClick = onClick,
        )
}

/** Row clickable: fills the row with `pal.sel` while pressed, no ripple, >= 48dp touch height. */
@Composable
fun Modifier.rowClickable(
    enabled: Boolean = true,
    minHeight: Dp = 48.dp,
    onClickLabel: String? = null,
    role: Role? = Role.Button,
    onClick: () -> Unit,
): Modifier {
    val interactionSource = remember { MutableInteractionSource() }
    val sel = pal.sel
    return this
        .then(if (minHeight > 0.dp) Modifier.defaultMinSize(minWidth = 48.dp, minHeight = minHeight) else Modifier)
        .clickable(
            interactionSource = interactionSource,
            indication = RowSelIndication(sel),
            enabled = enabled,
            onClickLabel = onClickLabel,
            role = role,
            onClick = onClick,
        )
}

@Composable
fun Reveal(
    visible: Boolean,
    modifier: Modifier = Modifier,
    enter: EnterTransition = Motion.appear(),
    exit: ExitTransition = Motion.vanish(),
    content: @Composable () -> Unit,
) {
    androidx.compose.animation.AnimatedVisibility(visible, modifier, enter, exit) { content() }
}
