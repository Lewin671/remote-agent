import Foundation
import Observation
import Testing
import UIKit
import os

/// UIKit layout tests share one foreground scene. Swift Testing runs
/// suites concurrently, so reserve that scene across asynchronous waits.
@MainActor
final class WindowTestGate {
    static let shared = WindowTestGate()
    private var busy = false
    private var waiting: [CheckedContinuation<Void, Never>] = []

    func acquire() async {
        if !busy {
            busy = true
            return
        }
        await withCheckedContinuation { waiting.append($0) }
    }

    func release() {
        if waiting.isEmpty { busy = false }
        else { waiting.removeFirst().resume() }
    }
}

/// A clock the test moves by hand.
final class TestClock: @unchecked Sendable {
    private let lock = NSLock()
    private var date: Date
    init(_ date: Date = Date()) { self.date = date }
    var now: Date { lock.withLock { date } }
    func advance(_ seconds: TimeInterval) { lock.withLock { date += seconds } }
}

/// Thread-safe append-only recorder with continuation-driven waiting (no wall-clock polling).
final class AsyncRecorder<Value: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var entries: [Value] = []
    private var waiters: [(predicate: @Sendable ([Value]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []

    var items: [Value] { lock.withLock { entries } }

    func append(_ value: Value) {
        let ready: [CheckedContinuation<Void, Error>] = lock.withLock {
            entries.append(value)
            var remaining: [(predicate: @Sendable ([Value]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
            var woken: [CheckedContinuation<Void, Error>] = []
            for w in waiters {
                if w.predicate(entries) { woken.append(w.cont) } else { remaining.append(w) }
            }
            waiters = remaining
            return woken
        }
        for cont in ready { cont.resume() }
    }

    func waitFor(_ label: String = "", _ predicate: @escaping @Sendable ([Value]) -> Bool) async throws {
        _ = label
        try Task.checkCancellation()
        if predicate(items) { return }
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let immediate: Bool = lock.withLock {
                    if predicate(entries) { return true }
                    waiters.append((predicate, cont))
                    return false
                }
                if immediate { cont.resume() }
            }
        } onCancel: {
            let taken = lock.withLock { () -> [CheckedContinuation<Void, Error>] in
                let all = waiters.map(\.cont)
                waiters.removeAll()
                return all
            }
            for cont in taken { cont.resume(throwing: CancellationError()) }
        }
    }
}

/// Observe display frames until UIKit has completed the requested geometry.
/// Cancellation propagates from Swift Testing's suite `.timeLimit` rather than a hard-coded wall clock.
@MainActor
private final class LayoutReadiness: NSObject {
    private let ready: () -> Bool
    private var continuation: CheckedContinuation<Void, Error>?
    private var link: CADisplayLink?
    init(_ ready: @escaping () -> Bool) { self.ready = ready }
    func wait() async throws {
        try Task.checkCancellation()
        if ready() { return }
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                self.continuation = continuation
                if Task.isCancelled {
                    finish(.failure(CancellationError()))
                    return
                }
                let link = CADisplayLink(target: self, selector: #selector(frame))
                self.link = link
                link.add(to: .main, forMode: .common)
            }
        } onCancel: {
            Task { @MainActor [weak self] in
                self?.finish(.failure(CancellationError()))
            }
        }
    }
    @objc private func frame() { if ready() { finish(.success(())) } }
    private func finish(_ result: Result<Void, Error>) {
        guard let continuation else { return }
        self.continuation = nil
        link?.invalidate(); link = nil
        continuation.resume(with: result)
    }
}

@MainActor
func waitForLayout(_ ready: @escaping () -> Bool) async throws {
    try await LayoutReadiness(ready).wait()
}

/// Waits for `count` real display-link ticks (never resolving synchronously before a frame fires).
@MainActor
func waitForDisplayFrames(_ count: Int) async throws {
    guard count > 0 else { return }
    var ticks = 0
    try await LayoutReadiness {
        // First synchronous check inside LayoutReadiness.wait() skips tick 0;
        // each subsequent invocation is a real CADisplayLink frame.
        ticks += 1
        return ticks > count
    }.wait()
}

/// Suspends on `@Observable` mutations until `condition()` holds, with no wall-clock polling.
@MainActor
func awaitObservable(_ label: String = "", _ condition: @MainActor () -> Bool) async throws {
    while !condition() {
        try Task.checkCancellation()
        let gate = OSAllocatedUnfairLock<CheckedContinuation<Void, Error>?>(initialState: nil)
        let resumeOnce: @Sendable (Result<Void, Error>) -> Void = { result in
            let cont = gate.withLock { c -> CheckedContinuation<Void, Error>? in
                let taken = c
                c = nil
                return taken
            }
            cont?.resume(with: result)
        }
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let ready = OSAllocatedUnfairLock(initialState: false)
                let notify: @Sendable () -> Void = {
                    let first = ready.withLock { seen -> Bool in
                        guard !seen else { return false }
                        seen = true
                        return true
                    }
                    if first { resumeOnce(.success(())) }
                }
                gate.withLock { $0 = cont }
                withObservationTracking {
                    _ = condition()
                } onChange: {
                    notify()
                }
                if Task.isCancelled {
                    resumeOnce(.failure(CancellationError()))
                } else if condition() {
                    notify()
                }
            }
        } onCancel: {
            resumeOnce(.failure(CancellationError()))
        }
    }
    _ = label
}

/// Awaits `cleanup` deterministically on both normal return and thrown error,
/// replacing fire-and-forget `defer { Task { await ... } }` blocks.
func withAsyncCleanup<T>(
    isolation: isolated (any Actor)? = #isolation,
    _ cleanup: () async -> Void,
    body: () async throws -> T
) async rethrows -> T {
    _ = isolation
    do {
        let result = try await body()
        await cleanup()
        return result
    } catch {
        await cleanup()
        throw error
    }
}
