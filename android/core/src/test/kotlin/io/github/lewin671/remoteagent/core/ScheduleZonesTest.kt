package io.github.lewin671.remoteagent.core

import org.junit.Assert.*
import org.junit.Test
import java.time.Instant

class ScheduleZonesTest {
    @Test fun validatesIanaZonesAndRejectsOffsetsOrUnknown() {
        for (ok in listOf("UTC", "Etc/UTC", "Etc/GMT", "Asia/Shanghai", "Asia/Chongqing", "America/New_York", "America/Los_Angeles", "Europe/Berlin", "Australia/Lord_Howe", "Etc/GMT+8")) {
            assertTrue("expected valid zone: $ok", ScheduleZones.isValidZone(ok))
        }
        for (bad in listOf("", "   ", "Local", "Asia/NoSuchCity", "asia/shanghai", "+08:00", "GMT+8", "GMT+08:00", "UTC+8", "Z", "PST")) {
            assertFalse("expected invalid zone: $bad", ScheduleZones.isValidZone(bad))
        }
    }

    @Test fun detectsSpringForwardDstGaps() {
        val cases = listOf(
            Triple("2026-03-08", "02:30", "America/New_York"),
            Triple("2027-03-14", "02:30", "America/Los_Angeles"),
            Triple("2026-03-29", "02:30", "Europe/Berlin"),
            Triple("2026-10-04", "02:15", "Australia/Lord_Howe"),
        )
        for ((date, time, zone) in cases) {
            val res = ScheduleZones.resolveWall(date, time, 0, zone)
            assertTrue("$zone $date $time should be valid zone", res.valid)
            assertTrue("$zone $date $time should be DST gap", res.gap)
            assertNull("$zone $date $time gap should have null ms", res.ms)
        }
    }

    @Test fun picksEarlierOccurrenceOnFallBackDstFold() {
        val ny = ScheduleZones.resolveWall("2026-11-01", "01:30", 0, "America/New_York")
        assertTrue(ny.valid && !ny.gap)
        assertEquals(Instant.parse("2026-11-01T05:30:00Z").toEpochMilli(), ny.ms)

        val berlin = ScheduleZones.resolveWall("2027-10-31", "02:30", 0, "Europe/Berlin")
        assertTrue(berlin.valid && !berlin.gap)
        assertEquals(Instant.parse("2027-10-31T00:30:00Z").toEpochMilli(), berlin.ms)

        val lordHowe = ScheduleZones.resolveWall("2026-04-05", "01:45", 0, "Australia/Lord_Howe")
        assertTrue(lordHowe.valid && !lordHowe.gap)
        assertEquals(Instant.parse("2026-04-04T14:45:00Z").toEpochMilli(), lordHowe.ms)
    }

    @Test fun resolvesEndOfDayAndFormatsAcrossZones() {
        val laEnd = ScheduleZones.resolveWall("2026-10-10", "23:59", 59, "America/Los_Angeles")
        assertTrue(laEnd.valid && !laEnd.gap)
        val expectedMs = Instant.parse("2026-10-11T06:59:59Z").toEpochMilli()
        assertEquals(expectedMs, laEnd.ms)
        assertEquals("2026-10-11", ScheduleZones.formatDate(expectedMs, "Asia/Tokyo"))
        assertEquals("2026-10-10", ScheduleZones.formatDate(expectedMs, "America/Los_Angeles"))
        assertEquals("2026-10-11", ScheduleZones.formatDate(expectedMs, "UTC"))
        assertNull(ScheduleZones.formatDate(expectedMs, "Asia/NoSuchCity"))

        val summerPdtMs = Instant.parse("2027-07-01T16:00:00Z").toEpochMilli()
        assertEquals("2027-07-01" to "09:00", ScheduleZones.formatDateTime(summerPdtMs, "America/Los_Angeles"))
        assertNull(ScheduleZones.formatDateTime(summerPdtMs, "Asia/NoSuchCity"))
    }

    @Test fun resolvesEndOfDayAcrossDstTransitionsAndRejectsGapSeconds() {
        val cases = listOf(
            Triple("2027-03-13", "America/Los_Angeles", "2027-03-14T07:59:59Z"),
            Triple("2027-03-14", "America/Los_Angeles", "2027-03-15T06:59:59Z"),
            Triple("2027-11-06", "America/Los_Angeles", "2027-11-07T06:59:59Z"),
            Triple("2027-11-07", "America/Los_Angeles", "2027-11-08T07:59:59Z"),
            Triple("2026-04-04", "America/Santiago", "2026-04-05T02:59:59Z"),
        )
        for ((date, zone, wantIso) in cases) {
            val res = ScheduleZones.resolveWall(date, "23:59", 59, zone)
            assertTrue("$zone $date valid", res.valid && !res.gap)
            assertEquals("$zone $date", Instant.parse(wantIso).toEpochMilli(), res.ms)
        }
        val gap = ScheduleZones.resolveWall("2027-03-14", "02:30", 59, "America/Los_Angeles")
        assertTrue(gap.valid && gap.gap)
        assertNull(gap.ms)
    }
}
