package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** Rows that share a line between words and a control give no part of either up when the line is short. */
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class, qualifiers = "w400dp-h900dp-mdpi")
class NarrowRowsTest {
    @get:Rule val ui = createComposeRule()

    private fun show(width: Int, font: Float, content: @Composable () -> Unit) = ui.setContent {
        CompositionLocalProvider(LocalDensity provides Density(1f, font)) {
            RaTheme(ThemeMode.LIGHT) { Column(Modifier.width(width.dp).testTag("box")) { content() } }
        }
    }

    private fun bounds(text: String): Rect = ui.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot

    private fun assertWhole(text: String) {
        val box = ui.onNodeWithTag("box").fetchSemanticsNode().boundsInRoot
        val at = bounds(text)
        assertTrue("$text $at", at.width > 0 && at.left >= box.left && at.right <= box.right)
        val results = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText(text, useUnmergedTree = true).performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(results) }
        val laid = results.single()
        assertTrue("$text is cut", laid.lineCount > 1 || laid.size.width >= laid.multiParagraph.maxIntrinsicWidth)
    }

    @Test fun everyValueOfASettingIsThereAtTheLargestFont() {
        val items = listOf("Minutes", "Hours", "Days", "Seconds")
        show(296, 2f) { SegPick(items, 1) {} }
        items.forEach(::assertWhole)
    }

    @Test fun aSettingsControlGoesUnderALabelItCannotStandBeside() {
        val items = listOf("Send now", "Send after")
        show(328, 1f) { GRowSeg("Send while running", items) { SegPick(items, 0) {} } }
        (items + "Send while running").forEach(::assertWhole)
        assertTrue(bounds("Send now").top >= bounds("Send while running").bottom)
    }

    @Test fun aShortLabelKeepsTheControlOnItsLine() {
        val items = listOf("A", "B")
        show(328, 1f) { GRowSeg("CLI", items) { SegPick(items, 0) {} } }
        assertEquals(bounds("CLI").center.y, bounds("A").center.y, 2f)
    }

    @Test fun sidebarTabsOmitNumericBadgesAndStayInsideBoundsAtLargestFont() {
        show(196, 2f) {
            Row {
                SidebarTab("Sessions", true, io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_WAIT, "s") {}
                SidebarTab("Schedules", false, io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_WAIT, "t") {}
            }
        }
        assertTrue(bounds("Sessions").right <= 98f)
        assertTrue(bounds("Schedules").right <= 196f)
    }
}
