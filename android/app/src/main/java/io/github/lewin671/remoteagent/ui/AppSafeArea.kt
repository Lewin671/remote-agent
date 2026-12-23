package io.github.lewin671.remoteagent.ui

import android.os.Build
import android.view.WindowManager
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat

/** The activity owns system insets for both account setup and enrolled navigation. */
@Composable
internal fun AppSafeArea(
    insets: WindowInsets = WindowInsets.safeDrawing,
    content: @Composable () -> Unit,
) {
    Box(Modifier.fillMaxSize().windowInsetsPadding(insets)) { content() }
}

/**
 * Draws the page's [WallKind] only when no outer [WallBox] (such as `NavHost`'s edge-to-edge route
 * wrapper or the wide window's single `wallWide` backdrop) has already painted it. This ensures
 * standalone screens in unit tests render on their real wall while navigated pages draw once.
 */
@Composable
internal fun Modifier.pageWall(kind: WallKind = WallKind.READ): Modifier {
    if (LocalWallWindow.current === LocalView.current) return this
    val effective = if (wideWindow()) WallKind.WIDE else kind
    return this.wall(pal.wallSpec(effective))
}

/**
 * For dialog and sheet windows: transparent system bars with icon brightness matching [pal.dark].
 */
@Composable
internal fun ClearDialogBars(fullScreen: Boolean = false, ownScrim: Boolean = false) {
    val view = LocalView.current
    val dark = pal.dark
    val page = if (fullScreen) null else LocalActivity.current?.window
    SideEffect {
        val window = (view.parent as? DialogWindowProvider)?.window ?: return@SideEffect
        if (ownScrim) window.clearFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND)
        window.addFlags(WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS)
        window.statusBarColor = android.graphics.Color.TRANSPARENT
        window.navigationBarColor = android.graphics.Color.TRANSPARENT
        if (Build.VERSION.SDK_INT >= 29) window.isNavigationBarContrastEnforced = false
        WindowCompat.getInsetsController(window, view).apply {
            isAppearanceLightStatusBars = if (page == null) !dark else WindowCompat.getInsetsController(page, page.decorView).isAppearanceLightStatusBars
            isAppearanceLightNavigationBars = !dark
        }
    }
}
