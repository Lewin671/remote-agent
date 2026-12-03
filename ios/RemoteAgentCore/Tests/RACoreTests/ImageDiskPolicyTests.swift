import Foundation
import Testing

@testable import RACore

/// Android's core ImageDiskPolicyTest.
@Suite(.timeLimit(.minutes(2))) struct ImageDiskPolicyTests {
    private let fm = FileManager.default

    private func tempDir(_ name: String) throws -> URL {
        let dir = fm.temporaryDirectory.appendingPathComponent("\(name)-\(UUID().uuidString)", isDirectory: true)
        try fm.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }

    @Test func bytesCountFilesHoweverDeepAndNothingForNoFolder() throws {
        let dir = try tempDir("deep")
        defer { try? fm.removeItem(at: dir) }
        let sub = dir.appendingPathComponent("a/b", isDirectory: true)
        try fm.createDirectory(at: sub, withIntermediateDirectories: true)
        try Data(count: 5).write(to: sub.appendingPathComponent("x.img"))
        try Data(count: 3).write(to: dir.appendingPathComponent("y"))
        #expect(ImageDiskPolicy.bytes(dir) == 8)
        #expect(ImageDiskPolicy.bytes(dir.appendingPathComponent("none")) == 0)
    }
}
