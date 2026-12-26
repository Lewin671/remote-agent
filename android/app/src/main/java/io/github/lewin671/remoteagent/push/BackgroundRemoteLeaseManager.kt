package io.github.lewin671.remoteagent.push

internal interface BackgroundRemoteLease : AutoCloseable {
    fun release()
    override fun close() = release()
}

/**
 * Thread-safe reference-counted lease manager coordinating foreground lifecycle transitions with
 * concurrent background workers (e.g. multiple [ApprovalWorker]s) sharing a single `Remote`.
 *
 * Calls [start] only on `0 -> 1` while backgrounded, and calls [stop] only on `1 -> 0` (or when
 * entering background with count `0`) while backgrounded.
 */
internal class BackgroundRemoteLeaseManager<T : Any>(
    private val start: (T) -> Unit,
    private val stop: (T) -> Unit,
) {
    private val lock = Any()
    @Volatile var isForeground: Boolean = false
        private set
    private val counts = java.util.IdentityHashMap<T, Int>()

    fun <R> withLock(block: () -> R): R = synchronized(lock) { block() }

    fun setForeground(foreground: Boolean) {
        synchronized(lock) {
            isForeground = foreground
        }
    }

    fun onForegroundStop(currentProvider: () -> T?, onBackgrounded: (T) -> Unit = {}) {
        synchronized(lock) {
            isForeground = false
            val current = currentProvider()
            if (current != null) {
                onBackgrounded(current)
                if ((counts[current] ?: 0) == 0) {
                    stop(current)
                }
            }
        }
    }

    fun acquire(target: T, isActive: () -> Boolean = { true }): BackgroundRemoteLease {
        val acquired = synchronized(lock) {
            if (!isActive()) {
                false
            } else {
                val prev = counts[target] ?: 0
                counts[target] = prev + 1
                if (prev == 0 && !isForeground) {
                    try {
                        start(target)
                    } catch (t: Throwable) {
                        counts.remove(target)
                        throw t
                    }
                }
                true
            }
        }
        if (!acquired) {
            return object : BackgroundRemoteLease {
                override fun release() {}
            }
        }
        val released = java.util.concurrent.atomic.AtomicBoolean(false)
        return object : BackgroundRemoteLease {
            override fun release() {
                if (!released.compareAndSet(false, true)) return
                synchronized(lock) {
                    val prev = counts[target] ?: 0
                    if (prev <= 1) {
                        counts.remove(target)
                        if (prev == 1 && !isForeground && isActive()) {
                            stop(target)
                        }
                    } else {
                        counts[target] = prev - 1
                    }
                }
            }
        }
    }

    fun detach(target: T) {
        synchronized(lock) {
            counts.remove(target)
        }
    }

    fun clear() {
        synchronized(lock) {
            counts.clear()
        }
    }

    fun activeCount(target: T): Int = synchronized(lock) { counts[target] ?: 0 }
}
