package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.CacheBootstrapLoadedEvent
import io.github.lewin671.remoteagent.core.proto.CacheDeleteEffect
import io.github.lewin671.remoteagent.core.proto.CacheEventsLoadedEvent
import io.github.lewin671.remoteagent.core.proto.CacheReadEffect
import io.github.lewin671.remoteagent.core.proto.CacheWriteEffect
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.LifecycleEvent
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

internal sealed interface CacheWritePayload {
    class MachineWrite(val machineId: String, val raw: ByteArray) : CacheWritePayload
    class SessionWrite(val sessionId: String, val machineId: String, val raw: ByteArray) : CacheWritePayload
    class KeepOwnerWrite(val sessionId: String, val machineId: String) : CacheWritePayload
    class EventsWrite(val sessionId: String, val rows: List<Pair<Long, ByteArray>>, val rawSnapshot: ByteArray? = null) : CacheWritePayload
    class PrefsWrite(val raw: ByteArray) : CacheWritePayload
    class SessionOpenWrite(val sessionId: String, val open: Boolean) : CacheWritePayload
}

internal class CacheOp(
    val run: suspend () -> Unit,
    val onDrop: (() -> Unit)? = null,
)

internal fun Remote.enqueueCacheOp(onDrop: (() -> Unit)? = null, op: suspend () -> Unit) {
    var dropped = false
    val toStart = synchronized(pendingCacheOps) {
        if (cacheClosed) {
            dropped = true
            null
        } else {
            pendingCacheOps.addLast(CacheOp(op, onDrop))
            if (cacheWriterJob != null) {
                null
            } else {
                lateinit var job: Job
                job = scope.launch(start = CoroutineStart.LAZY) {
                    try {
                        while (true) {
                            val next = synchronized(pendingCacheOps) {
                                if (cacheClosed || pendingCacheOps.isEmpty()) {
                                    if (cacheWriterJob === job) cacheWriterJob = null
                                    null
                                } else {
                                    pendingCacheOps.removeFirst()
                                }
                            } ?: break
                            try {
                                next.run()
                            } catch (e: Exception) {
                                if (e is CancellationException) throw e
                                report(e)
                            }
                        }
                    } finally {
                        synchronized(pendingCacheOps) {
                            if (cacheWriterJob === job) cacheWriterJob = null
                        }
                    }
                }
                cacheWriterJob = job
                job
            }
        }
    }
    if (dropped) {
        onDrop?.invoke()
        return
    }
    toStart?.start()
}

internal suspend fun Remote.removeUsageBlobs(machineId: String) {
    usageHydratedMachines.remove(machineId)
    for (key in CacheBlobKeys.usageKeys(machineId)) {
        cache?.removeBlob(key)
    }
}

internal fun Remote.replySkippedCacheRead(eff: CacheReadEffect) {
    when (eff.kindCase) {
        CacheReadEffect.KindCase.BOOTSTRAP -> {
            sendEvent {
                setLifecycle(
                    LifecycleEvent.newBuilder().setCacheBootstrapLoaded(
                        CacheBootstrapLoadedEvent.newBuilder()
                            .setOpId(eff.bootstrap.opId)
                            .setError(CACHE_CLEARED_ERROR),
                    ),
                )
            }
            _bootstrapped.value = true
        }
        CacheReadEffect.KindCase.EVENTS -> {
            val req = eff.events
            sendEvent {
                setLifecycle(
                    LifecycleEvent.newBuilder().setCacheEventsLoaded(
                        CacheEventsLoadedEvent.newBuilder()
                            .setOpId(req.opId)
                            .setSessionId(req.sessionId),
                    ),
                )
            }
        }
        else -> {}
    }
}

internal suspend fun Remote.executeCacheRead(eff: CacheReadEffect) {
    when (eff.kindCase) {
        CacheReadEffect.KindCase.BOOTSTRAP -> {
            val b = CacheBootstrapLoadedEvent.newBuilder().setOpId(eff.bootstrap.opId)
            try {
                ensureSecurityBootstrapped()
                b.addAllRawMachines(cache?.machines().orEmpty().map { ByteString.copyFrom(it) })
                    .addAllRawSessions(cache?.sessions().orEmpty().map { ByteString.copyFrom(it) })
                cache?.blob(PROJECT_PREFS)?.let { b.setRawPrefs(ByteString.copyFrom(it)) }
                homeScopeStore?.readToken()?.takeIf { it.isNotEmpty() }?.let { b.setHomeScopeToken(it) }
                deriveScopeKey(account.localKey, "home-scope").takeIf { it.isNotEmpty() }?.let { b.setScopeHmacKey(ByteString.copyFrom(it)) }
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                report(e)
                b.setError(e.message ?: e.javaClass.simpleName)
            }
            try {
                coreHost.dispatchAndWait(CoreEvent.newBuilder().setLifecycle(LifecycleEvent.newBuilder().setCacheBootstrapLoaded(b)).build())
            } finally {
                _bootstrapped.value = true
            }
        }
        CacheReadEffect.KindCase.EVENTS -> {
            val req = eff.events
            val sid = req.sessionId
            val b = CacheEventsLoadedEvent.newBuilder().setOpId(req.opId).setSessionId(sid)
            try {
                val raw = if (req.beforeSeq != 0L) {
                    cache?.eventsBefore(sid, req.beforeSeq, if (req.limit > 0) req.limit else 200).orEmpty()
                } else if (req.newest) {
                    cache?.newestEvents(sid, if (req.limit > 0) req.limit else CACHE_EVENT_PAGE).orEmpty()
                } else {
                    cache?.eventPage(sid, req.afterSeq, if (req.limit > 0) req.limit else CACHE_EVENT_PAGE).orEmpty()
                }
                b.addAllRawEvents(raw.map { ByteString.copyFrom(it) })
                if (req.includeSnapshot) {
                    cache?.blob(CacheBlobKeys.snapshot(sid))?.takeIf { it.isNotEmpty() }?.let {
                        b.setRawSnapshot(ByteString.copyFrom(it))
                    }
                }
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                report(e)
                b.setError(e.message ?: e.javaClass.simpleName)
            }
            sendEvent { setLifecycle(LifecycleEvent.newBuilder().setCacheEventsLoaded(b)) }
        }
        else -> {}
    }
}

internal fun Remote.extractCacheWrite(eff: CacheWriteEffect): CacheWritePayload? {
    if (cache == null) return null
    return when (eff.kindCase) {
        CacheWriteEffect.KindCase.PUT_MACHINE -> {
            val m = eff.putMachine
            if (m.machineId.isNotEmpty() && !m.raw.isEmpty) {
                CacheWritePayload.MachineWrite(m.machineId, m.raw.toByteArray())
            } else null
        }
        CacheWriteEffect.KindCase.PUT_SESSION -> {
            val s = eff.putSession
            if (s.sessionId.isNotEmpty() && !s.raw.isEmpty) {
                CacheWritePayload.SessionWrite(s.sessionId, s.machineId, s.raw.toByteArray())
            } else null
        }
        CacheWriteEffect.KindCase.KEEP_OWNER -> {
            val k = eff.keepOwner
            if (k.sessionId.isNotEmpty() && k.machineId.isNotEmpty()) {
                CacheWritePayload.KeepOwnerWrite(k.sessionId, k.machineId)
            } else null
        }
        CacheWriteEffect.KindCase.WRITE_STORED_EVENTS -> {
            val we = eff.writeStoredEvents
            val rows = we.rowsList.mapNotNull { row ->
                if (row.seq == 0L || row.raw.isEmpty) null else row.seq to row.raw.toByteArray()
            }
            val rawSnap = we.rawSnapshot.takeIf { !it.isEmpty }?.toByteArray()
            if (we.sessionId.isNotEmpty() && (rows.isNotEmpty() || rawSnap != null)) {
                CacheWritePayload.EventsWrite(we.sessionId, rows, rawSnap)
            } else null
        }
        CacheWriteEffect.KindCase.RAW_WRITE_PREFS -> {
            if (!eff.rawWritePrefs.isEmpty) CacheWritePayload.PrefsWrite(eff.rawWritePrefs.toByteArray()) else null
        }
        CacheWriteEffect.KindCase.SET_SESSION_OPEN -> {
            CacheWritePayload.SessionOpenWrite(eff.setSessionOpen.sessionId, eff.setSessionOpen.open)
        }
        else -> null
    }
}

internal suspend fun Remote.writeCachePayload(payload: CacheWritePayload) {
    when (payload) {
        is CacheWritePayload.MachineWrite -> cache?.putMachine(payload.machineId, payload.raw)
        is CacheWritePayload.SessionWrite -> cache?.putSession(payload.sessionId, payload.machineId, payload.raw)
        is CacheWritePayload.KeepOwnerWrite -> cache?.keepOwner(payload.sessionId, payload.machineId)
        is CacheWritePayload.EventsWrite -> {
            if (payload.rows.isNotEmpty()) cache?.putEvents(payload.sessionId, payload.rows)
            if (payload.rawSnapshot != null) cache?.putBlob(CacheBlobKeys.snapshot(payload.sessionId), payload.rawSnapshot)
        }
        is CacheWritePayload.PrefsWrite -> cache?.putBlob(PROJECT_PREFS, payload.raw)
        is CacheWritePayload.SessionOpenWrite -> cache?.setSessionOpen(payload.sessionId, payload.open)
    }
}

internal suspend fun Remote.executeCacheDelete(eff: CacheDeleteEffect) {
    try {
        when (eff.kindCase) {
            CacheDeleteEffect.KindCase.DROP_EVENTS_SESSION_ID ->
                cache?.dropEvents(eff.dropEventsSessionId)
            CacheDeleteEffect.KindCase.REMOVE_SESSION_ID -> {
                val sid = eff.removeSessionId
                cache?.removeSession(sid)
                runCatchingCancellable { onSessionRemoved(sid) }
            }
            CacheDeleteEffect.KindCase.UNLIST_SESSION_ID ->
                cache?.unlistSession(eff.unlistSessionId)
            CacheDeleteEffect.KindCase.REMOVE_MACHINE_ID -> {
                val mid = eff.removeMachineId
                usageHydratedMachines.remove(mid)
                cache?.removeMachine(mid)
            }
            CacheDeleteEffect.KindCase.DROP_MACHINE_EVENT_CACHES_ID ->
                cache?.dropMachineEventCaches(eff.dropMachineEventCachesId)
            else -> {}
        }
    } catch (e: Exception) {
        if (e is CancellationException) throw e
        report(e)
    }
}
