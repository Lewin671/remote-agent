package io.github.lewin671.remoteagent.core

import com.google.protobuf.UnsafeByteOperations
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

private const val INITIAL_ENTROPY_IDS = 32
private const val INITIAL_ENTROPY_FLOATS = 32
private const val INITIAL_ENTROPY_RANDOM_BYTES = 4096

private inline val CoreHostLifecycleOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostLifecycleOps {
    fun tickClock(nowMs: Long = host.clock()) = host.dispatchAction {
        val tz = host.zone()
        host.sendOnWorker {
            setLifecycle(
                LifecycleEvent.newBuilder().setClockUpdated(
                    buildLocalCalendar(nowMs, tz, host.calendarMonthHistory, host.calendarDayHistory),
                ),
            )
        }
        host.sendOnWorker {
            setSchedules(ScheduleEvent.newBuilder().setScheduleLocalContext(buildScheduleLocalContext(nowMs, tz)))
        }
    }

    fun close() {
        val h = host
        if (h.closed.compareAndSet(false, true)) {
            synchronized(h.timers) {
                h.timers.values.forEach { it.cancel() }
                h.timers.clear()
            }
            h.clearMachinePollTimers()
            for ((k, w) in h.pendingPushRpcs.entries.toList()) {
                if (h.pendingPushRpcs.remove(k, w)) w.completeExceptionally(IllegalStateException("core closed"))
            }
            for ((k, w) in h.pendingImageFetches.entries.toList()) {
                if (h.pendingImageFetches.remove(k, w)) {
                    w.completeExceptionally(CommandException("canceled", UiMessages.terminalAndroidClosed().messageText()))
                }
            }
            synchronized(h.appRootSettleWaiters) {
                h.appRootSettleWaiters.forEach { it.completeExceptionally(IllegalStateException("core closed")) }
                h.appRootSettleWaiters.clear()
            }
            synchronized(h.retryNowWaiters) {
                for (list in h.retryNowWaiters.values) list.forEach { it.complete(false) }
                h.retryNowWaiters.clear()
            }
            h.abortWorkerBarriers(IllegalStateException("CoreHost closed"))
            h._navigationEvents.close()
            h._scheduleNavigationEvents.close()
            h._prepareCleanupEvents.close()
            h.clearRestoreComposerEvents()
            h.terminalReopenListeners.clear()
            h.terminalHistoryRequestListeners.clear()
            h.terminalHistoryUpdatedListeners.clear()
            h.cancelLazySubscriptions()
            h.closeCoreAndMailbox()
        }
    }
}

internal fun CoreHost.bootstrapOnWorker() {
    dispatchOnWorker(
        CoreEvent.newBuilder()
            .setLifecycle(
                LifecycleEvent.newBuilder().setEntropyProvided(
                    buildEntropyProvided(INITIAL_ENTROPY_IDS, INITIAL_ENTROPY_FLOATS, INITIAL_ENTROPY_RANDOM_BYTES),
                ),
            )
            .build(),
    )
    val reqs = viewOnWorker(
        Screen.newBuilder().setAppRoot(AppRootScreenRequest.getDefaultInstance()).build(),
    )?.takeIf { it.viewCase == ViewModel.ViewCase.APP_ROOT }?.appRoot?.shellRequirements
    calendarMonthHistory = reqs?.calendarMonthHistory ?: 0
    calendarDayHistory = reqs?.calendarDayHistory ?: 0
    val nowMs = clock()
    val tz = zone()
    dispatchOnWorker(
        CoreEvent.newBuilder()
            .setLifecycle(
                LifecycleEvent.newBuilder().setClockUpdated(
                    buildLocalCalendar(nowMs, tz, calendarMonthHistory, calendarDayHistory),
                ),
            )
            .build(),
    )
    dispatchOnWorker(
        CoreEvent.newBuilder()
            .setSchedules(ScheduleEvent.newBuilder().setScheduleLocalContext(buildScheduleLocalContext(nowMs, tz)))
            .build(),
    )
    dispatchOnWorker(
        CoreEvent.newBuilder()
            .setLifecycle(LifecycleEvent.newBuilder().setLocaleChanged(LocaleChangedEvent.newBuilder().setUiLocale(initialLocale)))
            .build(),
    )
    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)
    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_PROJECT)
    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_NEW_SESSION)
    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_CONNECTION)
}

internal fun CoreHost.handleLifecycleEffect(effect: LifecycleEffect) {
    when (effect.effectCase) {
        LifecycleEffect.EffectCase.RENDER -> renderScreensOnWorker(effect.render.screensList.distinct())
        LifecycleEffect.EffectCase.SCHEDULE_TIMER -> scheduleTimer(effect.scheduleTimer)
        LifecycleEffect.EffectCase.CANCEL_TIMER -> cancelTimer(effect.cancelTimer)
        LifecycleEffect.EffectCase.NAVIGATE -> {
            _navigationEvents.trySend(effect.navigate)
        }
        LifecycleEffect.EffectCase.REQUEST_ENTROPY -> {
            val req = effect.requestEntropy
            val ids = maxOf(req.minIds, INITIAL_ENTROPY_IDS / 2)
            val floats = maxOf(req.minFloats, INITIAL_ENTROPY_FLOATS / 2)
            dispatch(
                CoreEvent.newBuilder()
                    .setLifecycle(LifecycleEvent.newBuilder().setEntropyProvided(buildEntropyProvided(ids, floats, req.minRandomBytes)))
                    .build(),
            )
        }
        LifecycleEffect.EffectCase.EFFECT_NOT_SET, null -> Unit
    }
}

private fun CoreHost.buildEntropyProvided(minIds: Int, minFloats: Int, minRandomBytes: Int = 0): EntropyProvided {
    val b = EntropyProvided.newBuilder()
    val idBytes = ByteArray(16)
    repeat(minIds.coerceAtLeast(0)) {
        random.nextBytes(idBytes)
        b.addRandomIds(idBytes.hex())
    }
    repeat(minFloats.coerceAtLeast(0)) {
        b.addUnitFloats(random.nextDouble())
    }
    if (minRandomBytes > 0) {
        val raw = ByteArray(maxOf(minRandomBytes, INITIAL_ENTROPY_RANDOM_BYTES))
        random.nextBytes(raw)
        b.setRandomBytes(UnsafeByteOperations.unsafeWrap(raw))
    }
    return b.build()
}

internal fun CoreHost.scheduleTimer(eff: ScheduleTimerEffect) {
    val id = eff.timerId
    val kind = eff.kind
    val key = eff.key
    val delayMs = eff.delayMs.coerceAtLeast(0L)
    lateinit var job: Job
    job = scope.launch(start = CoroutineStart.LAZY) {
        if (delayMs > 0L) delay(delayMs)
        if (!isActive || closed.get()) return@launch
        dispatchAction {
            val active = synchronized(timers) { (timers[id] === job).also { if (it) timers.remove(id) } }
            if (active) {
                sendOnWorker {
                    setLifecycle(
                        LifecycleEvent.newBuilder().setTimerFired(
                            TimerFiredEvent.newBuilder().setTimerId(id).setKind(kind).setKey(key),
                        ),
                    )
                }
            }
        }
    }
    val shouldStart = synchronized(timers) {
        if (closed.get()) {
            false
        } else {
            timers.remove(id)?.cancel()
            timers[id] = job
            true
        }
    }
    if (shouldStart) {
        job.start()
    } else {
        job.cancel()
    }
}

private fun CoreHost.cancelTimer(eff: CancelTimerEffect) {
    synchronized(timers) { timers.remove(eff.timerId)?.cancel() }
}

internal fun CoreHost.clearMachinePollTimers() {
    synchronized(machinePollTimers) {
        machinePollTimers.values.forEach { it.cancel() }
        machinePollTimers.clear()
    }
    synchronized(liveMachineWatchers) {
        liveMachineWatchers.clear()
        machineStatusId = ""
    }
}

internal fun CoreHost.activeTimerCountForTest(): Int = synchronized(timers) { timers.size }

internal fun CoreHost.activeMachinePollTimerCountForTest(): Int = synchronized(machinePollTimers) { machinePollTimers.size }
