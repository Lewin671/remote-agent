import Foundation

/// Serializes queued async jobs in FIFO order without blocking actor executors.
/// Uses a single-consumer FIFO queue so fire-and-forget jobs avoid per-item Task
/// allocations, while typed jobs allocate only their returned Task and preserve
/// cancellation propagation into `work`.
final class SerialChain: @unchecked Sendable {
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
    private var queue: [(@Sendable () async -> Void)?] = []
    private var head = 0
    private var running = false

    func run(_ work: @escaping @Sendable () async -> Void) {
        enqueue(work)
    }

    @discardableResult
    func run<T: Sendable>(_ work: @escaping @Sendable () async -> T) -> Task<T, Never> {
        let startGate = Gate()
        let doneGate = Gate()
        enqueue {
            startGate.open()
            await doneGate.wait()
        }
        return Task<T, Never> {
            await startGate.wait()
            defer { doneGate.open() }
            return await work()
        }
    }

    func drain() async {
        let idle = lock.withLock { !running && head == queue.count }
        if idle { return }
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            enqueue { cont.resume() }
        }
    }

    private func enqueue(_ work: @escaping @Sendable () async -> Void) {
        let shouldStart: Bool = lock.withLock {
            queue.append(work)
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
            let next: (@Sendable () async -> Void)? = lock.withLock {
                if head >= queue.count {
                    queue.removeAll(keepingCapacity: false)
                    head = 0
                    running = false
                    return nil
                }
                let item = queue[head]
                queue[head] = nil
                head += 1
                if head >= 32 && head * 2 >= queue.count {
                    queue.removeFirst(head)
                    head = 0
                }
                return item
            }
            guard let next else { return }
            await next()
        }
    }
}
