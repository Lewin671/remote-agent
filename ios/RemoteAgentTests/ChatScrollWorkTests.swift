import Foundation
import Testing

@testable import RemoteAgent

@MainActor
private final class ManualFrameClock {
    private var waiters: [(id: UUID, cont: CheckedContinuation<Void, Error>)] = []
    private var registrationWaiters: [(target: Int, cont: CheckedContinuation<Void, Never>)] = []

    func waitForNextFrame() async throws {
        try Task.checkCancellation()
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                if Task.isCancelled {
                    cont.resume(throwing: CancellationError())
                } else {
                    waiters.append((id, cont))
                    resumeRegistrationWaiters()
                }
            }
        } onCancel: {
            Task { @MainActor [weak self] in
                guard let self, let idx = self.waiters.firstIndex(where: { $0.id == id }) else { return }
                let removed = self.waiters.remove(at: idx)
                removed.cont.resume(throwing: CancellationError())
            }
        }
    }

    private func resumeRegistrationWaiters() {
        var remaining: [(target: Int, cont: CheckedContinuation<Void, Never>)] = []
        var ready: [CheckedContinuation<Void, Never>] = []
        for entry in registrationWaiters {
            if waiters.count >= entry.target {
                ready.append(entry.cont)
            } else {
                remaining.append(entry)
            }
        }
        registrationWaiters = remaining
        for cont in ready { cont.resume() }
    }

    func waitUntilWaiters(count: Int = 1) async {
        guard waiters.count < count else { return }
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            if waiters.count >= count {
                cont.resume()
            } else {
                registrationWaiters.append((count, cont))
            }
        }
    }

    /// Deterministically waits for `work`'s scheduled task to register on the frame clock,
    /// advances one frame, and awaits completion of that task's closure.
    func tick(for work: ChatScrollWork) async {
        if let running = work.currentTask {
            await waitUntilWaiters(count: 1)
            let current = waiters
            waiters.removeAll()
            for w in current { w.cont.resume() }
            await running.value
        } else {
            let current = waiters
            waiters.removeAll()
            for w in current { w.cont.resume() }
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
        work.schedule { calls.append(3) }
        let cancelledThird = work.currentTask
        work.cancel()
        await cancelledThird?.value
        await clock.tick(for: work)
        #expect(calls == [2])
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
