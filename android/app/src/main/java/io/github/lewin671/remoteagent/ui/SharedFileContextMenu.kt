package io.github.lewin671.remoteagent.ui

import android.os.Build
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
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
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import io.github.lewin671.remoteagent.core.proto.SharedFileMenuAction
import io.github.lewin671.remoteagent.core.proto.SharedFileMenuItemView
import kotlin.math.roundToInt
import kotlinx.coroutines.flow.distinctUntilChanged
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
        val dialogWindow = (view.parent as? DialogWindowProvider)?.window
        LaunchedEffect(dialogWindow, parentView, blurred) {
            dialogWindow?.let { window ->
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
                }
            }
        }
        LaunchedEffect(dialogWindow, blurred, blurPx) {
            if (!blurred || dialogWindow == null) return@LaunchedEffect
            snapshotFlow { (blurPx * progress.value).roundToInt() }
                .distinctUntilChanged()
                .collect { radius ->
                    val attrs = dialogWindow.attributes
                    attrs.blurBehindRadius = radius
                    dialogWindow.attributes = attrs
                }
        }

        val scrim = SharedFileSpec.scrim(p.dark, blurred, p)
        val sourceCaption = if (shown.item.hasSourceCaption()) uiText(shown.item.sourceCaption) else ""
        val cardShape = RoundedCornerShape(SharedFileSpec.cardRadius(wideWindow()))
        val darkHairline = SharedFileSpec.darkHairline(p.dark, p)
        Layout(
            content = {
                Box(
                    Modifier.graphicsLayer {
                        val scale = if (reduced) 1f else 1f + (SharedFileSpec.LiftScale - 1f) * progress.value
                        scaleX = scale
                        scaleY = scale
                    },
                ) {
                    Box(
                        Modifier
                            .matchParentSize()
                            .graphicsLayer { alpha = progress.value }
                            .floating(p, cardShape)
                            .then(
                                if (darkHairline != null) Modifier.border(0.5.dp, darkHairline, cardShape)
                                else Modifier,
                            ),
                    )
                    SharedFileCard(
                        item = shown.item,
                        thumbnail = shown.thumbnail,
                        lifted = true,
                        onClick = { close() },
                        onButtonClick = { close() },
                        onLongClick = {},
                        shadowAlpha = 0f,
                    )
                }
                SharedFileContextMenuCard(
                    path = shown.item.displayPath,
                    sourceCaption = sourceCaption,
                    entries = shown.item.menuItemsList,
                    onAction = { action ->
                        onAction(action)
                        close()
                    },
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
                .drawBehind { drawRect(scrim.copy(alpha = scrim.alpha * progress.value)) }
                .pointerInput(Unit) { detectTapGestures { close() } },
        ) { measurables, constraints ->
            val card = shown.cardBoundsOnScreen
            val cardW = card.width.roundToInt().coerceIn(0, constraints.maxWidth)
            val cardP = measurables[0].measure(Constraints.fixedWidth(cardW))
            val gap = SharedFileSpec.OverlayGap.roundToPx()
            val margin = SharedFileSpec.OverlayMargin.roundToPx()
            val top = insets.getTop(this) + margin
            val bottom = constraints.maxHeight - insets.getBottom(this) - margin
            // Where the menu cannot be all shown under the card it scrolls.
            val room = (bottom - top - cardP.height - gap).coerceAtLeast(0)
            val menuP = measurables[1].measure(Constraints(maxWidth = constraints.maxWidth, maxHeight = room))
            val total = cardP.height + gap + menuP.height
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
    SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DELETE_LOCAL -> Lucide.Trash2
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

/** The file's menu: the tile menu's surface, rows and dividers, under the file's path and where it came from. */
@Composable
internal fun SharedFileContextMenuCard(
    path: String,
    sourceCaption: String,
    entries: List<SharedFileMenuItemView>,
    onAction: (SharedFileMenuAction) -> Unit,
    modifier: Modifier = Modifier,
    palette: PaletteTokens = pal,
) {
    val p = palette
    CompositionLocalProvider(LocalPalette provides p) {
        PopMenu(modifier.width(SharedFileSpec.MenuWidth)) {
            val hasHeader = path.isNotEmpty() || sourceCaption.isNotEmpty()
            if (hasHeader) Column(
                Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                if (path.isNotEmpty()) Text(path, style = T.s13, color = p.ink2)
                if (sourceCaption.isNotEmpty()) Text(sourceCaption, style = T.s13, color = p.ink2)
            }
            entries.forEachIndexed { index, entry ->
                if (if (index == 0) hasHeader else entry.separated) PopMenuDivider()
                PopMenuItem(
                    uiText(entry.label),
                    icon = sharedFileMenuIcon(entry.action),
                    danger = entry.destructive,
                    enabled = entry.enabled,
                    note = if (!entry.enabled && entry.hasDisabledReason()) uiText(entry.disabledReason) else "",
                ) { onAction(entry.action) }
            }
        }
    }
}
