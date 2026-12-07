import Observation
import RACore
import RAProto
import SwiftUI
import UIKit

/// Synchronizes local composer text with Core's `(text, textRevision)` without
/// rolling back in-flight keystrokes when a stale or echoed snapshot arrives.
/// Mirrors Android's `rememberDraftTextState`.
struct DraftTextSync: Equatable, Sendable {
    private(set) var text = ""
    private(set) var lastCoreText = ""
    private(set) var lastCoreRev: UInt64 = 0
    private var pendingEdits: [String] = []
    private var seeded = false

    mutating func seed(coreText: String, coreRevision: UInt64) {
        if seeded {
            reconcile(coreText: coreText, coreRevision: coreRevision)
            return
        }
        seeded = true
        lastCoreText = coreText
        lastCoreRev = coreRevision
        if pendingEdits.isEmpty {
            text = coreText
        }
    }

    @discardableResult
    mutating func applyLocalEdit(_ next: String) -> Bool {
        guard next != text else { return false }
        seeded = true
        text = next
        pendingEdits.append(next)
        return true
    }

    mutating func reconcile(coreText: String, coreRevision: UInt64) {
        if !seeded {
            seed(coreText: coreText, coreRevision: coreRevision)
            return
        }
        guard coreText != lastCoreText || coreRevision != lastCoreRev else { return }
        lastCoreText = coreText
        lastCoreRev = coreRevision
        if let idx = pendingEdits.firstIndex(of: coreText) {
            pendingEdits.removeFirst(idx + 1)
        } else {
            pendingEdits.removeAll()
            text = coreText
        }
    }
}

/// Serializes composer keystrokes to `CoreHost.setDraftText` in strict FIFO order
/// without spawning unordered per-keystroke tasks.
@MainActor
@Observable
final class DraftTextRelay {
    private(set) var pendingCount = 0
    @ObservationIgnored private var tail: Task<Void, Never>?

    func enqueue(_ action: @escaping @Sendable () async -> Void) {
        pendingCount += 1
        let prev = tail
        tail = Task { @MainActor [weak self] in
            if let prev { await prev.value }
            await action()
            if let self {
                self.pendingCount = max(0, self.pendingCount - 1)
            }
        }
    }

    func send(scope: PBDraftScope, text: String, host: CoreHost) {
        enqueue {
            await host.setDraftText(scope: scope, text: text)
        }
    }

    func flushAndRun(_ action: @escaping @Sendable () async -> Void) {
        let prev = tail
        tail = Task { @MainActor in
            if let prev { await prev.value }
            await action()
        }
    }

    func flush() async {
        while let current = tail {
            await current.value
            if tail == current { break }
        }
    }
}

/// Thin adapter passing Core's `PBAttachmentDraftView` and `CoreHost` / `ImageCenter`
/// to `AttachMenu` and `ImageStrip` for both session and new-session composers.
@MainActor
struct ComposerAttachments {
    let center: ImageCenter
    let host: CoreHost
    let scope: PBDraftScope
    let draft: PBAttachmentDraftView

    init(context: AccountContext, scope: PBDraftScope, draft: PBAttachmentDraftView) {
        self.center = ImageCenter.of(context)
        self.host = context.coreHost
        self.scope = scope
        self.draft = draft
    }

    var canSend: Bool { draft.canSend }

    var canAttach: Bool { draft.canAttach }

    var restoring: Bool { draft.restoring }

    var blocked: String? {
        guard !draft.canAttach, !draft.restoring, draft.hasAttachBlockedReason else { return nil }
        let s = draft.attachBlockedReason.rendered()
        return s.isEmpty ? nil : s
    }

    /// The computer accepts files: ＋ offers Files and the photo library includes videos.
    var filesOffered: Bool { draft.galleryAllowsVideo }

    var fileMetadataNotice: String {
        draft.hasFileMetadataNotice ? draft.fileMetadataNotice.rendered() : ""
    }

    /// Checking whether the clipboard has an image does not read it, so no system prompt appears yet.
    var clipboardHasImage: Bool { UIPasteboard.general.hasImages }

    func pick() { center.plus(scope: scope, draft: draft) }
    func pickLibrary() { center.library(scope: scope, draft: draft) }
    func pickFiles() { center.documents(scope: scope, draft: draft) }
    func paste() { center.paste(scope: scope) }

    func strip(focus: FocusState<Bool>.Binding? = nil) -> some View {
        ImageStrip(center: center, host: host, scope: scope, draft: draft, focus: focus)
            .imageDraftDebug(self)
    }
}
