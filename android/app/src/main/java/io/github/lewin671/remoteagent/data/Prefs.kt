package io.github.lewin671.remoteagent.data

import android.content.Context
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.longPreferencesKey
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import io.github.lewin671.remoteagent.ui.PaletteId
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map

private val Context.store by preferencesDataStore("prefs")

enum class ThemeMode { SYSTEM, LIGHT, DARK }

enum class RunningSendMode { STEER, QUEUE }

data class Settings(
    val theme: ThemeMode = ThemeMode.SYSTEM,
    val palette: PaletteId = PaletteId.DEFAULT,
    /** Default send behavior while a turn is running. */
    val runningSendMode: RunningSendMode = RunningSendMode.STEER,
    /** Push when a session waits for the user (approvals, questions, plans, popups). */
    val notifyAttention: Boolean = true,
    /** Push when a turn ends. */
    val notifyTurnEnded: Boolean = false,
    val notifyScheduled: Boolean = true,
    /** Show approval content in notifications and allow deciding there. Off by default. */
    val showContent: Boolean = false,
    /** The version code of a release the user put off: the home page stops mentioning it. */
    val skippedUpdate: Long = 0,
)

/** Preferences; none of them are secret or content. */
class Prefs(private val context: Context) {
    private val theme = stringPreferencesKey("theme")
    private val palette = stringPreferencesKey("palette")
    private val runningSend = stringPreferencesKey("running_send_mode")
    private val attention = booleanPreferencesKey("notify_attention")
    private val turnEnded = booleanPreferencesKey("notify_turn_ended")
    private val scheduled = booleanPreferencesKey("notify_scheduled")
    private val content = booleanPreferencesKey("notify_show_content")
    private val skipped = longPreferencesKey("skipped_update")

    private val syncPrefs by lazy { context.getSharedPreferences("prefs_sync", Context.MODE_PRIVATE) }

    /** Reads the last saved theme synchronously so the first frame uses the right appearance. */
    fun cachedTheme(): ThemeMode =
        syncPrefs.getString("theme", null)?.let { runCatching { ThemeMode.valueOf(it) }.getOrNull() }
            ?: ThemeMode.SYSTEM

    /** Reads the last saved palette synchronously so the first frame uses the chosen hue without flashing default blue. */
    fun cachedPalette(): PaletteId =
        PaletteId.fromId(syncPrefs.getString("palette", null))

    /** True the first time only, for this account on this phone: the system's notification prompt is not shown again. */
    fun takeNotificationAsk(): Boolean {
        if (syncPrefs.getBoolean("notify_asked", false)) return false
        syncPrefs.edit().putBoolean("notify_asked", true).apply()
        return true
    }

    private fun Preferences.toSettings(): Settings = Settings(
        theme = this[theme]?.let { runCatching { ThemeMode.valueOf(it) }.getOrNull() } ?: ThemeMode.SYSTEM,
        palette = PaletteId.fromId(this[palette]),
        runningSendMode = this[runningSend]?.let { runCatching { RunningSendMode.valueOf(it) }.getOrNull() } ?: RunningSendMode.STEER,
        notifyAttention = this[attention] ?: true,
        notifyTurnEnded = this[turnEnded] ?: false,
        notifyScheduled = this[scheduled] ?: true,
        showContent = this[content] ?: false,
        skippedUpdate = this[skipped] ?: 0,
    )

    val settings: Flow<Settings> = context.store.data.map { p ->
        p.toSettings().also {
            syncPrefs.edit()
                .putString("theme", it.theme.name)
                .putString("palette", it.palette.id)
                .apply()
        }
    }.distinctUntilChanged()

    suspend fun setTheme(mode: ThemeMode) = update { it.copy(theme = mode) }

    suspend fun setPalette(id: PaletteId) = update { it.copy(palette = id) }

    suspend fun update(f: (Settings) -> Settings) {
        context.store.edit { p ->
            val n = f(p.toSettings())
            syncPrefs.edit()
                .putString("theme", n.theme.name)
                .putString("palette", n.palette.id)
                .apply()
            p[theme] = n.theme.name
            p[palette] = n.palette.id
            p[runningSend] = n.runningSendMode.name
            p[attention] = n.notifyAttention
            p[turnEnded] = n.notifyTurnEnded
            p[scheduled] = n.notifyScheduled
            p[content] = n.showContent
            p[skipped] = n.skippedUpdate
        }
    }

    suspend fun clear() {
        syncPrefs.edit().clear().apply()
        context.store.edit { it.clear() }
    }
}
