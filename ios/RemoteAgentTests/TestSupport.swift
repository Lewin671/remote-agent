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

struct EventuallyTimeoutError: Error, CustomStringConvertible {
    let what: String
    var description: String { "never happened: \(what)" }
}

/// Waits for observable work to finish, reporting a failure at a wall-clock deadline.
@MainActor
func eventually(_ what: String = "", _ condition: @MainActor () -> Bool) async {
    let deadline = ContinuousClock.now.advanced(by: .seconds(5))
    while !condition() {
        guard ContinuousClock.now < deadline else {
            Issue.record("never happened: \(what)")
            return
        }
        try? await Task.sleep(for: .milliseconds(2))
    }
}

/// Throwing variant of `eventually` for `@MainActor` conditions.
@MainActor
func eventuallyOrThrow(
    _ what: String = "",
    timeoutSeconds: Double = 5,
    _ condition: @MainActor () -> Bool
) async throws {
    let deadline = ContinuousClock.now.advanced(by: .milliseconds(Int64(timeoutSeconds * 1000)))
    while !condition() {
        try Task.checkCancellation()
        guard ContinuousClock.now < deadline else {
            throw EventuallyTimeoutError(what: what)
        }
        try await Task.sleep(for: .milliseconds(2))
    }
}

/// Throwing variant of `eventually` for async conditions (e.g. actor state).
func eventuallyAsync(
    _ what: String = "",
    timeoutSeconds: Double = 5,
    _ condition: @Sendable () async -> Bool
) async throws {
    let deadline = ContinuousClock.now.advanced(by: .milliseconds(Int64(timeoutSeconds * 1000)))
    while !(await condition()) {
        try Task.checkCancellation()
        guard ContinuousClock.now < deadline else {
            throw EventuallyTimeoutError(what: what)
        }
        try await Task.sleep(for: .milliseconds(2))
    }
}

/// Observe display frames until UIKit has completed the requested geometry.
/// The timer is only a failure deadline; readiness never depends on a sleep.
@MainActor
private final class LayoutReadiness: NSObject {
    private let ready: () -> Bool
    private var continuation: CheckedContinuation<Void, Error>?
    private var link: CADisplayLink?
    private var timeout: Timer?
    init(_ ready: @escaping () -> Bool) { self.ready = ready }
    func wait() async throws {
        try await withCheckedThrowingContinuation { continuation in
            self.continuation = continuation
            let link = CADisplayLink(target: self, selector: #selector(frame))
            self.link = link
            link.add(to: .main, forMode: .common)
            timeout = Timer.scheduledTimer(withTimeInterval: 5, repeats: false) { [weak self] _ in
                Task { @MainActor in self?.finish(.failure(LayoutTimeout())) }
            }
            frame()
        }
    }
    @objc private func frame() { if ready() { finish(.success(())) } }
    private func finish(_ result: Result<Void, Error>) {
        guard let continuation else { return }
        self.continuation = nil
        link?.invalidate(); link = nil
        timeout?.invalidate(); timeout = nil
        continuation.resume(with: result)
    }
    private struct LayoutTimeout: Error {}
}

@MainActor
func waitForLayout(_ ready: @escaping () -> Bool) async throws {
    try await LayoutReadiness(ready).wait()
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
