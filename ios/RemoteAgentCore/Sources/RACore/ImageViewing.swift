// What the image viewer says while fetching display copies and the names a
// picture leaves the app under. Collection, indexing, source captions, pixel
// dimensions, and display-copy availability live in Go clientcore.
import Foundation
import RAProto

/// Where a display copy stands while the viewer shows an image.
public enum BigImage: Equatable, Sendable {
    case loading
    case ready
    /// The event says there is no display copy.
    case notSynced
    case expired
    /// Never fetched and no connection to fetch it.
    case offline
    case failed(why: String)
    case corrupt(why: String)
    case retiredHistory
}

/// What the viewer writes over the picture for a state; nil while there is nothing to say.
public func viewerNote(_ big: BigImage, sync: PBSessionImageSyncState) -> String? {
    switch big {
    case .loading, .ready: return nil
    case .notSynced: return sync == .nameOnly ? L10n.imageIosNameOnly() : L10n.imageOriginalOnComputer()
    case .expired: return L10n.imageOriginalExpired()
    case .offline: return L10n.imageLoadConnected()
    case .failed(let why): return L10n.imageIosDownloadFailed(reason: why)
    case .corrupt(let why): return L10n.imageIosVerificationFailed(reason: why)
    case .retiredHistory: return L10n.errorsThisHistoryUsesAnOldEncryptionFormatAndCan()
    }
}

/// A tap on the note asks for the display copy again.
public func viewerCanRetry(_ big: BigImage) -> Bool {
    switch big {
    case .failed, .offline: return true
    default: return false
    }
}

/// How fetching a display copy ended, as the viewer's state; the encoded bytes and format when ready.
public func viewerOutcome(_ result: Result<PBSessionImageLoadedEffect, any Error>, online: Bool) -> (
    state: BigImage, data: Data?, format: PBImageFormat
) {
    switch result {
    case .success(let res):
        switch res.status {
        case .ok:
            return (.ready, res.data, res.format)
        case .expired:
            return (.expired, nil, .unspecified)
        case .missing:
            return (.notSynced, nil, .unspecified)
        case .bad:
            if res.retiredHistory { return (.retiredHistory, nil, .unspecified) }
            let msg = res.hasErrorText ? renderCoreText(res.errorText) : ""
            return (.corrupt(why: msg.isEmpty ? L10n.errorsInvalidCiphertextSignatureKeyOrContentVerificationFailed() : msg), nil, .unspecified)
        default:
            guard online else { return (.offline, nil, .unspecified) }
            let rendered = res.hasErrorText ? renderCoreText(res.errorText) : ""
            return (.failed(why: rendered.isEmpty ? L10n.connectionNoServer() : rendered), nil, .unspecified)
        }
    case .failure(let error):
        return (online ? .failed(why: errorText(error)) : .offline, nil, .unspecified)
    }
}
