// Platform media coordinator for the account in use:
//   - viewed images and event previews (decrypted in memory for the session viewer);
//   - async thumbnail and sharp-preview decoding from `PendingScope` local refs;
//   - OS picker / pasteboard presentation and ingestion into Core's
//     `DraftReserveSlots` / `DraftAddItems` / `DraftReleaseSlots` actions.
//
// Draft state, upload chunking/retries, capabilities, and outbox lifecycle live
// exclusively in Go clientcore (`PBAttachmentDraftView`, `CoreHost`).
import CoreTransferable
import ImageIO
import Observation
import RACore
import RAProto
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// A photo picked from the library, taken as the file the picker hands over: its size is known before any
/// of it is read, so one too large is refused without coming into memory.
struct PickedPhoto: Transferable, Sendable {
    let read: Result<Data, ImageTooLarge>

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .image) { received in
            do {
                return PickedPhoto(read: .success(try readPicked(received.file)))
            } catch let refused as ImageTooLarge {
                return PickedPhoto(read: .failure(refused))
            }
        }
    }
}

/// A display copy decrypted for the viewer: in memory only, for as long as the account is in use.
struct ViewedImage: @unchecked Sendable {
    let image: UIImage
    let bytes: Data
    let format: PBImageFormat
}

@MainActor
@Observable
final class ImageCenter {
    /// What ＋ is showing for a draft.
    enum Pick: Equatable {
        case choose
        case photos
        case attachments
        case documents
    }

    // MARK: One per account

    @ObservationIgnored private static var centers: [ObjectIdentifier: ImageCenter] = [:]

    @discardableResult
    static func install(remote: Remote, coreHost: CoreHost, pending: PendingScope, live: Bool = true) -> ImageCenter {
        centers[ObjectIdentifier(remote)]?.close()
        let center = ImageCenter(remote: remote, coreHost: coreHost, pending: pending, live: live)
        centers[ObjectIdentifier(remote)] = center
        return center
    }

    static func remove(_ remote: Remote) {
        centers.removeValue(forKey: ObjectIdentifier(remote))?.close()
    }

    /// Returns the account's installed center, or a closed inert center ONLY when `context` has
    /// already been unloaded (a SwiftUI view finishing its teardown layout pass). Looking up an
    /// active context before `ImageCenter.install` triggers `assertionFailure`.
    static func of(_ context: AccountContext) -> ImageCenter {
        if let c = centers[ObjectIdentifier(context.remote)] {
            return c
        }
        if !context.isUnloaded {
            assertionFailure("ImageCenter.install must be called before ImageCenter.of for an active AccountContext")
        }
        let inert = ImageCenter(remote: context.remote, coreHost: context.coreHost, pending: context.pendingStore, live: false)
        inert.close()
        return inert
    }

    // MARK: State

    @ObservationIgnored let remote: Remote
    @ObservationIgnored let coreHost: CoreHost
    @ObservationIgnored let pending: PendingScope
    @ObservationIgnored let live: Bool
    @ObservationIgnored private var closed = false

    /// Display copies decrypted while the session image viewer is open.
    @ObservationIgnored private let viewed = AccountCache<ViewedImage>(limit: 6)
    private var arrivals = 0
    @ObservationIgnored private let previews: NSCache<NSString, UIImage> = {
        let c = NSCache<NSString, UIImage>()
        c.countLimit = 60
        return c
    }()

    /// Bounded LRU cache of decoded thumbnails for Core's local attachment refs (`thumb_ref` / `prepared_ref`).
    static let maxLocalImages = 64
    /// Bounded negative cache so undecodable/missing/oversized blobs do not re-trigger reads on every SwiftUI render.
    static let maxFailedLocalRefs = 256
    /// Size cap for inline strip thumbnail decodes (normal `thumb_ref` is ~20 KiB; huge original blobs skip full decrypt here).
    static let maxThumbnailBlobBytes: Int64 = 8 * 1024 * 1024
    private var localImages: [String: UIImage] = [:]
    @ObservationIgnored private var localImageOrder: [String] = []
    @ObservationIgnored private var loadingRefs = Set<String>()
    @ObservationIgnored private var failedLocalRefs = Set<String>()
    @ObservationIgnored private var failedLocalRefOrder: [String] = []
    @ObservationIgnored private var loadTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored private var ingestTasks: [UUID: Task<Void, Never>] = [:]
    #if DEBUG
    @ObservationIgnored private var localImageLoadCount = 0
    #endif

    var picking: [String: Pick] = [:]

    private init(remote: Remote, coreHost: CoreHost, pending: PendingScope, live: Bool) {
        self.remote = remote
        self.coreHost = coreHost
        self.pending = pending
        self.live = live
        viewed.use(remote)
    }

    func handlers() -> CoreHost.AttachmentHandlers {
        CoreHost.AttachmentHandlers(
            onReleaseLocalRefs: { [weak self] refs in
                self?.evictLocalRefs(refs)
            },
            onClearAllLocal: { [weak self] in
                self?.clearLocalCache()
            }
        )
    }

    private func close() {
        closed = true
        for task in loadTasks.values { task.cancel() }
        loadTasks.removeAll()
        for task in ingestTasks.values { task.cancel() }
        ingestTasks.removeAll()
        loadingRefs.removeAll()
        failedLocalRefs.removeAll()
        failedLocalRefOrder.removeAll()
        localImages.removeAll()
        localImageOrder.removeAll()
        picking.removeAll()
        viewed.clear()
        previews.removeAllObjects()
    }

    private func evictLocalRefs(_ refs: [String]) {
        guard !refs.isEmpty else { return }
        let removed = Set(refs)
        for ref in refs {
            loadTasks.removeValue(forKey: ref)?.cancel()
            loadingRefs.remove(ref)
            failedLocalRefs.remove(ref)
            localImages.removeValue(forKey: ref)
        }
        localImageOrder.removeAll { removed.contains($0) }
        failedLocalRefOrder.removeAll { removed.contains($0) }
    }

    private func clearLocalCache() {
        for task in loadTasks.values { task.cancel() }
        loadTasks.removeAll()
        loadingRefs.removeAll()
        failedLocalRefs.removeAll()
        failedLocalRefOrder.removeAll()
        localImages.removeAll()
        localImageOrder.removeAll()
    }

    private func recordFailedLocalRef(_ ref: String) {
        guard failedLocalRefs.insert(ref).inserted else { return }
        failedLocalRefOrder.append(ref)
        while failedLocalRefOrder.count > Self.maxFailedLocalRefs {
            let evicted = failedLocalRefOrder.removeFirst()
            failedLocalRefs.remove(evicted)
        }
    }

    private func cacheLocalImage(_ image: UIImage, for ref: String) {
        failedLocalRefs.remove(ref)
        localImages[ref] = image
        if let idx = localImageOrder.firstIndex(of: ref) {
            localImageOrder.remove(at: idx)
        }
        localImageOrder.append(ref)
        while localImageOrder.count > Self.maxLocalImages {
            let evicted = localImageOrder.removeFirst()
            localImages.removeValue(forKey: evicted)
        }
    }

    #if DEBUG
    var localImageCacheCountForTesting: Int { localImages.count }
    var failedLocalRefCountForTesting: Int { failedLocalRefs.count }
    var localImageLoadCountForTesting: Int { localImageLoadCount }

    func drainLocalImageLoadsForTesting() async {
        while !loadTasks.isEmpty {
            let current = Array(loadTasks.values)
            for task in current {
                await task.value
            }
        }
    }

    func drainIngestTasksForTesting() async {
        while !ingestTasks.isEmpty {
            let current = Array(ingestTasks.values)
            for task in current {
                await task.value
            }
        }
    }

    func closeForTesting() {
        close()
    }
    #endif

    // MARK: Viewed images & timeline previews

    func viewedImage(_ key: String) -> ViewedImage? {
        _ = arrivals
        return viewed.get(remote, key: key)
    }

    func keepViewed(_ key: String, _ image: ViewedImage) {
        if closed { return }
        viewed.put(remote, key: key, value: image)
        arrivals += 1
    }

    func preview(imageID: String, displayName: String, data: Data) -> UIImage? {
        if data.isEmpty { return nil }
        let key = "\(imageID)/\(data.count)/\(displayName)" as NSString
        if let held = previews.object(forKey: key) { return held }
        guard let image = UIImage(data: data) else { return nil }
        if !closed { previews.setObject(image, forKey: key) }
        return image
    }

    // MARK: Local attachment thumbnails & sharp viewer decode

    private enum LocalThumbnailDecode: @unchecked Sendable {
        case image(UIImage)
        case transientFailure
        case permanentFailure
    }

    /// Returns a cached thumbnail for `ref` (`thumb_ref` or `prepared_ref`), or triggers an async decode.
    func localImage(for ref: String) -> UIImage? {
        guard !ref.isEmpty, !closed else { return nil }
        if let cached = localImages[ref] {
            if localImageOrder.last != ref, let idx = localImageOrder.firstIndex(of: ref) {
                localImageOrder.remove(at: idx)
                localImageOrder.append(ref)
            }
            return cached
        }
        guard !failedLocalRefs.contains(ref) else { return nil }
        guard loadingRefs.insert(ref).inserted else { return nil }
        #if DEBUG
        localImageLoadCount += 1
        #endif
        let store = pending
        let maxBytes = Self.maxThumbnailBlobBytes
        loadTasks[ref] = Task { [weak self] in
            let outcome: LocalThumbnailDecode = await Task.detached(priority: .userInitiated) {
                do {
                    let bytes = try store.readBlob(ref, maxBytes: maxBytes)
                    guard let cg = thumbnailImage(bytes, maxLong: 256) else {
                        return .permanentFailure
                    }
                    return .image(UIImage(cgImage: cg))
                } catch let v as VaultError where v.isLocked {
                    return .transientFailure
                } catch {
                    return .permanentFailure
                }
            }.value
            guard let self else { return }
            self.loadingRefs.remove(ref)
            self.loadTasks.removeValue(forKey: ref)
            guard !self.closed, !Task.isCancelled else { return }
            switch outcome {
            case .image(let decoded):
                self.cacheLocalImage(decoded, for: ref)
            case .permanentFailure:
                self.recordFailedLocalRef(ref)
            case .transientFailure:
                break
            }
        }
        return nil
    }

    /// Decodes a full-resolution (up to 2048px) preview from a local blob ref for `DraftImageViewer`.
    func loadSharpImage(for ref: String) async -> UIImage? {
        guard !ref.isEmpty, !closed else { return nil }
        let store = pending
        return await Task.detached(priority: .userInitiated) {
            guard let bytes = try? store.readBlob(ref) else { return nil }
            guard let source = CGImageSourceCreateWithData(bytes as CFData, nil),
                  let cg = CGImageSourceCreateThumbnailAtIndex(source, 0, [
                      kCGImageSourceCreateThumbnailFromImageAlways: true,
                      kCGImageSourceCreateThumbnailWithTransform: true,
                      kCGImageSourceThumbnailMaxPixelSize: 2048,
                  ] as CFDictionary)
            else { return nil }
            return UIImage(cgImage: cg)
        }.value
    }

    // MARK: Notices

    func say(_ scope: PBDraftScope, _ text: String) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !closed else { return }
        let host = coreHost
        Task { await host.showDraftNotice(scope: scope, text: trimmed) }
    }

    // MARK: Picker triggers

    func plus(scope: PBDraftScope, draft: PBAttachmentDraftView) {
        guard !draft.restoring else { return }
        let key = scope.debugKey
        if !draft.canAttach {
            if draft.hasAttachBlockedReason {
                say(scope, draft.attachBlockedReason.rendered())
            }
            return
        }
        if draft.galleryAllowsVideo {
            picking[key] = .attachments
            return
        }
        guard draft.canPickImages else {
            if draft.hasImagesPickBlockedReason {
                say(scope, draft.imagesPickBlockedReason.rendered())
            }
            return
        }
        ClipboardImageObserver.shared.refresh()
        picking[key] = ClipboardImageObserver.shared.hasImages ? .choose : .photos
    }

    func library(scope: PBDraftScope, draft: PBAttachmentDraftView, offerPaste: Bool = false) {
        guard !draft.restoring else { return }
        let key = scope.debugKey
        guard draft.canPickGallery else {
            if draft.hasGalleryBlockedReason {
                say(scope, draft.galleryBlockedReason.rendered())
            }
            return
        }
        if offerPaste { ClipboardImageObserver.shared.refresh() }
        picking[key] = (offerPaste && ClipboardImageObserver.shared.hasImages) ? .choose : .photos
    }

    func documents(scope: PBDraftScope, draft: PBAttachmentDraftView) {
        guard !draft.restoring else { return }
        let key = scope.debugKey
        guard draft.canPickFiles else {
            if draft.hasFilesPickBlockedReason {
                say(scope, draft.filesPickBlockedReason.rendered())
            }
            return
        }
        picking[key] = .documents
    }

    // MARK: Ingestion into Core (`ReserveSlots` -> `AddItems` / `ReleaseSlots`)

    private static func imageMimeType(for provider: NSItemProvider) -> String {
        for identifier in provider.registeredTypeIdentifiers {
            if let type = UTType(identifier), type.conforms(to: .image), let mime = type.preferredMIMEType {
                return mime
            }
        }
        return "image/jpeg"
    }

    private static func mimeType(for imageData: Data) -> String {
        switch detectFormat(imageData) {
        case .png: return "image/png"
        case .webp: return "image/webp"
        case .gif: return "image/gif"
        default: return "image/jpeg"
        }
    }

    private struct DraftIngestOutcome {
        var picked: [PBDraftPickedItem] = []
        var createdRefs: [String] = []
        var noticeText: String?
    }

    @discardableResult
    private func ingestDraftItems(
        scope: PBDraftScope,
        imageSlots: Int32,
        fileSlots: Int32,
        produce: @escaping @MainActor (
            _ store: PendingScope,
            _ host: CoreHost,
            _ isActive: @escaping @MainActor () -> Bool
        ) async -> DraftIngestOutcome
    ) -> Task<Void, Never>? {
        guard !closed else { return nil }
        let reservationID = newRequestId()
        let taskID = UUID()
        let store = pending
        let host = coreHost
        let task = Task { [weak self] in
            defer { self?.ingestTasks.removeValue(forKey: taskID) }
            guard let self, !self.closed, !Task.isCancelled else { return }
            await host.reserveDraftSlots(
                scope: scope,
                reservationID: reservationID,
                imageSlots: imageSlots,
                fileSlots: fileSlots
            )
            guard !self.closed, !Task.isCancelled else {
                await host.releaseDraftSlots(scope: scope, reservationID: reservationID)
                return
            }
            let outcome = await produce(store, host) { [weak self] in
                guard let self else { return false }
                return !self.closed && !Task.isCancelled
            }
            guard !self.closed, !Task.isCancelled else {
                store.releaseLocal(refs: outcome.createdRefs)
                await host.releaseDraftSlots(scope: scope, reservationID: reservationID)
                return
            }
            if outcome.picked.isEmpty {
                await host.releaseDraftSlots(scope: scope, reservationID: reservationID)
                if let notice = outcome.noticeText {
                    await host.showDraftNotice(scope: scope, text: notice)
                }
                return
            }
            await host.addDraftItems(scope: scope, reservationID: reservationID, items: outcome.picked)
            if let notice = outcome.noticeText {
                await host.showDraftNotice(scope: scope, text: notice)
            }
        }
        ingestTasks[taskID] = task
        return task
    }

    /// Adds raw image bytes (from debug signals or pasteboard data).
    @discardableResult
    func addImageData(scope: PBDraftScope, _ dataList: [Data]) -> Task<Void, Never>? {
        guard !dataList.isEmpty, !closed else { return nil }
        return ingestDraftItems(scope: scope, imageSlots: Int32(dataList.count), fileSlots: 0) { store, _, isActive in
            var outcome = DraftIngestOutcome()
            var firstError: Error?
            for data in dataList {
                guard isActive() else { break }
                do {
                    let ref = try await Task.detached(priority: .userInitiated) {
                        try Task.checkCancellation()
                        return try store.storeBlob(data, prefix: "src")
                    }.value
                    outcome.createdRefs.append(ref)
                    outcome.picked.append(.with {
                        $0.candidate = .with {
                            $0.mimeType = Self.mimeType(for: data)
                            $0.sizeBytes = Int64(data.count)
                            $0.forceFile = false
                        }
                        $0.sourceRef = ref
                        $0.hasOriginalSource_p = true
                    })
                } catch {
                    if firstError == nil { firstError = error }
                }
            }
            if let firstError { outcome.noticeText = errorText(firstError) }
            return outcome
        }
    }

    /// Imports mixed photos and videos from `PHPicker` (`force_file = false`).
    @discardableResult
    func addLibraryItems(scope: PBDraftScope, _ providers: [NSItemProvider]) -> Task<Void, Never>? {
        guard !providers.isEmpty, !closed else { return nil }
        let videoCount = providers.filter { $0.hasItemConformingToTypeIdentifier(UTType.movie.identifier) }.count
        let imageCount = providers.count - videoCount
        return ingestDraftItems(scope: scope, imageSlots: Int32(imageCount), fileSlots: Int32(videoCount)) { store, host, isActive in
            let coreMaxFileBytes: Int64 = videoCount > 0 ? await host.maxFileBytes(for: scope) : 0
            var outcome = DraftIngestOutcome()
            var copyFailed = false
            var firstError: Error?
            for provider in providers {
                guard isActive() else { break }
                if provider.hasItemConformingToTypeIdentifier(UTType.movie.identifier) {
                    do {
                        let staged: StagedLibraryVideo = try await withCheckedThrowingContinuation { done in
                            _ = provider.loadFileRepresentation(forTypeIdentifier: UTType.movie.identifier) { url, error in
                                guard let url else {
                                    done.resume(throwing: error ?? AttachmentFileIOError(.sourceMissing))
                                    return
                                }
                                done.resume(with: Result {
                                    try LibraryVideos.stage(url, maxBytes: coreMaxFileBytes)
                                })
                            }
                        }
                        switch staged {
                        case .rejectedCandidate(let info):
                            guard isActive() else { break }
                            // Hand the oversized/directory candidate straight to Core without copying or encrypting bytes.
                            outcome.picked.append(.with {
                                $0.candidate = info.candidate(forceFile: false)
                                $0.sourceRef = ""
                            })
                        case .copied(let info, let copiedURL):
                            defer { LibraryVideos.discard(copiedURL) }
                            guard isActive() else { break }
                            let (ref, thumbRef, durationMs) = try await Task.detached(priority: .userInitiated) {
                                try Task.checkCancellation()
                                let media = await CoreHost.probeVideoMedia(at: copiedURL, securityScoped: false)
                                try Task.checkCancellation()
                                let ref = try store.storeBlob(from: copiedURL, prefix: "vid")
                                let thumbRef = media.thumbJPEG.flatMap { try? store.storeBlob($0, prefix: "thumb") } ?? ""
                                return (ref, thumbRef, media.durationMs)
                            }.value
                            outcome.createdRefs.append(ref)
                            if !thumbRef.isEmpty { outcome.createdRefs.append(thumbRef) }
                            outcome.picked.append(.with {
                                $0.candidate = info.candidate(forceFile: false)
                                $0.sourceRef = ref
                                $0.thumbRef = thumbRef
                                if durationMs > 0 {
                                    $0.hasDuration_p = true
                                    $0.durationMs = durationMs
                                }
                            })
                        }
                    } catch {
                        copyFailed = true
                        if firstError == nil { firstError = error }
                    }
                } else {
                    do {
                        let photo: PickedPhoto = try await withCheckedThrowingContinuation { done in
                            _ = provider.loadTransferable(type: PickedPhoto.self) { done.resume(with: $0) }
                        }
                        guard isActive() else { break }
                        let data = try photo.read.get()
                        let ref = try await Task.detached(priority: .userInitiated) {
                            try Task.checkCancellation()
                            return try store.storeBlob(data, prefix: "src")
                        }.value
                        outcome.createdRefs.append(ref)
                        let suggestedName = provider.suggestedName ?? ""
                        let mime = Self.imageMimeType(for: provider)
                        outcome.picked.append(.with {
                            $0.candidate = .with {
                                $0.name = suggestedName
                                $0.mimeType = mime
                                $0.sizeBytes = Int64(data.count)
                                $0.forceFile = false
                            }
                            $0.sourceRef = ref
                            $0.hasOriginalSource_p = true
                        })
                    } catch {
                        if firstError == nil { firstError = error }
                    }
                }
            }
            if copyFailed {
                outcome.noticeText = L10n.imageIosCannotReadThisVideoSelectItAgain()
            } else if let firstError {
                outcome.noticeText = errorText(firstError)
            }
            return outcome
        }
    }

    /// Imports documents from `UIDocumentPicker` (`force_file = true`).
    @discardableResult
    func addFiles(scope: PBDraftScope, _ urls: [URL]) -> Task<Void, Never>? {
        guard !urls.isEmpty, !closed else { return nil }
        return ingestDraftItems(scope: scope, imageSlots: 0, fileSlots: Int32(urls.count)) { store, _, isActive in
            var outcome = DraftIngestOutcome()
            var firstError: Error?
            for url in urls {
                guard isActive() else { break }
                do {
                    let item: (candidate: PBAttachmentCandidateInput, ref: String) = try await Task.detached(priority: .userInitiated) {
                        try Task.checkCancellation()
                        let info = try PickedFile.inspect(url: url)
                        if info.isDirectory {
                            return (info.candidate(forceFile: true), "")
                        }
                        guard let bookmark = info.bookmark else {
                            throw AttachmentFileIOError(.sourceMissing)
                        }
                        let ref = try store.storeBookmark(bookmark)
                        return (info.candidate(forceFile: true), ref)
                    }.value
                    if !item.ref.isEmpty { outcome.createdRefs.append(item.ref) }
                    outcome.picked.append(.with {
                        $0.candidate = item.candidate
                        $0.sourceRef = item.ref
                    })
                } catch {
                    if firstError == nil { firstError = error }
                }
            }
            if let firstError { outcome.noticeText = errorText(firstError) }
            return outcome
        }
    }

    /// Picks candidate image UTIs registered on `provider` (concrete types first, then `public.image`)
    /// because `UIPasteboard` item providers register concrete types (`public.jpeg`, `public.png`, …)
    /// and reject `loadFileRepresentation(forTypeIdentifier: "public.image")`.
    static func imageTypeIdentifiers(for provider: NSItemProvider) -> [String] {
        var ids: [String] = []
        for id in provider.registeredTypeIdentifiers {
            if let type = UTType(id), type.conforms(to: .image), !ids.contains(id) {
                ids.append(id)
            }
        }
        if !ids.contains(UTType.image.identifier) {
            ids.append(UTType.image.identifier)
        }
        return ids
    }

    /// Loads one image `NSItemProvider` via `loadFileRepresentation` + `readPicked` so oversized clipboard
    /// images are refused by size before reading bytes into memory. Falls back to `loadDataRepresentation`
    /// only when the provider cannot serve a file representation for its concrete image UTI.
    static func loadBoundedImageData(from provider: NSItemProvider) async throws -> Data {
        let typeIDs = imageTypeIdentifiers(for: provider)
        var lastError: Error?
        for typeID in typeIDs {
            do {
                return try await withCheckedThrowingContinuation { done in
                    _ = provider.loadFileRepresentation(forTypeIdentifier: typeID) { url, error in
                        guard let url else {
                            done.resume(throwing: error ?? AttachmentFileIOError(.decode))
                            return
                        }
                        done.resume(with: Result { try readPicked(url) })
                    }
                }
            } catch let tooLarge as ImageTooLarge {
                throw tooLarge
            } catch {
                lastError = error
            }
        }
        for typeID in typeIDs {
            do {
                let data: Data = try await withCheckedThrowingContinuation { done in
                    _ = provider.loadDataRepresentation(forTypeIdentifier: typeID) { d, error in
                        if let d {
                            done.resume(returning: d)
                        } else {
                            done.resume(throwing: error ?? AttachmentFileIOError(.decode))
                        }
                    }
                }
                try checkSourceReadLimit(bytes: Int64(data.count), original: false, maxSourceReadBytes: maxPickerReadBytes)
                return data
            } catch let tooLarge as ImageTooLarge {
                throw tooLarge
            } catch {
                lastError = error
            }
        }
        throw lastError ?? AttachmentFileIOError(.decode)
    }

    /// Pastes images from the system clipboard.
    @discardableResult
    func paste(scope: PBDraftScope) -> Task<Void, Never>? {
        guard !closed else { return nil }
        let providers = UIPasteboard.general.itemProviders.filter {
            $0.hasItemConformingToTypeIdentifier(UTType.image.identifier)
        }
        guard !providers.isEmpty else {
            say(scope, L10n.attachmentIosClipboardEmpty())
            return nil
        }
        return ingestDraftItems(scope: scope, imageSlots: Int32(providers.count), fileSlots: 0) { store, _, isActive in
            var outcome = DraftIngestOutcome()
            var firstError: Error?
            for provider in providers {
                guard isActive() else { break }
                do {
                    let data = try await Self.loadBoundedImageData(from: provider)
                    guard isActive() else { break }
                    let ref = try await Task.detached(priority: .userInitiated) {
                        try Task.checkCancellation()
                        return try store.storeBlob(data, prefix: "src")
                    }.value
                    outcome.createdRefs.append(ref)
                    let suggestedName = provider.suggestedName ?? ""
                    let mime = Self.imageMimeType(for: provider)
                    outcome.picked.append(.with {
                        $0.candidate = .with {
                            $0.name = suggestedName
                            $0.mimeType = mime
                            $0.sizeBytes = Int64(data.count)
                            $0.forceFile = false
                        }
                        $0.sourceRef = ref
                        $0.hasOriginalSource_p = true
                    })
                } catch {
                    if firstError == nil { firstError = error }
                }
            }
            if let firstError { outcome.noticeText = errorText(firstError) }
            return outcome
        }
    }
}

/// Result of inspecting a picked library movie before deciding whether to copy and encrypt it.
enum StagedLibraryVideo: Sendable {
    /// Video exceeds Core's `maxFileBytes` (or is a directory); pass candidate straight to Core to reject without copying bytes.
    case rejectedCandidate(PickedFileInspection)
    /// Video is within Core's limit and copied into transient staging for duration probe + streaming encryption.
    case copied(PickedFileInspection, URL)
}

/// Transient staging folder for `PHPicker` movie transfers before they are copied into `PendingStore`.
/// Cleared on app startup and logout so interrupted transfers never leave plaintext videos behind.
enum LibraryVideos {
    static let root = FileManager.default.temporaryDirectory.appendingPathComponent("library-videos", isDirectory: true)

    /// Inspects `file` in place first; only copies into `root` when within Core's `maxBytes` limit.
    static func stage(_ file: URL, maxBytes: Int64, root: URL = root) throws -> StagedLibraryVideo {
        let info = try PickedFile.inspect(url: file)
        if info.isDirectory || (maxBytes > 0 && info.sizeBytes > maxBytes) {
            return .rejectedCandidate(info)
        }
        return .copied(info, try copy(file, root: root))
    }

    static func copy(_ file: URL, root: URL = root) throws -> URL {
        let folder = root.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let copy = folder.appendingPathComponent(file.lastPathComponent)
        do { try FileManager.default.copyItem(at: file, to: copy) } catch {
            try? FileManager.default.removeItem(at: folder)
            throw error
        }
        return copy
    }

    static func discard(_ url: URL, root: URL = root) {
        let folder = url.standardizedFileURL.resolvingSymlinksInPath().deletingLastPathComponent()
        let base = root.standardizedFileURL.resolvingSymlinksInPath()
        guard folder.deletingLastPathComponent().path == base.path else { return }
        try? FileManager.default.removeItem(at: folder)
    }

    static func discardAll(root: URL = root) {
        try? FileManager.default.removeItem(at: root)
    }
}
