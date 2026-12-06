import Foundation
import RAProto

extension Remote {
    // --- images (fetched, decrypted, and validated in Go clientcore) ---

    public func image(_ sid: String, imageId: String) async throws -> PBSessionImageLoadedEffect {
        guard !closed, !isClosedFlag else { throw CancellationError() }
        let cacheKey = "\(sid)/\(imageId)"
        let cachedEnvelope = await cache?.image(key: cacheKey)
        let res = try await fetchSessionImageViaCore(
            sessionId: sid,
            imageId: imageId,
            cachedEnvelope: cachedEnvelope,
            machineId: ""
        )
        if res.status == .ok, !res.cacheEnvelopeBytes.isEmpty, !closed, !isClosedFlag {
            await cache?.putImage(key: cacheKey, envelope: res.cacheEnvelopeBytes)
        }
        return res
    }
}
