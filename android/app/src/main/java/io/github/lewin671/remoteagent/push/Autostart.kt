package io.github.lewin671.remoteagent.push

import android.app.AppOpsManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Process
import android.provider.Settings

/**
 * Xiaomi phones have an "Autostart" switch per app, off after installing. While it is off the
 * system may not let a push start the app, and neither the server nor FCM reports that.
 */
internal object Autostart {
    /** Xiaomi's own app op for the switch. There is no public API for it. */
    const val OP_AUTO_START = 10008

    /** Whether the switch exists and is off. False when that cannot be told: never warn on a guess. */
    fun isOff(context: Context): Boolean {
        // Redmi and POCO phones report Xiaomi here too.
        if (!Build.MANUFACTURER.equals("Xiaomi", ignoreCase = true)) return false
        return try {
            val int = Int::class.javaPrimitiveType
            val mode = AppOpsManager::class.java
                .getMethod("checkOpNoThrow", int, int, String::class.java)
                .invoke(context.getSystemService(AppOpsManager::class.java), OP_AUTO_START, Process.myUid(), context.packageName)
            mode != AppOpsManager.MODE_ALLOWED
        } catch (e: ReflectiveOperationException) {
            // Other systems on a Xiaomi phone do not know the op.
            false
        }
    }

    /** The system's page about this app, where the switch is. */
    fun settings(context: Context): Intent =
        Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null))
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
}
