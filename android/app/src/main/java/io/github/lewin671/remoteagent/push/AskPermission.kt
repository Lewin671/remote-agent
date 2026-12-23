package io.github.lewin671.remoteagent.push

import android.Manifest
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

/**
 * Asks for the notification permission once after an account is in use, and registers this phone
 * as soon as it is granted: the prompt does not send the app to the background, so nothing else
 * would retry. Declining is final here; the notification settings still offer the system page.
 *
 * [takeAsk] says whether to ask, and is not asked again for the same [account].
 */
@Composable
internal fun AskForNotifications(account: Any, takeAsk: () -> Boolean, onGranted: () -> Unit) {
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) onGranted()
    }
    LaunchedEffect(account) {
        if (takeAsk()) ask.launch(Manifest.permission.POST_NOTIFICATIONS)
    }
}
