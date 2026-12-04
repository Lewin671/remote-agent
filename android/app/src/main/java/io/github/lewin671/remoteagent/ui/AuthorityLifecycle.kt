package io.github.lewin671.remoteagent.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.withStarted

/** Start once after the page first becomes visible; resuming must retain pairing consent. */
@Composable
internal fun AuthorityStartEffect(key: Any?, action: () -> Unit) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(lifecycle, key) { lifecycle.withStarted(action) }
}
