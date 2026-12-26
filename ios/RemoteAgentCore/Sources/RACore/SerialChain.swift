import Foundation

/// Serializes queued async jobs in FIFO order without blocking actor executors.
/// Uses a single-consumer FIFO queue so fire-and-forget jobs avoid per-item Task
/// allocations, while typed jobs allocate only their returned Task and preserve
/// cancellation propagation into `work`.
public final class SerialChain: @unchecked Sendable {
    private struct Entry {
        let work: @Sendable () async -> Void
        let onCancel: (@Sendable () -> Void)?
    }

    private final class Gate: @unchecked Sendable {
        private let lock = NSLock()
        private var opened = false
        private var waiter: CheckedContinuation<Void, Never>?

        func open() {
            let cont: CheckedContinuation<Void, Never>? = lock.withLock {
                guard !opened else { return nil }
                opened = true
                let current = waiter
                waiter = nil
                return current
            }
            cont?.resume()
        }

        func wait() async {
            await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
                let immediate: Bool = lock.withLock {
                    if opened { return true }
                    waiter = cont
                    return false
                }
                if immediate { cont.resume() }
            }
        }
    }

    private let lock = NSLock()
    private var queue: [Entry?] = []
    private var head = 0
    private var running = false
    private var idleWaiters: [CheckedContinuation<Void, Never>] = []
    #if DEBUG
    private var onDrainWait: (@Sendable () -> Void)?
    public func setOnDrainWaitForTesting(_ hook: (@Sendable () -> Void)?) {
        lock.withLock { onDrainWait = hook }
    }
    #endif

    public init() {}

    public func run(_ work: @escaping @Sendable () async -> Void) {
        enqueue(Entry(work: work, onCancel: nil))
    }

    public func run(
        _ work: @escaping @Sendable () async -> Void,
        onCancel: (@Sendable () -> Void)?
    ) {
        enqueue(Entry(work: work, onCancel: onCancel))
    }

    @discardableResult
    public func run<T: Sendable>(_ work: @escaping @Sendable () async -> T) -> Task<T, Never> {
        let startGate = Gate()
        let doneGate = Gate()
        let task = Task<T, Never> {
            await startGate.wait()
            defer { doneGate.open() }
            return await work()
        }
        enqueue(Entry(
            work: {
                startGate.open()
                await doneGate.wait()
            },
            onCancel: {
                task.cancel()
                startGate.open()
            }
        ))
        return task
    }

    public func drain() async {
        let idle = lock.withLock { !running && head == queue.count }
        if idle { return }
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            enqueue(Entry(work: { cont.resume() }, onCancel: { cont.resume() }))
        }
    }

    /// Drops all queued, not-yet-started jobs and cancels any pending typed tasks/drain waiters.
    public func cancelPending() {
        let hooks = dropPendingLocked()
        for hook in hooks { hook() }
    }

    /// Drops all queued, not-yet-started jobs and waits until any currently executing job finishes.
    /// Unlike `drain()`, this barrier is never resumed early by subsequent `cancelPending()` calls.
    public func cancelPendingAndDrain() async {
        let hooks = dropPendingLocked()
        for hook in hooks { hook() }
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let (idle, hook): (Bool, (@Sendable () -> Void)?) = lock.withLock {
                if !running && head == queue.count { return (true, nil) }
                idleWaiters.append(cont)
                #if DEBUG
                return (false, onDrainWait)
                #else
                return (false, nil)
                #endif
            }
            if idle {
                cont.resume()
            } else {
                hook?()
            }
        }
    }

    private func dropPendingLocked() -> [@Sendable () -> Void] {
        lock.withLock {
            guard head < queue.count else { return [] }
            var cancelled: [@Sendable () -> Void] = []
            for i in head..<queue.count {
                if let hook = queue[i]?.onCancel {
                    cancelled.append(hook)
                }
            }
            queue.removeAll(keepingCapacity: false)
            head = 0
            return cancelled
        }
    }

    private func enqueue(_ entry: Entry) {
        let shouldStart: Bool = lock.withLock {
            queue.append(entry)
            if running { return false }
            running = true
            return true
        }
        if shouldStart {
            Task { [self] in
                await consume()
            }
        }
    }

    private func consume() async {
        while true {
            let step: (work: (@Sendable () async -> Void)?, waiters: [CheckedContinuation<Void, Never>]) = lock.withLock {
                if head >= queue.count {
                    queue.removeAll(keepingCapacity: false)
                    head = 0
                    running = false
                    let waiters = idleWaiters
                    idleWaiters.removeAll(keepingCapacity: false)
                    return (nil, waiters)
                }
                let item = queue[head]
                queue[head] = nil
                head += 1
                if head >= 32 && head * 2 >= queue.count {
                    queue.removeFirst(head)
                    head = 0
                }
                return (item?.work, [])
            }
            guard let next = step.work else {
                for w in step.waiters { w.resume() }
                return
            }
            await next()
        }
    }
}

/// Single-flight latest-wins async relay: at most one delivery runs at a time,
/// newer values supersede any queued undelivered value, and `flush()` awaits
/// completion of the latest queued value.
public final class CoalescingRelay<Value: Sendable>: @unchecked Sendable {
    private let deliver: @Sendable (Value) async -> Void
    private let lock = NSLock()
    private var pending: Value?
    private var running = false
    private var idleWaiters: [CheckedContinuation<Void, Never>] = []

    public init(deliver: @escaping @Sendable (Value) async -> Void) {
        self.deliver = deliver
    }

    public func send(_ value: Value) {
        let shouldStart: Bool = lock.withLock {
            pending = value
            if running { return false }
            running = true
            return true
        }
        if shouldStart {
            Task { [self] in
                await drainLoop()
            }
        }
    }

    public func flush() async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let idle: Bool = lock.withLock {
                if !running && pending == nil { return true }
                idleWaiters.append(cont)
                return false
            }
            if idle { cont.resume() }
        }
    }

    private func drainLoop() async {
        while true {
            let step: (value: Value?, waiters: [CheckedContinuation<Void, Never>]) = lock.withLock {
                if let next = pending {
                    pending = nil
                    return (next, [])
                }
                running = false
                let waiters = idleWaiters
                idleWaiters.removeAll(keepingCapacity: false)
                return (nil, waiters)
            }
            guard let next = step.value else {
                for w in step.waiters { w.resume() }
                return
            }
            await deliver(next)
        }
    }
}

/// Single-consumer FIFO async queue whose baseline priority is `.utility` when nobody is
/// waiting, and dynamically escalates to the highest active `drain()` caller's priority
/// (restoring `.utility` once idle and all drainers return).
public final class PriorityEscalatingSerialQueue: @unchecked Sendable {
    private let lock = NSLock()
    private var queue: [(@Sendable () async -> Void)?] = []
    private var head = 0
    private var pending = 0
    private var runningTask: Task<Void, Never>?
    private var waiters: [UUID: TaskPriority] = [:]
    #if DEBUG
    private var onDrainWaitForTesting: (@Sendable () -> Void)?
    #endif

    public init() {}

    public var hasPending: Bool {
        lock.withLock { pending > 0 }
    }

    private func effectivePriorityLocked() -> TaskPriority {
        var effective: TaskPriority = .utility
        for priority in waiters.values where priority > effective {
            effective = priority
        }
        return effective
    }

    public func enqueue(_ op: @escaping @Sendable () async -> Void) {
        lock.withLock {
            pending += 1
            if runningTask == nil {
                let prio = effectivePriorityLocked()
                runningTask = Task.detached(priority: prio) { [self] in
                    await self.runOne(op)
                }
            } else {
                queue.append(op)
            }
        }
    }

    private func runOne(_ op: @escaping @Sendable () async -> Void) async {
        await op()
        lock.withLock {
            pending -= 1
            if head >= queue.count {
                queue.removeAll(keepingCapacity: true)
                head = 0
                pending = 0
                runningTask = nil
                return
            }
            let next = queue[head]!
            queue[head] = nil
            head += 1
            if head == queue.count {
                queue.removeAll(keepingCapacity: true)
                head = 0
            } else if head >= 32 && head * 2 >= queue.count {
                queue.removeFirst(head)
                head = 0
            }
            let prio = effectivePriorityLocked()
            runningTask = Task.detached(priority: prio) { [self] in
                await self.runOne(next)
            }
        }
    }

    public func drain() async {
        let waiterID = UUID()
        let callerPriority = Task.currentPriority
        let (initialTask, hook): (Task<Void, Never>?, (@Sendable () -> Void)?) = lock.withLock {
            waiters[waiterID] = callerPriority
            #if DEBUG
            return (runningTask, onDrainWaitForTesting)
            #else
            return (runningTask, nil)
            #endif
        }
        defer {
            lock.withLock { _ = waiters.removeValue(forKey: waiterID) }
        }
        hook?()
        var current = initialTask
        while let task = current {
            await task.value
            current = lock.withLock { runningTask }
        }
    }

    #if DEBUG
    public func setOnDrainWaitForTesting(_ hook: (@Sendable () -> Void)?) {
        lock.withLock { onDrainWaitForTesting = hook }
    }
    #endif
}

/// Suspends until the current task is cancelled, without periodic timer wakeups.
public func waitUntilCancelled() async {
    final class Gate: @unchecked Sendable {
        private let lock = NSLock()
        private var continuation: CheckedContinuation<Void, Never>?
        private var cancelled = false

        func store(_ cont: CheckedContinuation<Void, Never>) {
            let resumeNow: Bool = lock.withLock {
                if cancelled { return true }
                continuation = cont
                return false
            }
            if resumeNow { cont.resume() }
        }

        func cancel() {
            let cont: CheckedContinuation<Void, Never>? = lock.withLock {
                cancelled = true
                let current = continuation
                continuation = nil
                return current
            }
            cont?.resume()
        }
    }

    if Task.isCancelled { return }
    let gate = Gate()
    await withTaskCancellationHandler {
        await withCheckedContinuation { cont in
            gate.store(cont)
        }
    } onCancel: {
        gate.cancel()
    }
}
