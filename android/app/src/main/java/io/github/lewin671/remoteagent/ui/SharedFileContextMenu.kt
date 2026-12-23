package io.github.lewin671.remoteagent.ui

import android.os.Build
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionOnScreen
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import io.github.lewin671.remoteagent.core.proto.SharedFileMenuAction
import io.github.lewin671.remoteagent.core.proto.SharedFileMenuItemView
import kotlin.math.roundToInt
import kotlinx.coroutines.launch

/**
 * The long-press menu: its own window over the whole screen (top bar, tabs and composer included),
 * so the dim and the blur reach everywhere. The lifted card is drawn exactly where the pressed card
 * is; if the menu would not fit under it, both move up together by just enough.
 */
@Composable
internal fun SharedFileContextMenuOverlay(
    request: SharedFileMenuRequest,
    onDismiss: () -> Unit,
    onAction: (SharedFileMenuAction) -> Unit,
    onDisabledAction: (String) -> Unit = {},
) {
    val p = pal
    val density = LocalDensity.current
    val context = LocalContext.current
    val progress = remember { Animatable(0f) }
    var closing by remember { mutableStateOf(false) }
    // What was shown when it started closing: the exit must not change with the file's state.
    var frozen by remember { mutableStateOf<SharedFileMenuRequest?>(null) }
    val shown = frozen ?: request
    val scope = rememberCoroutineScope()
    fun close() {
        if (closing) return
        closing = true
        frozen = request
        scope.launch {
            progress.animateTo(0f, tween(Motion.BASE, easing = Motion.Accelerate))
            onDismiss()
        }
    }
    LaunchedEffect(Unit) { progress.animateTo(1f, tween(Motion.BASE, easing = Motion.Decelerate)) }

    val blurred = remember {
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S &&
            context.getSystemService(android.view.WindowManager::class.java)?.isCrossWindowBlurEnabled == true
    }
    val reduced = Motion.reduced
    val insets = WindowInsets.systemBars.union(WindowInsets.displayCutout)
    var rootOnScreen by remember { mutableStateOf(Offset.Zero) }

    val parentView = LocalView.current
    Dialog(
        onDismissRequest = { close() },
        properties = DialogProperties(
            dismissOnBackPress = true,
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
        ),
    ) {
        val view = LocalView.current
        val blurPx = with(density) { SharedFileSpec.BlurRadius.toPx() }
        val windowProgress = progress.value
        SideEffect {
            (view.parent as? DialogWindowProvider)?.window?.let { window ->
                // Only our animated scrim dims the page, including its system-bar regions.
                window.clearFlags(android.view.WindowManager.LayoutParams.FLAG_DIM_BEHIND)
                window.statusBarColor = android.graphics.Color.TRANSPARENT
                window.navigationBarColor = android.graphics.Color.TRANSPARENT
                if (Build.VERSION.SDK_INT >= 29) {
                    window.isStatusBarContrastEnforced = false
                    window.isNavigationBarContrastEnforced = false
                }
                val appearance = if (Build.VERSION.SDK_INT >= 30) {
                    parentView.windowInsetsController?.systemBarsAppearance ?: 0
                } else 0
                androidx.core.view.WindowCompat.getInsetsController(window, view).apply {
                    isAppearanceLightStatusBars = if (Build.VERSION.SDK_INT >= 30) {
                        appearance and android.view.WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS != 0
                    } else parentView.rootView.systemUiVisibility and android.view.View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR != 0
                    isAppearanceLightNavigationBars = if (Build.VERSION.SDK_INT >= 30) {
                        appearance and android.view.WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS != 0
                    } else parentView.rootView.systemUiVisibility and android.view.View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR != 0
                }
                if (blurred) {
                    window.addFlags(android.view.WindowManager.LayoutParams.FLAG_BLUR_BEHIND)
                    val attrs = window.attributes
                    attrs.blurBehindRadius = (blurPx * windowProgress).roundToInt()
                    window.attributes = attrs
                }
            }
        }

        val scrim = SharedFileSpec.scrim(p.dark, blurred, p)
        val sourceCaption = if (shown.item.hasSourceCaption()) uiText(shown.item.sourceCaption) else ""
        Layout(
            content = {
                SharedFileCard(
                    item = shown.item,
                    thumbnail = shown.thumbnail,
                    lifted = true,
                    onClick = { close() },
                    onButtonClick = { close() },
                    onLongClick = {},
                    modifier = Modifier.graphicsLayer {
                        val scale = if (reduced) 1f else 1f + (SharedFileSpec.LiftScale - 1f) * progress.value
                        scaleX = scale
                        scaleY = scale
                    },
                    shadowAlpha = progress.value,
                )
                SharedFileContextMenuCard(
                    path = shown.item.displayPath,
                    sourceCaption = sourceCaption,
                    entries = shown.item.menuItemsList,
                    onAction = { action ->
                        onAction(action)
                        close()
                    },
                    onDisabledAction = onDisabledAction,
                    modifier = Modifier.testTag(SharedFileMenuTag).graphicsLayer {
                        alpha = progress.value
                        translationY = if (reduced) 0f else (1f - progress.value) * SharedFileSpec.MenuRiseDp.toPx()
                    },
                )
            },
            modifier = Modifier
                .fillMaxSize()
                .testTag(SharedFileOverlayTag)
                .onGloballyPositioned { rootOnScreen = it.positionOnScreen() }
                .background(scrim.copy(alpha = scrim.alpha * progress.value))
                .pointerInput(Unit) { detectTapGestures { close() } },
        ) { measurables, constraints ->
            val card = shown.cardBoundsOnScreen
            val cardW = card.width.roundToInt().coerceIn(0, constraints.maxWidth)
            val cardP = measurables[0].measure(Constraints.fixedWidth(cardW))
            val menuP = measurables[1].measure(Constraints(maxWidth = constraints.maxWidth))
            val gap = SharedFileSpec.OverlayGap.roundToPx()
            val margin = SharedFileSpec.OverlayMargin.roundToPx()
            val total = cardP.height + gap + menuP.height
            val top = insets.getTop(this) + margin
            val bottom = constraints.maxHeight - insets.getBottom(this) - margin
            // Where the card is, in this window.
            val x = (card.left - rootOnScreen.x).roundToInt()
            var y = (card.top - rootOnScreen.y).roundToInt()
            if (y + total > bottom) y = bottom - total
            if (y < top) y = top
            val menuX = minOf(x, constraints.maxWidth - menuP.width - margin).coerceAtLeast(0)
            layout(constraints.maxWidth, constraints.maxHeight) {
                cardP.place(x, y)
                menuP.place(menuX, y + cardP.height + gap)
            }
        }
    }
}

internal fun sharedFileMenuIcon(action: SharedFileMenuAction): ImageVector = when (action) {
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DOWNLOAD,
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RESUME,
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RETRY -> SharedFileIcons.Down
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_PAUSE -> SharedFileIcons.Pause
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_CANCEL_DOWNLOAD -> SharedFileIcons.Close
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE_TO_ALBUM -> SharedFileIcons.Image
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE -> SharedFileIcons.Save
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SHARE -> SharedFileIcons.Share
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_OPEN_WITH -> SharedFileIcons.OpenWith
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DELETE_LOCAL -> SharedFileIcons.Trash
    else -> SharedFileIcons.Doc
}

/** What the player's ⋯ menu offers: Core's downloaded-card menu entries, minus delete. */
internal fun playerMenuItems(item: SessionSharedFileItem): List<SharedFileMenuItemView> =
    item.menuItemsList.filter { it.action != SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DELETE_LOCAL }

/** What the text/PDF viewer's ⋯ menu offers: open-with and save from Core's menu entries (share is on the toolbar). */
internal fun viewerMenuItems(item: SessionSharedFileItem): List<SharedFileMenuItemView> =
    item.menuItemsList.filter {
        it.action == SharedFileMenuAction.SHARED_FILE_MENU_ACTION_OPEN_WITH ||
            it.action == SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE
    }

@Composable
internal fun SharedFileContextMenuCard(
    path: String,
    sourceCaption: String,
    entries: List<SharedFileMenuItemView>,
    onAction: (SharedFileMenuAction) -> Unit,
    onDisabledAction: (String) -> Unit = {},
    modifier: Modifier = Modifier,
    palette: PaletteTokens = pal,
) {
    val p = palette
    val menuBg = SharedFileSpec.menuSurface(p.dark, p)
    val gapBg = SharedFileSpec.menuDestructiveGap(p.dark, p)
    val hairlineColor = SharedFileSpec.darkHairline(p.dark, p)

    val hasHeader = path.isNotEmpty() || sourceCaption.isNotEmpty()
    Column(
        modifier = modifier
            .width(SharedFileSpec.MenuWidth)
            .sharedFloatingShadow(SharedFileSpec.MenuRadius, p.dark)
            .then(
                if (hairlineColor != null) {
                    Modifier.border(
                        width = 0.5.dp,
                        color = hairlineColor,
                        shape = RoundedCornerShape(SharedFileSpec.MenuRadius),
                    )
                } else {
                    Modifier
                },
            )
            .clip(RoundedCornerShape(SharedFileSpec.MenuRadius))
            .background(menuBg)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = {},
            ),
    ) {
        if (hasHeader) Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 11.dp, bottom = 10.dp),
        ) {
            if (path.isNotEmpty()) Text(
                text = path,
                style = TextStyle(
                    fontFamily = MonoFamily,
                    fontSize = 11.5.sp,
                    lineHeight = (11.5f * 1.45f).sp,
                    lineHeightStyle = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None),
                ),
                color = p.ink2,
            )
            if (sourceCaption.isNotEmpty()) {
                if (path.isNotEmpty()) Spacer(Modifier.height(3.dp))
                Text(
                    text = sourceCaption,
                    style = T.s12.copy(lineHeight = 16.sp),
                    color = p.ink3,
                )
            }
        }

        entries.forEachIndexed { index, entry ->
            if (entry.separated) {
                Box(Modifier.fillMaxWidth().height(8.dp).background(gapBg))
            } else if (hasHeader || index > 0) {
                Box(Modifier.fillMaxWidth().height(0.5.dp).background(p.hair))
            }
            val itemColor = when {
                !entry.enabled -> p.ink3
                entry.destructive -> p.red
                else -> p.ink
            }
            val labelText = uiText(entry.label)
            val disabledText = if (entry.hasDisabledReason()) uiText(entry.disabledReason) else ""
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(44.dp)
                    .clickable {
                        if (entry.enabled) onAction(entry.action)
                        else onDisabledAction(disabledText)
                    }
                    .padding(horizontal = 16.dp)
                    .semantics {
                        contentDescription = labelText
                        role = Role.Button
                    },
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = labelText,
                    style = T.s17,
                    color = itemColor,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Icon(
                    imageVector = sharedFileMenuIcon(entry.action),
                    contentDescription = null,
                    tint = itemColor,
                    modifier = Modifier.size(19.dp),
                )
            }
        }
    }
}
