import Foundation
import Testing
@testable import RACore

@Suite(.timeLimit(.minutes(2))) struct LinkStreamTests {
    private static let parkedSleep: Sleeper = { _ in
        try await Task.sleep(for: .seconds(3600))
    }

    @Test func closedLinkDisposesAStreamRegisteredAfterSuspendedOpening() throws {
        let path = RelayPath(origin: try RelayOrigin(server: "https://example.com"), http: HTTP(), sleep: Self.parkedSleep)
        let link = Link(relay: path)
        let stopped = Counter(), notified = Counter()
        link.closeStreams()
        let stream = link.openStream(stop: { _ in stopped.increment() }, onClose: { _ in notified.increment() })
        #expect(stopped.value == 1)
        stream.end("late callback")
        link.closeStreams()
        #expect(stopped.value == 1)
        #expect(notified.value == 0)
    }

    @Test func physicalPathEndingDoesNotOwnProductClose() async throws {
        let server = try StreamBlackhole(firstClose: 1000)
        defer { server.close() }
        let path = RelayPath(origin: try RelayOrigin(server: server.url), http: HTTP(), sleep: Self.parkedSleep)
        let link = Link(relay: path)
        let closed = Counter(), stopped = Counter()
        let stream = link.openStream(stop: { _ in stopped.increment() }, onClose: { _ in closed.increment() })
        let socket = path.openStream("/v1/term", hello: Data("opaque".utf8))
        await #expect(throws: (any Error).self) { try await socket.receive() }
        #expect(await socket.ended().closeCode == 1000)
        #expect(closed.value == 0)
        stream.end("closed")
        stream.end("late callback")
        #expect(closed.value == 1)
        #expect(stopped.value == 1)
    }
}
