import Foundation
import os
import RACore
import RAProto

protocol CoreHostExecutor: AnyObject, Sendable {
    var account: Account { get }
    var directSupported: Bool { get }
    var directServerHost: String { get }
    var directConfiguredStun: String { get }
    func installCoreHooks(_ hooks: Remote.CoreHooks) async
    func openStream(legId: UInt64, helloFrame: Data, callbacks: Remote.StreamCallbacks) async
    func closeStream(legId: UInt64) async
    func executeCacheRead(_ effect: PBCoreCacheReadEffect) async -> PBCoreEvent
    func pinSessionOpen(_ sessionId: String)
    func executeCacheWrite(_ effect: PBCoreCacheWriteEffect) async
    func executeCacheDelete(_ effect: PBCoreCacheDeleteEffect, onSessionRemoved: (@Sendable (String) async -> Void)?) async
    func readScheduleCacheBlob(_ machineId: String) async throws -> Data?
    func writeScheduleCacheBlob(_ machineId: String, blob: Data) async
    func deleteScheduleCache(_ machineId: String) async
    func loadDirectPreferences() -> [String: Bool]
    func persistDirectPreference(_ machineId: String, enabled: Bool) throws
    func detachDirectStreams()
    func applySecurityTokenUpdated(_ eff: PBSecurityTokenUpdatedEffect) async
    func applySecurityStatusSnapshot(_ status: PBSecurityWorkflowStatus) async
    func handleDirectSignalSend(_ eff: PBCoreDirectSignalSendEffect) -> Bool
    func handleDirectPcCreate(_ eff: PBCoreDirectPcCreateEffect)
    func handleDirectPcDescribe(_ eff: PBCoreDirectPcDescribeEffect) async
    func handleDirectPcSetRemote(_ eff: PBCoreDirectPcSetRemoteEffect) async
    func handleDirectPcAddCandidates(_ eff: PBCoreDirectPcAddCandidatesEffect) async
    func handleDirectPcConfirm(_ eff: PBCoreDirectPcConfirmEffect)
    func handleDirectPcClose(_ eff: PBCoreDirectPcCloseEffect)
    func handleDirectPcSendProbe(_ eff: PBCoreDirectPcSendProbeEffect)
    func handleDirectDcReadStats(_ eff: PBCoreDirectDcReadStatsEffect) async
    func handleDirectDcSendMessage(_ eff: PBCoreDirectDcSendMessageEffect)
    func handleDirectDcCancelSend(_ eff: PBCoreDirectDcCancelSendEffect)
    func handleTerminalRelaySend(_ eff: PBTerminalRelaySendEffect)
    func handleTerminalOpenSocket(_ eff: PBTerminalOpenSocketEffect)
    func handleTerminalCloseSocket(_ eff: PBTerminalCloseSocketEffect)
    func handleTerminalDeliverOutput(_ eff: PBTerminalDeliverOutputEffect)
    func handleTerminalStateChanged(_ eff: PBTerminalStateChangedEffect)
    func handleSessionImageLoaded(_ eff: PBSessionImageLoadedEffect)
    func close() async
}

extension CoreHostExecutor {
    var directSupported: Bool { false }
    var directServerHost: String { "" }
    var directConfiguredStun: String { "" }
    func applySecurityTokenUpdated(_ eff: PBSecurityTokenUpdatedEffect) async {}
    func applySecurityStatusSnapshot(_ status: PBSecurityWorkflowStatus) async {}
    func readScheduleCacheBlob(_ machineId: String) async throws -> Data? { nil }
    func writeScheduleCacheBlob(_ machineId: String, blob: Data) async {}
    func deleteScheduleCache(_ machineId: String) async {}
    func loadDirectPreferences() -> [String: Bool] { [:] }
    func persistDirectPreference(_ machineId: String, enabled: Bool) throws {}
    func detachDirectStreams() {}
    func pinSessionOpen(_ sessionId: String) {}
    func handleDirectSignalSend(_ eff: PBCoreDirectSignalSendEffect) -> Bool { false }
    func handleDirectPcCreate(_ eff: PBCoreDirectPcCreateEffect) {}
    func handleDirectPcDescribe(_ eff: PBCoreDirectPcDescribeEffect) async {}
    func handleDirectPcSetRemote(_ eff: PBCoreDirectPcSetRemoteEffect) async {}
    func handleDirectPcAddCandidates(_ eff: PBCoreDirectPcAddCandidatesEffect) async {}
    func handleDirectPcConfirm(_ eff: PBCoreDirectPcConfirmEffect) {}
    func handleDirectPcClose(_ eff: PBCoreDirectPcCloseEffect) {}
    func handleDirectPcSendProbe(_ eff: PBCoreDirectPcSendProbeEffect) {}
    func handleDirectDcReadStats(_ eff: PBCoreDirectDcReadStatsEffect) async {}
    func handleDirectDcSendMessage(_ eff: PBCoreDirectDcSendMessageEffect) {}
    func handleDirectDcCancelSend(_ eff: PBCoreDirectDcCancelSendEffect) {}
    func handleTerminalRelaySend(_ eff: PBTerminalRelaySendEffect) {}
    func handleTerminalOpenSocket(_ eff: PBTerminalOpenSocketEffect) {}
    func handleTerminalCloseSocket(_ eff: PBTerminalCloseSocketEffect) {}
    func handleTerminalDeliverOutput(_ eff: PBTerminalDeliverOutputEffect) {}
    func handleTerminalStateChanged(_ eff: PBTerminalStateChangedEffect) {}
    func handleSessionImageLoaded(_ eff: PBSessionImageLoadedEffect) {}
}

extension Remote: CoreHostExecutor {}

extension CoreHost {
    struct SecurityHostCallbacks: Sendable {
        var onUnregisterPushOnExit: @Sendable (PBUnregisterPushOnExitEffect) async -> Void = { _ in }
        var onClearAccountCaches: @Sendable (PBClearAccountCachesEffect) async -> Void = { _ in }
        var onAccountRuntimeChanged: @Sendable (PBAccountRuntimeChangedEffect) async -> Void = { _ in }
        var onDismissUpgradeNotice: @Sendable () -> Void = {}
        var onPersistLastServer: @Sendable (String) async -> Void = { _ in }
    }

    #if DEBUG
    /// Creates a process-wide single-core host that starts via `ClientInitEvent` before any
    /// account is loaded and keeps one `CoreClient` + `SecurityExecutor` across account lifecycles.
    static func singleCore(
        store: any SecurityStoreV4,
        http: HTTP,
        allowPlainHttp: Bool,
        screens: CoreScreens,
        defaults: UserDefaults = .standard,
        sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot),
        sharedFileQueue: SharedFileStorageQueue = .shared,
        pendingStore: PendingScope = PendingStore.ephemeral().scoped(),
        draftStorageQueue: DraftStorageQueue = .shared,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles(),
        demoDirectories: DirectorySource? = nil,
        demoModels: [String: PBListModelsResponse] = [:],
        demoMode: Bool = false,
        scopeHmacKey: Data = Data(),
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        sleep: @escaping Sleeper = realSleep,
        relayRpcOverride: SecurityExecutor.RelayRpcOverride? = nil,
        callbacks: SecurityHostCallbacks = SecurityHostCallbacks(),
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in },
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
    ) throws -> CoreHost {
        try singleCoreImpl(
            store: store,
            http: http,
            allowPlainHttp: allowPlainHttp,
            screens: screens,
            defaults: defaults,
            sharedFileStore: sharedFileStore,
            sharedFileQueue: sharedFileQueue,
            pendingStore: pendingStore,
            draftStorageQueue: draftStorageQueue,
            connQualityFiles: connQualityFiles,
            demo: CoreHostDemoOptions(directories: demoDirectories, models: demoModels, mode: demoMode),
            scopeHmacKey: scopeHmacKey,
            clock: clock,
            sleep: sleep,
            relayRpcOverride: relayRpcOverride,
            callbacks: callbacks,
            onNavigate: onNavigate,
            onScheduleNavigate: onScheduleNavigate
        )
    }
    #else
    static func singleCore(
        store: any SecurityStoreV4,
        http: HTTP,
        allowPlainHttp: Bool,
        screens: CoreScreens,
        defaults: UserDefaults = .standard,
        sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot),
        sharedFileQueue: SharedFileStorageQueue = .shared,
        pendingStore: PendingScope = PendingStore.ephemeral().scoped(),
        draftStorageQueue: DraftStorageQueue = .shared,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles(),
        scopeHmacKey: Data = Data(),
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        sleep: @escaping Sleeper = realSleep,
        relayRpcOverride: SecurityExecutor.RelayRpcOverride? = nil,
        callbacks: SecurityHostCallbacks = SecurityHostCallbacks(),
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in },
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
    ) throws -> CoreHost {
        try singleCoreImpl(
            store: store,
            http: http,
            allowPlainHttp: allowPlainHttp,
            screens: screens,
            defaults: defaults,
            sharedFileStore: sharedFileStore,
            sharedFileQueue: sharedFileQueue,
            pendingStore: pendingStore,
            draftStorageQueue: draftStorageQueue,
            connQualityFiles: connQualityFiles,
            demo: .none,
            scopeHmacKey: scopeHmacKey,
            clock: clock,
            sleep: sleep,
            relayRpcOverride: relayRpcOverride,
            callbacks: callbacks,
            onNavigate: onNavigate,
            onScheduleNavigate: onScheduleNavigate
        )
    }
    #endif

    private static func singleCoreImpl(
        store: any SecurityStoreV4,
        http: HTTP,
        allowPlainHttp: Bool,
        screens: CoreScreens,
        defaults: UserDefaults,
        sharedFileStore: SharedFileStore,
        sharedFileQueue: SharedFileStorageQueue,
        pendingStore: PendingScope,
        draftStorageQueue: DraftStorageQueue,
        connQualityFiles: ConnectionQualityFiles,
        demo: CoreHostDemoOptions,
        scopeHmacKey: Data,
        clock: @escaping @Sendable () -> Int64,
        sleep: @escaping Sleeper,
        relayRpcOverride: SecurityExecutor.RelayRpcOverride?,
        callbacks: SecurityHostCallbacks,
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void,
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void
    ) throws -> CoreHost {
        let client = try CoreClient()
        let holder = WeakHost()
        let closedFlag = OSAllocatedUnfairLock<Bool>(initialState: false)
        let secExec = SecurityExecutor(
            store: store,
            http: http,
            allowPlainHttp: allowPlainHttp,
            relayRpcOverride: relayRpcOverride,
            emit: { ev in
                await holder.host?.dispatch(ev)
            }
        )
        let host = CoreHost(
            client: client,
            executor: nil,
            sharedSecurityExecutor: secExec,
            closedFlag: closedFlag,
            securityCallbacks: callbacks,
            screens: screens,
            defaults: ScopeDefaults(defaults),
            scopeHmacKey: scopeHmacKey,
            sharedFileStore: sharedFileStore,
            sharedFileQueue: sharedFileQueue,
            pendingStore: pendingStore,
            draftStorageQueue: draftStorageQueue,
            connQualityFiles: connQualityFiles,
            clock: clock,
            monoClock: hostMonoMs,
            sleep: sleep,
            demo: demo,
            onNavigate: onNavigate,
            onScheduleNavigate: onScheduleNavigate
        )
        holder.host = host
        return host
    }

    // MARK: - Single-Core Security Lifecycle & Semantic UI Actions

    func clientInit(
        platform: String = "ios",
        deviceDescription: String,
        inlineCrypto: Bool = true,
        foreground: Bool,
        networkAvailable: Bool,
        networkSignature: String,
        initialURL: String = "",
        defaultServer: String = "",
        requestStoragePersist: Bool = false,
        exitPushUnregisterMode: PBExitPushUnregisterMode = .localOnly,
        theme: PBThemePreference = .unspecified,
        palette: PBPalettePreference = .unspecified
    ) async {
        guard !closed else { return }
        foregrounded = foreground
        startClockTicker()
        replenishEntropy(minIds: 16, minFloats: 16)
        let initIds = randomIdPool
        let initFloats = unitFloatPool
        randomIdPool.removeAll(keepingCapacity: true)
        unitFloatPool.removeAll(keepingCapacity: true)
        await dispatch {
            $0.lifecycle.entropyProvided = .with {
                $0.randomIds = initIds
                $0.unitFloats = initFloats
                $0.randomBytes = Self.randomBytes(4096)
            }
        }
        await dispatchClockUpdated()
        let locale = MessageLocale.current
        await dispatch {
            $0.security.clientInit = .with {
                $0.uiLocale = locale
                $0.platform = platform
                $0.deviceDescription = deviceDescription
                $0.inlineCrypto = inlineCrypto
                $0.foreground = foreground
                $0.networkAvailable = networkAvailable
                $0.networkSignature = networkSignature
                $0.initialURL = initialURL
                $0.defaultServer = defaultServer
                $0.requestStoragePersist = requestStoragePersist
                $0.exitPushUnregisterMode = exitPushUnregisterMode
                $0.theme = theme
                $0.palette = palette
            }
        }
    }

    func storagePersistResult(opID: UInt64, persisted: Bool) async {
        await dispatch { $0.security.storagePersistResult = .with { $0.opID = opID; $0.persisted = persisted } }
    }

    func pushUnregistered(opID: UInt64) async {
        await dispatch { $0.security.pushUnregistered = .with { $0.opID = opID } }
    }

    func accountCachesCleared(opID: UInt64, error: String = "") async {
        await dispatch { $0.security.accountCachesCleared = .with { $0.opID = opID; $0.error = error } }
    }

    func externalLogout() async {
        await dispatch { $0.security.externalLogout = PBExternalLogoutEvent() }
    }

    func appRootRetryBootstrap() async {
        await dispatch { $0.security.appRootRetryBootstrap = PBAppRootRetryBootstrapAction() }
    }

    func appRootVerifyPendingOp() async {
        await dispatch { $0.security.appRootVerifyPendingOp = PBAppRootVerifyPendingOpAction() }
    }

    func appRootDismissUpgradeNotice() async {
        await dispatch { $0.security.appRootDismissUpgradeNotice = PBAppRootDismissUpgradeNoticeAction() }
    }

    nonisolated func nextOnboardingEditSeq() -> UInt64 {
        onboardingEditSeqLock.withLock { seq in
            seq &+= 1
            return seq
        }
    }

    func settleOnboardingEditSeq(_ seq: UInt64) async {
        guard seq > 0 else { return }
        await MainActor.run { [screens, seq] in
            if seq > screens.settledOnboardingEditSeq {
                screens.settledOnboardingEditSeq = seq
            }
        }
    }

    func onboardingSetMode(
        _ mode: PBOnboardingMode,
        initialURL: String = "",
        existingRepair: Bool = false,
        existingServer: String = ""
    ) async {
        await dispatch {
            $0.security.onboardingSetMode = .with {
                $0.mode = mode
                $0.initialURL = initialURL
                $0.existingRepair = existingRepair
                $0.existingServer = existingServer
            }
        }
    }

    private func acceptOnboardingEditSeq(_ seq: UInt64, hasCode: Bool, hasServer: Bool) -> Bool {
        guard seq > 0 else { return true }
        if hasCode && seq < lastOnboardingCodeEditSeq { return false }
        if hasServer && seq < lastOnboardingServerEditSeq { return false }
        if !hasCode && !hasServer && seq < lastOnboardingEditSeq { return false }
        if hasCode && seq > lastOnboardingCodeEditSeq { lastOnboardingCodeEditSeq = seq }
        if hasServer && seq > lastOnboardingServerEditSeq { lastOnboardingServerEditSeq = seq }
        if seq > lastOnboardingEditSeq { lastOnboardingEditSeq = seq }
        return true
    }

    func onboardingCreateEdit(serverInput: String? = nil, codeSavedChecked: Bool? = nil, seq: UInt64 = 0) async {
        guard acceptOnboardingEditSeq(seq, hasCode: false, hasServer: serverInput != nil) else { return }
        await dispatch {
            $0.security.onboardingCreateEdit = .with {
                if let serverInput { $0.hasServerInput_p = true; $0.serverInput = serverInput }
                if let codeSavedChecked { $0.hasCodeSavedChecked_p = true; $0.codeSavedChecked = codeSavedChecked }
            }
        }
        await settleOnboardingEditSeq(seq)
    }

    func onboardingCreateSubmit(
        serverInput: String = "",
        setupToken: String = "",
        confirmCodeSaved: Bool = false
    ) async {
        await dispatch {
            $0.security.onboardingCreateSubmit = .with {
                $0.serverInput = serverInput
                $0.setupToken = setupToken
                $0.confirmCodeSaved = confirmCodeSaved
            }
        }
    }

    func onboardingJoinEdit(codeInput: String? = nil, serverInput: String? = nil, seq: UInt64 = 0) async {
        guard acceptOnboardingEditSeq(seq, hasCode: codeInput != nil, hasServer: serverInput != nil) else { return }
        await dispatch {
            $0.security.onboardingJoinEdit = .with {
                if let codeInput { $0.hasCodeInput_p = true; $0.codeInput = codeInput }
                if let serverInput { $0.hasServerInput_p = true; $0.serverInput = serverInput }
            }
        }
        await settleOnboardingEditSeq(seq)
    }

    func onboardingJoinSubmit(rawLink: String = "", serverInput: String = "", codeInput: String = "") async {
        await dispatch {
            $0.security.onboardingJoinSubmit = .with {
                $0.rawLink = rawLink
                $0.serverInput = serverInput
                $0.codeInput = codeInput
            }
        }
    }

    func onboardingJoinConfirmSAS() async {
        await dispatch { $0.security.onboardingJoinConfirmSas = PBOnboardingJoinConfirmSasAction() }
    }

    func onboardingJoinCancel() async {
        await dispatch { $0.security.onboardingJoinCancel = PBOnboardingJoinCancelAction() }
    }

    func onboardingJoinBannerAction() async {
        await dispatch { $0.security.onboardingJoinBannerAction = PBOnboardingJoinBannerAction() }
    }

    func onboardingRecoveryEdit(serverInput: String? = nil, codeSavedChecked: Bool? = nil, seq: UInt64 = 0) async {
        guard acceptOnboardingEditSeq(seq, hasCode: false, hasServer: serverInput != nil) else { return }
        await dispatch {
            $0.security.onboardingRecoveryEdit = .with {
                if let serverInput { $0.hasServerInput_p = true; $0.serverInput = serverInput }
                if let codeSavedChecked { $0.hasCodeSavedChecked_p = true; $0.codeSavedChecked = codeSavedChecked }
            }
        }
        await settleOnboardingEditSeq(seq)
    }

    func onboardingRecoveryAction(
        _ kind: PBOnboardingRecoveryActionKind,
        serverInput: String = "",
        oldCode: String = ""
    ) async {
        await dispatch {
            $0.security.onboardingRecoveryAction = .with {
                $0.kind = kind
                $0.serverInput = serverInput
                $0.oldCode = oldCode
            }
        }
    }

    func addDeviceOpen(replacesDeviceID: String = "", webOrigin: String = "", autoStart: Bool = true) async {
        activeSubscreens.insert(.addDevice)
        await dispatch {
            $0.security.addDeviceOpen = .with {
                $0.replacesDeviceID = replacesDeviceID
                $0.webOrigin = webOrigin
                $0.autoStart = autoStart
            }
        }
    }

    func addDeviceClose(replacesDeviceID: String = "") async {
        await dispatch { $0.security.addDeviceClose = .with { $0.replacesDeviceID = replacesDeviceID } }
        activeSubscreens.remove(.addDevice)
    }

    func addDeviceAction(_ kind: PBAddDeviceActionKind, flag: Bool = false, deviceID: String = "") async {
        activeSubscreens.insert(.addDevice)
        await dispatch {
            $0.security.addDeviceAction = .with {
                $0.kind = kind
                $0.flag = flag
                $0.deviceID = deviceID
            }
        }
    }

    func accountSecurityOpen(subpage: PBAccountSecuritySubpage = .overview) async {
        activeSubscreens.insert(.accountSecurity)
        await dispatch { $0.security.accountSecurityOpen = .with { $0.subpage = subpage } }
    }

    func accountSecurityClose() async {
        await dispatch { $0.security.accountSecurityClose = PBAccountSecurityCloseAction() }
        activeSubscreens.remove(.accountSecurity)
    }

    func accountSecurityAction(
        _ kind: PBAccountSecurityActionKind,
        subpage: PBAccountSecuritySubpage = .unspecified,
        flag: Bool = false,
        deviceID: String = ""
    ) async {
        activeSubscreens.insert(.accountSecurity)
        await dispatch {
            $0.security.accountSecurityAction = .with {
                $0.kind = kind
                $0.subpage = subpage
                $0.flag = flag
                $0.deviceID = deviceID
            }
        }
    }

    func handoffAction(
        _ kind: PBHandoffActionKind,
        targetDeviceID: String = "",
        flag: Bool = false,
        recoveryCode: String = ""
    ) async {
        activeSubscreens.insert(.handoff)
        await dispatch {
            $0.security.handoffAction = .with {
                $0.kind = kind
                $0.targetDeviceID = targetDeviceID
                $0.flag = flag
                $0.recoveryCode = recoveryCode
            }
        }
    }

    func exitRequest(intent: PBExitIntentKind, server: String = "") async {
        await dispatch { $0.security.exitRequest = .with { $0.intent = intent; $0.server = server } }
    }

    func exitConfirm(_ confirm: Bool) async {
        await dispatch { $0.security.exitConfirm = .with { $0.confirm = confirm } }
    }

    func openAccountDeletion() async {
        guard !closed else { return }
        accountDeletionOpen = true
        await dispatch { $0.security.deleteAccount = .with { $0.clearError_p = true } }
        await renderTargets([.accountSecurity])
    }

    func closeAccountDeletion() async {
        guard !closed else {
            accountDeletionOpen = false
            return
        }
        await dispatch { $0.security.deleteAccount = .with { $0.clearError_p = true } }
        accountDeletionOpen = false
    }

    func deleteAccount(clearError: Bool = false) async {
        guard !closed else { return }
        if !clearError { accountDeletionOpen = true }
        await dispatch { $0.security.deleteAccount = .with { $0.clearError_p = clearError } }
    }

    // MARK: - Security & Account Lifecycle Effect Handler

    func handleSecurityEffect(_ outer: PBCoreEffect) async -> Bool {
        switch outer.security.effect {
        case .securityNotifyOpened:
            return true

        case .securityKeyGenerate,
             .securityKeySign,
             .securityKeyAgree,
             .securityKeyEncapsulate,
             .securityKeyDiscard,
             .securityStorage:
            guard !demoMode else { return true }
            _ = sharedSecurityExecutor?.handleEffect(outer)
            return true

        case .securityTokenUpdated(let tokenEff):
            guard !demoMode else { return true }
            if let executor {
                await executor.applySecurityTokenUpdated(tokenEff)
            }
            return true

        case .securityWorkflowResult(let resEff):
            guard !demoMode else { return true }
            if resEff.hasStatus, let exec = executor {
                let st = resEff.status
                spawnIO { _ in
                    await exec.applySecurityStatusSnapshot(st)
                }
            }
            return true

        case .securityStatusChanged(let stEff):
            guard !demoMode else { return true }
            if stEff.hasStatus, let exec = executor {
                let st = stEff.status
                spawnIO { _ in
                    await exec.applySecurityStatusSnapshot(st)
                }
            }
            return true

        case .securityCryptoBatch(let batchEff):
            await dispatch {
                $0.security.securityCryptoBatchDone = .with {
                    $0.opID = batchEff.opID
                    $0.error = "crypto batch unavailable on iOS"
                }
            }
            return true

        case .requestStoragePersist(let persistEff):
            await storagePersistResult(opID: persistEff.opID, persisted: true)
            return true

        case .unregisterPushOnExit(let exitEff):
            let handler = securityCallbacks.onUnregisterPushOnExit
            securityCallbackChain.run { [weak self] in
                guard let self, !self.closedFlag.withLock({ $0 }) else { return }
                await handler(exitEff)
            }
            return true

        case .clearAccountCaches_p(let clearEff):
            let handler = securityCallbacks.onClearAccountCaches
            securityCallbackChain.run { [weak self] in
                guard let self, !self.closedFlag.withLock({ $0 }) else { return }
                await handler(clearEff)
            }
            return true

        case .accountRuntimeChanged(let runtimeEff):
            let handler = securityCallbacks.onAccountRuntimeChanged
            securityCallbackChain.run { [weak self] in
                guard let self, !self.closedFlag.withLock({ $0 }) else { return }
                await handler(runtimeEff)
            }
            return true

        case .dismissUpgradeNotice:
            securityCallbacks.onDismissUpgradeNotice()
            return true

        case .persistLastServer(let srvEff):
            let handler = securityCallbacks.onPersistLastServer
            let server = srvEff.server
            securityCallbackChain.run { [weak self] in
                guard let self, !self.closedFlag.withLock({ $0 }) else { return }
                await handler(server)
            }
            return true

        default:
            return false
        }
    }
}
