package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeout

internal const val BOOTSTRAP_RETRY_TIMEOUT_MS = 30_000L

private inline val CoreHostSecurityOps.host: CoreHost get() = this as CoreHost

private inline fun CoreHost.sendOnboardingEdit(block: CoreEvent.Builder.() -> Unit): Long {
    val seq = nextOnboardingEditSeq.incrementAndGet()
    dispatch(CoreEvent.newBuilder().apply(block).build()) {
        processedOnboardingEditSeq.accumulateAndGet(seq, ::maxOf)
    }
    return seq
}

sealed interface CoreHostSecurityOps {
    suspend fun refreshDevices() {
        host.dispatchAndWait(CoreEvent.newBuilder().setRefreshDevices(RefreshDevicesAction.getDefaultInstance()).build())
    }

    suspend fun pushRpc(block: PushRpcAction.Builder.() -> Unit): PushRpcResultEffect {
        val opId = host.nextPushRpcOpId.getAndIncrement()
        val deferred = CompletableDeferred<PushRpcResultEffect>()
        host.pendingPushRpcs[opId] = deferred
        host.dispatch(
            CoreEvent.newBuilder()
                .setPushRpc(PushRpcAction.newBuilder().setOpId(opId).apply(block))
                .build(),
        )
        return try {
            deferred.await()
        } finally {
            host.pendingPushRpcs.remove(opId, deferred)
        }
    }

    fun sendSecurityConfig(
        account: String,
        deviceId: String,
        server: String = "",
        inlineCrypto: Boolean = true,
        foreground: Boolean = true,
        platform: String = "",
        deviceDescription: String = "",
    ) = host.send {
        setSecurityConfig(
            SecurityConfigEvent.newBuilder()
                .setAccount(account)
                .setDeviceId(deviceId)
                .setServer(server)
                .setInlineCrypto(inlineCrypto)
                .setForeground(foreground)
                .setPlatform(platform)
                .setDeviceDescription(deviceDescription),
        )
    }

    fun sendSecurityForeground(foreground: Boolean) = host.send {
        setSecurityForeground(SecurityForegroundEvent.newBuilder().setForeground(foreground))
    }

    /** Clears only Remote-owned sync/transport/cache callbacks when detaching Remote from a shared CoreHost. */
    fun clearRemoteCallbacks() {
        val h = host
        h.onOpenStream = {}
        h.onCloseStream = {}
        h.onCacheRead = {}
        h.onCacheWrite = {}
        h.onCacheDelete = {}
        h.onDispatchCommand = {}
        h.onCancelDispatch = {}
        h.onSaveHomeScope = {}
        h.onDirectPreference = {}
        h.onSecurityTokenUpdated = {}
        h.onSecurityStatusChanged = {}
        h.onDirectSignalSend = {}
        h.onDirectPcCreate = {}
        h.onDirectPcDescribe = {}
        h.onDirectPcSetRemote = {}
        h.onDirectPcAddCandidates = {}
        h.onDirectPcConfirm = {}
        h.onDirectPcClose = {}
        h.onDirectPcSendProbe = {}
        h.onDirectDcReadStats = {}
        h.onTerminalDirectSend = {}
        h.onWatchedSessions = {}
        h.onUsageCacheRequest = {}
        h.onUsageCacheWrite = {}
        h.onHydrateUsageCache = {}
        h.onScheduleReadCache = {}
        h.onScheduleWriteCache = {}
        h.onScheduleDeleteCache = {}
        h.onScheduleLoadSeen = {}
        h.onScheduleSaveSeen = {}
        h.onScheduleDismissNotifications = {}
    }

    fun clientInit(
        uiLocale: String = host.initialLocale,
        platform: String = "android",
        deviceDescription: String = "",
        inlineCrypto: Boolean = true,
        foreground: Boolean = true,
        networkAvailable: Boolean = true,
        networkSignature: String = "",
        initialUrl: String = "",
        defaultServer: String = "",
        requestStoragePersist: Boolean = false,
    ) = host.send {
        setClientInit(
            ClientInitEvent.newBuilder()
                .setUiLocale(uiLocale).setPlatform(platform).setDeviceDescription(deviceDescription)
                .setInlineCrypto(inlineCrypto).setForeground(foreground).setNetworkAvailable(networkAvailable)
                .setNetworkSignature(networkSignature).setInitialUrl(initialUrl)
                .setDefaultServer(defaultServer).setRequestStoragePersist(requestStoragePersist),
        )
    }

    fun sendStoragePersistResult(opId: Long, persisted: Boolean) = host.send {
        setStoragePersistResult(StoragePersistResultEvent.newBuilder().setOpId(opId).setPersisted(persisted))
    }

    fun sendPushUnregistered(opId: Long) = host.send {
        setPushUnregistered(PushUnregisteredEvent.newBuilder().setOpId(opId))
    }

    fun sendAccountCachesCleared(opId: Long, error: String = "") = host.send {
        setAccountCachesCleared(AccountCachesClearedEvent.newBuilder().setOpId(opId).setError(error))
    }

    fun appRootRetryBootstrap() = host.send {
        setAppRootRetryBootstrap(AppRootRetryBootstrapAction.getDefaultInstance())
    }

    /** Re-runs bootstrap and waits for it to settle; a bootstrap that never settles fails after [timeoutMs]. */
    suspend fun retryBootstrapAndAwait(timeoutMs: Long = BOOTSTRAP_RETRY_TIMEOUT_MS): AppRootViewModel {
        if (host.closed.get()) throw IllegalStateException("core closed")
        val d = CompletableDeferred<AppRootViewModel>()
        host.dispatchAction {
            synchronized(host.appRootSettleWaiters) { host.appRootSettleWaiters.add(d) }
            host.sendOnWorker { setAppRootRetryBootstrap(AppRootRetryBootstrapAction.getDefaultInstance()) }
        }
        try {
            return withTimeout(timeoutMs) { d.await() }
        } finally {
            synchronized(host.appRootSettleWaiters) { host.appRootSettleWaiters.remove(d) }
        }
    }

    fun appRootVerifyPendingOp() = host.send {
        setAppRootVerifyPendingOp(AppRootVerifyPendingOpAction.getDefaultInstance())
    }

    fun appRootDismissUpgradeNotice() = host.send {
        setAppRootDismissUpgradeNotice(AppRootDismissUpgradeNoticeAction.getDefaultInstance())
    }

    fun onboardingSetMode(
        mode: OnboardingMode,
        initialUrl: String = "",
        existingRepair: Boolean = false,
        existingServer: String = "",
    ) = host.send {
        setOnboardingSetMode(
            OnboardingSetModeAction.newBuilder()
                .setMode(mode).setInitialUrl(initialUrl)
                .setExistingRepair(existingRepair).setExistingServer(existingServer),
        )
    }

    fun onboardingCreateEdit(serverInput: String? = null, codeSavedChecked: Boolean? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingCreateEditAction.newBuilder()
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        if (codeSavedChecked != null) b.setHasCodeSavedChecked(true).setCodeSavedChecked(codeSavedChecked)
        setOnboardingCreateEdit(b)
    }

    fun onboardingCreateSubmit(
        serverInput: String = "",
        setupToken: String = "",
        confirmCodeSaved: Boolean = false,
    ) = host.send {
        setOnboardingCreateSubmit(
            OnboardingCreateSubmitAction.newBuilder()
                .setServerInput(serverInput).setSetupToken(setupToken).setConfirmCodeSaved(confirmCodeSaved),
        )
    }

    fun onboardingJoinEdit(codeInput: String? = null, serverInput: String? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingJoinEditAction.newBuilder()
        if (codeInput != null) b.setHasCodeInput(true).setCodeInput(codeInput)
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        setOnboardingJoinEdit(b)
    }

    fun onboardingJoinSubmit(rawLink: String = "", serverInput: String = "", codeInput: String = "") = host.send {
        setOnboardingJoinSubmit(
            OnboardingJoinSubmitAction.newBuilder()
                .setRawLink(rawLink).setServerInput(serverInput).setCodeInput(codeInput),
        )
    }

    fun onboardingJoinConfirmSas() = host.send {
        setOnboardingJoinConfirmSas(OnboardingJoinConfirmSasAction.getDefaultInstance())
    }

    fun onboardingJoinCancel() = host.send {
        setOnboardingJoinCancel(OnboardingJoinCancelAction.getDefaultInstance())
    }

    fun onboardingJoinBannerAction() = host.send {
        setOnboardingJoinBannerAction(OnboardingJoinBannerAction.getDefaultInstance())
    }

    fun onboardingRecoveryEdit(serverInput: String? = null, codeSavedChecked: Boolean? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingRecoveryEditAction.newBuilder()
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        if (codeSavedChecked != null) b.setHasCodeSavedChecked(true).setCodeSavedChecked(codeSavedChecked)
        setOnboardingRecoveryEdit(b)
    }

    fun onboardingRecoveryAction(
        kind: OnboardingRecoveryActionKind,
        serverInput: String = "",
        oldCode: String = "",
    ) = host.send {
        setOnboardingRecoveryAction(
            OnboardingRecoveryAction.newBuilder().setKind(kind).setServerInput(serverInput).setOldCode(oldCode),
        )
    }

    fun addDeviceOpen(replacesDeviceId: String = "", webOrigin: String = "", autoStart: Boolean = true) = host.dispatchAction {
        host.sendOnWorker {
            setAddDeviceOpen(
                AddDeviceOpenAction.newBuilder()
                    .setReplacesDeviceId(replacesDeviceId).setWebOrigin(webOrigin).setAutoStart(autoStart),
            )
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_ADD_DEVICE)
    }

    fun addDeviceClose(replacesDeviceId: String = "") = host.send {
        setAddDeviceClose(AddDeviceCloseAction.newBuilder().setReplacesDeviceId(replacesDeviceId))
    }

    fun addDeviceAction(kind: AddDeviceActionKind, flag: Boolean = false, deviceId: String = "") = host.send {
        setAddDeviceAction(AddDeviceAction.newBuilder().setKind(kind).setFlag(flag).setDeviceId(deviceId))
    }

    fun accountSecurityOpen(
        subpage: AccountSecuritySubpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
    ) = host.dispatchAction {
        host.sendOnWorker { setAccountSecurityOpen(AccountSecurityOpenAction.newBuilder().setSubpage(subpage)) }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY)
    }

    fun accountSecurityAction(
        kind: AccountSecurityActionKind,
        subpage: AccountSecuritySubpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_UNSPECIFIED,
        flag: Boolean = false,
    ) = host.send {
        setAccountSecurityAction(AccountSecurityAction.newBuilder().setKind(kind).setSubpage(subpage).setFlag(flag))
    }

    fun handoffAction(
        kind: HandoffActionKind,
        targetDeviceId: String = "",
        flag: Boolean = false,
        recoveryCode: String = "",
    ) = host.dispatchAction {
        host.sendOnWorker {
            setHandoffAction(
                HandoffAction.newBuilder()
                    .setKind(kind).setTargetDeviceId(targetDeviceId).setFlag(flag).setRecoveryCode(recoveryCode),
            )
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HANDOFF)
    }

    fun exitRequest(intent: ExitIntentKind, server: String = "") = host.send {
        setExitRequest(ExitRequestAction.newBuilder().setIntent(intent).setServer(server))
    }

    fun accountSecurityClose() = host.send {
        setAccountSecurityClose(AccountSecurityCloseAction.getDefaultInstance())
    }

    fun externalLogout() = host.send {
        setExternalLogout(ExternalLogoutEvent.getDefaultInstance())
    }

    fun exitConfirm(confirm: Boolean) = host.send {
        setExitConfirm(ExitConfirmAction.newBuilder().setConfirm(confirm))
    }
}

internal fun CoreHost.handleSecurityEffect(effect: Effect): Boolean {
    when (effect.effectCase) {
        Effect.EffectCase.SECURITY_KEY_GENERATE,
        Effect.EffectCase.SECURITY_KEY_SIGN,
        Effect.EffectCase.SECURITY_KEY_AGREE,
        Effect.EffectCase.SECURITY_KEY_ENCAPSULATE,
        Effect.EffectCase.SECURITY_KEY_DISCARD,
        Effect.EffectCase.SECURITY_STORAGE,
        Effect.EffectCase.RELAY_RPC,
        Effect.EffectCase.RELAY_RPC_CANCEL -> {
            onSecurityEffect(effect)
        }
        Effect.EffectCase.PUSH_RPC_RESULT -> {
            val res = effect.pushRpcResult
            pendingPushRpcs.remove(res.opId)?.complete(res)
        }
        Effect.EffectCase.SECURITY_TOKEN_UPDATED -> onSecurityTokenUpdated(effect.securityTokenUpdated)
        Effect.EffectCase.SECURITY_WORKFLOW_RESULT ->
            securityClient.handleWorkflowResult(effect.securityWorkflowResult)
        Effect.EffectCase.SECURITY_STATUS_CHANGED -> {
            val st = effect.securityStatusChanged
            if (st.hasStatus()) securityClient.handleStatusChanged(st.status)
            onSecurityStatusChanged(st)
        }
        Effect.EffectCase.SECURITY_NOTIFY_OPENED -> {}
        Effect.EffectCase.REQUEST_STORAGE_PERSIST -> onRequestStoragePersist(effect.requestStoragePersist)
        Effect.EffectCase.UNREGISTER_PUSH_ON_EXIT -> onUnregisterPushOnExit(effect.unregisterPushOnExit)
        Effect.EffectCase.CLEAR_ACCOUNT_CACHES -> onClearAccountCaches(effect.clearAccountCaches)
        Effect.EffectCase.ACCOUNT_RUNTIME_CHANGED -> {
            val eff = effect.accountRuntimeChanged
            if (!eff.active && !eff.removed) {
                val canceledErr = CommandException("canceled", UiMessages.terminalAndroidClosed().messageText())
                for ((k, w) in pendingPushRpcs.entries.toList()) {
                    if (pendingPushRpcs.remove(k, w)) w.completeExceptionally(canceledErr)
                }
                for ((k, w) in pendingImageFetches.entries.toList()) {
                    if (pendingImageFetches.remove(k, w)) w.completeExceptionally(canceledErr)
                }
            }
            onAccountRuntimeChanged(eff)
        }
        Effect.EffectCase.DISMISS_UPGRADE_NOTICE -> onDismissUpgradeNotice()
        Effect.EffectCase.PERSIST_LAST_SERVER -> onPersistLastServer(effect.persistLastServer)
        else -> return false
    }
    return true
}
