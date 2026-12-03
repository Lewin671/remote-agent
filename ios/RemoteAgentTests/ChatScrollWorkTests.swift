import Foundation
import Testing

@testable import RemoteAgent

@MainActor
private final class ManualFrameClock {
    private var waiters: [(id: UUID, cont: CheckedContinuation<Void, Error>)] = []

    func waitForNextFrame() async throws {
        try Task.checkCancellation()
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                if Task.isCancelled {
                    cont.resume(throwing: CancellationError())
                } else {
                    waiters.append((id, cont))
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

    func tick() async {
        // Yield once so any newly created MainActor Task enters waitForNextFrame().
        await Task.yield()
        let current = waiters
        waiters.removeAll()
        for w in current { w.cont.resume() }
        // Yield so resumed tasks finish executing their scheduled closures.
        await Task.yield()
    }
}

@MainActor
@Suite struct ChatScrollWorkTests {
    @Test func correctionsLeaveLayoutAndCoalesceToTheLatestRequest() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        var calls: [Int] = []
        for n in 0..<100 { work.schedule { calls.append(n) } }
        #expect(calls.isEmpty, "never scroll synchronously from a geometry callback")
        await clock.tick()
        #expect(calls == [99])
    }

    @Test func cancelingAnOldCorrectionDoesNotCancelItsReplacement() async throws {
        let clock = ManualFrameClock()
        let work = ChatScrollWork(sleep: { try await clock.waitForNextFrame() })
        var calls: [Int] = []
        work.schedule { calls.append(1) }
        work.cancel()
        work.schedule { calls.append(2) }
        await clock.tick()
        #expect(calls == [2])
        work.schedule { calls.append(3) }
        work.cancel()
        await clock.tick()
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
        await clock.tick()
        #expect(calls == 1)
        await clock.tick()
        #expect(calls == 2)
    }

    @Test func queuedFollowRechecksGestureRestorationAndLatestGeometry() async throws {
        let clock = ManualFrameClock()
        let tracker = ChatScrollTracker(followWork: ChatScrollWork(sleep: { try await clock.waitForNextFrame() }))
        _ = tracker.viewport(height: 2_000, offset: 1_100, floor: 700, count: 10)
        var calls = 0
        tracker.follow { calls += 1 }
        _ = tracker.interaction(true)
        await clock.tick()
        #expect(calls == 0)
        _ = tracker.interaction(false)
        tracker.follow { calls += 1 }
        tracker.keep()
        await clock.tick()
        #expect(calls == 0)
        tracker.kept()
        tracker.follow { calls += 1 }
        _ = tracker.viewport(height: 2_000, offset: 1_300, floor: 700, count: 10)
        await clock.tick()
        #expect(calls == 0, "the system already placed the bottom while the request waited")
        _ = tracker.viewport(height: 2_200, offset: 1_300, floor: 700, count: 10)
        tracker.follow { calls += 1 }
        await clock.tick()
        #expect(calls == 1)
    }
}
