import AVFoundation
import Foundation
import UIKit

/// Tracks background media/transport I/O tasks owned by `CoreHost` so account switches
/// and shutdown cancel every in-flight task deterministically.
struct CoreHostMediaRunner {
    private(set) var tasks: [UUID: Task<Void, Never>] = [:]

    var isEmpty: Bool { tasks.isEmpty }

    var activeTasks: [Task<Void, Never>] { Array(tasks.values) }

    mutating func register(id: UUID, task: Task<Void, Never>) {
        tasks[id] = task
    }

    mutating func finish(_ id: UUID) {
        tasks.removeValue(forKey: id)
    }

    mutating func cancelAll() {
        for task in tasks.values {
            task.cancel()
        }
        tasks.removeAll()
    }

    private static func loadVideoDuration(_ asset: AVURLAsset) async -> (seconds: Double, ms: Int64) {
        guard let duration = try? await asset.load(.duration) else { return (0, 0) }
        let seconds = CMTimeGetSeconds(duration)
        guard seconds.isFinite && seconds > 0 else { return (0, 0) }
        return (seconds, Int64((seconds * 1000).rounded()))
    }

    static func probeVideoDurationMs(at url: URL, securityScoped: Bool) async -> Int64 {
        let scoped = securityScoped ? url.startAccessingSecurityScopedResource() : false
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        return await loadVideoDuration(AVURLAsset(url: url)).ms
    }

    static func probeVideoMedia(at url: URL, securityScoped: Bool) async -> (durationMs: Int64, thumbJPEG: Data?) {
        let scoped = securityScoped ? url.startAccessingSecurityScopedResource() : false
        defer { if scoped { url.stopAccessingSecurityScopedResource() } }
        let asset = AVURLAsset(url: url)
        let (seconds, durationMs) = await loadVideoDuration(asset)
        let generator = AVAssetImageGenerator(asset: asset)
        generator.appliesPreferredTrackTransform = true
        generator.maximumSize = CGSize(width: 240, height: 240)
        let at = CMTime(seconds: min(0.5, max(0, seconds / 2)), preferredTimescale: 600)
        let frame = (try? await generator.image(at: at))?.image
        let jpeg = frame.flatMap { UIImage(cgImage: $0).jpegData(compressionQuality: 0.78) }
        return (durationMs, jpeg)
    }
}
