import Foundation
import RACore
import Testing

@testable import RAWebRTC

@Suite struct WebRtcAdapterTests {
    private final class Gate: @unchecked Sendable {
        private let lock = NSLock()
        private var target: Int
        private var count = 0
        private var waiters: [CheckedContinuation<Void, Never>] = []

        init(target: Int) { self.target = target }

        func arrive() {
            let ready: [CheckedContinuation<Void, Never>] = lock.withLock {
                count += 1
                guard count >= target else { return [] }
                let all = waiters
                waiters.removeAll()
                return all
            }
            for c in ready { c.resume() }
        }

        func wait() async {
            await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
                let done = lock.withLock { () -> Bool in
                    if count >= target { return true }
                    waiters.append(c)
                    return false
                }
                if done { c.resume() }
            }
        }
    }

    private final class CallbackBox<T: Sendable>: @unchecked Sendable {
        private let lock = NSLock()
        private var stored: (@Sendable (T) -> Void)?
        var invocations = 0

        func store(_ cb: @escaping @Sendable (T) -> Void) {
            lock.withLock { stored = cb }
        }

        func invoke(_ value: T) {
            let cb = lock.withLock { () -> (@Sendable (T) -> Void)? in
                invocations += 1
                return stored
            }
            cb?(value)
        }
    }

    @Test func normalizeCandidateSdpAppendsUfragWhenMissing() {
        let base = "candidate:1 1 udp 2122260223 192.0.2.1 50000 typ host"
        #expect(normalizeCandidateSdp(base, usernameFragment: "abcd") == "\(base) ufrag abcd")
        #expect(normalizeCandidateSdp("\(base)  \r\n", usernameFragment: "  abcd  ") == "\(base) ufrag abcd")

        // Already contains a ufrag token -> unchanged.
        let withUfrag = "\(base) ufrag existing generation 0"
        #expect(normalizeCandidateSdp(withUfrag, usernameFragment: "newufrag") == withUfrag)
        let withTrailingUfrag = "\(base) ufrag existing"
        #expect(normalizeCandidateSdp(withTrailingUfrag, usernameFragment: "newufrag") == withTrailingUfrag)

        // Substring match inside another token must NOT count as a ufrag token.
        let withSubstring = "\(base) myufrag foo"
        #expect(normalizeCandidateSdp(withSubstring, usernameFragment: "abcd") == "\(withSubstring) ufrag abcd")

        // Empty, whitespace-only, or whitespace-containing usernameFragment -> unchanged.
        #expect(normalizeCandidateSdp(base, usernameFragment: "") == base)
        #expect(normalizeCandidateSdp(base, usernameFragment: "   \t\n") == base)
        #expect(normalizeCandidateSdp(base, usernameFragment: "bad ufrag") == base)

        // Empty or whitespace-only candidate -> unchanged.
        #expect(normalizeCandidateSdp("", usernameFragment: "abcd") == "")
        #expect(normalizeCandidateSdp("   ", usernameFragment: "abcd") == "   ")
    }

    @Test func isSrflxCandidateSdpTokenizesWhitespace() {
        // Middle of line.
        #expect(isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ srflx raddr 0.0.0.0 rport 0"))
        // End of line (previously missed by `" typ srflx "` substring check).
        #expect(isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ srflx"))
        // Trailing CRLF and mixed whitespace.
        #expect(isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ\tsrflx\r\n"))
        #expect(isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ   srflx  "))

        // Non-srflx types and false-positive token boundaries.
        #expect(!isSrflxCandidateSdp("candidate:1 1 udp 2122260223 192.0.2.1 50000 typ host"))
        #expect(!isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ relay"))
        #expect(!isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ prflx"))
        #expect(!isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 typ srflx2"))
        #expect(!isSrflxCandidateSdp("candidate:1 1 udp 1686052607 203.0.113.9 50000 mytyp srflx"))
        #expect(!isSrflxCandidateSdp("srflx typ"))
        #expect(!isSrflxCandidateSdp("typ"))
        #expect(!isSrflxCandidateSdp(""))
    }

    @Test(.timeLimit(.minutes(1))) func pendingRegistrySingleResumeAndCancellation() async throws {
        let registry = PendingContinuationRegistry()

        // Synchronous double-resume from a callback must settle once without trapping.
        let syncResult: String = try await registry.awaitThrowing { resolve in
            resolve(.success("first"))
            resolve(.success("second"))
            resolve(.failure(SdkFailure.description))
        }
        #expect(syncResult == "first")
        #expect(registry.pendingCount == 0)

        // Asynchronous double-resume must also settle once without trapping.
        let asyncResult: Int = await registry.awaitWithTimeout(
            timeoutMs: 30_000,
            fallback: { -1 }
        ) { resolve in
            DispatchQueue.global().async {
                resolve(42)
                resolve(99)
            }
        }
        #expect(asyncResult == 42)
        #expect(registry.pendingCount == 0)

        // Cancelling a pending task unblocks it with CancellationError and ignores a late callback.
        let started = Gate(target: 1)
        let lateBox = CallbackBox<Result<String, Error>>()
        let task = Task<String, Error> {
            try await registry.awaitThrowing { resolve in
                lateBox.store(resolve)
                started.arrive()
            }
        }
        await started.wait()
        #expect(registry.pendingCount == 1)
        task.cancel()

        do {
            _ = try await task.value
            Issue.record("expected CancellationError")
        } catch is CancellationError {
            // Expected.
        }
        #expect(registry.pendingCount == 0)

        // Late SDK callback after cancellation must be a safe no-op.
        lateBox.invoke(.success("too-late"))
        lateBox.invoke(.failure(SdkFailure.description))
    }

    @Test(.timeLimit(.minutes(1))) func pendingRegistryCloseUnblocksAllWithoutDoubleResume() async throws {
        let registry = PendingContinuationRegistry()
        let started = Gate(target: 2)
        let throwingCallback = CallbackBox<Result<String, Error>>()
        let statsCallback = CallbackBox<String>()

        let throwingTask = Task<String, Error> {
            try await registry.awaitThrowing { resolve in
                throwingCallback.store(resolve)
                started.arrive()
            }
        }
        let statsTask = Task<String, Never> {
            await registry.awaitWithTimeout(
                timeoutMs: 30_000,
                fallback: { "timeout" },
                onClose: { "empty-closed" }
            ) { resolve in
                statsCallback.store(resolve)
                started.arrive()
            }
        }

        await started.wait()
        #expect(registry.pendingCount == 2)

        // Closing immediately resumes every pending continuation.
        registry.close()
        registry.close() // Idempotent.
        #expect(registry.isClosed)
        #expect(registry.pendingCount == 0)

        do {
            _ = try await throwingTask.value
            Issue.record("expected SdkFailure.closed")
        } catch let err as SdkFailure {
            #expect(err == .closed)
        }
        let statsResult = await statsTask.value
        #expect(statsResult == "empty-closed")

        // Late callbacks firing after close must not double-resume or trap.
        throwingCallback.invoke(.success("late-sdp"))
        throwingCallback.invoke(.failure(SdkFailure.description))
        statsCallback.invoke("late-stats")
        statsCallback.invoke("late-stats-2")

        // Calls after close reject/fallback immediately without invoking `start`.
        let startCalledAfterClose = CallbackBox<Void>()
        do {
            let _: String = try await registry.awaitThrowing { _ in
                startCalledAfterClose.invoke(())
            }
            Issue.record("expected SdkFailure.closed after close")
        } catch let err as SdkFailure {
            #expect(err == .closed)
        }
        let closedStats = await registry.awaitWithTimeout(
            timeoutMs: 30_000,
            fallback: { "timeout" },
            onClose: { "empty-closed" }
        ) { _ in
            startCalledAfterClose.invoke(())
        }
        #expect(closedStats == "empty-closed")
        #expect(startCalledAfterClose.invocations == 0)
    }

    @Test(.timeLimit(.minutes(1))) func pendingRegistryStatsTimeoutUnblocksWithoutDoubleResume() async {
        let registry = PendingContinuationRegistry()
        let lateCallback = CallbackBox<String>()

        let timedOut = await registry.awaitWithTimeout(
            timeoutMs: 30,
            fallback: { "timed-out-fallback" },
            onClose: { "closed-fallback" }
        ) { resolve in
            lateCallback.store(resolve)
        }
        #expect(timedOut == "timed-out-fallback")
        #expect(registry.pendingCount == 0)

        // Late callback + close after timeout must not trap.
        lateCallback.invoke("late-report")
        registry.close()
        lateCallback.invoke("even-later-report")

        // Zero timeout returns fallback immediately without invoking start.
        let freshRegistry = PendingContinuationRegistry()
        let zeroStart = CallbackBox<Void>()
        let immediate = await freshRegistry.awaitWithTimeout(
            timeoutMs: 0,
            fallback: { "zero-timeout" }
        ) { _ in
            zeroStart.invoke(())
        }
        #expect(immediate == "zero-timeout")
        #expect(zeroStart.invocations == 0)
    }

    @Test func parseDirectStatsReportMarksSelectedCandidatePair() {
        let records: [DirectStatsRecord] = [
            DirectStatsRecord(id: "lc1", type: "local-candidate", values: ["candidateType": "host", "address": "192.0.2.1"]),
            DirectStatsRecord(id: "rc1", type: "remote-candidate", values: ["candidateType": "srflx", "address": "203.0.113.5"]),
            DirectStatsRecord(id: "lc2", type: "local-candidate", values: ["candidateType": "host", "address": "2001:db8::1"]),
            DirectStatsRecord(id: "rc2", type: "remote-candidate", values: ["candidateType": "host", "address": "2001:db8::2"]),
            DirectStatsRecord(id: "tr1", type: "transport", values: ["dtlsState": "connected", "selectedCandidatePairId": "cp1"]),
            DirectStatsRecord(id: "dc0", type: "data-channel", values: ["dataChannelIdentifier": NSNumber(value: 0), "state": "open"]),
            DirectStatsRecord(id: "cp1", type: "candidate-pair", values: [
                "localCandidateId": "lc1",
                "remoteCandidateId": "rc1",
                "nominated": NSNumber(value: true),
                "state": "succeeded",
                "requestsSent": NSNumber(value: 4),
                "responsesReceived": NSNumber(value: 4),
                "currentRoundTripTime": NSNumber(value: 0.015),
            ]),
            DirectStatsRecord(id: "cp2", type: "candidate-pair", values: [
                "localCandidateId": "lc2",
                "remoteCandidateId": "rc2",
                "nominated": NSNumber(value: false),
                "selected": NSNumber(value: false),
                "state": "waiting",
            ]),
        ]
        let report = parseDirectStatsReport(iceState: "connected", records: records)
        #expect(report.iceState == "connected")
        #expect(report.dtlsState == "connected")
        #expect(report.dcState == "open")
        #expect(report.pairs.count == 2)
        let selectedPairs = report.pairs.filter(\.selected)
        #expect(selectedPairs.count == 1)
        #expect(selectedPairs[0].localType == .host && selectedPairs[0].localFamily == .v4)
        #expect(selectedPairs[0].remoteType == .srflx && selectedPairs[0].remoteFamily == .v4)
        #expect(selectedPairs[0].nominated)
        #expect(selectedPairs[0].hasCurrentRtt_p && selectedPairs[0].currentRttSeconds == 0.015)

        // Fallback to pair-level `selected` boolean when transport omits `selectedCandidatePairId`.
        let fallback = parseDirectStatsReport(iceState: "connected", records: [
            DirectStatsRecord(id: "cp-fallback", type: "candidate-pair", values: [
                "selected": NSNumber(value: true),
                "state": "succeeded",
            ]),
        ])
        #expect(fallback.pairs.count == 1 && fallback.pairs[0].selected)
    }
}
