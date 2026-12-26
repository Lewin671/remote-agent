import Foundation
import Testing
import os
@testable import RACore

@Suite(.timeLimit(.minutes(1))) struct SerialChainTests {
    @Test func preservesFifoOrderUnderConcurrentEnqueues() async {
        let chain = SerialChain()
        let order = OSAllocatedUnfairLock<[Int]>(initialState: [])

        for i in 0..<50 {
            chain.run {
                if i % 5 == 0 {
                    await Task.yield()
                }
                order.withLock { $0.append(i) }
            }
        }
        await chain.drain()
        #expect(order.withLock { $0 } == Array(0..<50))
    }

    @Test func typedRunReturnsValueAndPropagatesCancellation() async {
        let chain = SerialChain()
        let first = chain.run { () -> Int in
            await Task.yield()
            return 42
        }
        #expect(await first.value == 42)

        // Hold the chain with a gate so a queued typed job can be cancelled before running.
        let started = AsyncStream<Void>.makeStream()
        let release = AsyncStream<Void>.makeStream()
        chain.run {
            started.continuation.yield()
            for await _ in release.stream { break }
        }
        for await _ in started.stream { break }

        let cancelledJob = chain.run { () -> Bool in
            Task.isCancelled
        }
        cancelledJob.cancel()
        release.continuation.yield()
        release.continuation.finish()

        #expect(await cancelledJob.value == true)
        await chain.drain()
    }

    @Test func supportsReEntrantEnqueueAndIdleDrain() async {
        let chain = SerialChain()
        // Idle drain returns immediately.
        await chain.drain()

        let log = OSAllocatedUnfairLock<[String]>(initialState: [])
        chain.run {
            log.withLock { $0.append("outer") }
            chain.run {
                log.withLock { $0.append("inner") }
            }
        }
        // First drain waits for "outer" (which enqueues "inner"), second waits for "inner".
        await chain.drain()
        await chain.drain()
        #expect(log.withLock { $0 } == ["outer", "inner"])
    }

    @Test func cancelPendingDropsQueuedFireAndForgetAndCancelsQueuedTypedJobs() async {
        let chain = SerialChain()
        let started = AsyncStream<Void>.makeStream()
        let release = AsyncStream<Void>.makeStream()
        let ran = OSAllocatedUnfairLock<[String]>(initialState: [])

        chain.run {
            ran.withLock { $0.append("first") }
            started.continuation.yield()
            for await _ in release.stream { break }
        }
        for await _ in started.stream { break }

        chain.run { ran.withLock { $0.append("dropped") } }
        let queuedTyped = chain.run { () -> Bool in Task.isCancelled }
        chain.cancelPending()

        #expect(await queuedTyped.value == true)
        release.continuation.yield()
        release.continuation.finish()
        await chain.drain()
        #expect(ran.withLock { $0 } == ["first"])
    }

    @Test func cancelPendingAndDrainWaitsForInFlightAndDropsQueued() async {
        let chain = SerialChain()
        let started = AsyncStream<Void>.makeStream()
        let release = AsyncStream<Void>.makeStream()
        let finished = OSAllocatedUnfairLock(initialState: false)
        let ran = OSAllocatedUnfairLock<[String]>(initialState: [])

        chain.run {
            ran.withLock { $0.append("first") }
            started.continuation.yield()
            for await _ in release.stream { break }
            finished.withLock { $0 = true }
        }
        for await _ in started.stream { break }

        chain.run { ran.withLock { $0.append("dropped") } }

        let drainDone = OSAllocatedUnfairLock(initialState: false)
        let drainTask = Task {
            await chain.cancelPendingAndDrain()
            drainDone.withLock { $0 = true }
        }

        // Subsequent cancelPending() must not prematurely resume cancelPendingAndDrain() while first is in-flight.
        chain.cancelPending()
        #expect(!finished.withLock { $0 })
        #expect(!drainDone.withLock { $0 })

        release.continuation.yield()
        release.continuation.finish()
        await drainTask.value

        #expect(finished.withLock { $0 })
        #expect(drainDone.withLock { $0 })
        #expect(ran.withLock { $0 } == ["first"])
    }

    @Test func coalescingRelayDropsSupersededValuesAndFlushesLatest() async {
        let started = AsyncStream<Void>.makeStream()
        let release = AsyncStream<Void>.makeStream()
        let delivered = OSAllocatedUnfairLock<[Int]>(initialState: [])

        let relay = CoalescingRelay<Int> { value in
            delivered.withLock { $0.append(value) }
            if value == 1 {
                started.continuation.yield()
                for await _ in release.stream { break }
            }
        }

        relay.send(1)
        for await _ in started.stream { break }
        relay.send(2)
        relay.send(3)
        relay.send(4)

        release.continuation.yield()
        release.continuation.finish()
        await relay.flush()

        #expect(delivered.withLock { $0 } == [1, 4])
    }

    @Test func waitUntilCancelledResumesOnCancelWithoutSleeping() async {
        let task = Task {
            await waitUntilCancelled()
            return Task.isCancelled
        }
        await Task.yield()
        task.cancel()
        #expect(await task.value == true)

        // Already-cancelled task returns immediately.
        let preCancelled = Task {
            withUnsafeCurrentTask { $0?.cancel() }
            await waitUntilCancelled()
            return true
        }
        #expect(await preCancelled.value == true)
    }
}
