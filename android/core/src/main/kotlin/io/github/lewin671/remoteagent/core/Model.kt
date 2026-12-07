// Remaining shell-side display helpers not yet retired by clientcore.
package io.github.lewin671.remoteagent.core

import java.time.Instant
import java.time.ZoneId
import java.time.ZonedDateTime

fun hhmm(ms: Long, zone: ZoneId = ZoneId.systemDefault()): String {
    val t = ZonedDateTime.ofInstant(Instant.ofEpochMilli(ms), zone)
    return "${t.hour}:${"%02d".format(t.minute)}"
}
