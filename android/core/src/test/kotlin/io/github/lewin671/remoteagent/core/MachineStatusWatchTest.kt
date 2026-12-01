package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.MachinePollMode
import org.junit.Assert.assertEquals
import org.junit.Test

class MachineStatusWatchTest {
    // Navigating 设置 › 电脑 -> 电脑状态 starts the live watch before the previous screen stops
    // its overview watch; the late stop must not switch polling off.
    @Test
    fun previousScreenStoppingAfterNextStartsKeepsPolling() {
        val live = MachinePollMode.MACHINE_POLL_MODE_LIVE
        val overview = MachinePollMode.MACHINE_POLL_MODE_OVERVIEW
        val watches = HashMap<Any, Pair<String, MachinePollMode>>()
        val settings = Any()
        val status = Any()
        watches[settings] = "m1" to overview
        watches[status] = "m1" to live
        watches.remove(settings)
        assertEquals(live, mergedMachinePollMode(watches.values, "m1"))
        // Back: settings starts again, then status stops.
        watches[settings] = "m1" to overview
        watches.remove(status)
        assertEquals(overview, mergedMachinePollMode(watches.values, "m1"))
        watches.remove(settings)
        assertEquals(MachinePollMode.MACHINE_POLL_MODE_OFF, mergedMachinePollMode(watches.values, "m1"))
    }
}
