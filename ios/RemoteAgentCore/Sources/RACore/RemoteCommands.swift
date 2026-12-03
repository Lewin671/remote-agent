import Foundation
import RAProto

/// A display copy fetched for viewing: its pixels, or why there are none.
public enum ImageResult: Equatable, Sendable {
    case loaded(PBImagePayload)
    /// Kept past its retention: only the preview in the event is left.
    case expired
    /// The server never had it.
    case missing
    /// The bytes are not the image they claim to be, or do not open.
    case corrupt(why: String)
    case retiredHistory
}

extension Remote {
    // --- images (fetched, decrypted, and validated in Go clientcore) ---

    public func image(_ sid: String, imageId: String) async throws -> ImageResult {
        guard !closed, !isClosedFlag else { throw CancellationError() }
        let cacheKey = "\(sid)/\(imageId)"
        let cachedEnvelope = await cache?.image(key: cacheKey)
        let res = try await fetchSessionImageViaCore(
            sessionId: sid,
            imageId: imageId,
            cachedEnvelope: cachedEnvelope,
            machineId: ""
        )
        switch res.status {
        case .ok:
            if !res.cacheEnvelopeBytes.isEmpty, !closed, !isClosedFlag {
                await cache?.putImage(key: cacheKey, envelope: res.cacheEnvelopeBytes)
            }
            var payload = PBImagePayload()
            payload.format = res.format
            payload.width = Int32(res.width)
            payload.height = Int32(res.height)
            payload.data = res.data
            return .loaded(payload)
        case .missing:
            return .missing
        case .expired:
            return .expired
        case .bad:
            if res.retiredHistory { return .retiredHistory }
            let msg = res.hasErrorText
                ? renderCoreText(res.errorText)
                : L10n.errorsInvalidCiphertextSignatureKeyOrContentVerificationFailed()
            return .corrupt(why: msg.isEmpty ? L10n.errorsInvalidCiphertextSignatureKeyOrContentVerificationFailed() : msg)
        default:
            let code = res.errorCode.isEmpty ? "unavailable" : res.errorCode
            let rendered = res.hasErrorText ? renderCoreText(res.errorText) : ""
            throw CommandError(
                code,
                rendered.isEmpty ? L10nMessage.connectionNoServer() : LocalizedMessage(raw: rendered)
            )
        }
    }
}
