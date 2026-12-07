import Foundation
import RACore
import RAProto
import Testing

@testable import RemoteAgent

@MainActor
@Suite struct LocalImageFilesTests {
    private let root = FileManager.default.temporaryDirectory.appending(path: "ra-settings-\(UUID().uuidString)", directoryHint: .isDirectory)
    private let account = Account(
        server: "http://127.0.0.1:1", deviceId: "00112233445566778899aabbccddeeff")

    private func cache() throws -> CipherStore {
        try CipherStore.open(root: root.appending(path: "cache"), account: CipherStore.accountKey(server: account.server, deviceId: account.deviceId))
    }

    private func pending() -> PendingStore {
        PendingStore(
            directory: root.appending(path: "pending"),
            vault: Vault(service: "io.github.lewin671.remoteagent.tests.\(UUID().uuidString)")
        )
    }

    @Test func nothingStoredIsZeroNotAnError() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let store = try cache()
        let files = LocalImageFiles.stores(cache: store, pending: pending())
        #expect(files.pendingUsed() == 0 && files.cacheUsed() == 0)
        try store.close()
    }

    @Test func withoutAnOpenCacheThereIsNothingToCountOrClear() async throws {
        let files = LocalImageFiles.stores(cache: nil, pending: pending())
        #expect(files.pendingUsed() == 0 && files.cacheUsed() == 0)
        try files.clearCache()
    }

    @Test func itCountsAndClearsThroughTheStoreItself() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let store = try cache()
        await store.putImage(key: "s1/a", envelope: Data(count: 3000))
        await store.putImage(key: "s1/b", envelope: Data(count: 2000))
        #expect(store.imageBytes == 5000)
        let files = LocalImageFiles.stores(cache: store, pending: pending())
        #expect(files.cacheUsed() == 5000)

        try files.clearCache()
        #expect(files.cacheUsed() == 0)
        #expect(store.imageBytes == 0)
        // The store goes on working: a cleared image is simply not there, and a new one is kept.
        #expect(await store.image(key: "s1/a") == nil)
        await store.putImage(key: "s1/c", envelope: Data(count: 100))
        #expect(await store.image(key: "s1/c")?.count == 100)
        try store.close()
    }

    @Test func clearingKeepsTheImagesWaitingToBeSent() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let store = try cache()
        await store.putImage(key: "s1/one", envelope: Data(count: 4096))
        let waiting = pending()
        defer { try? waiting.clearAll() }
        let written = waiting.write(opID: 1, bucket: .draft, key: "draft:session:s1", data: Data(count: 1234))
        #expect(written.ok)
        let files = LocalImageFiles.stores(cache: store, pending: waiting)
        #expect(files.cacheUsed() == 4096)
        let pendingBefore = files.pendingUsed()
        #expect(pendingBefore >= 1234)
        try files.clearCache()
        #expect(files.cacheUsed() == 0)
        #expect(files.pendingUsed() == pendingBefore)
        #expect(waiting.read(opID: 2, bucket: .draft, key: "draft:session:s1").data.count == 1234)
        try store.close()
    }
}

@Suite struct ClientIconTests {
    @Test func aClientIsDrawnAsWhatItIs() {
        #expect(clientIcon(kind: .browser) == "globe")
        #expect(clientIcon(kind: .tablet) == "ipad")
        #expect(clientIcon(kind: .desktop) == "laptopcomputer")
        #expect(clientIcon(kind: .phone) == "iphone")
        #expect(clientIcon(kind: .unspecified) == "iphone")
    }
}
