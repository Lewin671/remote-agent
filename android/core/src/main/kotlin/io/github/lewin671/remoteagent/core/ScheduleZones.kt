package io.github.lewin671.remoteagent.core

import java.time.Instant
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.LocalTime
import java.time.ZoneId

data class ZonedWallResolution(
    val valid: Boolean,
    val ms: Long? = null,
    val gap: Boolean = false,
)

/**
 * Platform IANA timezone & DST resolver for schedule timing drafts.
 * Reuses the Web Intl delegation contract so clientcore omits embedded time/tzdata.
 */
object ScheduleZones {
    private val availableZones: Set<String> by lazy { ZoneId.getAvailableZoneIds() }

    fun resolveZoneId(zone: String): ZoneId? {
        val z = zone.trim()
        if (z.isEmpty() || z == "Local" || z !in availableZones) return null
        return runCatching { ZoneId.of(z) }.getOrNull()
    }

    fun isValidZone(zone: String): Boolean = resolveZoneId(zone) != null

    fun formatDate(ms: Long, zone: String): String? {
        if (ms <= 0L) return null
        val zid = resolveZoneId(zone) ?: return null
        return Instant.ofEpochMilli(ms).atZone(zid).toLocalDate().toString()
    }

    fun formatDateTime(ms: Long, zone: String): Pair<String, String>? {
        if (ms <= 0L) return null
        val zid = resolveZoneId(zone) ?: return null
        val zdt = Instant.ofEpochMilli(ms).atZone(zid)
        val date = zdt.toLocalDate().toString()
        val time = "%02d:%02d".format(zdt.hour, zdt.minute)
        return date to time
    }

    /**
     * Resolves a civil wall date+time in an IANA zone to Unix ms.
     * - Spring-forward DST gaps report valid=true, ms=null, gap=true.
     * - Fall-back DST folds select the earlier occurrence (matching daemon CalendarOn & Web Intl).
     */
    fun resolveWall(dateStr: String, timeStr: String, second: Int = 0, zone: String): ZonedWallResolution {
        val zid = resolveZoneId(zone) ?: return ZonedWallResolution(valid = false)
        if (second !in 0..59) return ZonedWallResolution(valid = false)
        val date = parseStrictYmd(dateStr) ?: return ZonedWallResolution(valid = false)
        val time = parseStrictHm(timeStr) ?: return ZonedWallResolution(valid = false)
        return resolveLocalDateTime(LocalDateTime.of(date, time.withSecond(second)), zid)
    }

    fun resolveEndOfDay(dateStr: String, zone: String): ZonedWallResolution =
        resolveWall(dateStr, "23:59", 59, zone)

    private fun resolveLocalDateTime(ldt: LocalDateTime, zid: ZoneId): ZonedWallResolution {
        val offsets = zid.rules.getValidOffsets(ldt)
        if (offsets.isEmpty()) {
            return ZonedWallResolution(valid = true, ms = null, gap = true)
        }
        val earliestMs = offsets.minOf { offset -> ldt.toInstant(offset).toEpochMilli() }
        return ZonedWallResolution(valid = true, ms = earliestMs, gap = false)
    }

    private fun parseStrictYmd(raw: String): LocalDate? {
        val s = raw.trim()
        if (s.length != 10 || s[4] != '-' || s[7] != '-') return null
        val y = s.substring(0, 4).toIntOrNull() ?: return null
        val m = s.substring(5, 7).toIntOrNull() ?: return null
        val d = s.substring(8, 10).toIntOrNull() ?: return null
        return runCatching { LocalDate.of(y, m, d) }.getOrNull()
    }

    private fun parseStrictHm(raw: String): LocalTime? {
        val s = raw.trim()
        if (s.length != 5 || s[2] != ':') return null
        val h = s.substring(0, 2).toIntOrNull() ?: return null
        val m = s.substring(3, 5).toIntOrNull() ?: return null
        return runCatching { LocalTime.of(h, m, 0) }.getOrNull()
    }
}
