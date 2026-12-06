import Foundation

/// The repository root, found from this file: the vectors are shared with Go, TypeScript and Kotlin.
let repoRoot: URL = {
    var u = URL(fileURLWithPath: #filePath)
    // .../ios/RemoteAgentCore/Tests/RACoreTests/Fixtures.swift
    for _ in 0..<5 { u.deleteLastPathComponent() }
    return u
}()

func loadJSON(_ path: String) throws -> [String: Any] {
    let data = try Data(contentsOf: repoRoot.appendingPathComponent(path))
    return try JSONSerialization.jsonObject(with: data) as! [String: Any]
}

extension Dictionary where Key == String, Value == Any {
    func s(_ k: String) -> String { self[k] as! String }
    func o(_ k: String) -> [String: Any] { self[k] as! [String: Any] }
    func bytes(_ k: String) -> Data { Data(hex: s(k))! }
}

extension Data {
    init?(hex: String) {
        let s = Array(hex.utf8)
        guard s.count % 2 == 0 else { return nil }
        func nibble(_ c: UInt8) -> UInt8? {
            switch c {
            case 0x30...0x39: return c - 0x30
            case 0x61...0x66: return c - 0x61 + 10
            case 0x41...0x46: return c - 0x41 + 10
            default: return nil
            }
        }
        var out = [UInt8]()
        out.reserveCapacity(s.count / 2)
        for i in stride(from: 0, to: s.count, by: 2) {
            guard let hi = nibble(s[i]), let lo = nibble(s[i + 1]) else { return nil }
            out.append(hi << 4 | lo)
        }
        self.init(out)
    }
}
