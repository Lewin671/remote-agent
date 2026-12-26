package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.FlowCollector
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.flow

private val DEFAULT_SESSION_WINDOW: SessionWindowRequest = SessionWindowRequest.getDefaultInstance()

internal class KeyedWatcher<V, K>(
    val flow: MutableStateFlow<V>,
    var meta: K,
    var refCount: Int = 0,
)

private class KeyedWatchFlow<V, K>(
    private val lock: Any,
    private val key: Any,
    private val acquire: () -> KeyedWatcher<V, K>,
    private val release: () -> Unit,
) : Flow<V> {
    override suspend fun collect(collector: FlowCollector<V>) {
        val watcher = acquire()
        try {
            watcher.flow.collect { collector.emit(it) }
        } finally {
            release()
        }
    }

    override fun equals(other: Any?): Boolean =
        other is KeyedWatchFlow<*, *> && lock === other.lock && key == other.key

    override fun hashCode(): Int = 31 * System.identityHashCode(lock) + key.hashCode()
}

internal class RestoreComposerSlot(
    val channel: Channel<SessionRestoreComposerEffect> = Channel(capacity = 4),
    var collectors: Int = 0,
    var pending: Int = 0,
)

internal class CoreHostWatcherState {
    val sessionWatchers = LinkedHashMap<String, KeyedWatcher<SessionViewModel, SessionWindowRequest>>()
    val testSessionViews = HashMap<String, SessionViewModel>()
    val scheduleStripWatchers = HashMap<String, KeyedWatcher<ScheduleSessionStripViewModel, Unit>>()
    val testScheduleStripViews = HashMap<String, ScheduleSessionStripViewModel>()
    val dirPickerWatchers = HashMap<String, KeyedWatcher<DirPickerView, Unit>>()
    val draftWatchers = HashMap<String, KeyedWatcher<AttachmentDraftView, DraftScope>>()
    val testDraftViews = HashMap<String, AttachmentDraftView>()

    val restoreComposerLock = Any()
    val restoreComposerSlots = LinkedHashMap<String, RestoreComposerSlot>()

    fun overrideTestViews(
        scheduleStrips: Map<String, ScheduleSessionStripViewModel>,
        sessions: Map<String, SessionViewModel>,
    ) {
        if (scheduleStrips.isNotEmpty()) {
            synchronized(scheduleStripWatchers) {
                testScheduleStripViews.putAll(scheduleStrips)
                for ((sid, vm) in scheduleStrips) scheduleStripWatchers[sid]?.flow?.value = vm
            }
        }
        if (sessions.isNotEmpty()) {
            synchronized(sessionWatchers) {
                testSessionViews.putAll(sessions)
                for ((sid, vm) in sessions) sessionWatchers[sid]?.flow?.value = vm
            }
            synchronized(draftWatchers) {
                for ((sid, vm) in sessions) {
                    if (vm.hasComposer() && vm.composer.hasDraft()) {
                        val sk = draftScopeStorageKey(sessionDraftScope(sid))
                        testDraftViews[sk] = vm.composer.draft
                        draftWatchers[sk]?.flow?.value = vm.composer.draft
                    }
                }
            }
        }
    }
}

private inline val CoreHostWatcherOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostWatcherOps {
    fun restoreComposerEvents(sessionId: String): Flow<SessionRestoreComposerEffect> = flow {
        val h = host
        val w = h.watchers
        val slot = synchronized(w.restoreComposerLock) {
            if (h.closed.get()) return@flow
            w.restoreComposerSlots.getOrPut(sessionId) { RestoreComposerSlot() }.also { it.collectors++ }
        }
        try {
            for (ev in slot.channel) {
                synchronized(w.restoreComposerLock) {
                    if (slot.pending > 0) slot.pending--
                }
                emit(ev)
            }
        } finally {
            synchronized(w.restoreComposerLock) {
                slot.collectors--
                if (slot.collectors == 0 && slot.pending == 0 && w.restoreComposerSlots[sessionId] === slot) {
                    w.restoreComposerSlots.remove(sessionId)
                    slot.channel.close()
                }
            }
        }
    }

    fun watchSession(sessionId: String, initialWindow: SessionWindowRequest? = null): Flow<SessionViewModel> =
        KeyedWatchFlow(
            host.watchers.sessionWatchers,
            sessionId to initialWindow,
            { host.acquireSessionWatcher(sessionId, initialWindow) },
        ) { host.releaseSessionWatcher(sessionId) }

    fun watchScheduleSessionStrip(sessionId: String): Flow<ScheduleSessionStripViewModel> =
        KeyedWatchFlow(
            host.watchers.scheduleStripWatchers,
            sessionId,
            { host.acquireScheduleStripWatcher(sessionId) },
        ) { releaseSimpleWatcher(host.watchers.scheduleStripWatchers, sessionId) }

    fun watchDirPicker(pickerKey: String): Flow<DirPickerView> {
        require(pickerKey.isNotEmpty()) { "pickerKey must not be empty" }
        return KeyedWatchFlow(
            host.watchers.dirPickerWatchers,
            pickerKey,
            { host.acquireDirPickerWatcher(pickerKey) },
        ) { releaseSimpleWatcher(host.watchers.dirPickerWatchers, pickerKey) }
    }

    fun watchAttachmentDraft(scope: DraftScope): Flow<AttachmentDraftView> {
        val key = draftScopeStorageKey(scope)
        require(key.isNotEmpty()) { "draft scope must not be empty" }
        return KeyedWatchFlow(
            host.watchers.draftWatchers,
            key,
            { host.acquireDraftWatcher(key, scope) },
        ) { releaseSimpleWatcher(host.watchers.draftWatchers, key) }
    }

    fun snapshotAttachmentDraft(scope: DraftScope): AttachmentDraftView {
        val h = host
        val key = draftScopeStorageKey(scope)
        if (key.isEmpty() || h.closed.get()) return AttachmentDraftView.getDefaultInstance()
        synchronized(h.watchers.draftWatchers) {
            h.watchers.draftWatchers[key]?.flow?.value?.let { return it }
        }
        val vm = h.viewOnWorker(
            Screen.newBuilder()
                .setAttachmentDraft(AttachmentDraftScreenRequest.newBuilder().setScope(scope))
                .build(),
        )
        return if (vm != null && vm.viewCase == ViewModel.ViewCase.ATTACHMENT_DRAFT) vm.attachmentDraft.draft
        else AttachmentDraftView.getDefaultInstance()
    }

    fun updateSessionWindow(sessionId: String, window: SessionWindowRequest) {
        val h = host
        val updated = synchronized(h.watchers.sessionWatchers) {
            val w = h.watchers.sessionWatchers[sessionId] ?: return@synchronized false
            if (w.meta == window) return@synchronized false
            w.meta = window
            true
        }
        if (updated) h.dispatchAction { h.refreshSessionOnWorker(sessionId) }
    }

    fun cachedSessionView(sessionId: String): SessionViewModel? {
        val w = host.watchers
        return synchronized(w.sessionWatchers) {
            w.sessionWatchers[sessionId]?.flow?.value ?: w.testSessionViews[sessionId]
        }
    }

    fun currentSessionView(sessionId: String): SessionViewModel? =
        currentSessionView(sessionId, initialWindow = null)

    fun currentSessionView(sessionId: String, initialWindow: SessionWindowRequest?): SessionViewModel? {
        val w = host.watchers
        synchronized(w.sessionWatchers) {
            w.sessionWatchers[sessionId]?.flow?.value?.let { return it }
            w.testSessionViews[sessionId]?.let { return it }
        }
        return host.computeSessionView(sessionId, initialWindow)
    }
}

internal fun CoreHost.emitRestoreComposer(effect: SessionRestoreComposerEffect) {
    val sid = effect.sessionId
    if (sid.isEmpty()) return
    val w = watchers
    synchronized(w.restoreComposerLock) {
        if (closed.get()) return
        var slot = w.restoreComposerSlots[sid]
        if (slot == null) {
            if (w.restoreComposerSlots.size >= 64) {
                val evictKey = w.restoreComposerSlots.entries.firstOrNull { it.value.collectors == 0 }?.key
                if (evictKey != null) {
                    w.restoreComposerSlots.remove(evictKey)?.channel?.close()
                }
            }
            slot = RestoreComposerSlot()
            w.restoreComposerSlots[sid] = slot
        }
        if (slot.channel.trySend(effect).isSuccess) {
            slot.pending++
        }
    }
}

internal fun CoreHost.clearRestoreComposerEvents() {
    val w = watchers
    val slots = synchronized(w.restoreComposerLock) {
        w.restoreComposerSlots.values.toList().also { w.restoreComposerSlots.clear() }
    }
    for (slot in slots) {
        slot.channel.close()
    }
}

internal fun CoreHost.refreshSessionsOnWorker() =
    refreshAllKeyed(watchers.sessionWatchers, ::refreshSessionOnWorker)

internal fun CoreHost.refreshScheduleStripsOnWorker() =
    refreshAllKeyed(watchers.scheduleStripWatchers, ::refreshScheduleStripOnWorker)

internal fun CoreHost.refreshDirPickersOnWorker() =
    refreshAllKeyed(watchers.dirPickerWatchers, ::refreshDirPickerOnWorker)

internal fun CoreHost.refreshDraftsOnWorker() =
    refreshAllKeyed(watchers.draftWatchers, ::refreshDraftOnWorker)

private fun <V, K> refreshAllKeyed(
    watchers: HashMap<String, KeyedWatcher<V, K>>,
    refresh: (String) -> Unit,
) {
    for (id in synchronized(watchers) { watchers.keys.toList() }) refresh(id)
}

private inline fun <V, K> acquireSimpleWatcher(
    watchers: HashMap<String, KeyedWatcher<V, K>>,
    key: String,
    meta: K,
    initial: () -> V,
): Pair<KeyedWatcher<V, K>, Boolean> = synchronized(watchers) {
    val existing = watchers[key]
    if (existing != null) {
        existing.refCount++
        existing to false
    } else {
        val created = KeyedWatcher(MutableStateFlow(initial()), meta, refCount = 1)
        watchers[key] = created
        created to true
    }
}

private fun <V, K> releaseSimpleWatcher(
    watchers: HashMap<String, KeyedWatcher<V, K>>,
    key: String,
) {
    synchronized(watchers) {
        val existing = watchers[key] ?: return
        if (--existing.refCount <= 0) watchers.remove(key)
    }
}

private fun CoreHost.refreshDirPickerOnWorker(pickerKey: String) {
    if (pickerKey.isEmpty() || closed.get() || isTestOverrideViews) return
    val watcher = synchronized(watchers.dirPickerWatchers) { watchers.dirPickerWatchers[pickerKey] ?: return }
    val screen = Screen.newBuilder()
        .setProject(ProjectScreenRequest.newBuilder().setPickerKey(pickerKey))
        .build()
    val vm = viewOnWorker(screen) ?: return
    if (vm.viewCase == ViewModel.ViewCase.PROJECT && vm.project.hasManage()) {
        watcher.flow.value = vm.project.manage.dirPicker
    }
}

private fun CoreHost.refreshScheduleStripOnWorker(sessionId: String) {
    if (sessionId.isEmpty() || closed.get() || isTestOverrideViews) return
    val w = watchers
    if (synchronized(w.scheduleStripWatchers) { sessionId in w.testScheduleStripViews }) return
    val watcher = synchronized(w.scheduleStripWatchers) { w.scheduleStripWatchers[sessionId] ?: return }
    val screen = Screen.newBuilder()
        .setScheduleSessionStrip(ScheduleSessionStripScreenRequest.newBuilder().setSessionId(sessionId))
        .build()
    val vm = viewOnWorker(screen) ?: return
    if (vm.viewCase == ViewModel.ViewCase.SCHEDULE_SESSION_STRIP) watcher.flow.value = vm.scheduleSessionStrip
}

private fun CoreHost.refreshSessionOnWorker(sessionId: String) {
    if (sessionId.isEmpty() || closed.get() || isTestOverrideViews) return
    val w = watchers
    if (synchronized(w.sessionWatchers) { sessionId in w.testSessionViews }) return
    val (watcher, window) = synchronized(w.sessionWatchers) {
        val entry = w.sessionWatchers[sessionId] ?: return
        entry to entry.meta
    }
    val screen = Screen.newBuilder()
        .setSession(SessionScreenRequest.newBuilder().setSessionId(sessionId).setWindow(window))
        .build()
    val vm = viewOnWorker(screen) ?: return
    if (vm.viewCase == ViewModel.ViewCase.SESSION) watcher.flow.value = vm.session
}

private fun CoreHost.refreshDraftOnWorker(scopeKey: String) {
    if (scopeKey.isEmpty() || closed.get() || isTestOverrideViews) return
    val w = watchers
    if (synchronized(w.draftWatchers) { scopeKey in w.testDraftViews }) return
    val (watcher, scope) = synchronized(w.draftWatchers) {
        val entry = w.draftWatchers[scopeKey] ?: return
        entry to entry.meta
    }
    val screen = Screen.newBuilder()
        .setAttachmentDraft(AttachmentDraftScreenRequest.newBuilder().setScope(scope))
        .build()
    val vm = viewOnWorker(screen) ?: return
    if (vm.viewCase == ViewModel.ViewCase.ATTACHMENT_DRAFT) watcher.flow.value = vm.attachmentDraft.draft
}

private fun CoreHost.computeSessionView(sessionId: String, initialWindow: SessionWindowRequest?): SessionViewModel? {
    if (isTestOverrideViews || closed.get()) return null
    val screen = Screen.newBuilder()
        .setSession(
            SessionScreenRequest.newBuilder()
                .setSessionId(sessionId)
                .setWindow(initialWindow ?: DEFAULT_SESSION_WINDOW),
        )
        .build()
    val vm = viewOnWorker(screen) ?: return null
    return if (vm.viewCase == ViewModel.ViewCase.SESSION) vm.session else null
}

private fun CoreHost.acquireSessionWatcher(
    sessionId: String,
    initialWindow: SessionWindowRequest?,
): KeyedWatcher<SessionViewModel, SessionWindowRequest> {
    val w = watchers
    var needsWindowRefresh = false
    val (watcher, becameActive) = synchronized(w.sessionWatchers) {
        val existing = w.sessionWatchers[sessionId]
        if (existing != null) {
            existing.refCount++
            if (initialWindow != null && existing.meta != initialWindow) {
                existing.meta = initialWindow
                needsWindowRefresh = true
            }
            existing to false
        } else {
            val created = KeyedWatcher(
                MutableStateFlow(w.testSessionViews[sessionId] ?: SessionViewModel.getDefaultInstance()),
                initialWindow ?: DEFAULT_SESSION_WINDOW,
                refCount = 1,
            )
            w.sessionWatchers[sessionId] = created
            created to true
        }
    }
    if (becameActive) dispatchAction {
        sendOnWorker {
            setSession(SessionEvent.newBuilder().setSessionWatch(SessionWatchEvent.newBuilder().setSessionId(sessionId).setWatched(true)))
        }
        enqueueRenderOrRun(ScreenTarget.SCREEN_TARGET_SESSION) { refreshSessionOnWorker(sessionId) }
    } else if (needsWindowRefresh) dispatchAction {
        enqueueRenderOrRun(ScreenTarget.SCREEN_TARGET_SESSION) { refreshSessionOnWorker(sessionId) }
    }
    return watcher
}

private fun CoreHost.releaseSessionWatcher(sessionId: String) {
    val w = watchers
    val becameIdle = synchronized(w.sessionWatchers) {
        val existing = w.sessionWatchers[sessionId] ?: return
        existing.refCount--
        if (existing.refCount <= 0) {
            w.sessionWatchers.remove(sessionId)
            true
        } else false
    }
    if (becameIdle) {
        send {
            setSession(SessionEvent.newBuilder().setSessionWatch(SessionWatchEvent.newBuilder().setSessionId(sessionId).setWatched(false)))
        }
    }
}

private fun CoreHost.acquireScheduleStripWatcher(sessionId: String): KeyedWatcher<ScheduleSessionStripViewModel, Unit> {
    val w = watchers
    val (watcher, becameActive) = acquireSimpleWatcher(w.scheduleStripWatchers, sessionId, Unit) {
        w.testScheduleStripViews[sessionId] ?: ScheduleSessionStripViewModel.getDefaultInstance()
    }
    if (becameActive) dispatchAction { refreshScheduleStripOnWorker(sessionId) }
    return watcher
}

private fun CoreHost.acquireDirPickerWatcher(pickerKey: String): KeyedWatcher<DirPickerView, Unit> {
    val (watcher, becameActive) = acquireSimpleWatcher(watchers.dirPickerWatchers, pickerKey, Unit) {
        DirPickerView.getDefaultInstance()
    }
    if (becameActive) dispatchAction { refreshDirPickerOnWorker(pickerKey) }
    return watcher
}

private fun CoreHost.acquireDraftWatcher(scopeKey: String, scope: DraftScope): KeyedWatcher<AttachmentDraftView, DraftScope> {
    val w = watchers
    val (watcher, becameActive) = acquireSimpleWatcher(w.draftWatchers, scopeKey, scope) {
        w.testDraftViews[scopeKey] ?: AttachmentDraftView.getDefaultInstance()
    }
    if (becameActive) dispatchAction {
        enqueueRenderOrRun(ScreenTarget.SCREEN_TARGET_ATTACHMENT_DRAFT) { refreshDraftOnWorker(scopeKey) }
    }
    return watcher
}
