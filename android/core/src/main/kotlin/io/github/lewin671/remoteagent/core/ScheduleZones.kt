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

data class ScheduleTimingDisplay(
    val onceDate: String,
    val onceTime: String,
    val untilDate: String,
    val formattedOnce: Pair<String, String>?,
    val formattedUntil: String?,
)

data class ScheduleZoneChangeResolution(
    val nextZone: String,
    val anchorMs: Long? = null,
    val convertedUntilDate: String? = null,
)

data class ScheduleTimingApplyResolution(
    val zone: String,
    val zoneValid: Boolean,
    val resolvedAtMs: Long? = null,
    val atDstGap: Boolean = false,
    val resolvedUntilMs: Long? = null,
    val untilDstGap: Boolean = false,
    val resolvedUntilDate: String? = null,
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

    /** Projects displayed civil date/time fields for the timing sheet given dirty flags and zone input. */
    fun resolveDisplayedTiming(
        isOnce: Boolean,
        draftDate: String,
        draftTime: String,
        draftAtMs: Long,
        atDirty: Boolean,
        lastValidOnceDate: String,
        lastValidOnceTime: String,
        draftUntilDate: String,
        draftUntilMs: Long,
        untilDirty: Boolean,
        lastValidUntilDate: String,
        zoneInput: String,
    ): ScheduleTimingDisplay {
        val effectiveZone = zoneInput.trim()
        val formattedOnce = if (!atDirty && draftAtMs > 0L) formatDateTime(draftAtMs, effectiveZone) else null
        val displayedOnceDate = when {
            atDirty || draftAtMs <= 0L -> draftDate
            formattedOnce != null -> formattedOnce.first
            lastValidOnceDate.isNotEmpty() -> lastValidOnceDate
            else -> draftDate
        }
        val displayedOnceTime = when {
            !isOnce -> draftTime
            atDirty || draftAtMs <= 0L -> draftTime
            formattedOnce != null -> formattedOnce.second
            lastValidOnceTime.isNotEmpty() -> lastValidOnceTime
            else -> draftTime
        }
        val formattedUntil = if (!untilDirty && draftUntilMs > 0L) formatDate(draftUntilMs, effectiveZone) else null
        val displayedUntilDate = when {
            untilDirty || draftUntilMs <= 0L -> draftUntilDate
            formattedUntil != null -> formattedUntil
            lastValidUntilDate.isNotEmpty() -> lastValidUntilDate
            else -> draftUntilDate
        }
        return ScheduleTimingDisplay(
            onceDate = displayedOnceDate,
            onceTime = displayedOnceTime,
            untilDate = displayedUntilDate,
            formattedOnce = formattedOnce,
            formattedUntil = formattedUntil,
        )
    }

    /** Converts the end-date anchor when the user edits the timezone input in the timing sheet. */
    fun resolveZoneChange(
        hasEndDate: Boolean,
        nextZoneRaw: String,
        currentZone: String,
        draftUntilMs: Long,
        displayedUntilDate: String,
        untilDefaultTime: String,
        untilDefaultSecond: Int,
    ): ScheduleZoneChangeResolution {
        val nextZone = nextZoneRaw.trim()
        if (!hasEndDate) return ScheduleZoneChangeResolution(nextZone = nextZone)
        val anchorMs = if (draftUntilMs > 0L) {
            draftUntilMs
        } else {
            resolveWall(displayedUntilDate, untilDefaultTime, untilDefaultSecond, currentZone).ms
        }
        val convertedDate = if (anchorMs != null) formatDate(anchorMs, nextZone) else null
        return ScheduleZoneChangeResolution(
            nextZone = nextZone,
            anchorMs = anchorMs,
            convertedUntilDate = convertedDate,
        )
    }

    /** Resolves once/end-date wall instants and DST gaps when applying the timing sheet. */
    fun resolveTimingApply(
        isOnce: Boolean,
        hasEndDate: Boolean,
        zoneInput: String,
        draftZone: String,
        draftAtMs: Long,
        atDirty: Boolean,
        displayedOnceDate: String,
        displayedOnceTime: String,
        draftUntilMs: Long,
        untilDirty: Boolean,
        displayedUntilDate: String,
        untilDefaultTime: String,
        untilDefaultSecond: Int,
    ): ScheduleTimingApplyResolution {
        val zone = zoneInput.trim()
        val zoneValid = isValidZone(zone)
        var resolvedAtMs: Long? = null
        var atDstGap = false
        if (isOnce) {
            if (!atDirty && draftAtMs > 0L) {
                resolvedAtMs = draftAtMs
            } else {
                val atRes = resolveWall(displayedOnceDate, displayedOnceTime, 0, zone)
                resolvedAtMs = atRes.ms
                atDstGap = atRes.gap
            }
        }
        var resolvedUntilMs: Long? = null
        var untilDstGap = false
        var resolvedUntilDate: String? = null
        if (!isOnce && hasEndDate) {
            if (untilDirty || draftUntilMs <= 0L) {
                val res = resolveWall(displayedUntilDate, untilDefaultTime, untilDefaultSecond, zone)
                untilDstGap = res.gap
                resolvedUntilMs = res.ms
            } else {
                resolvedUntilMs = draftUntilMs
                if (zoneValid && zone != draftZone) {
                    resolvedUntilDate = formatDate(draftUntilMs, zone)
                }
            }
        }
        return ScheduleTimingApplyResolution(
            zone = zone,
            zoneValid = zoneValid,
            resolvedAtMs = resolvedAtMs,
            atDstGap = atDstGap,
            resolvedUntilMs = resolvedUntilMs,
            untilDstGap = untilDstGap,
            resolvedUntilDate = resolvedUntilDate,
        )
    }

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
