import Foundation
import RAProto
import Testing
@testable import RACore

extension ServerTests {
    @Test func retiredCachedEventAndImageKeepTheirError() async throws {
        try await World.run(setUp: { w in
            try await w.daemon.putMachine("fixture-machine")
            try await w.daemon.putSession("s1", session("/fixture", "current session"))
        }) { w in
            let cache = MemoryCache()
            var header = PBHeader(); header.version = 1; header.kind = .event
            var event = PBStoredEvent(); event.seq = 1; event.envelope.header = try header.serializedData()
            await cache.putEvents(sessionId: "s1", rows: [CachedEventRow(seq: 1, raw: try event.serializedData())])
            header.kind = .image
            var image = PBEnvelope(); image.header = try header.serializedData()
            await cache.putImage(key: "s1/retired", envelope: try image.serializedData())
            let r = try await w.client(cache: cache)
            try await r.hydrateExecutorState()
            let events = await r.executeCacheRead(PBCoreCacheReadEffect.with {
                $0.events = .with { $0.opID = 1; $0.sessionID = "s1"; $0.limit = 50 }
            }).lifecycle.cacheEventsLoaded
            #expect(events.rawEvents.count == 1)
            #expect(cache.allEvents(sessionId: "s1").count == 1)
            let retired = try await r.image("s1", imageId: "retired")
            #expect(retired.status == .bad && retired.retiredHistory)
        }
    }
}
