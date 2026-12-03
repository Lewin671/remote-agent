import Foundation

/// File-only rules, shared by the encrypted stores on the phone and tested without it.
public enum ImageDiskPolicy {
    public static let draftLimit: Int64 = 256 * 1024 * 1024
    public static let defaultLimit: Int64 = 150 * 1024 * 1024

    private static let keys: Set<URLResourceKey> = [.isRegularFileKey, .fileSizeKey]

    private static func isFile(_ u: URL) -> Bool { (try? u.resourceValues(forKeys: keys))?.isRegularFile == true }

    /// A file's size, 0 when there is none.
    private static func length(_ u: URL) -> Int64 { Int64((try? u.resourceValues(forKeys: keys))?.fileSize ?? 0) }

    /// The bytes of every file under `dir`, however deep.
    public static func bytes(_ dir: URL) -> Int64 {
        guard let walk = FileManager.default.enumerator(at: dir, includingPropertiesForKeys: Array(keys)) else { return 0 }
        var total: Int64 = 0
        for case let u as URL in walk where isFile(u) { total += length(u) }
        return total
    }
}
