package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import io.github.lewin671.remoteagent.proto.PlanChoice
import io.github.lewin671.remoteagent.proto.SendMode
import kotlinx.coroutines.CompletableDeferred

private inline val CoreHostMediaOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostMediaOps {
    // --- Session Image & Shared File Actions ---

    suspend fun fetchSessionImage(
        sessionId: String,
        imageId: String,
        cachedEnvelope: ByteArray? = null,
        machineId: String = "",
    ): SessionImageLoadedEffect {
        val opId = host.nextImageFetchOpId.getAndIncrement()
        val deferred = CompletableDeferred<SessionImageLoadedEffect>()
        host.pendingImageFetches[opId] = deferred
        val b = SessionFetchImageAction.newBuilder()
            .setOpId(opId)
            .setSessionId(sessionId)
            .setImageId(imageId)
            .setMachineId(machineId)
        if (cachedEnvelope != null && cachedEnvelope.isNotEmpty()) {
            b.setCachedEnvelope(ByteString.copyFrom(cachedEnvelope))
        }
        host.dispatch(CoreEvent.newBuilder().setSessionFetchImage(b).build())
        return try {
            deferred.await()
        } finally {
            host.pendingImageFetches.remove(opId, deferred)
        }
    }

    fun sendSharedFileConfig(
        localCacheMaxBytes: Long = 0L,
        storageFullKind: SharedFileFailureKind = SharedFileFailureKind.SHARED_FILE_FAILURE_KIND_PHONE_STORAGE_FULL,
        scanLocal: Boolean = true,
    ) = host.send {
        setSharedFileConfig(
            SharedFileConfigEvent.newBuilder()
                .setLocalCacheMaxBytes(localCacheMaxBytes)
                .setStorageFullKind(storageFullKind)
                .setScanLocal(scanLocal),
        )
    }

    fun deliverSharedFileLocalScanned(event: SharedFileLocalScannedEvent) =
        host.send { setSharedFileLocalScanned(event) }

    fun startSharedFileDownload(sessionId: String, fileId: String, autoOpenIfStaying: Boolean = true) = host.send {
        setSharedFileStartDownload(
            SharedFileStartDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId)
                .setAutoOpenIfStaying(autoOpenIfStaying),
        )
    }

    fun pauseSharedFileDownload(sessionId: String, fileId: String) = host.send {
        setSharedFilePauseDownload(
            SharedFilePauseDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        )
    }

    fun cancelSharedFileDownload(sessionId: String, fileId: String) = host.send {
        setSharedFileCancelDownload(
            SharedFileCancelDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        )
    }

    fun deleteSharedFileLocal(sessionId: String, fileId: String) = host.send {
        setSharedFileDeleteLocal(
            SharedFileDeleteLocalAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        )
    }

    fun setSharedFileVisibleSession(sessionId: String) = host.send {
        setSharedFileSetVisibleSession(SharedFileSetVisibleSessionAction.newBuilder().setSessionId(sessionId))
    }

    fun forgetSharedFileSession(sessionId: String) = host.send {
        setSharedFileForgetSession(SharedFileForgetSessionAction.newBuilder().setSessionId(sessionId))
    }

    fun clearAllSharedFiles() =
        host.send { setSharedFileClearAll(SharedFileClearAllAction.getDefaultInstance()) }

    suspend fun clearAllSharedFilesAndWait() {
        host.dispatchAndWait(
            CoreEvent.newBuilder()
                .setSharedFileClearAll(SharedFileClearAllAction.getDefaultInstance())
                .build(),
        )
    }

    fun reportSharedFileDurationProbed(sessionId: String, fileId: String, durationMs: Long) = host.send {
        setSharedFileDurationProbed(
            SharedFileDurationProbedEvent.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId)
                .setDurationMs(durationMs),
        )
    }

    fun reportSharedFileLocalMissing(sessionId: String, fileId: String) = host.send {
        setSharedFileLocalMissing(
            SharedFileLocalMissingEvent.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        )
    }

    fun deliverSharedFileDiskInspected(event: SharedFileDiskInspectedEvent) =
        host.send { setSharedFileDiskInspected(event) }

    fun deliverSharedFileWriteChunkResult(event: SharedFileWriteChunkResultEvent) =
        host.send { setSharedFileWriteChunkResult(event) }

    fun deliverSharedFileVerifyAndCommitResult(event: SharedFileVerifyAndCommitResultEvent) =
        host.send { setSharedFileVerifyAndCommitResult(event) }

    // --- Attachment Upload, Draft Tray & Outbox Actions ---

    fun sendAttachmentConfig(
        persistDrafts: Boolean = true,
        persistOutbox: Boolean = true,
        scanStorage: Boolean = true,
        maxChunkBytes: Int = 0,
        hasPersistedPreparedImages: Boolean = true,
    ) = host.send {
        setAttachmentConfig(
            AttachmentConfigEvent.newBuilder()
                .setPersistDrafts(persistDrafts)
                .setPersistOutbox(persistOutbox)
                .setScanStorage(scanStorage)
                .setMaxChunkBytes(maxChunkBytes)
                .setHasPersistedPreparedImages(hasPersistedPreparedImages),
        )
    }

    fun deliverDraftStorageListed(event: DraftStorageListedEvent) =
        host.send { setDraftStorageListed(event) }

    fun deliverDraftStorageReadResult(event: DraftStorageReadResultEvent) =
        host.send { setDraftStorageReadResult(event) }

    fun deliverDraftStorageWriteResult(event: DraftStorageWriteResultEvent) =
        host.send { setDraftStorageWriteResult(event) }

    fun openDraft(scope: DraftScope, machineId: String = "") = host.send {
        setDraftOpen(DraftOpenAction.newBuilder().setScope(scope).setMachineId(machineId))
    }

    fun setDraftText(scope: DraftScope, text: String) = host.send {
        setDraftSetText(DraftSetTextAction.newBuilder().setScope(scope).setText(text))
    }

    fun reserveDraftSlots(scope: DraftScope, reservationId: String, imageSlots: Int, fileSlots: Int) = host.send {
        setDraftReserveSlots(
            DraftReserveSlotsAction.newBuilder()
                .setScope(scope)
                .setReservationId(reservationId)
                .setImageSlots(imageSlots)
                .setFileSlots(fileSlots),
        )
    }

    fun releaseDraftSlots(scope: DraftScope, reservationId: String) = host.send {
        setDraftReleaseSlots(DraftReleaseSlotsAction.newBuilder().setScope(scope).setReservationId(reservationId))
    }

    fun addDraftItems(scope: DraftScope, items: List<DraftPickedItem>, reservationId: String = "") = host.send {
        setDraftAddItems(
            DraftAddItemsAction.newBuilder()
                .setScope(scope)
                .setReservationId(reservationId)
                .addAllItems(items),
        )
    }

    fun removeDraftItem(scope: DraftScope, itemId: String) = host.send {
        setDraftRemoveItem(DraftRemoveItemAction.newBuilder().setScope(scope).setItemId(itemId))
    }

    fun retryDraftItem(scope: DraftScope, itemId: String) = host.send {
        setDraftRetryItem(DraftRetryItemAction.newBuilder().setScope(scope).setItemId(itemId))
    }

    fun setDraftOriginal(scope: DraftScope, original: Boolean) = host.send {
        setDraftSetOriginal(DraftSetOriginalAction.newBuilder().setScope(scope).setOriginal(original))
    }

    fun forgetDraftSession(sessionId: String) = host.send {
        setDraftForgetSession(DraftForgetSessionAction.newBuilder().setSessionId(sessionId))
    }

    fun clearAllDrafts() = host.send {
        setDraftClearAll(DraftClearAllAction.getDefaultInstance())
    }

    fun dismissDraftNotice(scope: DraftScope) = host.send {
        setDraftDismissNotice(DraftDismissNoticeAction.newBuilder().setScope(scope))
    }

    fun pauseAttachmentUpload(scope: DraftScope, itemId: String) = host.send {
        setAttachmentPauseUpload(AttachmentPauseUploadAction.newBuilder().setScope(scope).setItemId(itemId))
    }

    fun resumeAttachmentUpload(scope: DraftScope, itemId: String) = host.send {
        setAttachmentResumeUpload(AttachmentResumeUploadAction.newBuilder().setScope(scope).setItemId(itemId))
    }

    fun deliverAttachmentPrepareImageResult(event: AttachmentPrepareImageResultEvent) =
        host.send { setAttachmentPrepareImageResult(event) }

    fun deliverAttachmentHashFileResult(event: AttachmentHashFileResultEvent) =
        host.send { setAttachmentHashFileResult(event) }

    fun deliverAttachmentReadChunkResult(event: AttachmentReadChunkResultEvent) =
        host.send { setAttachmentReadChunkResult(event) }

    fun sendDraftSession(sessionId: String, mode: SendMode = SendMode.SEND_MODE_STEER) = host.send {
        setDraftSendSession(DraftSendSessionAction.newBuilder().setSessionId(sessionId).setMode(mode))
    }

    fun putBackDraftInput(sessionId: String, requestId: String) = host.send {
        setDraftPutBackInput(DraftPutBackInputAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun openDraftImageViewer(scope: DraftScope, index: Int) = host.send {
        setDraftImageViewerOpen(DraftImageViewerOpenAction.newBuilder().setScope(scope).setIndex(index))
    }

    fun navigateDraftImageViewer(scope: DraftScope, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = host.send {
        setDraftImageViewerNavigate(
            DraftImageViewerNavigateAction.newBuilder()
                .setScope(scope)
                .setDelta(delta)
                .setSetIndex(setIndex)
                .setIndex(index),
        )
    }

    fun closeDraftImageViewer(scope: DraftScope) = host.send {
        setDraftImageViewerClose(DraftImageViewerCloseAction.newBuilder().setScope(scope))
    }

    // --- Session Screen & Image Viewer Actions ---

    fun retrySessionLoad(sessionId: String) =
        host.send { setSessionRetryLoad(SessionRetryLoadAction.newBuilder().setSessionId(sessionId)) }

    fun openSessionImageViewer(sessionId: String, seq: Long = 0L, imageIndex: Int = 0, viewerIndex: Int = 0) = host.send {
        setSessionImageViewerOpen(
            SessionImageViewerOpenAction.newBuilder()
                .setSessionId(sessionId)
                .setSeq(seq)
                .setImageIndex(imageIndex)
                .setViewerIndex(viewerIndex),
        )
    }

    fun navigateSessionImageViewer(sessionId: String, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = host.send {
        setSessionImageViewerNavigate(
            SessionImageViewerNavigateAction.newBuilder()
                .setSessionId(sessionId)
                .setDelta(delta)
                .setSetIndex(setIndex)
                .setIndex(index),
        )
    }

    fun closeSessionImageViewer(sessionId: String) =
        host.send { setSessionImageViewerClose(SessionImageViewerCloseAction.newBuilder().setSessionId(sessionId)) }

    fun openSession(sessionId: String, refreshModels: Boolean = false, refreshSettings: Boolean = false) = host.send {
        setSessionOpen(
            SessionOpenAction.newBuilder()
                .setSessionId(sessionId)
                .setRefreshModels(refreshModels)
                .setRefreshSettings(refreshSettings),
        )
    }

    fun abandonSessionCommand(sessionId: String, slotKey: String) = host.send {
        setSessionAbandonCommand(SessionSlotAction.newBuilder().setSessionId(sessionId).setSlotKey(slotKey))
    }

    fun cancelTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionCancelTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun ignoreTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionIgnoreTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun promoteTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionPromoteTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun restoreTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionRestoreTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun retryTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionRetryTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun resumeTrayItem(sessionId: String, requestId: String) = host.send {
        setSessionResumeTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId))
    }

    fun cancelAllPaused(sessionId: String) = host.send {
        setSessionCancelAllPaused(SessionTraySessionAction.newBuilder().setSessionId(sessionId))
    }

    fun undoCancel(sessionId: String) = host.send {
        setSessionUndoCancel(SessionTraySessionAction.newBuilder().setSessionId(sessionId))
    }

    fun setSessionQuestionIndex(sessionId: String, questionId: String, questionIndex: Int) = host.send {
        setSessionSetQuestionIndex(
            SessionQuestionStepAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setQuestionIndex(questionIndex),
        )
    }

    fun loadEarlierSessionHistory(sessionId: String) = host.send {
        setSessionLoadEarlier(SessionRefreshHistoryAction.newBuilder().setSessionId(sessionId))
    }

    fun editApprovalDeny(sessionId: String, approvalId: String, denyingOpen: Boolean) = host.send {
        setSessionEditApprovalDeny(
            SessionEditApprovalDenyAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setDenyingOpen(denyingOpen),
        )
    }

    fun resolveApproval(
        sessionId: String,
        approvalId: String,
        allow: Boolean,
        always: Boolean = false,
        denyReason: String = "",
        observedEventSeq: Long = 0L,
    ) = host.send {
        setSessionResolveApproval(
            SessionResolveApprovalAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setAllow(allow)
                .setAlways(always)
                .setDenyReason(denyReason)
                .setObservedEventSeq(observedEventSeq),
        )
    }

    fun toggleQuestionOption(sessionId: String, questionId: String, optionNum: Int) = host.send {
        setSessionToggleQuestionOption(
            SessionToggleQuestionOptionAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setOptionNum(optionNum),
        )
    }

    fun answerQuestion(
        sessionId: String,
        questionId: String,
        optionNum: Int = 0,
        optionNums: List<Int> = emptyList(),
    ) = host.send {
        setSessionAnswerQuestion(
            SessionAnswerQuestionAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setOptionNum(optionNum)
                .addAllOptionNums(optionNums),
        )
    }

    fun answerPlan(sessionId: String, choice: PlanChoice) = host.send {
        setSessionAnswerPlan(SessionAnswerPlanAction.newBuilder().setSessionId(sessionId).setChoice(choice))
    }

    fun sessionSimpleCommand(sessionId: String, kind: SessionSimpleCommandKind) = host.send {
        setSessionSimpleCommand(SessionSimpleCommandAction.newBuilder().setSessionId(sessionId).setKind(kind))
    }

    fun renameSession(sessionId: String, title: String) = host.send {
        setSessionRename(SessionRenameAction.newBuilder().setSessionId(sessionId).setTitle(title))
    }

    fun setApprovalMode(sessionId: String, mode: ApprovalMode) = host.send {
        setSessionSetApprovalMode(SessionSetApprovalModeAction.newBuilder().setSessionId(sessionId).setMode(mode))
    }

    fun setSessionModel(sessionId: String, model: String, effort: String = "") = host.send {
        setSessionSetModel(SessionSetModelAction.newBuilder().setSessionId(sessionId).setModel(model).setEffort(effort))
    }

    fun retrySessionCommand(sessionId: String, slotKey: String) = host.send {
        setSessionRetryCommand(SessionRetryCommandAction.newBuilder().setSessionId(sessionId).setSlotKey(slotKey))
    }
}

internal fun CoreHost.handleMediaEffect(effect: Effect): Boolean {
    when (effect.effectCase) {
        Effect.EffectCase.SESSION_RESTORE_COMPOSER ->
            _restoreComposerEvents.tryEmit(effect.sessionRestoreComposer)
        Effect.EffectCase.SESSION_IMAGE_LOADED -> {
            val res = effect.sessionImageLoaded
            pendingImageFetches.remove(res.opId)?.complete(res)
        }
        Effect.EffectCase.SHARED_FILE_SCAN_LOCAL -> onSharedFileScanLocal(effect.sharedFileScanLocal)
        Effect.EffectCase.SHARED_FILE_INSPECT_DISK -> onSharedFileInspectDisk(effect.sharedFileInspectDisk)
        Effect.EffectCase.SHARED_FILE_WRITE_CHUNK -> onSharedFileWriteChunk(effect.sharedFileWriteChunk)
        Effect.EffectCase.SHARED_FILE_VERIFY_AND_COMMIT ->
            onSharedFileVerifyAndCommit(effect.sharedFileVerifyAndCommit)
        Effect.EffectCase.SHARED_FILE_DELETE_PARTIAL -> onSharedFileDeletePartial(effect.sharedFileDeletePartial)
        Effect.EffectCase.SHARED_FILE_DELETE_LOCAL -> onSharedFileDeleteLocal(effect.sharedFileDeleteLocal)
        Effect.EffectCase.SHARED_FILE_DELETE_SESSION -> onSharedFileDeleteSession(effect.sharedFileDeleteSession)
        Effect.EffectCase.SHARED_FILE_CLEAR_ALL -> onSharedFileClearAll(effect.sharedFileClearAll)
        Effect.EffectCase.SHARED_FILE_COMPLETED -> onSharedFileCompleted(effect.sharedFileCompleted)
        Effect.EffectCase.DRAFT_STORAGE_LIST -> onDraftStorageList(effect.draftStorageList)
        Effect.EffectCase.DRAFT_STORAGE_READ -> onDraftStorageRead(effect.draftStorageRead)
        Effect.EffectCase.DRAFT_STORAGE_WRITE -> onDraftStorageWrite(effect.draftStorageWrite)
        Effect.EffectCase.DRAFT_STORAGE_DELETE -> onDraftStorageDelete(effect.draftStorageDelete)
        Effect.EffectCase.DRAFT_STORAGE_CLEAR_ALL -> onDraftStorageClearAll(effect.draftStorageClearAll)
        Effect.EffectCase.ATTACHMENT_PREPARE_IMAGE -> onAttachmentPrepareImage(effect.attachmentPrepareImage)
        Effect.EffectCase.ATTACHMENT_HASH_FILE -> onAttachmentHashFile(effect.attachmentHashFile)
        Effect.EffectCase.ATTACHMENT_READ_CHUNK -> onAttachmentReadChunk(effect.attachmentReadChunk)
        Effect.EffectCase.ATTACHMENT_RELEASE_LOCAL -> onAttachmentReleaseLocal(effect.attachmentReleaseLocal)
        else -> return false
    }
    return true
}
