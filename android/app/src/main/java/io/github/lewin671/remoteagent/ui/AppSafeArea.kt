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
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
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
 * A page's ground, drawn to the edges of the window: [AppSafeArea] keeps the content clear of the
 * system bars, and the strips under them take the page's own colour, so a grey page of white cards
 * is not cut off by a white band above and below.
 */
@Composable
internal fun Modifier.pageGround(color: Color): Modifier {
    val insets = WindowInsets.safeDrawing
    return drawBehind {
        val left = insets.getLeft(this, layoutDirection).toFloat()
        val top = insets.getTop(this).toFloat()
        val right = insets.getRight(this, layoutDirection)
        val bottom = insets.getBottom(this)
        drawRect(color, Offset(-left, -top), Size(size.width + left + right, size.height + top + bottom))
    }
}

/**
 * For what is shown in a window of its own: the system lays no band of its own over the bars, so the
 * sheet's colour goes to the edge. The icons at the bottom follow the theme; those at the top too in a
 * [fullScreen] dialog, while over a sheet they stay as on the page that still shows there (light on
 * the terminal, which is dark in both themes).
 */
@Composable
internal fun ClearDialogBars(fullScreen: Boolean = false) {
    val view = LocalView.current
    val dark = pal.dark
    val page = if (fullScreen) null else LocalActivity.current?.window
    SideEffect {
        val window = (view.parent as? DialogWindowProvider)?.window ?: return@SideEffect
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
