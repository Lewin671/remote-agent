import Foundation
import RACore
import RAProto
import Testing

@testable import RemoteAgent

@MainActor
@Suite struct ImageStorageModelTests {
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
        let model = ImageStorageModel(files: .stores(cache: store, pending: pending()))
        await model.load()
        #expect(model.pending == 0 && model.cache == 0 && model.error.isEmpty)
        try store.close()
    }

    @Test func withoutAnOpenCacheThereIsNothingToCountOrClear() async {
        let model = ImageStorageModel(files: .stores(cache: nil, pending: pending()))
        await model.load()
        #expect(model.pending == 0 && model.cache == 0)
        await model.clear()
        #expect(model.error.isEmpty && !model.clearing)
    }

    @Test func itCountsAndClearsThroughTheStoreItself() async throws {
        defer { try? FileManager.default.removeItem(at: root) }
        let store = try cache()
        await store.putImage(key: "s1/a", envelope: Data(count: 3000))
        await store.putImage(key: "s1/b", envelope: Data(count: 2000))
        #expect(store.imageBytes == 5000)
        let model = ImageStorageModel(files: .stores(cache: store, pending: pending()))
        await model.load()
        #expect(model.cache == 5000)

        await model.clear()
        #expect(model.cache == 0 && !model.clearing && model.error.isEmpty)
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
        let model = ImageStorageModel(files: .stores(cache: store, pending: waiting))
        await model.load()
        #expect(model.cache == 4096)
        let pendingBefore = try #require(model.pending)
        #expect(pendingBefore >= 1234)
        await model.clear()
        #expect(model.cache == 0)
        #expect(model.pending == pendingBefore)
        #expect(waiting.read(opID: 2, bucket: .draft, key: "draft:session:s1").data.count == 1234)
        try store.close()
    }

    @Test func aClearThatFailsSaysSoAndReadsAgain() async {
        struct Refused: LocalizedError { var errorDescription: String? { "磁盘只读" } }
        let model = ImageStorageModel(files: LocalImageFiles(pendingUsed: { 1 }, cacheUsed: { 77 }, clearCache: { throw Refused() }))
        await model.load()
        await model.clear()
        #expect(model.error.contains("磁盘只读"))
        #expect(model.cache == 77 && !model.clearing)
    }

    @Test func totalBytesIncludesReceivedSharedFiles() async {
        let model = ImageStorageModel(files: LocalImageFiles(
            pendingUsed: { 100 },
            cacheUsed: { 200 },
            clearCache: {},
            receivedUsed: { 50_000_000 }
        ))
        #expect(model.totalBytes == nil)
        await model.load()
        #expect(model.totalBytes == 50_000_300)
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
