import Foundation
import Testing
import os

@testable import RemoteAgent

private final class ManualFrameClock: Sendable {
    private struct State {
        var waiters: [(id: UUID, cont: CheckedContinuation<Void, Error>)] = []
        var registrationWaiters: [(target: Int, cont: CheckedContinuation<Void, Never>)] = []
    }

    private let state = OSAllocatedUnfairLock<State>(initialState: State())

    func waitForNextFrame() async throws {
        try Task.checkCancellation()
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let result: (cancelled: Bool, readyRegistrations: [CheckedContinuation<Void, Never>]) = state.withLock { s in
                    if Task.isCancelled {
                        return (true, [])
                    }
                    s.waiters.append((id, cont))
                    var remaining: [(target: Int, cont: CheckedContinuation<Void, Never>)] = []
                    var ready: [CheckedContinuation<Void, Never>] = []
                    for entry in s.registrationWaiters {
                        if s.waiters.count >= entry.target {
                            ready.append(entry.cont)
                        } else {
                            remaining.append(entry)
                        }
                    }
                    s.registrationWaiters = remaining
                    return (false, ready)
                }
                if result.cancelled {
                    cont.resume(throwing: CancellationError())
                } else {
                    for reg in result.readyRegistrations { reg.resume() }
                }
            }
        } onCancel: {
            // Remove and cancel synchronously inside task.cancel() so a replacement task
            // scheduled immediately after cancel() can never collide with a stale waiter.
            let removed: CheckedContinuation<Void, Error>? = state.withLock { s in
                guard let idx = s.waiters.firstIndex(where: { $0.id == id }) else { return nil }
                return s.waiters.remove(at: idx).cont
            }
            removed?.resume(throwing: CancellationError())
        }
    }

    func waitUntilWaiters(count: Int = 1) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let immediate: Bool = state.withLock { s in
                if s.waiters.count >= count { return true }
                s.registrationWaiters.append((count, cont))
                return false
            }
            if immediate { cont.resume() }
        }
    }

    /// Deterministically waits for `work`'s scheduled task to register on the frame clock,
    /// advances one frame, and awaits completion of that task's closure.
    @MainActor
    func tick(for work: ChatScrollWork) async {
        if let running = work.currentTask {
            await waitUntilWaiters(count: 1)
            let current: [CheckedContinuation<Void, Error>] = state.withLock { s in
                let taken = s.waiters.map(\.cont)
                s.waiters.removeAll()
                return taken
            }
            for cont in current { cont.resume() }
            await running.value
        } else {
            let current: [CheckedContinuation<Void, Error>] = state.withLock { s in
                let taken = s.waiters.map(\.cont)
                s.waiters.removeAll()
                return taken
            }
            for cont in current { cont.resume() }
        }
    }
}

@MainActor
@Suite(.timeLimit(.minutes(1))) struct ChatScrollWorkTests {
    @Test func correctionsLeaveLayoutAndCoalesceToTheLatestRequest() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        var calls: [Int] = []
        for n in 0..<100 { work.schedule { calls.append(n) } }
        #expect(calls.isEmpty, "never scroll synchronously from a geometry callback")
        await clock.tick(for: work)
        #expect(calls == [99])
    }

    @Test func cancelingAnOldCorrectionDoesNotCancelItsReplacement() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        var calls: [Int] = []
        work.schedule { calls.append(1) }
        let cancelledFirst = work.currentTask
        work.cancel()
        work.schedule { calls.append(2) }
        await clock.tick(for: work)
        await cancelledFirst?.value
        #expect(calls == [2])
        // Also cancel an already-suspended correction and immediately schedule a replacement.
        work.schedule { calls.append(3) }
        let suspendedThird = work.currentTask
        await clock.waitUntilWaiters(count: 1)
        work.cancel()
        work.schedule { calls.append(4) }
        await clock.tick(for: work)
        await suspendedThird?.value
        #expect(calls == [2, 4])
        work.schedule { calls.append(5) }
        let cancelledFifth = work.currentTask
        work.cancel()
        await cancelledFifth?.value
        await clock.tick(for: work)
        #expect(calls == [2, 4])
    }

    @Test func aCorrectionThatCausesMoreGeometryCannotReenterItself() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        var calls = 0
        work.schedule {
            calls += 1
            work.schedule { calls += 1 }
            #expect(calls == 1)
        }
        await clock.tick(for: work)
        #expect(calls == 1)
        await clock.tick(for: work)
        #expect(calls == 2)
    }

    @Test func queuedFollowRechecksGestureRestorationAndLatestGeometry() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        let tracker = ChatScrollTracker(followWork: work)
        _ = tracker.viewport(height: 2_000, offset: 1_100, floor: 700, count: 10)
        var calls = 0
        tracker.follow { calls += 1 }
        let cancelledByDrag = work.currentTask
        _ = tracker.interaction(true)
        await cancelledByDrag?.value
        await clock.tick(for: work)
        #expect(calls == 0)
        _ = tracker.interaction(false)
        tracker.follow { calls += 1 }
        let cancelledByKeep = work.currentTask
        tracker.keep()
        await cancelledByKeep?.value
        await clock.tick(for: work)
        #expect(calls == 0)
        tracker.kept()
        tracker.follow { calls += 1 }
        _ = tracker.viewport(height: 2_000, offset: 1_300, floor: 700, count: 10)
        await clock.tick(for: work)
        #expect(calls == 0, "the system already placed the bottom while the request waited")
        _ = tracker.viewport(height: 2_200, offset: 1_300, floor: 700, count: 10)
        tracker.follow { calls += 1 }
        await clock.tick(for: work)
        #expect(calls == 1)
    }
}
