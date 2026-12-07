package io.github.lewin671.remoteagent.ui

import android.app.Application
import io.github.lewin671.remoteagent.core.CommandException
import io.github.lewin671.remoteagent.core.proto.MachineChartPoint
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import kotlin.math.abs

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class MachineStatusLogicTest {
    @get:org.junit.Rule val resources = SessionMessageContextRule()

    private fun pt(timeMs: Long, value: Double): MachineChartPoint =
        MachineChartPoint.newBuilder().setTimeMs(timeMs).setValue(value).build()

    @Test fun actionFormatsDiskErrorsInPlainWords() {
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
        try {
            val action = Action(scope)
            action.run({ throw CommandException("disk_full", "mkdir /Users/x/.state: no space left on device") })
            // Said in plain words; the raw error never reaches the screen.
            assertEquals("这台电脑磁盘满了", action.error)
            action.run({ throw CommandException("storage_exhausted", "write: quota") })
            assertEquals("存储配额已用尽，或写入目标的空间不足", action.error)
            action.run({ throw CommandException("internal", "boom") })
            assertEquals("boom", action.error)
        } finally {
            scope.cancel()
        }
    }

    @Test fun otherFailuresKeepTheirPrefixAroundThePlainWords() {
        val e = CommandException("disk_full", "no space left on device")
        assertEquals("启动失败：这台电脑磁盘满了", sessionText(io.github.lewin671.remoteagent.core.UiMessages.newSessionStartFailed(reason = displayError(e))))
    }

    @Test fun chartTimelineTableCoversPlaybackRules() {
        data class Step(
            val nowMs: Long,
            val firstMs: Long,
            val latestMs: Long,
            val moving: Boolean = true,
            val offsetMs: Long? = 2_800L,
            val expected: Double,
            val delta: Double = 1e-6,
        )
        data class Case(val name: String, val steps: List<Step>)

        val cases = listOf(
            Case(
                name = "steady 1x advance with history",
                steps = buildList {
                    val t0 = 218_400L
                    add(Step(nowMs = t0, firstMs = 100_000L, latestMs = 218_000L, offsetMs = 2_800L, expected = (t0 - 2_800L).toDouble()))
                    for (i in 1..60) {
                        val t = t0 + i * 16L
                        add(Step(nowMs = t, firstMs = 100_000L, latestMs = 218_000L, offsetMs = 2_800L, expected = (t - 2_800L).toDouble()))
                    }
                },
            ),
            Case(
                name = "clamps safely at latest when samples arrive late (no extrapolation)",
                steps = listOf(
                    Step(nowMs = 100_400L, firstMs = 90_000L, latestMs = 100_000L, offsetMs = 2_500L, expected = 97_900.0),
                    Step(nowMs = 102_000L, firstMs = 90_000L, latestMs = 100_000L, offsetMs = 2_500L, expected = 99_500.0),
                    Step(nowMs = 104_500L, firstMs = 90_000L, latestMs = 100_000L, offsetMs = 2_500L, expected = 100_000.0),
                    Step(nowMs = 106_000L, firstMs = 90_000L, latestMs = 100_000L, offsetMs = 2_500L, expected = 100_000.0),
                ),
            ),
            Case(
                name = "sequence reset (latest < end) snaps immediately",
                steps = listOf(
                    Step(nowMs = 220_400L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = 2_800L, expected = 217_600.0),
                    Step(nowMs = 220_500L, firstMs = 150_000L, latestMs = 160_000L, offsetMs = 2_800L, expected = 160_000.0),
                    Step(nowMs = 160_400L, firstMs = 150_000L, latestMs = 160_000L, offsetMs = 2_800L, expected = 160_000.0),
                ),
            ),
            Case(
                name = "sequence reset below end aligns to target within new range",
                steps = listOf(
                    Step(nowMs = 220_400L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = 2_800L, expected = 217_600.0),
                    Step(nowMs = 180_400L, firstMs = 150_000L, latestMs = 180_000L, offsetMs = 2_800L, expected = 177_600.0),
                ),
            ),
            Case(
                name = "frame gap > 5s snaps directly to target",
                steps = listOf(
                    Step(nowMs = 220_400L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = 2_800L, expected = 217_600.0),
                    Step(nowMs = 226_000L, firstMs = 100_000L, latestMs = 226_000L, offsetMs = 2_800L, expected = 223_200.0),
                ),
            ),
            Case(
                name = "reduced motion / paused stops at latest and re-aligns on resume",
                steps = listOf(
                    Step(nowMs = 220_400L, firstMs = 100_000L, latestMs = 220_000L, moving = true, offsetMs = 2_800L, expected = 217_600.0),
                    Step(nowMs = 220_500L, firstMs = 100_000L, latestMs = 220_000L, moving = false, offsetMs = 2_800L, expected = 220_000.0),
                    Step(nowMs = 222_500L, firstMs = 100_000L, latestMs = 222_000L, moving = false, offsetMs = 2_800L, expected = 222_000.0),
                    Step(nowMs = 222_600L, firstMs = 100_000L, latestMs = 222_000L, moving = true, offsetMs = 2_800L, expected = 219_800.0),
                ),
            ),
            Case(
                name = "fallback without playback offset starts at latest - 2000 and advances at 1x",
                steps = listOf(
                    Step(nowMs = 220_400L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = null, expected = 218_000.0),
                    Step(nowMs = 220_900L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = null, expected = 218_500.0),
                    Step(nowMs = 223_000L, firstMs = 100_000L, latestMs = 220_000L, offsetMs = null, expected = 220_000.0),
                ),
            ),
            Case(
                name = "single point stays at right edge then grows smoothly on second sample",
                steps = listOf(
                    Step(nowMs = 100_400L, firstMs = 100_000L, latestMs = 100_000L, offsetMs = 2_700L, expected = 100_000.0),
                    Step(nowMs = 101_400L, firstMs = 100_000L, latestMs = 100_000L, offsetMs = 2_700L, expected = 100_000.0),
                    // dt = 1020ms, target = 102420 - 2700 = 99720, err = 99720 - 101020 = -1300 -> rate = 0.9 -> 100000 + 918
                    Step(nowMs = 102_420L, firstMs = 100_000L, latestMs = 102_000L, offsetMs = 2_700L, expected = 100_918.0),
                ),
            ),
            Case(
                name = "empty latestMs returns 0",
                steps = listOf(
                    Step(nowMs = 100_000L, firstMs = 0L, latestMs = 0L, offsetMs = 2_800L, expected = 0.0),
                ),
            ),
        )

        for (tc in cases) {
            val tl = ChartTimeline()
            tc.steps.forEachIndexed { idx, s ->
                val actual = tl.advance(s.nowMs, s.firstMs, s.latestMs, s.moving, s.offsetMs)
                assertEquals("${tc.name} step $idx", s.expected, actual, s.delta)
            }
        }
    }

    @Test fun chartTimelineConvergesSmoothlyWithinBoundedRateWhenOffsetChanges() {
        val tl = ChartTimeline()
        val first = 100_000L
        var latest = 220_000L
        var now = 220_400L
        var prev = tl.advance(now, first, latest, moving = true, playbackOffsetMs = 2_800L)

        // Offset widens by +600ms: slows to >= 0.9x, never reverses.
        for (i in 0 until 600) {
            now += 20L
            if (now % 2_000L == 400L) latest += 2_000L
            val cur = tl.advance(now, first, latest, moving = true, playbackOffsetMs = 3_400L)
            val rate = (cur - prev) / 20.0
            assertTrue("widen rate >= 0.9, got $rate", rate >= 0.9 - 1e-9)
            assertTrue("widen rate <= 1.1, got $rate", rate <= 1.1 + 1e-9)
            assertTrue("never reverses", cur >= prev)
            prev = cur
        }
        assertTrue("converged after widen: diff=${abs(prev - (now - 3_400L))}", abs(prev - (now - 3_400L)) < 10.0)

        // Offset shrinks by -600ms: speeds up to <= 1.1x, no lunge, never exceeds latest.
        for (i in 0 until 600) {
            now += 20L
            if (now % 2_000L == 400L) latest += 2_000L
            val cur = tl.advance(now, first, latest, moving = true, playbackOffsetMs = 2_800L)
            val rate = (cur - prev) / 20.0
            assertTrue("shrink rate >= 0.9, got $rate", rate >= 0.9 - 1e-9)
            assertTrue("shrink rate <= 1.1, got $rate", rate <= 1.1 + 1e-9)
            assertTrue("never extrapolates", cur <= latest.toDouble())
            prev = cur
        }
        assertTrue("converged after shrink: diff=${abs(prev - (now - 2_800L))}", abs(prev - (now - 2_800L)) < 10.0)
    }

    @Test fun chartGeometryInterpolatesHeadBreaksGapsAndClipsLeftEdge() {
        val windowMs = 116_000L
        val gapMs = 10_000L
        val width = 232f
        val height = 100f

        // 1. Right-edge linear interpolation between two samples within gapThresholdMs.
        val interpPts = listOf(pt(100_000L, 20.0), pt(102_000L, 60.0))
        val interp = chartGeometry(interpPts, endMs = 101_000.0, windowMs = windowMs, gapThresholdMs = gapMs, ceiling = 100.0, plotWidth = width, height = height)
        assertEquals(1, interp.runs.size)
        assertEquals(2, interp.runs[0].points.size)
        val head = interp.head
        assertNotNull(head)
        assertEquals(width, head!!.x, 1e-3f)
        // Interpolated value = 40.0 on ceiling 100.0 -> y = (1 - 0.4) * 100 = 60.
        assertEquals(60f, head.y, 1e-3f)

        // 2. Gap > gapThresholdMs breaks runs; endMs inside gap does not interpolate across it.
        val gappedPts = listOf(pt(100_000L, 20.0), pt(102_000L, 40.0), pt(115_000L, 80.0), pt(117_000L, 90.0))
        val split = chartGeometry(gappedPts, endMs = 117_000.0, windowMs = windowMs, gapThresholdMs = gapMs, ceiling = 100.0, plotWidth = width, height = height)
        assertEquals(2, split.runs.size)
        assertEquals(2, split.runs[0].points.size)
        assertEquals(2, split.runs[1].points.size)
        assertEquals(width, split.head!!.x, 1e-3f)
        assertEquals(10f, split.head!!.y, 1e-3f)

        val midGap = chartGeometry(gappedPts, endMs = 108_000.0, windowMs = windowMs, gapThresholdMs = gapMs, ceiling = 100.0, plotWidth = width, height = height)
        assertEquals(1, midGap.runs.size)
        assertEquals(2, midGap.runs[0].points.size)
        // Head stays at the 102_000 sample (6s behind 108_000), not interpolated to width.
        assertEquals(chartX(102_000.0, 108_000.0, windowMs, width), midGap.head!!.x, 1e-3f)
        assertEquals(60f, midGap.head!!.y, 1e-3f)

        // 3. Points just older than windowStart keep negative x (no clamping pile-up), older than window + gap dropped.
        val scrollPts = listOf(pt(0L, 10.0), pt(100_000L, 50.0), pt(110_000L, 50.0), pt(220_000L, 50.0))
        val scrolled = chartGeometry(scrollPts, endMs = 220_000.0, windowMs = windowMs, gapThresholdMs = gapMs, ceiling = 100.0, plotWidth = width, height = height)
        // windowStart = 104_000, minKeep = 94_000 -> 0 dropped, 100_000 kept with x < 0.
        assertTrue(scrolled.runs.first().points.first().x < 0f)
        assertEquals(3, scrolled.runs.sumOf { it.points.size })

        // 4. Empty points produce empty geometry and null head.
        val empty = chartGeometry(emptyList(), endMs = 100_000.0, windowMs = windowMs, gapThresholdMs = gapMs, ceiling = 100.0, plotWidth = width, height = height)
        assertTrue(empty.runs.isEmpty())
        assertNull(empty.head)
    }

    @Test fun nearestSampleIndexInvertsPlaybackWindowAndSkipsBufferedFuture() {
        val pts = listOf(pt(100_000L, 10.0), pt(158_000L, 50.0), pt(216_000L, 80.0), pt(218_000L, 90.0))
        // Live playback end = 216_000, window = 116_000 -> [100_000, 216_000]; 218_000 is in jitter buffer.
        assertEquals(0, nearestSampleIndex(pts, endMs = 216_000.0, windowMs = 116_000L, fracX = 0f))
        assertEquals(1, nearestSampleIndex(pts, endMs = 216_000.0, windowMs = 116_000L, fracX = 0.5f))
        assertEquals(2, nearestSampleIndex(pts, endMs = 216_000.0, windowMs = 116_000L, fracX = 1f))
        // Scrub/paused end = latest 218_000 -> right edge hits 218_000 (index 3).
        assertEquals(3, nearestSampleIndex(pts, endMs = 218_000.0, windowMs = 116_000L, fracX = 1f))
        assertEquals(-1, nearestSampleIndex(emptyList(), endMs = 218_000.0, windowMs = 116_000L, fracX = 0.5f))
    }
}
