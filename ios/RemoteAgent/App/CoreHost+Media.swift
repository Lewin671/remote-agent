import AVFoundation
import CryptoKit
import Foundation
import RACore
import RAProto
import UIKit

/// Process-wide single FIFO queue serializing all shared-file disk operations across
/// CoreHost lifetimes (e.g., logout ClearAll followed by a new account's ScanLocal).
final class SharedFileStorageQueue: Sendable {
    static let shared = SharedFileStorageQueue()

    private let queue = PriorityEscalatingSerialQueue()

    var hasPending: Bool { queue.hasPending }

    func enqueue(_ op: @escaping @Sendable () async -> Void) {
        queue.enqueue(op)
    }

    /// Waits until all queued operations and any follow-up operations synchronously
    /// enqueued during their completion callbacks have finished.
    func drain() async {
        await queue.drain()
    }

    #if DEBUG
    func setOnDrainWaitForTesting(_ hook: (@Sendable () -> Void)?) {
        queue.setOnDrainWaitForTesting(hook)
    }
    #endif
}

/// Process-wide single FIFO queue serializing all draft/outbox storage and local-ref
/// release operations across CoreHost lifetimes (e.g., logout ClearAll followed by a
/// new account's startup DraftStorageList).
final class DraftStorageQueue: Sendable {
    static let shared = DraftStorageQueue()

    private let queue = PriorityEscalatingSerialQueue()

    var hasPending: Bool { queue.hasPending }

    func enqueue(_ op: @escaping @Sendable () async -> Void) {
        queue.enqueue(op)
    }

    /// Waits until all queued operations and any follow-up operations synchronously
    /// enqueued during their completion callbacks (such as coalesced `dirtyWrite`
    /// flushes or post-write deletes/releases) have finished.
    func drain() async {
        await queue.drain()
    }

    #if DEBUG
    func setOnDrainWaitForTesting(_ hook: (@Sendable () -> Void)?) {
        queue.setOnDrainWaitForTesting(hook)
    }
    #endif
}

extension CoreHost {
    struct SharedFileHandlers: Sendable {
        var onCompleted: @MainActor @Sendable (PBSharedFileCompletedEffect) -> Void = { _ in }
        var onClearThumbnail: @MainActor @Sendable (SharedFileKey) -> Void = { _ in }
        var onClearSessionThumbnails: @MainActor @Sendable (String) -> Void = { _ in }
        var onClearAllThumbnails: @MainActor @Sendable () -> Void = {}
    }

    struct AttachmentHandlers: Sendable {
        var onReleaseLocalRefs: @MainActor @Sendable ([String]) -> Void = { _ in }
        var onClearAllLocal: @MainActor @Sendable () -> Void = {}
    }

    /// Sends `AttachmentConfigEvent` once per host lifetime before any `Draft*`/`Attachment*` event.
    func configureAttachments(
        persistDrafts: Bool? = nil,
        persistOutbox: Bool? = nil,
        scanStorage: Bool? = nil
    ) async {
        guard !closed, !attachmentConfigured else { return }
        attachmentConfigured = true
        let pd = persistDrafts ?? !demoMode
        let po = persistOutbox ?? !demoMode
        let scan = scanStorage ?? !demoMode
        await dispatch {
            $0.media.attachmentConfig = .with {
                $0.persistDrafts = pd
                $0.persistOutbox = po
                $0.scanStorage = scan
                $0.hasPersistedPreparedImages_p = true
            }
        }
    }

    // MARK: - Session, Shared File, Image Viewer, Draft & Attachment Actions

    func acquireSessionWatch(
        _ sid: String,
        initialWindow: PBSessionWindowRequest = PBSessionWindowRequest()
    ) async -> UUID? {
        guard !closed, !sid.isEmpty else { return nil }
        let token = UUID()
        let wasWatched = sessionWatches.values.contains { $0.sessionID == sid }
        sessionWatches[token] = SessionWatchEntry(token: token, sessionID: sid, window: initialWindow)
        sessionWatchOrder.append(token)
        if !wasWatched {
            await dispatch {
                $0.session.sessionWatch = .with {
                    $0.sessionID = sid
                    $0.watched = true
                }
            }
        }
        await refreshSessionViews(for: [sid])
        return token
    }

    func updateSessionWindow(token: UUID?, window: PBSessionWindowRequest) async {
        guard !closed, let token, var entry = sessionWatches[token] else { return }
        if entry.window != window {
            entry.window = window
            sessionWatches[token] = entry
        }
        await refreshSessionViews(for: [entry.sessionID])
    }

    func releaseSessionWatch(_ token: UUID?) async {
        guard let token, let entry = sessionWatches.removeValue(forKey: token) else { return }
        sessionWatchOrder.removeAll { $0 == token }
        guard !closed else { return }
        let stillWatched = sessionWatches.values.contains { $0.sessionID == entry.sessionID }
        if !stillWatched {
            await dispatch {
                $0.session.sessionWatch = .with {
                    $0.sessionID = entry.sessionID
                    $0.watched = false
                }
            }
        }
    }

    func openSession(_ sid: String, refreshModels: Bool = false) async {
        guard !closed, !sid.isEmpty else { return }
        await dispatch {
            $0.session.sessionOpen = .with {
                $0.sessionID = sid
                $0.refreshModels = refreshModels
            }
        }
    }

    func retryLoadSession(_ sid: String) async {
        guard !closed, !sid.isEmpty else { return }
        await dispatch { $0.session.sessionRetryLoad.sessionID = sid }
    }

    func setSharedFileHandlers(_ handlers: SharedFileHandlers) {
        sharedFileHandlers = handlers
    }

    func startSharedFileDownload(sessionID: String, fileID: String, autoOpenIfStaying: Bool) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty else { return }
        await dispatch {
            $0.media.sharedFileStartDownload = .with {
                $0.sessionID = sessionID
                $0.fileID = fileID
                $0.autoOpenIfStaying = autoOpenIfStaying
            }
        }
    }

    func pauseSharedFileDownload(sessionID: String, fileID: String) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty else { return }
        await dispatch {
            $0.media.sharedFilePauseDownload = .with { $0.sessionID = sessionID; $0.fileID = fileID }
        }
    }

    func cancelSharedFileDownload(sessionID: String, fileID: String) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty else { return }
        await dispatch {
            $0.media.sharedFileCancelDownload = .with { $0.sessionID = sessionID; $0.fileID = fileID }
        }
    }

    func deleteSharedFileLocal(sessionID: String, fileID: String) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty else { return }
        await dispatch {
            $0.media.sharedFileDeleteLocal = .with { $0.sessionID = sessionID; $0.fileID = fileID }
        }
    }

    func enterVisibleSession(_ sid: String) async -> UUID {
        let token = UUID()
        guard !closed, !sid.isEmpty else { return token }
        await dispatch {
            $0.session.setVisibleSession = .with {
                $0.sessionID = sid
                $0.ownerID = token.uuidString
            }
        }
        return token
    }

    func leaveVisibleSession(_ token: UUID) async {
        guard !closed else { return }
        await dispatch {
            $0.session.setVisibleSession = .with {
                $0.ownerID = token.uuidString
            }
        }
    }

    func forgetSharedFileSession(_ sessionID: String) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch { $0.media.sharedFileForgetSession = .with { $0.sessionID = sessionID } }
    }

    func clearAllSharedFiles() async {
        guard !closed else { return }
        await dispatch { $0.media.sharedFileClearAll = PBSharedFileClearAllAction() }
        await drainSharedFileQueue()
    }

    func recordSharedFileDuration(sessionID: String, fileID: String, durationMs: Int64) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty, durationMs > 0 else { return }
        let store = self.sharedFileStore
        let key = SharedFileKey(sessionId: sessionID, fileId: fileID)
        enqueueSharedFileOp {
            store.recordDuration(key, ms: durationMs)
        }
        await dispatch {
            $0.media.sharedFileDurationProbed = .with {
                $0.sessionID = sessionID
                $0.fileID = fileID
                $0.durationMs = durationMs
            }
        }
    }

    func reportSharedFileLocalMissing(sessionID: String, fileID: String) async {
        guard !closed, !sessionID.isEmpty, !fileID.isEmpty else { return }
        await dispatch {
            $0.media.sharedFileLocalMissing = .with { $0.sessionID = sessionID; $0.fileID = fileID }
        }
    }

    func drainSharedFileQueue() async {
        await sharedFileQueue.drain()
    }

    func enqueueSharedFileOp(_ op: @escaping @Sendable () async -> Void) {
        sharedFileQueue.enqueue(op)
    }

    func openSessionImageViewer(sessionID: String, seq: UInt64, imageIndex: Int32 = 0, viewerIndex: Int32 = 0) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch {
            $0.session.sessionImageViewerOpen = .with {
                $0.sessionID = sessionID
                $0.seq = seq
                $0.imageIndex = imageIndex
                $0.viewerIndex = viewerIndex
            }
        }
    }

    func navigateSessionImageViewer(sessionID: String, delta: Int32 = 0, setIndex: Bool = false, index: Int32 = 0) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch {
            $0.session.sessionImageViewerNavigate = .with {
                $0.sessionID = sessionID
                $0.delta = delta
                $0.setIndex = setIndex
                $0.index = index
            }
        }
    }

    func closeSessionImageViewer(sessionID: String) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch { $0.session.sessionImageViewerClose = .with { $0.sessionID = sessionID } }
    }

    /// Queries Core's authoritative per-file byte limit for `scope` (0 when unavailable).
    func maxFileBytes(for scope: PBDraftScope) -> Int64 {
        guard !closed else { return 0 }
        switch scope.kind {
        case .session:
            return (try? client.view(PBCoreScreen.with {
                $0.attachmentDraft = .with { $0.scope = scope }
            }).attachmentDraft.draft.maxFileBytes) ?? 0
        case .newSession:
            return (try? client.view(PBCoreScreen.with {
                $0.newSession = .with { $0.projectKey = scope.id }
            }).newSession.maxFileBytes) ?? 0
        default:
            return 0
        }
    }

    func editApprovalDeny(sessionID: String, approvalID: String, denyingOpen: Bool) async {
        await dispatch {
            $0.session.sessionApprovalUi = .with {
                $0.sessionID = sessionID
                $0.approvalID = approvalID
                $0.denyingOpen = denyingOpen
            }
        }
    }

    func reportApprovalLayout(
        sessionID: String,
        approvalID: String,
        isPage: Bool,
        bodyVersion: String,
        measured: Bool,
        overflows: Bool,
        atBottom: Bool,
        setExpanded: Bool = false,
        expanded: Bool = false,
        reportSeq: UInt64 = 0
    ) async {
        let seq = reportSeq > 0 ? reportSeq : nextApprovalLayoutSeq()
        await dispatch {
            $0.session.sessionApprovalUi = .with {
                $0.sessionID = sessionID
                $0.approvalID = approvalID
                $0.isPage = isPage
                $0.bodyVersion = bodyVersion
                $0.measured = measured
                $0.overflows = overflows
                $0.atBottom = atBottom
                $0.reportSeq = seq
            }
        }
    }

    func setSessionDockFold(sessionID: String, foldKey: String, folded: Bool) async {
        await dispatch {
            $0.session.sessionSetDockFold = .with {
                $0.sessionID = sessionID
                $0.foldKey = foldKey
                $0.folded = folded
            }
        }
    }

    func resolveApproval(sessionID: String, approvalID: String, allow: Bool, always: Bool = false, denyReason: String = "", fromPage: Bool = false) async {
        await dispatch {
            $0.session.sessionResolveApproval = .with {
                $0.sessionID = sessionID
                $0.approvalID = approvalID
                $0.allow = allow
                $0.always = always
                $0.denyReason = denyReason
                $0.fromPage = fromPage
            }
        }
    }

    func toggleQuestionOption(sessionID: String, questionID: String, optionNum: Int32) async {
        await dispatch {
            $0.session.sessionToggleQuestionOption = .with {
                $0.sessionID = sessionID
                $0.questionID = questionID
                $0.optionNum = optionNum
            }
        }
    }

    func answerQuestion(sessionID: String, questionID: String, optionNum: Int32 = 0, optionNums: [Int32] = []) async {
        await dispatch {
            $0.session.sessionAnswerQuestion = .with {
                $0.sessionID = sessionID
                $0.questionID = questionID
                if optionNum > 0 { $0.optionNum = optionNum }
                if !optionNums.isEmpty { $0.optionNums = optionNums }
            }
        }
    }

    func answerPlan(sessionID: String, choice: PBPlanChoice) async {
        await dispatch {
            $0.session.sessionAnswerPlan = .with { $0.sessionID = sessionID; $0.choice = choice }
        }
    }

    func sessionSimpleCommand(sessionID: String, kind: PBSessionSimpleCommandKind) async {
        await dispatch {
            $0.session.sessionSimpleCommand = .with { $0.sessionID = sessionID; $0.kind = kind }
        }
    }

    func renameSession(sessionID: String, title: String) async {
        await dispatch {
            $0.session.sessionRename = .with { $0.sessionID = sessionID; $0.title = title }
        }
    }

    func setApprovalMode(sessionID: String, mode: PBApprovalMode) async {
        await dispatch {
            $0.session.sessionSetApprovalMode = .with { $0.sessionID = sessionID; $0.mode = mode }
        }
    }

    func setSessionModel(sessionID: String, model: String, effort: String = "") async {
        await dispatch {
            $0.session.sessionSetModel = .with {
                $0.sessionID = sessionID
                $0.model = model
                $0.effort = effort
            }
        }
    }

    func retrySessionCommand(sessionID: String, slotKey: String) async {
        await dispatch {
            $0.session.sessionRetryCommand = .with { $0.sessionID = sessionID; $0.slotKey = slotKey }
        }
    }

    func abandonSessionCommand(sessionID: String, slotKey: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionAbandonCommand = .with { $0.slotKey = slotKey; $0.sessionID = sessionID }
        }
    }

    func cancelTrayItem(sessionID: String, requestID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionCancelTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func ignoreTrayItem(sessionID: String, requestID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionIgnoreTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func promoteTrayItem(sessionID: String, requestID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionPromoteTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func restoreTrayItem(sessionID: String, requestID: String, replaceDraft: Bool) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionRestoreTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID; $0.replaceDraft = replaceDraft }
        }
    }

    func retryTrayItem(sessionID: String, requestID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionRetryTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func resumeTrayItem(sessionID: String, requestID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.session.sessionResumeTrayItem = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func cancelAllPaused(sessionID: String) async {
        guard !closed else { return }
        await dispatch { $0.session.sessionCancelAllPaused = .with { $0.sessionID = sessionID } }
    }

    func loadEarlierSessionHistory(_ sid: String, auto: Bool = false, windowFirstSeq: UInt64 = 0) async {
        guard !closed, !sid.isEmpty else { return }
        await dispatch { $0.session.sessionLoadEarlier = .with { $0.sessionID = sid; $0.auto = auto; $0.windowFirstSeq = windowFirstSeq } }
    }

    // MARK: - Attachment & Draft Actions

    func setAttachmentHandlers(_ handlers: AttachmentHandlers) {
        attachmentHandlers = handlers
    }

    func drainDraftStorageQueue() async {
        await draftStorageQueue.drain()
    }

    func enqueueDraftStorageOp(_ op: @escaping @Sendable () async -> Void) {
        draftStorageQueue.enqueue(op)
    }

    func openDraft(scope: PBDraftScope, machineID: String = "") async {
        guard !closed else { return }
        await dispatch { $0.media.draftOpen = .with { $0.scope = scope; $0.machineID = machineID } }
    }

    func setDraftText(scope: PBDraftScope, text: String) async {
        guard !closed else { return }
        await dispatch { $0.media.draftSetText = .with { $0.scope = scope; $0.text = text } }
    }

    func flushDraft(scope: PBDraftScope) async {
        guard !closed else { return }
        await dispatch { $0.media.draftSetText = .with { $0.scope = scope; $0.flushOnly = true } }
    }

    func appendDraftText(scope: PBDraftScope, text: String, machineID: String = "") async {
        guard !closed, !text.isEmpty else { return }
        await dispatch {
            $0.media.draftAppendText = .with { $0.scope = scope; $0.text = text; $0.machineID = machineID }
        }
    }

    func reserveDraftSlots(scope: PBDraftScope, reservationID: String, imageSlots: Int32, fileSlots: Int32) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftReserveSlots = .with {
                $0.scope = scope
                $0.reservationID = reservationID
                $0.imageSlots = imageSlots
                $0.fileSlots = fileSlots
            }
        }
    }

    func releaseDraftSlots(scope: PBDraftScope, reservationID: String) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftReleaseSlots = .with { $0.scope = scope; $0.reservationID = reservationID }
        }
    }

    func addDraftItems(scope: PBDraftScope, reservationID: String = "", items: [PBDraftPickedItem]) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftAddItems = .with { $0.scope = scope; $0.reservationID = reservationID; $0.items = items }
        }
    }

    func removeDraftItem(scope: PBDraftScope, itemID: String) async {
        guard !closed, !itemID.isEmpty else { return }
        await dispatch {
            $0.media.draftRemoveItem = .with { $0.scope = scope; $0.itemID = itemID }
        }
    }

    func retryDraftItem(scope: PBDraftScope, itemID: String) async {
        guard !closed, !itemID.isEmpty else { return }
        await dispatch {
            $0.media.draftRetryItem = .with { $0.scope = scope; $0.itemID = itemID }
        }
    }

    func setDraftOriginal(scope: PBDraftScope, original: Bool) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftSetOriginal = .with { $0.scope = scope; $0.original = original }
        }
    }

    func forgetDraftSession(_ sessionID: String) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch { $0.media.draftForgetSession = .with { $0.sessionID = sessionID } }
    }

    @discardableResult
    func clearAllDrafts() async -> (any Error)? {
        guard !closed else { return nil }
        lastDraftClearError = nil
        await dispatch { $0.media.draftClearAll = PBDraftClearAllAction() }
        await drainDraftStorageQueue()
        return lastDraftClearError
    }

    func recordDraftClearError(_ error: any Error) {
        if lastDraftClearError == nil {
            lastDraftClearError = error
        }
    }

    func showDraftNotice(scope: PBDraftScope, text: String) async {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !closed, !trimmed.isEmpty else { return }
        await dispatch { $0.media.draftShowNotice = .with { $0.scope = scope; $0.text = trimmed } }
    }

    func pauseAttachmentUpload(scope: PBDraftScope, itemID: String) async {
        guard !closed, !itemID.isEmpty else { return }
        await dispatch {
            $0.media.attachmentPauseUpload = .with { $0.scope = scope; $0.itemID = itemID }
        }
    }

    func resumeAttachmentUpload(scope: PBDraftScope, itemID: String) async {
        guard !closed, !itemID.isEmpty else { return }
        await dispatch {
            $0.media.attachmentResumeUpload = .with { $0.scope = scope; $0.itemID = itemID }
        }
    }

    func sendSessionDraft(sessionID: String, mode: PBSendMode) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch {
            $0.media.draftSendSession = .with { $0.sessionID = sessionID; $0.mode = mode }
        }
    }

    func setSessionSwarm(sessionID: String, enabled: Bool) async {
        guard !closed, !sessionID.isEmpty else { return }
        await dispatch {
            $0.session.sessionSetSwarm = .with { $0.sessionID = sessionID; $0.enabled = enabled }
        }
    }

    func putBackInput(sessionID: String, requestID: String) async {
        guard !closed, !sessionID.isEmpty, !requestID.isEmpty else { return }
        await dispatch {
            $0.media.draftPutBackInput = .with { $0.sessionID = sessionID; $0.requestID = requestID }
        }
    }

    func openDraftImageViewer(scope: PBDraftScope, index: Int32) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftImageViewerOpen = .with { $0.scope = scope; $0.index = index }
        }
    }

    func navigateDraftImageViewer(scope: PBDraftScope, delta: Int32 = 0, setIndex: Bool = false, index: Int32 = 0) async {
        guard !closed else { return }
        await dispatch {
            $0.media.draftImageViewerNavigate = .with {
                $0.scope = scope
                $0.delta = delta
                $0.setIndex = setIndex
                $0.index = index
            }
        }
    }

    func closeDraftImageViewer(scope: PBDraftScope) async {
        guard !closed else { return }
        await dispatch { $0.media.draftImageViewerClose = .with { $0.scope = scope } }
    }

    // MARK: - Media & Draft Storage Queues & Effect Handler

    /// Synchronously enqueues every draft/outbox storage and local-ref release Effect in `effects`
    /// onto the process-wide single FIFO queue before any `await` in `handleEffects` can allow
    /// Swift actor reentrancy to reorder a later dispatch ahead of this batch.
    func enqueueDraftStorageEffects(_ effects: [PBCoreEffect]) {
        guard !closed else { return }
        for outer in effects {
            guard case .media(let media)? = outer.domain else { continue }
            switch media.effect {
            case .draftStorageList(let eff):
                let store = self.pendingStore
                enqueueDraftStorageOp { [weak self] in
                    let result = store.list(opID: eff.opID)
                    await self?.dispatch { $0.media.draftStorageListed = result }
                }

            case .draftStorageRead(let eff):
                let store = self.pendingStore
                enqueueDraftStorageOp { [weak self] in
                    let result = store.read(opID: eff.opID, bucket: eff.bucket, key: eff.key)
                    await self?.dispatch { $0.media.draftStorageReadResult = result }
                }

            case .draftStorageWrite(let eff):
                let store = self.pendingStore
                enqueueDraftStorageOp { [weak self] in
                    let result = store.write(opID: eff.opID, bucket: eff.bucket, key: eff.key, data: eff.data)
                    await self?.dispatch { $0.media.draftStorageWriteResult = result }
                }

            case .draftStorageDelete(let eff):
                let store = self.pendingStore
                enqueueDraftStorageOp {
                    store.delete(bucket: eff.bucket, key: eff.key)
                }

            case .draftStorageClearAll:
                let store = self.pendingStore
                let clearAll = self.attachmentHandlers?.onClearAllLocal
                enqueueDraftStorageOp { [weak self] in
                    do {
                        try store.clearAll()
                    } catch {
                        await self?.recordDraftClearError(error)
                    }
                    if let clearAll {
                        await MainActor.run { clearAll() }
                    }
                }

            case .attachmentReleaseLocal(let eff):
                let store = self.pendingStore
                let refs = eff.refs
                let onRelease = self.attachmentHandlers?.onReleaseLocalRefs
                enqueueDraftStorageOp {
                    store.releaseLocal(refs: refs)
                    if let onRelease, !refs.isEmpty {
                        await MainActor.run { onRelease(refs) }
                    }
                }

            default:
                break
            }
        }
    }

    /// Synchronously enqueues every shared-file storage Effect in `effects` onto the single
    /// global FIFO queue before any `await` in `handleEffects` can allow actor reentrancy to
    /// interleave a later dispatch's storage Effects ahead of this batch.
    func enqueueSharedFileStorageEffects(_ effects: [PBCoreEffect]) {
        guard !closed else { return }
        for outer in effects {
            guard case .media(let media)? = outer.domain else { continue }
            switch media.effect {
            case .sharedFileScanLocal(let eff):
                let store = self.sharedFileStore
                enqueueSharedFileOp { [weak self] in
                    let result = store.scanLocal(opID: eff.opID)
                    await self?.dispatch { $0.media.sharedFileLocalScanned = result }
                }

            case .sharedFileInspectDisk(let eff):
                let store = self.sharedFileStore
                enqueueSharedFileOp { [weak self] in
                    let result = store.inspectDisk(eff)
                    await self?.dispatch { $0.media.sharedFileDiskInspected = result }
                }

            case .sharedFileWriteChunk(let eff):
                let store = self.sharedFileStore
                enqueueSharedFileOp { [weak self] in
                    let result = store.writeChunk(eff)
                    await self?.dispatch { $0.media.sharedFileWriteChunkResult = result }
                }

            case .sharedFileVerifyAndCommit(let eff):
                let store = self.sharedFileStore
                enqueueSharedFileOp { [weak self] in
                    let result = store.verifyAndCommit(eff)
                    await self?.dispatch { $0.media.sharedFileVerifyAndCommitResult = result }
                }

            case .sharedFileDeletePartial(let eff):
                let store = self.sharedFileStore
                enqueueSharedFileOp {
                    store.deletePartial(sessionID: eff.sessionID, fileID: eff.fileID)
                }

            case .sharedFileDeleteLocal(let eff):
                let store = self.sharedFileStore
                let clearThumb = self.sharedFileHandlers?.onClearThumbnail
                let key = SharedFileKey(sessionId: eff.sessionID, fileId: eff.fileID)
                enqueueSharedFileOp {
                    store.deleteLocal(sessionID: eff.sessionID, fileID: eff.fileID)
                    if let clearThumb {
                        await MainActor.run { clearThumb(key) }
                    }
                }

            case .sharedFileDeleteSession(let eff):
                let store = self.sharedFileStore
                let clearSession = self.sharedFileHandlers?.onClearSessionThumbnails
                enqueueSharedFileOp {
                    store.deleteSession(sessionID: eff.sessionID)
                    if let clearSession {
                        await MainActor.run { clearSession(eff.sessionID) }
                    }
                }

            case .sharedFileClearAll:
                let store = self.sharedFileStore
                let clearAll = self.sharedFileHandlers?.onClearAllThumbnails
                enqueueSharedFileOp {
                    store.clearAll()
                    if let clearAll {
                        await MainActor.run { clearAll() }
                    }
                }

            default:
                break
            }
        }
    }

    func handleMediaEffect(
        _ eff: PBCoreMediaEffect,
        restoredComposers: inout [PBSessionRestoreComposerEffect],
        completedSharedFiles: inout [PBSharedFileCompletedEffect]
    ) -> Bool {
        switch eff.effect {
        case .sessionRestoreComposer(let r):
            restoredComposers.append(r)
            return true

        case .sessionImageLoaded(let imgEff):
            executor?.handleSessionImageLoaded(imgEff)
            return true

        case .sharedFileScanLocal,
             .sharedFileInspectDisk,
             .sharedFileWriteChunk,
             .sharedFileVerifyAndCommit,
             .sharedFileDeletePartial,
             .sharedFileDeleteLocal,
             .sharedFileDeleteSession,
             .sharedFileClearAll:
            return true

        case .sharedFileCompleted(let compEff):
            completedSharedFiles.append(compEff)
            return true

        case .draftStorageList,
             .draftStorageRead,
             .draftStorageWrite,
             .draftStorageDelete,
             .draftStorageClearAll,
             .attachmentReleaseLocal:
            return true

        case .attachmentPrepareImage(let prepEff):
            spawnIO { host in
                await host.executePrepareImage(prepEff)
            }
            return true

        case .attachmentHashFile(let hashEff):
            spawnIO { host in
                await host.executeHashFile(hashEff)
            }
            return true

        case .attachmentReadChunk(let chunkEff):
            spawnIO { host in
                await host.executeReadChunk(chunkEff)
            }
            return true

        default:
            return false
        }
    }

    // MARK: - Attachment I/O Executors (guaranteed op_id replies)

    private static func runCancellableDetached<T: Sendable>(
        priority: TaskPriority = .userInitiated,
        operation: @escaping @Sendable (_ preCancelled: Bool) async -> T
    ) async -> T {
        let preCancelled = Task.isCancelled
        let worker = Task.detached(priority: priority) {
            await operation(preCancelled)
        }
        if preCancelled { worker.cancel() }
        return await withTaskCancellationHandler {
            await worker.value
        } onCancel: {
            worker.cancel()
        }
    }

    func executePrepareImage(_ eff: PBAttachmentPrepareImageEffect) async {
        let gen = accountGeneration
        let store = self.pendingStore
        let result = await runPrepareImage(eff)
        guard !closed, accountGeneration == gen, !Task.isCancelled else {
            var staleRefs: [String] = []
            if !result.preparedRef.isEmpty { staleRefs.append(result.preparedRef) }
            if !result.thumbRef.isEmpty { staleRefs.append(result.thumbRef) }
            if !staleRefs.isEmpty { store.releaseLocal(refs: staleRefs) }
            return
        }
        await dispatch { $0.media.attachmentPrepareImageResult = result }
    }

    func runPrepareImage(_ eff: PBAttachmentPrepareImageEffect) async -> PBAttachmentPrepareImageResultEvent {
        let store = self.pendingStore
        return await Self.runCancellableDetached { preCancelled in
            var ev = PBAttachmentPrepareImageResultEvent.with {
                $0.opID = eff.opID
                $0.scope = eff.scope
                $0.outboxRequestID = eff.outboxRequestID
                $0.itemID = eff.itemID
            }
            var readingSource = true
            var storedPreparedRef: String?
            var storedThumbRef: String?
            do {
                if preCancelled { throw CancellationError() }
                try Task.checkCancellation()
                let raw = try store.readBlob(eff.sourceRef)
                readingSource = false
                try Task.checkCancellation()
                let prepared = try await prepareImage(raw, effect: eff)
                try Task.checkCancellation()
                let digest = Data(SHA256.hash(data: prepared.bytes))
                let prepRef = try store.storeBlob(prepared.bytes, prefix: "prep")
                storedPreparedRef = prepRef
                var thumbRef = ""
                if let thumbBytes = thumbnailData(
                    prepared.bytes,
                    maxLong: Int(eff.thumbnailMaxDimensionPx),
                    jpegQuality: Int(eff.thumbnailJpegQuality),
                    skipBytes: eff.thumbnailSkipBytes
                ) {
                    thumbRef = try store.storeBlob(thumbBytes, prefix: "thumb")
                    storedThumbRef = thumbRef
                }
                ev.ok = true
                ev.preparedRef = prepRef
                ev.thumbRef = thumbRef
                ev.format = prepared.format
                ev.width = Int32(prepared.width)
                ev.height = Int32(prepared.height)
                ev.sizeBytes = Int64(prepared.bytes.count)
                ev.sha256 = digest
            } catch {
                var toClean: [String] = []
                if let r = storedPreparedRef { toClean.append(r) }
                if let r = storedThumbRef { toClean.append(r) }
                if !toClean.isEmpty { store.releaseLocal(refs: toClean) }
                ev.ok = false
                // Locked/unavailable Keychain is a transient storage failure, not a corrupt image decode.
                ev.isReadingSource = readingSource && !(error is VaultError)
                ev.errorKind = error is CancellationError ? .other : attachmentIOErrorKind(for: error)
                ev.errorDetail = coreErrorDetail(error)
            }
            return ev
        }
    }

    func executeHashFile(_ eff: PBAttachmentHashFileEffect) async {
        let gen = accountGeneration
        let result = await runHashFile(eff)
        guard !closed, accountGeneration == gen, !Task.isCancelled else { return }
        await dispatch { $0.media.attachmentHashFileResult = result }
    }

    func runHashFile(_ eff: PBAttachmentHashFileEffect) async -> PBAttachmentHashFileResultEvent {
        let store = self.pendingStore
        return await Self.runCancellableDetached { preCancelled in
            var ev = PBAttachmentHashFileResultEvent.with {
                $0.opID = eff.opID
                $0.scope = eff.scope
                $0.outboxRequestID = eff.outboxRequestID
                $0.itemID = eff.itemID
            }
            do {
                if preCancelled { throw CancellationError() }
                try Task.checkCancellation()
                let ref = eff.sourceRef
                if ref.hasPrefix("bmk:") {
                    let bmk = try store.readBookmark(ref)
                    let hashed = try PickedFile.hashBookmark(bmk, maxBytes: eff.maxBytes)
                    if let refreshed = hashed.refreshedBookmark {
                        try? store.updateBookmark(ref, bookmark: refreshed)
                    }
                    ev.ok = true
                    ev.sizeBytes = hashed.sizeBytes
                    ev.sha256 = hashed.sha256
                    if eff.isVideo {
                        let dur = await Self.probeVideoDurationMs(at: hashed.url, securityScoped: true)
                        if dur > 0 {
                            ev.hasDuration_p = true
                            ev.durationMs = dur
                        }
                    }
                } else if ref.hasPrefix("blob:") {
                    let hashed = try store.hashBlob(ref, maxBytes: eff.maxBytes)
                    ev.ok = true
                    ev.sizeBytes = hashed.sizeBytes
                    ev.sha256 = hashed.sha256
                } else {
                    throw AttachmentFileIOError(.sourceMissing)
                }
            } catch {
                ev.ok = false
                ev.errorKind = error is CancellationError ? .other : attachmentIOErrorKind(for: error)
                ev.errorDetail = coreErrorDetail(error)
            }
            return ev
        }
    }

    func executeReadChunk(_ eff: PBAttachmentReadChunkEffect) async {
        let gen = accountGeneration
        let result = await runReadChunk(eff)
        guard !closed, accountGeneration == gen, !Task.isCancelled else { return }
        await dispatch { $0.media.attachmentReadChunkResult = result }
    }

    func runReadChunk(_ eff: PBAttachmentReadChunkEffect) async -> PBAttachmentReadChunkResultEvent {
        let store = self.pendingStore
        return await Self.runCancellableDetached { preCancelled in
            var ev = PBAttachmentReadChunkResultEvent.with {
                $0.opID = eff.opID
                $0.scope = eff.scope
                $0.outboxRequestID = eff.outboxRequestID
                $0.itemID = eff.itemID
                $0.offset = eff.offset
            }
            do {
                if preCancelled { throw CancellationError() }
                try Task.checkCancellation()
                let ref: String
                switch eff.kind {
                case .image:
                    ref = eff.preparedRef
                case .file:
                    ref = eff.sourceRef
                case .unspecified, .UNRECOGNIZED:
                    throw AttachmentFileIOError(.sourceMissing)
                }
                let data: Data
                if ref.hasPrefix("blob:") {
                    data = try store.readBlobChunk(
                        ref,
                        offset: eff.offset,
                        length: Int(eff.length),
                        expectedSizeBytes: eff.expectedSizeBytes
                    )
                } else if ref.hasPrefix("bmk:") {
                    let bmk = try store.readBookmark(ref)
                    data = try PickedFile.readBookmarkChunk(
                        bmk,
                        offset: eff.offset,
                        length: Int(eff.length),
                        expectedSizeBytes: eff.expectedSizeBytes
                    )
                } else {
                    throw AttachmentFileIOError(.sourceMissing)
                }
                ev.ok = true
                ev.data = data
            } catch {
                ev.ok = false
                ev.errorKind = error is CancellationError ? .other : attachmentIOErrorKind(for: error)
                ev.errorDetail = coreErrorDetail(error)
            }
            return ev
        }
    }

    #if DEBUG
    func prepareImageForTesting(_ eff: PBAttachmentPrepareImageEffect) async -> PBAttachmentPrepareImageResultEvent {
        await runPrepareImage(eff)
    }

    func hashFileForTesting(_ eff: PBAttachmentHashFileEffect) async -> PBAttachmentHashFileResultEvent {
        await runHashFile(eff)
    }

    func readChunkForTesting(_ eff: PBAttachmentReadChunkEffect) async -> PBAttachmentReadChunkResultEvent {
        await runReadChunk(eff)
    }

    /// Waits until all in-flight CoreHost I/O tasks (`prepareImage`, `hashFile`, `readChunk`, etc.)
    /// and the draft storage queue reach a fixed point with zero pending work.
    func drainAttachmentWorkForTesting() async {
        while true {
            if !ioTasks.isEmpty {
                let current = Array(ioTasks.values)
                for task in current {
                    await task.value
                }
                continue
            }
            if draftStorageQueue.hasPending {
                await draftStorageQueue.drain()
                continue
            }
            break
        }
    }
    #endif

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
