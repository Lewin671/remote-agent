package io.github.lewin671.remoteagent.data

import android.content.Context
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.ScheduleSeenStore
import io.github.lewin671.remoteagent.core.proto.ScheduleSeenToken
import org.json.JSONArray

/** SharedPreferences-backed per-account schedule-seen token store. */
internal class SharedPrefsScheduleSeenStore(
    private val context: Context,
    private val account: Account,
) : ScheduleSeenStore {
    private fun prefs() = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    private fun keyFor(machineId: String): String =
        KEY_PREFIX + JSONArray()
            .put(account.server)
            .put(account.deviceId)
            .put(machineId)
            .toString()

    override fun load(machineId: String): List<ScheduleSeenToken>? {
        val raw = prefs().getString(keyFor(machineId), null) ?: return null
        return try {
            val arr = JSONArray(raw)
            (0 until arr.length()).mapNotNull { i ->
                val pair = arr.optJSONArray(i) ?: return@mapNotNull null
                if (pair.length() < 2 || pair.isNull(0) || pair.isNull(1)) return@mapNotNull null
                val task = pair.optString(0)
                val run = pair.optString(1)
                ScheduleSeenToken.newBuilder()
                    .setTaskId(task)
                    .setRunId(run)
                    .build()
            }
        } catch (_: Exception) {
            emptyList()
        }
    }

    override fun save(machineId: String, tokens: List<ScheduleSeenToken>) {
        val json = JSONArray().apply {
            for (tok in tokens) {
                put(JSONArray().put(tok.taskId).put(tok.runId))
            }
        }.toString()
        prefs().edit().putString(keyFor(machineId), json).apply()
    }

    override fun delete(machineId: String) {
        prefs().edit().remove(keyFor(machineId)).apply()
    }

    companion object {
        private const val PREFS_NAME = "schedule-seen"
        private const val KEY_PREFIX = "ra-schedule-seen:"

        fun clearAll(context: Context) {
            context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE).edit().clear().commit()
        }
    }
}
