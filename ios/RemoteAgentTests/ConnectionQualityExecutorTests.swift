import Foundation
import os
import RACore
import RAProto
@testable import RemoteAgent
import Testing

@Suite struct ConnectionQualityExecutorTests {
    @Test func defaultFileLivesInAppDiagnosticsContainer() {
        let files = ConnectionQualityFiles()
        let expectedDir = URL(fileURLWithPath: NSHomeDirectory(), isDirectory: true)
            .appendingPathComponent("Library/Application Support/Diagnostics", isDirectory: true)
        #expect(files.directory.standardizedFileURL == expectedDir.standardizedFileURL)
        #expect(files.directory.standardizedFileURL == ChatStallFiles().directory.standardizedFileURL)
        #expect(files.fileURL.lastPathComponent == "connection-quality.json")
    }

    @Test func saveLoadDeleteAndFileAttributes() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("ra-cq-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let files = ConnectionQualityFiles(directory: root)

        #expect(files.load().isEmpty)

        let first = Data("{\"v\":1,\"days\":[{\"d\":20792}]}".utf8)
        try files.save(first)
        #expect(files.load() == first)
        #expect(try files.directory.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup == true)
        #expect(try files.fileURL.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup == true)
        #if os(iOS)
        for url in [files.directory, files.fileURL] {
            let protection = try FileManager.default.attributesOfItem(atPath: url.path)[.protectionKey] as? FileProtectionType
            #if targetEnvironment(simulator)
            #expect(protection == nil || protection == .completeUntilFirstUserAuthentication)
            #else
            #expect(protection == .completeUntilFirstUserAuthentication)
            #endif
        }
        #endif

        let second = Data("{\"v\":1,\"days\":[{\"d\":20793}]}".utf8)
        try files.save(second)
        #expect(files.load() == second)

        try files.delete()
        #expect(!FileManager.default.fileExists(atPath: files.fileURL.path))
        #expect(files.load().isEmpty)

        // Second delete is idempotent.
        try files.delete()
    }

    @Test func coreHostHandlesLoadSaveDeleteAndReadFailureReply() async throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("ra-cq-host-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let files = ConnectionQualityFiles(directory: root)
        let screens = await MainActor.run { CoreScreens() }
        let suite = "cq-host-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            defaults: defaults,
            connQualityFiles: files
        )
        try await withAsyncCleanup({
            await host.setDebugEventObserver(nil)
            await host.closeAsync()
        }) {
            let loadedPayloads = OSAllocatedUnfairLock<[Data]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .settings(let s)? = ev.domain, case .connectionQualityLoaded(let loaded)? = s.event {
                    loadedPayloads.withLock { $0.append(loaded.payload) }
                }
            }

            func storeEffect(op: UInt32, payload: Data = Data()) -> PBCoreEffect {
                .with {
                    $0.storage.connectionQualityStore = .with {
                        $0.op = op
                        $0.payload = payload
                    }
                }
            }

            // 1. LOAD on missing file replies with empty payload.
            await host.processEffectBatchForTesting([storeEffect(op: 1)])
            #expect(loadedPayloads.withLock { $0 } == [Data()])

            // 2. SAVE persists payload, subsequent LOAD replies with exact bytes.
            let sample = Data("{\"v\":1,\"days\":[]}".utf8)
            await host.processEffectBatchForTesting([storeEffect(op: 2, payload: sample)])
            #expect(try Data(contentsOf: files.fileURL) == sample)
            await host.processEffectBatchForTesting([storeEffect(op: 1)])
            #expect(loadedPayloads.withLock { $0 } == [Data(), sample])

            // 3. DELETE removes file, subsequent LOAD replies empty.
            await host.processEffectBatchForTesting([storeEffect(op: 3)])
            #expect(!FileManager.default.fileExists(atPath: files.fileURL.path))
            await host.processEffectBatchForTesting([storeEffect(op: 1)])
            #expect(loadedPayloads.withLock { $0 } == [Data(), sample, Data()])

            // 4. Read failure (path is a directory) still replies with empty payload.
            try FileManager.default.createDirectory(at: files.fileURL, withIntermediateDirectories: true)
            await host.processEffectBatchForTesting([storeEffect(op: 1)])
            #expect(loadedPayloads.withLock { $0 } == [Data(), sample, Data(), Data()])
        }
    }

    @Test func formatConnectionQualitySummaryJoinsRenderedGroups() {
        let groups: [PBDiagGroupView] = [
            .with {
                $0.titleText = .with { $0.literal = "Window" }
                $0.rows = [
                    .with {
                        $0.labelText = .with { $0.literal = "Drops" }
                        $0.valueText = .with { $0.literal = "2" }
                    },
                    .with {
                        $0.labelText = .with { $0.literal = "Direct" }
                        $0.valueText = .with { $0.literal = "8/10" }
                    },
                ]
            }
        ]
        #expect(formatConnectionQualitySummary(groups) == "Window\nDrops: 2\nDirect: 8/10")
        #expect(formatConnectionQualitySummary([]) == "")
    }
}
