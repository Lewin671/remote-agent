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
        shellStatus: SessionImageLoadStatus = SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_UNSPECIFIED,
        shellErrorCode: String = "",
        shellErrorReason: String = "",
    ): SessionImageLoadedEffect {
        val opId = host.nextImageFetchOpId.getAndIncrement()
        val deferred = CompletableDeferred<SessionImageLoadedEffect>()
        host.pendingImageFetches[opId] = deferred
        if (host.closed.get()) {
            if (host.pendingImageFetches.remove(opId, deferred)) {
                deferred.completeExceptionally(CommandException("canceled", UiMessages.terminalAndroidClosed().messageText()))
            }
            return deferred.await()
        }
        val b = SessionFetchImageAction.newBuilder()
            .setOpId(opId)
            .setSessionId(sessionId)
            .setImageId(imageId)
            .setMachineId(machineId)
        if (cachedEnvelope != null && cachedEnvelope.isNotEmpty()) {
            b.setCachedEnvelope(ByteString.copyFrom(cachedEnvelope))
        }
        if (shellStatus != SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_UNSPECIFIED) {
            b.setShellStatus(shellStatus)
            if (shellErrorCode.isNotEmpty()) b.setShellErrorCode(shellErrorCode)
            if (shellErrorReason.isNotEmpty()) b.setShellErrorReason(shellErrorReason)
        }
        host.dispatch(CoreEvent.newBuilder().setMedia(MediaEvent.newBuilder().setSessionFetchImage(b)).build())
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
        setMedia(MediaEvent.newBuilder().setSharedFileConfig(
            SharedFileConfigEvent.newBuilder()
                .setLocalCacheMaxBytes(localCacheMaxBytes)
                .setStorageFullKind(storageFullKind)
                .setScanLocal(scanLocal),
        ))
    }

    fun deliverSharedFileLocalScanned(event: SharedFileLocalScannedEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setSharedFileLocalScanned(event)) }

    fun startSharedFileDownload(sessionId: String, fileId: String, autoOpenIfStaying: Boolean = true) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileStartDownload(
            SharedFileStartDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId)
                .setAutoOpenIfStaying(autoOpenIfStaying),
        ))
    }

    fun pauseSharedFileDownload(sessionId: String, fileId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFilePauseDownload(
            SharedFilePauseDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        ))
    }

    fun cancelSharedFileDownload(sessionId: String, fileId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileCancelDownload(
            SharedFileCancelDownloadAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        ))
    }

    fun deleteSharedFileLocal(sessionId: String, fileId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileDeleteLocal(
            SharedFileDeleteLocalAction.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        ))
    }

    fun forgetSharedFileSession(sessionId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileForgetSession(SharedFileForgetSessionAction.newBuilder().setSessionId(sessionId)))
    }

    fun clearAllSharedFiles() =
        host.send { setMedia(MediaEvent.newBuilder().setSharedFileClearAll(SharedFileClearAllAction.getDefaultInstance())) }

    suspend fun clearAllSharedFilesAndWait() {
        host.dispatchAndWait(
            CoreEvent.newBuilder()
                .setMedia(MediaEvent.newBuilder().setSharedFileClearAll(SharedFileClearAllAction.getDefaultInstance()))
                .build(),
        )
    }

    fun reportSharedFileDurationProbed(sessionId: String, fileId: String, durationMs: Long) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileDurationProbed(
            SharedFileDurationProbedEvent.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId)
                .setDurationMs(durationMs),
        ))
    }

    fun reportSharedFileLocalMissing(sessionId: String, fileId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setSharedFileLocalMissing(
            SharedFileLocalMissingEvent.newBuilder()
                .setSessionId(sessionId)
                .setFileId(fileId),
        ))
    }

    fun deliverSharedFileDiskInspected(event: SharedFileDiskInspectedEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setSharedFileDiskInspected(event)) }

    fun deliverSharedFileWriteChunkResult(event: SharedFileWriteChunkResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setSharedFileWriteChunkResult(event)) }

    fun deliverSharedFileVerifyAndCommitResult(event: SharedFileVerifyAndCommitResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setSharedFileVerifyAndCommitResult(event)) }

    // --- Attachment Upload, Draft Tray & Outbox Actions ---

    fun sendAttachmentConfig(
        persistDrafts: Boolean = true,
        persistOutbox: Boolean = true,
        scanStorage: Boolean = true,
        hasPersistedPreparedImages: Boolean = true,
    ) = host.send {
        setMedia(MediaEvent.newBuilder().setAttachmentConfig(
            AttachmentConfigEvent.newBuilder()
                .setPersistDrafts(persistDrafts)
                .setPersistOutbox(persistOutbox)
                .setScanStorage(scanStorage)
                .setHasPersistedPreparedImages(hasPersistedPreparedImages),
        ))
    }

    fun deliverDraftStorageListed(event: DraftStorageListedEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setDraftStorageListed(event)) }

    fun deliverDraftStorageReadResult(event: DraftStorageReadResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setDraftStorageReadResult(event)) }

    fun deliverDraftStorageWriteResult(event: DraftStorageWriteResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setDraftStorageWriteResult(event)) }

    fun openDraft(scope: DraftScope, machineId: String = "") = host.send {
        setMedia(MediaEvent.newBuilder().setDraftOpen(DraftOpenAction.newBuilder().setScope(scope).setMachineId(machineId)))
    }

    fun setDraftText(scope: DraftScope, text: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftSetText(DraftSetTextAction.newBuilder().setScope(scope).setText(text)))
    }

    fun reserveDraftSlots(scope: DraftScope, reservationId: String, imageSlots: Int, fileSlots: Int) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftReserveSlots(
            DraftReserveSlotsAction.newBuilder()
                .setScope(scope)
                .setReservationId(reservationId)
                .setImageSlots(imageSlots)
                .setFileSlots(fileSlots),
        ))
    }

    fun releaseDraftSlots(scope: DraftScope, reservationId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftReleaseSlots(DraftReleaseSlotsAction.newBuilder().setScope(scope).setReservationId(reservationId)))
    }

    fun addDraftItems(scope: DraftScope, items: List<DraftPickedItem>, reservationId: String = "") = host.send {
        setMedia(MediaEvent.newBuilder().setDraftAddItems(
            DraftAddItemsAction.newBuilder()
                .setScope(scope)
                .setReservationId(reservationId)
                .addAllItems(items),
        ))
    }

    fun removeDraftItem(scope: DraftScope, itemId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftRemoveItem(DraftRemoveItemAction.newBuilder().setScope(scope).setItemId(itemId)))
    }

    fun retryDraftItem(scope: DraftScope, itemId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftRetryItem(DraftRetryItemAction.newBuilder().setScope(scope).setItemId(itemId)))
    }

    fun setDraftOriginal(scope: DraftScope, original: Boolean) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftSetOriginal(DraftSetOriginalAction.newBuilder().setScope(scope).setOriginal(original)))
    }

    fun forgetDraftSession(sessionId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftForgetSession(DraftForgetSessionAction.newBuilder().setSessionId(sessionId)))
    }

    fun clearAllDrafts() = host.send {
        setMedia(MediaEvent.newBuilder().setDraftClearAll(DraftClearAllAction.getDefaultInstance()))
    }

    suspend fun clearAllDraftsAndWait() {
        host.dispatchAndWait(
            CoreEvent.newBuilder()
                .setMedia(MediaEvent.newBuilder().setDraftClearAll(DraftClearAllAction.getDefaultInstance()))
                .build(),
        )
    }

    fun showDraftNotice(scope: DraftScope, text: String) {
        if (text.isBlank()) return
        host.send {
            setMedia(MediaEvent.newBuilder().setDraftShowNotice(DraftShowNoticeAction.newBuilder().setScope(scope).setText(text)))
        }
    }

    fun pauseAttachmentUpload(scope: DraftScope, itemId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setAttachmentPauseUpload(AttachmentPauseUploadAction.newBuilder().setScope(scope).setItemId(itemId)))
    }

    fun resumeAttachmentUpload(scope: DraftScope, itemId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setAttachmentResumeUpload(AttachmentResumeUploadAction.newBuilder().setScope(scope).setItemId(itemId)))
    }

    fun deliverAttachmentPrepareImageResult(event: AttachmentPrepareImageResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setAttachmentPrepareImageResult(event)) }

    fun deliverAttachmentHashFileResult(event: AttachmentHashFileResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setAttachmentHashFileResult(event)) }

    fun deliverAttachmentReadChunkResult(event: AttachmentReadChunkResultEvent) =
        host.send { setMedia(MediaEvent.newBuilder().setAttachmentReadChunkResult(event)) }

    fun sendDraftSession(sessionId: String, mode: SendMode = SendMode.SEND_MODE_STEER) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftSendSession(DraftSendSessionAction.newBuilder().setSessionId(sessionId).setMode(mode)))
    }

    fun setSessionSwarm(sessionId: String, enabled: Boolean) = host.send {
        setSession(SessionEvent.newBuilder().setSessionSetSwarm(
            SessionSetSwarmAction.newBuilder()
                .setSessionId(sessionId)
                .setEnabled(enabled),
        ))
    }

    fun putBackDraftInput(sessionId: String, requestId: String) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftPutBackInput(DraftPutBackInputAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun openDraftImageViewer(scope: DraftScope, index: Int) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftImageViewerOpen(DraftImageViewerOpenAction.newBuilder().setScope(scope).setIndex(index)))
    }

    fun navigateDraftImageViewer(scope: DraftScope, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftImageViewerNavigate(
            DraftImageViewerNavigateAction.newBuilder()
                .setScope(scope)
                .setDelta(delta)
                .setSetIndex(setIndex)
                .setIndex(index),
        ))
    }

    fun closeDraftImageViewer(scope: DraftScope) = host.send {
        setMedia(MediaEvent.newBuilder().setDraftImageViewerClose(DraftImageViewerCloseAction.newBuilder().setScope(scope)))
    }

    // --- Session Screen & Image Viewer Actions ---

    fun retrySessionLoad(sessionId: String) =
        host.send { setSession(SessionEvent.newBuilder().setSessionRetryLoad(SessionRetryLoadAction.newBuilder().setSessionId(sessionId))) }

    fun openSessionImageViewer(sessionId: String, seq: Long = 0L, imageIndex: Int = 0, viewerIndex: Int = 0) = host.send {
        setSession(SessionEvent.newBuilder().setSessionImageViewerOpen(
            SessionImageViewerOpenAction.newBuilder()
                .setSessionId(sessionId)
                .setSeq(seq)
                .setImageIndex(imageIndex)
                .setViewerIndex(viewerIndex),
        ))
    }

    fun navigateSessionImageViewer(sessionId: String, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = host.send {
        setSession(SessionEvent.newBuilder().setSessionImageViewerNavigate(
            SessionImageViewerNavigateAction.newBuilder()
                .setSessionId(sessionId)
                .setDelta(delta)
                .setSetIndex(setIndex)
                .setIndex(index),
        ))
    }

    fun closeSessionImageViewer(sessionId: String) =
        host.send { setSession(SessionEvent.newBuilder().setSessionImageViewerClose(SessionImageViewerCloseAction.newBuilder().setSessionId(sessionId))) }

    fun openSession(sessionId: String, refreshModels: Boolean = false) = host.send {
        setSession(SessionEvent.newBuilder().setSessionOpen(
            SessionOpenAction.newBuilder()
                .setSessionId(sessionId)
                .setRefreshModels(refreshModels),
        ))
    }

    fun setVisibleSession(ownerId: String, sessionId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSetVisibleSession(
            SetVisibleSessionAction.newBuilder()
                .setOwnerId(ownerId)
                .setSessionId(sessionId),
        ))
    }

    fun abandonSessionCommand(sessionId: String, slotKey: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionAbandonCommand(SessionSlotAction.newBuilder().setSessionId(sessionId).setSlotKey(slotKey)))
    }

    fun cancelTrayItem(sessionId: String, requestId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionCancelTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun ignoreTrayItem(sessionId: String, requestId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionIgnoreTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun promoteTrayItem(sessionId: String, requestId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionPromoteTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun restoreTrayItem(sessionId: String, requestId: String, replaceDraft: Boolean = false) = host.send {
        setSession(
            SessionEvent.newBuilder().setSessionRestoreTrayItem(
                SessionTrayItemAction.newBuilder()
                    .setSessionId(sessionId)
                    .setRequestId(requestId)
                    .setReplaceDraft(replaceDraft),
            ),
        )
    }

    fun retryTrayItem(sessionId: String, requestId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionRetryTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun resumeTrayItem(sessionId: String, requestId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionResumeTrayItem(SessionTrayItemAction.newBuilder().setSessionId(sessionId).setRequestId(requestId)))
    }

    fun cancelAllPaused(sessionId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionCancelAllPaused(SessionTraySessionAction.newBuilder().setSessionId(sessionId)))
    }

    fun undoCancel(sessionId: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionUndoCancel(SessionTraySessionAction.newBuilder().setSessionId(sessionId)))
    }

    fun setSessionQuestionIndex(sessionId: String, questionId: String, questionIndex: Int) = host.send {
        setSession(SessionEvent.newBuilder().setSessionSetQuestionIndex(
            SessionQuestionStepAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setQuestionIndex(questionIndex),
        ))
    }

    fun loadEarlierSessionHistory(sessionId: String, auto: Boolean = false, windowFirstSeq: Long = 0L) = host.send {
        setSession(SessionEvent.newBuilder().setSessionLoadEarlier(SessionLoadEarlierAction.newBuilder().setSessionId(sessionId).setAuto(auto).setWindowFirstSeq(windowFirstSeq)))
    }

    fun editApprovalDeny(sessionId: String, approvalId: String, denyingOpen: Boolean, fromHome: Boolean = false) = host.send {
        setSession(SessionEvent.newBuilder().setSessionApprovalUi(
            SessionApprovalUiAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setDenyingOpen(denyingOpen)
                .setFromHome(fromHome),
        ))
    }

    fun reportApprovalLayout(
        sessionId: String,
        approvalId: String,
        isHome: Boolean,
        isPage: Boolean,
        bodyVersion: String,
        measured: Boolean,
        overflows: Boolean,
        atBottom: Boolean,
        setExpanded: Boolean = false,
        expanded: Boolean = false,
    ) {
        val seq = host.nextApprovalLayoutSeq.incrementAndGet()
        host.send {
            val b = SessionApprovalUiAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setFromHome(isHome)
                .setIsPage(isPage)
                .setBodyVersion(bodyVersion)
                .setMeasured(measured)
                .setOverflows(overflows)
                .setAtBottom(atBottom)
                .setReportSeq(seq)
            if (setExpanded) b.setExpanded(expanded)
            setSession(SessionEvent.newBuilder().setSessionApprovalUi(b))
        }
    }

    fun setSessionDockFold(sessionId: String, foldKey: String, folded: Boolean) = host.send {
        setSession(SessionEvent.newBuilder().setSessionSetDockFold(
            SessionSetDockFoldAction.newBuilder()
                .setSessionId(sessionId)
                .setFoldKey(foldKey)
                .setFolded(folded),
        ))
    }

    fun resolveApproval(
        sessionId: String,
        approvalId: String,
        allow: Boolean,
        always: Boolean = false,
        denyReason: String = "",
        observedEventSeq: Long = 0L,
        fromPage: Boolean = false,
        fromNotification: Boolean = false,
    ) = host.send {
        setSession(SessionEvent.newBuilder().setSessionResolveApproval(
            SessionResolveApprovalAction.newBuilder()
                .setSessionId(sessionId)
                .setApprovalId(approvalId)
                .setAllow(allow)
                .setAlways(always)
                .setDenyReason(denyReason)
                .setObservedEventSeq(observedEventSeq)
                .setFromPage(fromPage)
                .setFromNotification(fromNotification),
        ))
    }

    fun toggleQuestionOption(sessionId: String, questionId: String, optionNum: Int) = host.send {
        setSession(SessionEvent.newBuilder().setSessionToggleQuestionOption(
            SessionToggleQuestionOptionAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setOptionNum(optionNum),
        ))
    }

    fun answerQuestion(
        sessionId: String,
        questionId: String,
        optionNum: Int = 0,
        optionNums: List<Int> = emptyList(),
    ) = host.send {
        setSession(SessionEvent.newBuilder().setSessionAnswerQuestion(
            SessionAnswerQuestionAction.newBuilder()
                .setSessionId(sessionId)
                .setQuestionId(questionId)
                .setOptionNum(optionNum)
                .addAllOptionNums(optionNums),
        ))
    }

    fun answerPlan(sessionId: String, choice: PlanChoice) = host.send {
        setSession(SessionEvent.newBuilder().setSessionAnswerPlan(SessionAnswerPlanAction.newBuilder().setSessionId(sessionId).setChoice(choice)))
    }

    fun sessionSimpleCommand(sessionId: String, kind: SessionSimpleCommandKind) = host.send {
        setSession(SessionEvent.newBuilder().setSessionSimpleCommand(SessionSimpleCommandAction.newBuilder().setSessionId(sessionId).setKind(kind)))
    }

    fun renameSession(sessionId: String, title: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionRename(SessionRenameAction.newBuilder().setSessionId(sessionId).setTitle(title)))
    }

    fun setApprovalMode(sessionId: String, mode: ApprovalMode) = host.send {
        setSession(SessionEvent.newBuilder().setSessionSetApprovalMode(SessionSetApprovalModeAction.newBuilder().setSessionId(sessionId).setMode(mode)))
    }

    fun setSessionModel(sessionId: String, model: String, effort: String = "") = host.send {
        setSession(SessionEvent.newBuilder().setSessionSetModel(SessionSetModelAction.newBuilder().setSessionId(sessionId).setModel(model).setEffort(effort)))
    }

    fun retrySessionCommand(sessionId: String, slotKey: String) = host.send {
        setSession(SessionEvent.newBuilder().setSessionRetryCommand(SessionRetryCommandAction.newBuilder().setSessionId(sessionId).setSlotKey(slotKey)))
    }
}

internal fun CoreHost.handleMediaEffect(effect: MediaEffect): Boolean {
    when (effect.effectCase) {
        MediaEffect.EffectCase.SESSION_RESTORE_COMPOSER ->
            emitRestoreComposer(effect.sessionRestoreComposer)
        MediaEffect.EffectCase.SESSION_IMAGE_LOADED -> {
            val res = effect.sessionImageLoaded
            pendingImageFetches.remove(res.opId)?.complete(res)
        }
        MediaEffect.EffectCase.SHARED_FILE_SCAN_LOCAL -> onSharedFileScanLocal(effect.sharedFileScanLocal)
        MediaEffect.EffectCase.SHARED_FILE_INSPECT_DISK -> onSharedFileInspectDisk(effect.sharedFileInspectDisk)
        MediaEffect.EffectCase.SHARED_FILE_WRITE_CHUNK -> onSharedFileWriteChunk(effect.sharedFileWriteChunk)
        MediaEffect.EffectCase.SHARED_FILE_VERIFY_AND_COMMIT ->
            onSharedFileVerifyAndCommit(effect.sharedFileVerifyAndCommit)
        MediaEffect.EffectCase.SHARED_FILE_DELETE_PARTIAL -> onSharedFileDeletePartial(effect.sharedFileDeletePartial)
        MediaEffect.EffectCase.SHARED_FILE_DELETE_LOCAL -> onSharedFileDeleteLocal(effect.sharedFileDeleteLocal)
        MediaEffect.EffectCase.SHARED_FILE_DELETE_SESSION -> onSharedFileDeleteSession(effect.sharedFileDeleteSession)
        MediaEffect.EffectCase.SHARED_FILE_CLEAR_ALL -> onSharedFileClearAll(effect.sharedFileClearAll)
        MediaEffect.EffectCase.SHARED_FILE_COMPLETED -> onSharedFileCompleted(effect.sharedFileCompleted)
        MediaEffect.EffectCase.DRAFT_STORAGE_LIST -> onDraftStorageList(effect.draftStorageList)
        MediaEffect.EffectCase.DRAFT_STORAGE_READ -> onDraftStorageRead(effect.draftStorageRead)
        MediaEffect.EffectCase.DRAFT_STORAGE_WRITE -> onDraftStorageWrite(effect.draftStorageWrite)
        MediaEffect.EffectCase.DRAFT_STORAGE_DELETE -> onDraftStorageDelete(effect.draftStorageDelete)
        MediaEffect.EffectCase.DRAFT_STORAGE_CLEAR_ALL -> onDraftStorageClearAll(effect.draftStorageClearAll)
        MediaEffect.EffectCase.ATTACHMENT_PREPARE_IMAGE -> onAttachmentPrepareImage(effect.attachmentPrepareImage)
        MediaEffect.EffectCase.ATTACHMENT_HASH_FILE -> onAttachmentHashFile(effect.attachmentHashFile)
        MediaEffect.EffectCase.ATTACHMENT_READ_CHUNK -> onAttachmentReadChunk(effect.attachmentReadChunk)
        MediaEffect.EffectCase.ATTACHMENT_RELEASE_LOCAL -> onAttachmentReleaseLocal(effect.attachmentReleaseLocal)
        MediaEffect.EffectCase.EFFECT_NOT_SET, null -> return false
    }
    return true
}
