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
    fun refreshDevices() = host.send {
        setTransport(TransportEvent.newBuilder().setRefreshDevices(RefreshDevicesAction.getDefaultInstance()))
    }

    suspend fun pushRpc(block: PushRpcAction.Builder.() -> Unit): PushRpcResultEffect {
        val opId = host.nextPushRpcOpId.getAndIncrement()
        val deferred = CompletableDeferred<PushRpcResultEffect>()
        host.pendingPushRpcs[opId] = deferred
        if (host.closed.get()) {
            if (host.pendingPushRpcs.remove(opId, deferred)) {
                deferred.completeExceptionally(IllegalStateException("core closed"))
            }
            return deferred.await()
        }
        host.dispatch(
            CoreEvent.newBuilder()
                .setTransport(TransportEvent.newBuilder().setPushRpc(PushRpcAction.newBuilder().setOpId(opId).apply(block)))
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
        setSecurity(SecurityEvent.newBuilder().setSecurityConfig(
            SecurityConfigEvent.newBuilder()
                .setAccount(account)
                .setDeviceId(deviceId)
                .setServer(server)
                .setInlineCrypto(inlineCrypto)
                .setForeground(foreground)
                .setPlatform(platform)
                .setDeviceDescription(deviceDescription),
        ))
    }

    fun sendSecurityForeground(foreground: Boolean) = host.send {
        setSecurity(SecurityEvent.newBuilder().setSecurityForeground(SecurityForegroundEvent.newBuilder().setForeground(foreground)))
    }

    /** Clears only Remote-owned sync/transport/cache callbacks when detaching Remote from a shared CoreHost. */
    fun clearRemoteCallbacks() {
        val h = host
        h.onOpenStream = {}
        h.onCloseStream = {}
        h.onCacheRead = {}
        h.onCacheWrite = {}
        h.onCacheDelete = {}
        h.onDispatchCommand = null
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
        h.onDirectDcSendMessage = {}
        h.onDirectDcCancelSend = {}
        h.onTerminalRelaySend = {}
        h.onTerminalOpenSocket = {}
        h.onTerminalCloseSocket = {}
        h.onTerminalDeliverOutput = {}
        h.onTerminalStateChanged = {}
        h.onUsageCacheRequest = {}
        h.onUsageCacheWrite = {}
        h.onHydrateUsageCache = {}
        h.onScheduleReadCache = {}
        h.onScheduleWriteCache = {}
        h.onScheduleDeleteCache = {}
        h.onScheduleLoadSeen = {}
        h.onScheduleSaveSeen = {}
        h.onScheduleDismissNotifications = {}
        h.onConnectionQualityStore = null
        h.clearMachinePollTimers()
        while (h._navigationEvents.tryReceive().isSuccess) {}
        while (h._scheduleNavigationEvents.tryReceive().isSuccess) {}
        while (h._prepareCleanupEvents.tryReceive().isSuccess) {}
        h.clearRestoreComposerEvents()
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
        exitPushUnregisterMode: ExitPushUnregisterMode = ExitPushUnregisterMode.EXIT_PUSH_UNREGISTER_MODE_FCM,
        theme: ThemePreference = ThemePreference.THEME_PREFERENCE_UNSPECIFIED,
        palette: PalettePreference = PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED,
    ) = host.send {
        setSecurity(SecurityEvent.newBuilder().setClientInit(
            ClientInitEvent.newBuilder()
                .setUiLocale(uiLocale).setPlatform(platform).setDeviceDescription(deviceDescription)
                .setInlineCrypto(inlineCrypto).setForeground(foreground).setNetworkAvailable(networkAvailable)
                .setNetworkSignature(networkSignature).setInitialUrl(initialUrl)
                .setDefaultServer(defaultServer).setRequestStoragePersist(requestStoragePersist)
                .setExitPushUnregisterMode(exitPushUnregisterMode)
                .setTheme(theme)
                .setPalette(palette),
        ))
    }

    fun sendStoragePersistResult(opId: Long, persisted: Boolean) = host.send {
        setSecurity(SecurityEvent.newBuilder().setStoragePersistResult(StoragePersistResultEvent.newBuilder().setOpId(opId).setPersisted(persisted)))
    }

    fun sendPushUnregistered(opId: Long) = host.send {
        setSecurity(SecurityEvent.newBuilder().setPushUnregistered(PushUnregisteredEvent.newBuilder().setOpId(opId)))
    }

    fun sendAccountCachesCleared(opId: Long, error: String = "") = host.send {
        setSecurity(SecurityEvent.newBuilder().setAccountCachesCleared(AccountCachesClearedEvent.newBuilder().setOpId(opId).setError(error)))
    }

    fun appRootRetryBootstrap() = host.send {
        setSecurity(SecurityEvent.newBuilder().setAppRootRetryBootstrap(AppRootRetryBootstrapAction.getDefaultInstance()))
    }

    /** Re-runs bootstrap and waits for it to settle; a bootstrap that never settles fails after [timeoutMs]. */
    suspend fun retryBootstrapAndAwait(timeoutMs: Long = BOOTSTRAP_RETRY_TIMEOUT_MS): AppRootViewModel {
        if (host.closed.get()) throw IllegalStateException("core closed")
        val d = CompletableDeferred<AppRootViewModel>()
        host.dispatchAction {
            synchronized(host.appRootSettleWaiters) { host.appRootSettleWaiters.add(d) }
            host.sendOnWorker { setSecurity(SecurityEvent.newBuilder().setAppRootRetryBootstrap(AppRootRetryBootstrapAction.getDefaultInstance())) }
        }
        try {
            return withTimeout(timeoutMs) { d.await() }
        } finally {
            synchronized(host.appRootSettleWaiters) { host.appRootSettleWaiters.remove(d) }
        }
    }

    fun appRootVerifyPendingOp() = host.send {
        setSecurity(SecurityEvent.newBuilder().setAppRootVerifyPendingOp(AppRootVerifyPendingOpAction.getDefaultInstance()))
    }

    fun appRootDismissUpgradeNotice() = host.send {
        setSecurity(SecurityEvent.newBuilder().setAppRootDismissUpgradeNotice(AppRootDismissUpgradeNoticeAction.getDefaultInstance()))
    }

    fun onboardingSetMode(
        mode: OnboardingMode,
        initialUrl: String = "",
        existingRepair: Boolean = false,
        existingServer: String = "",
    ) = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingSetMode(
            OnboardingSetModeAction.newBuilder()
                .setMode(mode).setInitialUrl(initialUrl)
                .setExistingRepair(existingRepair).setExistingServer(existingServer),
        ))
    }

    fun onboardingCreateEdit(serverInput: String? = null, codeSavedChecked: Boolean? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingCreateEditAction.newBuilder()
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        if (codeSavedChecked != null) b.setHasCodeSavedChecked(true).setCodeSavedChecked(codeSavedChecked)
        setSecurity(SecurityEvent.newBuilder().setOnboardingCreateEdit(b))
    }

    fun onboardingCreateSubmit(
        serverInput: String = "",
        setupToken: String = "",
        confirmCodeSaved: Boolean = false,
    ) = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingCreateSubmit(
            OnboardingCreateSubmitAction.newBuilder()
                .setServerInput(serverInput).setSetupToken(setupToken).setConfirmCodeSaved(confirmCodeSaved),
        ))
    }

    fun onboardingJoinEdit(codeInput: String? = null, serverInput: String? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingJoinEditAction.newBuilder()
        if (codeInput != null) b.setHasCodeInput(true).setCodeInput(codeInput)
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        setSecurity(SecurityEvent.newBuilder().setOnboardingJoinEdit(b))
    }

    fun onboardingJoinSubmit(rawLink: String = "", serverInput: String = "", codeInput: String = "") = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingJoinSubmit(
            OnboardingJoinSubmitAction.newBuilder()
                .setRawLink(rawLink).setServerInput(serverInput).setCodeInput(codeInput),
        ))
    }

    fun onboardingJoinConfirmSas() = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingJoinConfirmSas(OnboardingJoinConfirmSasAction.getDefaultInstance()))
    }

    fun onboardingJoinCancel() = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingJoinCancel(OnboardingJoinCancelAction.getDefaultInstance()))
    }

    fun onboardingJoinBannerAction() = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingJoinBannerAction(OnboardingJoinBannerAction.getDefaultInstance()))
    }

    fun onboardingRecoveryEdit(serverInput: String? = null, codeSavedChecked: Boolean? = null): Long = host.sendOnboardingEdit {
        val b = OnboardingRecoveryEditAction.newBuilder()
        if (serverInput != null) b.setHasServerInput(true).setServerInput(serverInput)
        if (codeSavedChecked != null) b.setHasCodeSavedChecked(true).setCodeSavedChecked(codeSavedChecked)
        setSecurity(SecurityEvent.newBuilder().setOnboardingRecoveryEdit(b))
    }

    fun onboardingRecoveryAction(
        kind: OnboardingRecoveryActionKind,
        serverInput: String = "",
        oldCode: String = "",
    ) = host.send {
        setSecurity(SecurityEvent.newBuilder().setOnboardingRecoveryAction(
            OnboardingRecoveryAction.newBuilder().setKind(kind).setServerInput(serverInput).setOldCode(oldCode),
        ))
    }

    fun addDeviceOpen(replacesDeviceId: String = "", webOrigin: String = "", autoStart: Boolean = true) = host.dispatchAction {
        host.sendOnWorker {
            setSecurity(SecurityEvent.newBuilder().setAddDeviceOpen(
                AddDeviceOpenAction.newBuilder()
                    .setReplacesDeviceId(replacesDeviceId).setWebOrigin(webOrigin).setAutoStart(autoStart),
            ))
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_ADD_DEVICE)
    }

    fun addDeviceClose(replacesDeviceId: String = "") = host.send {
        setSecurity(SecurityEvent.newBuilder().setAddDeviceClose(AddDeviceCloseAction.newBuilder().setReplacesDeviceId(replacesDeviceId)))
    }

    fun addDeviceAction(kind: AddDeviceActionKind, flag: Boolean = false, deviceId: String = "") = host.send {
        setSecurity(SecurityEvent.newBuilder().setAddDeviceAction(AddDeviceAction.newBuilder().setKind(kind).setFlag(flag).setDeviceId(deviceId)))
    }

    fun accountSecurityOpen(
        subpage: AccountSecuritySubpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
    ) = host.dispatchAction {
        host.sendOnWorker { setSecurity(SecurityEvent.newBuilder().setAccountSecurityOpen(AccountSecurityOpenAction.newBuilder().setSubpage(subpage))) }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY)
    }

    fun accountSecurityAction(
        kind: AccountSecurityActionKind,
        subpage: AccountSecuritySubpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_UNSPECIFIED,
        flag: Boolean = false,
        deviceId: String = "",
    ) = host.send {
        setSecurity(
            SecurityEvent.newBuilder().setAccountSecurityAction(
                AccountSecurityAction.newBuilder().setKind(kind).setSubpage(subpage).setFlag(flag).setDeviceId(deviceId),
            ),
        )
    }

    fun handoffAction(
        kind: HandoffActionKind,
        targetDeviceId: String = "",
        flag: Boolean = false,
        recoveryCode: String = "",
    ) = host.dispatchAction {
        host.sendOnWorker {
            setSecurity(SecurityEvent.newBuilder().setHandoffAction(
                HandoffAction.newBuilder()
                    .setKind(kind).setTargetDeviceId(targetDeviceId).setFlag(flag).setRecoveryCode(recoveryCode),
            ))
        }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HANDOFF)
    }

    fun exitRequest(intent: ExitIntentKind, server: String = "") = host.send {
        setSecurity(SecurityEvent.newBuilder().setExitRequest(ExitRequestAction.newBuilder().setIntent(intent).setServer(server)))
    }

    fun accountSecurityClose() = host.send {
        setSecurity(SecurityEvent.newBuilder().setAccountSecurityClose(AccountSecurityCloseAction.getDefaultInstance()))
    }

    fun externalLogout() = host.send {
        setSecurity(SecurityEvent.newBuilder().setExternalLogout(ExternalLogoutEvent.getDefaultInstance()))
    }

    fun exitConfirm(confirm: Boolean) = host.send {
        setSecurity(SecurityEvent.newBuilder().setExitConfirm(ExitConfirmAction.newBuilder().setConfirm(confirm)))
    }

    fun deleteAccount(clearError: Boolean = false) = host.send {
        setSecurity(SecurityEvent.newBuilder().setDeleteAccount(DeleteAccountAction.newBuilder().setClearError(clearError)))
    }
}

internal fun CoreHost.handleSecurityEffect(outer: Effect): Boolean {
    val effect = outer.security
    when (effect.effectCase) {
        SecurityEffect.EffectCase.SECURITY_KEY_GENERATE,
        SecurityEffect.EffectCase.SECURITY_KEY_SIGN,
        SecurityEffect.EffectCase.SECURITY_KEY_AGREE,
        SecurityEffect.EffectCase.SECURITY_KEY_ENCAPSULATE,
        SecurityEffect.EffectCase.SECURITY_KEY_DISCARD,
        SecurityEffect.EffectCase.SECURITY_STORAGE -> {
            onSecurityEffect(outer)
        }
        SecurityEffect.EffectCase.SECURITY_TOKEN_UPDATED -> onSecurityTokenUpdated(effect.securityTokenUpdated)
        SecurityEffect.EffectCase.SECURITY_WORKFLOW_RESULT ->
            securityClient.handleWorkflowResult(effect.securityWorkflowResult)
        SecurityEffect.EffectCase.SECURITY_STATUS_CHANGED -> {
            val st = effect.securityStatusChanged
            if (st.hasStatus()) securityClient.handleStatusChanged(st.status)
            onSecurityStatusChanged(st)
        }
        SecurityEffect.EffectCase.SECURITY_NOTIFY_OPENED -> {}
        SecurityEffect.EffectCase.REQUEST_STORAGE_PERSIST -> onRequestStoragePersist(effect.requestStoragePersist)
        SecurityEffect.EffectCase.UNREGISTER_PUSH_ON_EXIT -> onUnregisterPushOnExit(effect.unregisterPushOnExit)
        SecurityEffect.EffectCase.CLEAR_ACCOUNT_CACHES -> {
            clearMachinePollTimers()
            onClearAccountCaches(effect.clearAccountCaches)
        }
        SecurityEffect.EffectCase.ACCOUNT_RUNTIME_CHANGED -> {
            val eff = effect.accountRuntimeChanged
            if (!eff.active && !eff.removed) {
                clearMachinePollTimers()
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
        SecurityEffect.EffectCase.DISMISS_UPGRADE_NOTICE -> onDismissUpgradeNotice()
        SecurityEffect.EffectCase.PERSIST_LAST_SERVER -> onPersistLastServer(effect.persistLastServer)
        // Android runs clientcore with inlineCrypto = true; SECURITY_CRYPTO_BATCH is unused.
        SecurityEffect.EffectCase.SECURITY_CRYPTO_BATCH,
        SecurityEffect.EffectCase.EFFECT_NOT_SET, null -> return false
    }
    return true
}
