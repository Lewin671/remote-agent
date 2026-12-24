package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import io.github.lewin671.remoteagent.core.*
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private fun corePlainText(value: String): Text = Text.newBuilder().setLiteral(value).build()
private fun coreMsgText(key: String, vararg args: Pair<String, Any>): Text {
    val b = Text.newBuilder().setKey(key)
    for ((k, v) in args) {
        val ab = TextArg.newBuilder().setName(k)
        when (v) {
            is Int -> ab.setIntValue(v.toLong())
            is Long -> ab.setIntValue(v)
            else -> ab.setStrValue(v.toString())
        }
        b.addArgs(ab)
    }
    return b.build()
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class ScheduleComponentsTest {
    @get:Rule val batchCResources = SessionMessageContextRule()
    @get:Rule val ui = createComposeRule()

    @Test fun fullTileOpensItsDetailAndShowsStatusTitleAndBody() {
        var clicked = false
        val tile = ScheduleTileView.newBuilder()
            .setMachineId("computer")
            .setTaskId("quiet")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_NEW_RESULT)
            .setTitle("每小时巡检")
            .setStatusText(corePlainText("每小时 · project"))
            .setTimeText(corePlainText("09:00"))
            .setBodyText(corePlainText("今天 2 次，都没有通知"))
            .setRepeats(true)
            .build()
        ui.setContent { RaTheme(ThemeMode.LIGHT) { ScheduleFullTile(tile = tile, onClick = { clicked = true }) } }
        ui.onNodeWithText("每小时 · project", useUnmergedTree = true).assertIsDisplayed()
        ui.onNodeWithText("今天 2 次，都没有通知", useUnmergedTree = true).assertIsDisplayed()
        ui.onNodeWithText("每小时巡检", useUnmergedTree = true).performClick()
        assertTrue(clicked)
    }

    @Test fun longTitleFullTileEllipsizesKeepRepeatIconAndAnnouncesLabel() {
        val tile = ScheduleTileView.newBuilder()
            .setMachineId("computer")
            .setTaskId("task")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_NEW_RESULT)
            .setTitle("很长的任务名".repeat(30))
            .setShowUnreadDot(true)
            .setRepeats(true)
            .setStatusText(coreMsgText("schedule.the_computer_is_offline_connect_to_create_tasks"))
            .setBodyText(corePlainText("最近摘要".repeat(100)))
            .setA11YLabel(corePlainText("很长的任务名，有新结果"))
            .build()
        ui.setContent {
            val density = LocalDensity.current
            CompositionLocalProvider(LocalDensity provides Density(density.density, 2f)) {
                RaTheme(ThemeMode.DARK) { ScheduleFullTile(tile = tile, onClick = {}) }
            }
        }
        ui.onNodeWithText("99+").assertDoesNotExist()
        ui.onNodeWithContentDescription("很长的任务名，有新结果").assertExists()
        ui.onNodeWithTag("schedule-tile-unread-dot", useUnmergedTree = true).assertExists()
        val titleBounds = ui.onNodeWithTag("schedule-tile-title", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val cardBounds = ui.onNodeWithContentDescription("很长的任务名，有新结果").fetchSemanticsNode().boundsInRoot
        // Title truncates before the right padding so the trailing 14dp repeat icon keeps its room.
        assertTrue("Expected ellipsized title to leave room for repeat icon: title=$titleBounds card=$cardBounds", titleBounds.right <= cardBounds.right - 16f)
        ui.onNodeWithText(messageTextForTest(UiMessages.scheduleTheComputerIsOfflineConnectToCreateTasks()), substring = true, useUnmergedTree = true).assertExists()
    }

    @Test fun visitDotsAppearOnlyForTheUnreadRunsCapturedOnEntry() {
        fun groupWith(r1Unread: Boolean) = ScheduleHistoryGroupView.newBuilder()
            .setGroupKey("runs")
            .setFoldedQuiet(false)
            .addRuns(
                ScheduleRunRowView.newBuilder()
                    .setRunId("r1")
                    .setUnreadOnEntry(r1Unread)
                    .setTimeText(corePlainText("08:00"))
                    .setSummaryText(corePlainText("摘要 1")),
            )
            .addRuns(
                ScheduleRunRowView.newBuilder()
                    .setRunId("r2")
                    .setUnreadOnEntry(false)
                    .setTimeText(corePlainText("07:00"))
                    .setSummaryText(corePlainText("摘要 2")),
            )
            .build()
        var group by mutableStateOf(groupWith(true))
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                Column { ScheduleRunGroup(group, onToggleQuiet = {}, openRun = {}) }
            }
        }
        ui.onAllNodesWithContentDescription("进入时未读", useUnmergedTree = true).assertCountEquals(1)
        ui.runOnIdle { group = groupWith(false) }
        ui.onAllNodesWithContentDescription("进入时未读", useUnmergedTree = true).assertCountEquals(0)
    }

    @Composable
    private fun Bar(active: ShellTab, waiting: Int, scheduled: Int, newResults: Boolean = false, onSelect: (ShellTab) -> Unit = {}) =
        BottomBar(
            active = active,
            waiting = waiting,
            scheduled = scheduled,
            newResults = newResults,
            onSelect = onSelect,
            action = "新任务",
            actionIcon = Lucide.SquarePen,
            onAction = {},
            actionEnabled = true,
            sessionsDot = if (waiting > 0) io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_WAIT else io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_NONE,
            schedulesDot = when {
                scheduled > 0 -> io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_WAIT
                newResults -> io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_LINK
                else -> io.github.lewin671.remoteagent.core.proto.TabDotKind.TAB_DOT_KIND_NONE
            },
        )

    @Test fun tabDotHidesNumericCountsAndNavigates() {
        var selected: ShellTab? = null
        ui.setContent { RaTheme(ThemeMode.LIGHT) { Bar(ShellTab.SESSIONS, 4, 2) { selected = it } } }
        ui.onNodeWithText("2", useUnmergedTree = true).assertDoesNotExist()
        ui.onNodeWithText("4", useUnmergedTree = true).assertDoesNotExist()
        ui.onNodeWithContentDescription("定时", substring = true).performClick()
        assertEquals(ShellTab.SCHEDULES, selected)
    }

    @Test fun tabAttentionSpokenLabelTakesPrecedenceOverNewResultsWithoutDigits() {
        val attention = mutableIntStateOf(120)
        ui.setContent { RaTheme(ThemeMode.DARK) { Bar(ShellTab.SESSIONS, 0, attention.intValue, true) } }
        ui.onNodeWithText("99+", useUnmergedTree = true).assertDoesNotExist()
        ui.onNodeWithContentDescription("定时，120 件等你", substring = true).assertExists()
        ui.onNodeWithContentDescription("有新结果", substring = true).assertDoesNotExist()
        ui.runOnIdle { attention.intValue = 0 }
        ui.onNodeWithContentDescription("有新结果", substring = true).assertExists()
    }

    @Test fun tileExposesReadActionAndSwipeInvokesIt() {
        val tile = ScheduleTileView.newBuilder()
            .setMachineId("m")
            .setTaskId("t")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_NEW_RESULT)
            .setTitle("测试任务")
            .setShowUnreadDot(true)
            .setActions(ScheduleTaskActionsView.newBuilder().setCanMarkRead(true))
            .build()
        var marks = 0
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                SwipeToMarkTile(canMarkRead = true, onMarkRead = { marks++ }) { _, _ ->
                    ScheduleFullTile(tile = tile, onClick = {}, onToggleRead = { marks++ })
                }
            }
        }
        val actions = ui.onNodeWithContentDescription("测试任务", substring = true).fetchSemanticsNode().config[SemanticsActions.CustomActions]
        ui.runOnIdle {
            assertEquals(messageTextForTest(UiMessages.scheduleMarkAsRead()), actions.single().label)
            actions.single().action()
        }
        ui.onNodeWithContentDescription("测试任务", substring = true).performTouchInput { swipeLeft() }
        ui.runOnIdle { assertEquals(2, marks) }
    }

    @Test fun markdownPreviewPreservesWholeBlocksAndExpandsTablesAndCode() {
        val text = "开头一段。\n\n" + (1..10).joinToString("\n\n") { "第 $it 段。" } + "\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```go\nfmt.Println(1)\n```"
        ui.setContent { RaTheme(ThemeMode.LIGHT) { Column(Modifier) { ScheduleResultMarkdown(parseMarkdownDocument(text)) } } }
        ui.onNodeWithText("开头一段。").assertExists()
        ui.onNodeWithText("第 10 段。").assertDoesNotExist()
        ui.onNodeWithText("展开全文").performClick()
        ui.onNodeWithText("第 10 段。").assertExists()
        ui.onNodeWithText("fmt.Println(1)", substring = true).assertExists()
    }

    @Test fun quietTurnsExpandToTheirOriginalText() {
        val group = SessionTimelineItem.newBuilder()
            .setId("quiet")
            .setQuietScheduledGroup(
                SessionQuietScheduledGroupItem.newBuilder()
                    .setGroupId("quiet")
                    .setRunCount(2)
                    .setTitle(coreMsgText("schedule.quiet_runs", "count" to 2, "day" to "今天"))
                    .addItems(
                        SessionTimelineItem.newBuilder()
                            .setId("u1")
                            .setUserMessage(SessionUserMessageItem.newBuilder().setText("第一次检查。").setIsScheduled(true)),
                    )
                    .addItems(
                        SessionTimelineItem.newBuilder()
                            .setId("a1")
                            .setAgentMessage(SessionAgentMessageItem.newBuilder().setMarkdown("无事发生")),
                    ),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                TimelineItemView(
                    item = group,
                    onRestoreInput = {},
                    onTerminalPopup = {},
                )
            }
        }
        ui.onNodeWithText("无事发生").assertDoesNotExist()
        ui.onNodeWithText("2 次，都没有通知", substring = true).performClick()
        ui.onNodeWithText("无事发生").assertExists()
    }

    @Test fun weeklySelectionDisabledWithoutDaysAndIntervalHidesTimezone() {
        var draft by mutableStateOf(
            ScheduleTimingDraftView.newBuilder()
                .setKind(ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY)
                .addWeekdays(1)
                .setTime("13:24")
                .setZone("UTC")
                .setEnd(ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT)
                .setCount("8")
                .setTimingDoneEnabled(true)
                .setShowTimezone(true)
                .setDoneLabel(coreMsgText("common.done"))
                .setShowJitter(true)
                .setJitterLabel(coreMsgText("schedule.jitter_label"))
                .setJitterHint(coreMsgText("schedule.jitter_hint"))
                .addJitterOptions(ScheduleJitterOptionView.newBuilder().setMinutes(0).setLabel(coreMsgText("schedule.jitter_none")).setSelected(true))
                .addJitterOptions(ScheduleJitterOptionView.newBuilder().setMinutes(30).setLabel(corePlainText("30 分钟内")).setSelected(false))
                .build(),
        )
        val updates = mutableListOf<ScheduleFormUpdateTimingAction>()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ScheduleTimeSheet(
                    draft = draft,
                    formKey = "f1",
                    enabled = true,
                    onEvent = { block ->
                        val ev = ScheduleEvent.newBuilder().apply(block).build()
                        if (!ev.hasScheduleFormUpdateTiming()) return@ScheduleTimeSheet
                        val act = ev.scheduleFormUpdateTiming
                        updates += act
                        if (act.replaceWeekdays) {
                            draft = draft.toBuilder()
                                .clearWeekdays()
                                .addAllWeekdays(act.weekdaysList)
                                .setTimingDoneEnabled(act.weekdaysCount > 0)
                                .build()
                        } else if (act.hasJitterMinutes()) {
                            draft = draft.toBuilder()
                                .clearJitterOptions()
                                .addAllJitterOptions(
                                    draft.jitterOptionsList.map { it.toBuilder().setSelected(it.minutes == act.jitterMinutes).build() },
                                )
                                .build()
                        } else if (act.hasKind()) {
                            val showJ = act.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY || act.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY
                            draft = draft.toBuilder()
                                .setKind(act.kind)
                                .setShowTimezone(act.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL)
                                .setShowJitter(showJ)
                                .setShowIntervalHint(act.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL)
                                .setIntervalHint(coreMsgText("schedule.the_first_run_is_after_a_full_interval_to"))
                                .build()
                        }
                    },
                )
            }
        }
        ui.onNodeWithText(messageTextForTest(UiMessages.scheduleJitterLabel())).performClick()
        ui.onNodeWithText("30 分钟内").performClick()
        assertTrue(updates.any { it.hasJitterMinutes() && it.jitterMinutes == 30L })
        ui.onNodeWithText("一").assertIsToggleable().assertIsOn().performClick()
        ui.onNodeWithText("完成").assertIsNotEnabled()
        ui.onNodeWithText("五").performClick().assertIsOn()
        ui.onNodeWithText("完成").assertIsEnabled().performClick()
        ui.onNodeWithText("每隔").performClick()
        ui.onNodeWithText("时区").assertDoesNotExist()
        ui.onNodeWithText(messageTextForTest(UiMessages.scheduleJitterLabel())).assertDoesNotExist()
        ui.onNodeWithText(messageTextForTest(UiMessages.scheduleTheFirstRunIsAfterAFullIntervalTo())).assertExists()
        assertTrue(updates.any { it.apply })
    }

    @Test fun timingSheetDelegatesDstGapFoldAndCrossZoneConversionToShell() {
        var draft by mutableStateOf(
            ScheduleTimingDraftView.newBuilder()
                .setKind(ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE)
                .setDate("2026-03-08")
                .setTime("02:30")
                .setZone("America/New_York")
                .setTimingDoneEnabled(true)
                .setShowTimezone(true)
                .setDoneLabel(coreMsgText("common.done"))
                .build(),
        )
        val updates = mutableListOf<ScheduleFormUpdateTimingAction>()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ScheduleTimeSheet(
                    draft = draft,
                    formKey = "f-dst",
                    enabled = true,
                    onEvent = { block ->
                        val ev = ScheduleEvent.newBuilder().apply(block).build()
                        if (!ev.hasScheduleFormUpdateTiming()) return@ScheduleTimeSheet
                        updates += ev.scheduleFormUpdateTiming
                    },
                )
            }
        }
        // Spring-forward DST gap sends zoneValid=true, atDstGap=true, no atMs.
        ui.onNodeWithText("完成").performClick()
        ui.runOnIdle {
            val gapAct = updates.last()
            assertTrue(gapAct.apply && gapAct.hasZoneValid() && gapAct.zoneValid)
            assertTrue(gapAct.hasAtDstGap() && gapAct.atDstGap)
            assertFalse(gapAct.hasAtMs())
        }

        // Fall-back DST fold sends earliest occurrence atMs and atDstGap=false.
        ui.runOnIdle {
            draft = draft.toBuilder().setDate("2026-11-01").setTime("01:30").build()
        }
        ui.onNodeWithText("完成").performClick()
        ui.runOnIdle {
            val foldAct = updates.last()
            assertTrue(foldAct.apply && foldAct.zoneValid && !foldAct.atDstGap)
            assertEquals(java.time.Instant.parse("2026-11-01T05:30:00Z").toEpochMilli(), foldAct.atMs)
        }

        // Cross-zone cutoff switch preserves absolute untilMs and converts untilDate.
        val shanghaiCutoff = java.time.Instant.parse("2027-10-30T00:15:29Z").toEpochMilli()
        ui.runOnIdle {
            draft = ScheduleTimingDraftView.newBuilder()
                .setKind(ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY)
                .setTime("08:00")
                .setZone("Asia/Shanghai")
                .setEnd(ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE)
                .setUntilDate("2027-10-30")
                .setUntilMs(shanghaiCutoff)
                .setUntilDefaultTime("23:59")
                .setUntilDefaultSecond(59)
                .setTimingDoneEnabled(true)
                .setShowTimezone(true)
                .setDoneLabel(coreMsgText("common.done"))
                .build()
        }
        ui.onNode(hasSetTextAction()).performTextReplacement("America/Los_Angeles")
        ui.runOnIdle {
            val zoneAct = updates.last()
            assertEquals("America/Los_Angeles", zoneAct.zone)
            assertEquals(shanghaiCutoff, zoneAct.untilMs)
            assertEquals("2027-10-29", zoneAct.untilDate)
        }
    }

    @Test fun timingSheetFormatsAtMsAcrossDstKeepsLastValidDateOnInvalidZoneAndSendsRevision() {
        val summerAtMs = java.time.Instant.parse("2027-07-01T16:00:00Z").toEpochMilli() // 09:00 PDT
        var draft by mutableStateOf(
            ScheduleTimingDraftView.newBuilder()
                .setKind(ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE)
                .setDate("")
                .setTime("")
                .setAtMs(summerAtMs)
                .setZone("America/Los_Angeles")
                .setTimingRevision(9L)
                .setTimingDoneEnabled(true)
                .setShowTimezone(true)
                .setDoneLabel(coreMsgText("common.done"))
                .build(),
        )
        val updates = mutableListOf<ScheduleFormUpdateTimingAction>()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ScheduleTimeSheet(
                    draft = draft,
                    formKey = "f-atms",
                    enabled = true,
                    onEvent = { block ->
                        val ev = ScheduleEvent.newBuilder().apply(block).build()
                        if (!ev.hasScheduleFormUpdateTiming()) return@ScheduleTimeSheet
                        updates += ev.scheduleFormUpdateTiming
                    },
                )
            }
        }
        // Displays 2027-07-01 and 09:00 (PDT), not 08:00 (PST), and preserves atMs + expectedRevision on Done.
        ui.onNodeWithText("2027年7月1日", substring = true).assertExists()
        ui.onNodeWithText("09:00", substring = true).assertExists()
        ui.onNodeWithText("完成").performClick()
        ui.runOnIdle {
            val act = updates.last()
            assertTrue(act.apply && act.hasExpectedRevision() && act.expectedRevision == 9L)
            assertEquals(summerAtMs, act.atMs)
            assertFalse(act.atDstGap)
        }

        // Cross-zone until_ms with empty draft.untilDate displays LA date 2027-10-10 and retains it while typing invalid zone.
        val laUntilMs = java.time.Instant.parse("2027-10-11T06:59:59Z").toEpochMilli()
        ui.runOnIdle {
            draft = ScheduleTimingDraftView.newBuilder()
                .setKind(ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY)
                .setTime("08:00")
                .setZone("America/Los_Angeles")
                .setEnd(ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE)
                .setUntilDate("")
                .setUntilMs(laUntilMs)
                .setUntilDefaultTime("23:59")
                .setUntilDefaultSecond(59)
                .setTimingRevision(10L)
                .setTimingDoneEnabled(true)
                .setShowTimezone(true)
                .setDoneLabel(coreMsgText("common.done"))
                .build()
        }
        ui.onNodeWithText("2027年10月10日", substring = true).assertExists()
        ui.onNode(hasSetTextAction()).performTextReplacement("America/Los_An")
        ui.onNodeWithText("2027年10月10日", substring = true).assertExists()
    }

    @Test fun descriptionFoldsInPlaceAndEditorConfirmsDiscard() {
        val long = (1..12).joinToString("\n") { "第 $it 行，检查项目并报告结果。" }
        ui.setContent { RaTheme(ThemeMode.LIGHT) { ScheduleDescription(long) } }
        ui.onNodeWithText("展开全文").performClick()
        ui.onNodeWithText("收起").assertExists()
    }

    @Test fun editorRejectsEmptyOrOversizeAndCancelConfirmsChanges() {
        var closed = false
        var formVm by mutableStateOf(
            ScheduleFormViewModel.newBuilder()
                .setFormKey("f1")
                .setMessage("原文")
                .setEditable(true)
                .setCanSubmit(true)
                .setSubmitLabel(coreMsgText("common.save"))
                .build(),
        )
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ScheduleMessageEditor(
                    vm = formVm,
                    onEvent = { block ->
                        val ev = ScheduleEvent.newBuilder().apply(block).build()
                        if (ev.hasScheduleFormSetMessage()) {
                            val msg = ev.scheduleFormSetMessage.value
                            val tooLong = msg.toByteArray(Charsets.UTF_8).size > 32768
                            formVm = formVm.toBuilder()
                                .setMessage(msg)
                                .setMessageTooLong(tooLong)
                                .setMessageError(if (tooLong) coreMsgText("schedule.too_long_maximum_32_kb") else Text.getDefaultInstance())
                                .setCanSubmit(msg.isNotBlank() && !tooLong)
                                .setHasUnsavedChanges(true)
                                .build()
                        }
                    },
                    close = { closed = true },
                )
            }
        }
        ui.onNode(hasSetTextAction()).performTextReplacement("")
        ui.onNodeWithText("保存").assertIsNotEnabled()
        ui.onNode(hasSetTextAction()).performTextReplacement("中".repeat(10923))
        ui.onNodeWithText("太长了，最多 32 KB").assertExists()
        ui.onNodeWithText("保存").assertIsNotEnabled()
        ui.onNodeWithText("取消").performClick()
        ui.onNodeWithText("放弃还没保存的修改？").assertExists()
        assertFalse(closed)
        ui.onNodeWithText("放弃修改", useUnmergedTree = true).performClick()
        assertTrue(closed)
    }

    @Test fun scheduledChatFoldsOnlyScheduledMessages() {
        val long = (1..12).joinToString("\n") { "描述第 $it 行" }
        ui.setContent { RaTheme(ThemeMode.LIGHT) { MeBubble(long, caption = "定时任务 · 08:00", foldScheduled = true) } }
        ui.onNodeWithText("定时任务 · 08:00 · 展开全文").performClick()
        ui.onNodeWithText("定时任务 · 08:00 · 收起").assertExists()
    }

    @Test fun offlineEditorCanCancelWhileSavingIsDisabled() {
        var closed = false
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ScheduleMessageEditor(
                    vm = ScheduleFormViewModel.newBuilder()
                        .setFormKey("f1")
                        .setMessage("原文")
                        .setEditable(false)
                        .setCanSubmit(false)
                        .setSubmitLabel(coreMsgText("common.save"))
                        .build(),
                    close = { closed = true },
                )
            }
        }
        ui.onNodeWithText("保存").assertIsNotEnabled()
        ui.onNodeWithText("取消").assertIsEnabled().performClick()
        assertTrue(closed)
    }

    @Test fun conversationTabOmitsNumericBadgeAndSaysTheWholeCount() {
        ui.setContent { RaTheme(ThemeMode.LIGHT) { Bar(ShellTab.SESSIONS, 120, 120) } }
        ui.onAllNodesWithText("99+", useUnmergedTree = true).assertCountEquals(0)
        ui.onAllNodesWithContentDescription("120 件等你处理", substring = true).assertCountEquals(1)
        ui.onAllNodesWithContentDescription("定时，120 件等你", substring = true).assertCountEquals(1)
    }

    @Test fun stoppedTileKeepsReasonInInkWhileStatusUsesWaitInk() {
        val tile = ScheduleTileView.newBuilder()
            .setMachineId("computer")
            .setTaskId("attention")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_STOPPED)
            .setTitle("每日总结")
            .setStatusText(corePlainText("已停下"))
            .setBodyText(corePlainText("权限需要确认"))
            .setA11YLabel(corePlainText("每日总结，已停下，需要你处理"))
            .build()
        var waitColor = Color.Unspecified
        var inkColor = Color.Unspecified
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                waitColor = pal.waitInk
                inkColor = pal.ink
                ScheduleFullTile(tile = tile, onClick = {})
            }
        }
        ui.onNodeWithContentDescription("每日总结，已停下，需要你处理").assertExists()
        val statusLayouts = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText("已停下", useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(statusLayouts) }
        assertEquals(waitColor, statusLayouts.single().layoutInput.style.color)
        val bodyLayouts = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText("权限需要确认", useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(bodyLayouts) }
        assertEquals(inkColor, bodyLayouts.single().layoutInput.style.color)
    }
}
