package io.github.lewin671.remoteagent

import android.app.Application
import android.app.KeyguardManager
import android.app.NotificationManager
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.util.Log
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.SecurityExecutor
import io.github.lewin671.remoteagent.core.SecurityStoreV4
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AccountRuntimeChangedEffect
import io.github.lewin671.remoteagent.core.proto.AppRootStage
import io.github.lewin671.remoteagent.core.proto.AppRootViewModel
import io.github.lewin671.remoteagent.core.proto.ClearAccountCachesEffect
import io.github.lewin671.remoteagent.core.proto.ExitPushUnregisterMode
import io.github.lewin671.remoteagent.data.CacheDao
import io.github.lewin671.remoteagent.data.CacheDb
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.data.RoomCache
import io.github.lewin671.remoteagent.data.Vault
import io.github.lewin671.remoteagent.data.everyStep
import io.github.lewin671.remoteagent.data.finishAccountChange
import io.github.lewin671.remoteagent.push.Push
import io.github.lewin671.remoteagent.ui.AccountMemory
import io.github.lewin671.remoteagent.ui.sessionText
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.OkHttpClient

/**
 * The app's single graph: a lazy singleton [CoreHost], the account sync engine ([Remote]), and the
 * local encrypted cache. The [CoreHost] is NEVER instantiated in [onCreate] or by lock-screen FCM
 * push delivery so background notifications never touch unlock-gated Android Keystore private keys.
 */
class RaApp : Application() {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    // What BuildConfig would hold, read from the manifest and resources:
    // see the note on buildConfig in app/build.gradle.kts.
    val versionName: String by lazy {
        packageManager.getPackageInfo(packageName, 0).versionName.orEmpty()
    }
    val buildCommit: String
        get() = getString(R.string.build_commit)

    val debuggable: Boolean
        get() = applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE != 0

    internal fun createVault(
        deleteSecretKeysOverride: (() -> Unit)? = null,
        syncDirectoryOverride: ((java.io.File) -> Unit)? = null,
    ): Vault =
        Vault(
            context = this,
            onLegacyWipe = { clearNonSettingsCaches() },
            onClearAll = { onVaultClearAll() },
            deleteSecretKeysOverride = deleteSecretKeysOverride,
            syncDirectoryOverride = syncDirectoryOverride,
        )

    val vault: Vault by lazy { createVault() }
    @Volatile internal var testSecurityStore: SecurityStoreV4? = null
    @Volatile internal var testDeviceLocked: (() -> Boolean)? = null
    private fun isDeviceLocked(): Boolean = testDeviceLocked?.invoke()
        ?: (getSystemService(KeyguardManager::class.java)?.isDeviceLocked == true)
    private fun AppRootViewModel.isStorageBootstrapError(): Boolean =
        stage == AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR && !bootstrapError.canReset
    val prefs: Prefs by lazy { Prefs(this) }
    internal val directPrefs by lazy { io.github.lewin671.remoteagent.transport.SharedPrefsDirectPreferenceStore(this) }
    internal val rtcFactory: io.github.lewin671.remoteagent.core.transport.RtcFactory by lazy { io.github.lewin671.remoteagent.transport.AndroidRtcFactory(this) }
    @Volatile internal var testRtcFactory: io.github.lewin671.remoteagent.core.transport.RtcFactory? = null
    @Volatile internal var testStunUrls: List<String>? = null
    @Volatile internal var testCacheDaoDecorator: ((CacheDao) -> CacheDao)? = null
    private val dbLazy = lazy { CacheDb.open(this) }
    val db: CacheDb get() = dbLazy.value
    val eventAccess by lazy { io.github.lewin671.remoteagent.data.EventAccess(this) }
    private val httpLazy = lazy { Api.defaultHttp() }
    val http: OkHttpClient get() = httpLazy.value
    val attachments by lazy { io.github.lewin671.remoteagent.data.AttachmentManager(this) { _remote.value } }
    val imageEnvelopes by lazy { io.github.lewin671.remoteagent.data.ImageEnvelopes(this) }
    val sharedFiles by lazy { io.github.lewin671.remoteagent.data.SharedFileManager(this) { _remote.value } }
    internal val connectionQualityStore by lazy {
        io.github.lewin671.remoteagent.core.FileConnectionQualityStore(
            java.io.File(java.io.File(filesDir, "diagnostics"), "connection-quality.json"),
        )
    }

    private val coreHostLock = Any()
    @Volatile private var _coreHost: CoreHost? = null
    private var coreSecurityExecutor: SecurityExecutor? = null
    @Volatile private var clientInitDispatched = false

    /** Exposed for tests verifying that lock-screen push delivery never instantiates CoreHost. */
    internal val hasCoreHostForTest: Boolean
        get() = _coreHost != null

    /** Releases the lazy singleton CoreHost, active Remote, and test resources during fixture teardown. */
    internal fun closeCoreHostForTest() {
        testCacheDaoDecorator = null
        val old = _remote.value
        _remote.value = null
        remoteLeases.clear()
        old?.close()
        Push.close()
        io.github.lewin671.remoteagent.ui.SettingsExecutor.detach()
        synchronized(coreHostLock) {
            coreSecurityExecutor?.close()
            coreSecurityExecutor = null
            _coreHost?.close()
            _coreHost = null
            clientInitDispatched = false
        }
        if (dbLazy.isInitialized()) runCatching { db.close() }
        if (httpLazy.isInitialized()) runCatching {
            http.dispatcher.cancelAll()
            http.connectionPool.evictAll()
        }
    }

    private val foregroundGatedSecurityStore: SecurityStoreV4
        get() = testSecurityStore ?: object : SecurityStoreV4 by vault {
            override fun loadLoginToken(server: String, deviceId: String) =
                if (foreground) vault.loadLoginToken(server, deviceId) else null
        }

    private val _remote = MutableStateFlow<Remote?>(null)
    val remote: StateFlow<Remote?> = _remote.asStateFlow()

    /** The session page currently visible; cleared when its activity stops or leaves it. */
    @Volatile internal var visibleSession: String? = null
    internal val remoteLeases = BackgroundRemoteLeaseManager<Remote>(
        start = { it.start() },
        stop = { it.stop() },
    )
    private val foreground: Boolean
        get() = remoteLeases.isForeground
    internal val isForeground: Boolean
        get() = remoteLeases.isForeground
    @Volatile private var erasePending = false
    val acceptsPush: Boolean
        get() = !erasePending && vault.hasAccount()

    /** The server of the account just left, to fill in when joining again. Only in memory. */
    @Volatile var lastServer = ""

    private data class ObservedNetwork(
        val signature: String,
        val available: Boolean,
        val snapshot: NetworkSnapshot? = null,
    )

    // Serializes Remote attach/detach and exit cache clearing so network/lifecycle callbacks
    // never race with logout or account enrollment.
    private val accountLock = Mutex()
    @Volatile private var observedNetwork: ObservedNetwork? = null

    /**
     * Returns the process-wide lazy singleton [CoreHost], creating it on first foreground UI entry
     * or post-unlock background approval work. Never called during [onCreate] or lock-screen FCM.
     */
    fun ensureCoreHost(): CoreHost {
        _coreHost?.let { return it }
        return synchronized(coreHostLock) {
            _coreHost?.let { return it }
            val host = CoreHost(
                clock = System::currentTimeMillis,
                monotonic = android.os.SystemClock::elapsedRealtime,
            )
            val exec = SecurityExecutor(
                store = foregroundGatedSecurityStore,
                http = http,
                emit = host::dispatch,
                parentScope = scope,
                allowPlainHttp = true,
            )
            host.resolveUiMessage = ::sessionText
            host.onDismissUpgradeNotice = { vault.dismissUpgradeNotice() }
            host.onSecurityEffect = exec::handleEffect
            host.onPersistLastServer = { eff ->
                if (eff.server.isNotEmpty()) lastServer = eff.server
            }
            host.onRequestStoragePersist = { eff ->
                host.sendStoragePersistResult(eff.opId, persisted = true)
            }
            host.onUnregisterPushOnExit = { eff ->
                scope.launch {
                    erasePending = true
                    Push.close()
                    host.sendPushUnregistered(eff.opId)
                }
            }
            host.onClearAccountCaches = { eff ->
                scope.launch { handleClearAccountCaches(host, eff) }
            }
            host.onAccountRuntimeChanged = { eff ->
                scope.launch { handleAccountRuntimeChanged(host, eff) }
            }
            coreSecurityExecutor = exec
            _coreHost = host
            host
        }
    }

    /**
     * Ensures the lazy singleton [CoreHost] exists and has received its initial [ClientInitEvent].
     * Called from foreground lifecycle and Activity UI only — never from background push delivery.
     */
    fun ensureForegroundCoreHost(): CoreHost {
        val host = ensureCoreHost()
        var retryStorage = false
        synchronized(coreHostLock) {
            if (!clientInitDispatched) {
                clientInitDispatched = true
                val net = observedNetwork
                host.clientInit(
                    platform = "android", deviceDescription = androidDeviceDescription(this),
                    inlineCrypto = true, foreground = foreground, networkAvailable = net?.available ?: true,
                    networkSignature = net?.signature.orEmpty(), defaultServer = lastServer,
                    requestStoragePersist = false,
                    exitPushUnregisterMode = ExitPushUnregisterMode.EXIT_PUSH_UNREGISTER_MODE_FCM,
                    theme = io.github.lewin671.remoteagent.ui.toThemePreference(prefs.cachedTheme()),
                    palette = io.github.lewin671.remoteagent.ui.toPalettePreference(prefs.cachedPalette()),
                )
            } else if (foreground && !isDeviceLocked() && host.appRootView.value.isStorageBootstrapError()) {
                retryStorage = true
            }
        }
        if (retryStorage) host.appRootRetryBootstrap()
        return host
    }

    private fun evictIdleHttpConnections() {
        if (httpLazy.isInitialized()) {
            runCatching { http.connectionPool.evictAll() }
        }
    }

    private fun evictIdleHttpConnectionsAsync() {
        if (httpLazy.isInitialized()) {
            scope.launch(Dispatchers.IO) { evictIdleHttpConnections() }
        }
    }

    internal fun acquireBackgroundRemoteLease(remote: Remote): BackgroundRemoteLease =
        remoteLeases.acquire(remote) { _remote.value === remote }

    internal fun onForegroundStart() {
        remoteLeases.setForeground(true)
        evictIdleHttpConnectionsAsync()
        prewarmRtcIfAccountPresent()
        val host = ensureForegroundCoreHost()
        host.sendSecurityForeground(true)
        io.github.lewin671.remoteagent.update.Updater.check(this)
        remoteLeases.withLock {
            if (remoteLeases.isForeground) {
                _remote.value?.let { r ->
                    r.foregroundChanged(true)
                    r.start()
                    r.renewLeaseIfNeeded()
                }
            }
        }
    }

    internal fun onForegroundStop() {
        remoteLeases.onForegroundStop({ _remote.value }) { r ->
            r.foregroundChanged(false)
        }
        Push.stop()
        _coreHost?.sendSecurityForeground(false)
        // Clearing waits for an in-flight security read; keep it off the main thread.
        scope.launch(Dispatchers.IO) {
            evictIdleHttpConnections()
            vault.clearMemoryCache()
        }
    }

    override fun onCreate() {
        super.onCreate()
        instance = this
        // Kept light: a push may start the process while locked just to show a notification.
        // Do NOT instantiate CoreHost or touch unlock-gated Vault/Keystore here.
        Push.createChannels(this)
        // Images shared last time have reached the other app by now.
        scope.launch(Dispatchers.IO) {
            java.io.File(cacheDir, io.github.lewin671.remoteagent.ui.SHARED_DIR).deleteRecursively()
        }
        ProcessLifecycleOwner.get()
            .lifecycle
            .addObserver(
                object : DefaultLifecycleObserver {
                    override fun onStart(owner: LifecycleOwner) = onForegroundStart()

                    override fun onStop(owner: LifecycleOwner) = onForegroundStop()
                },
            )
        // Without a network at start no callback comes.
        val connectivity = getSystemService(ConnectivityManager::class.java)
        observeCurrentNetwork(connectivity)
        val networkCoalescer = NetworkObservationCoalescer<NetworkSnapshot>(scope) { snapshot, _ ->
            observeNetwork(snapshot)
        }
        connectivity.registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
            private var current: Network? = connectivity.activeNetwork
            private var properties: LinkProperties? = current?.let(connectivity::getLinkProperties)
            private var capabilities: NetworkCapabilities? = current?.let(connectivity::getNetworkCapabilities)
            private fun scheduleChanged() {
                val network = current
                // Account attachment and observations share the main actor's order.
                val snapshot = networkSnapshot(network, properties, capabilities)
                networkCoalescer.schedule(snapshot, snapshot.available)
            }
            override fun onAvailable(network: Network) {
                if (current != network) {
                    current = network
                    properties = null
                    capabilities = null
                }
                scheduleChanged()
            }
            override fun onLinkPropertiesChanged(network: Network, linkProperties: LinkProperties) {
                if (network != current) return
                properties = linkProperties
                scheduleChanged()
            }
            override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
                if (network != current) return
                capabilities = networkCapabilities
                scheduleChanged()
            }
            override fun onLost(network: Network) {
                if (network != current) return
                val next = connectivity.activeNetwork?.takeUnless { it == network }
                current = next
                properties = null
                capabilities = null
                if (next == null) {
                    val offline = networkSnapshot(null, null, null)
                    networkCoalescer.emitNow(offline, false)
                } else {
                    scheduleChanged()
                }
            }
        })
    }

    /**
     * Overlaps native libwebrtc (.so + PeerConnectionFactory) startup with account bootstrap and
     * Room open during foreground launch; never runs for background push wakeups or empty vaults.
     */
    internal fun prewarmRtcIfAccountPresent(foregroundOverride: Boolean? = null): kotlinx.coroutines.Job? {
        if (!(foregroundOverride ?: foreground) || erasePending) return null
        return scope.launch(Dispatchers.IO) {
            if ((foregroundOverride ?: foreground) && !erasePending && runCatching { vault.hasAccount() }.getOrDefault(false)) {
                runCatching { (testRtcFactory ?: rtcFactory).prewarm() }
            }
        }
    }

    private fun observeCurrentNetwork(connectivity: ConnectivityManager) {
        val network = connectivity.activeNetwork
        observeNetwork(
            networkSnapshot(
                network,
                network?.let(connectivity::getLinkProperties),
                network?.let(connectivity::getNetworkCapabilities),
            ),
        )
    }

    /**
     * Called on the app's main dispatcher; absorbs late additive IPv6 SLAAC updates on the same
     * IPv4 network while delegating signature deduplication to clientcore.
     */
    internal fun observeNetwork(snapshot: NetworkSnapshot) {
        val cur = observedNetwork
        val prev = cur?.snapshot
        if (prev != null && (isAdditiveIpv6Supplement(prev, snapshot) || (prev == snapshot && cur.signature != snapshot.signature))) {
            observedNetwork = cur.copy(snapshot = snapshot)
            return
        }
        val changed = cur != null && (cur.signature != snapshot.signature || cur.available != snapshot.available)
        observedNetwork = ObservedNetwork(snapshot.signature, snapshot.available, snapshot)
        if (changed) evictIdleHttpConnectionsAsync()
        _remote.value?.networkChanged(snapshot.signature, snapshot.available)
    }

    /** Called on the app's main dispatcher, including observations before account loading. */
    internal fun observeNetwork(signature: String, available: Boolean) {
        val cur = observedNetwork
        val changed = cur != null && (cur.signature != signature || cur.available != available)
        observedNetwork = ObservedNetwork(signature, available)
        if (changed) evictIdleHttpConnectionsAsync()
        _remote.value?.networkChanged(signature, available)
    }

    internal fun attachNetwork(remote: Remote) {
        val net = observedNetwork ?: run {
            observeCurrentNetwork(getSystemService(ConnectivityManager::class.java))
            checkNotNull(observedNetwork)
        }
        remote.networkChanged(net.signature, net.available)
    }

    /**
     * A background token callback registers once with an already loaded account; it never loads
     * keys. Foreground startup/reconnect/retry registration is driven by Core's
     * `SyncPushSubscriptionEffect` + `TIMER_KIND_PUSH_RETRY`.
     */
    fun registerPush(token: String) {
        if (_remote.value != null) {
            io.github.lewin671.remoteagent.ui.SettingsExecutor.syncPushToken(token)
        }
    }

    private suspend fun clearAuxiliaryAccountCachesSync() {
        runCatching { eventAccess.clear() }
        runCatching { imageEnvelopes.clear() }
        runCatching { attachments.clearAllOnDisk() }
        runCatching { sharedFiles.clearAllOnDisk() }
        runCatching { directPrefs.clear() }
        runCatching { io.github.lewin671.remoteagent.ui.HomeScopes.clear(this@RaApp) }
        runCatching { getSharedPreferences("schedule-seen", MODE_PRIVATE).edit().clear().commit() }
        runCatching { connectionQualityStore.delete() }
    }

    private fun clearNonSettingsCaches() {
        kotlinx.coroutines.runBlocking(Dispatchers.IO) {
            runCatching { db.clearAllTables() }
            clearAuxiliaryAccountCachesSync()
        }
    }

    private fun onVaultClearAll() {
        // Vault invokes onClearAll after releasing SECURITY_LOCK. Serialize with accountLock so
        // any active Remote detaches and drains in-flight RoomCache writes before tables are wiped.
        kotlinx.coroutines.runBlocking(Dispatchers.IO) {
            accountLock.withLock {
                val active = _remote.value
                if (active != null) {
                    _remote.value = null
                    remoteLeases.detach(active)
                    Push.close()
                    io.github.lewin671.remoteagent.ui.SettingsExecutor.detach()
                    active.closeAndDrainCache()
                }
                runCatching { db.clearAllTables() }
                clearAuxiliaryAccountCachesSync()
            }
        }
    }

    internal suspend fun awaitReadyRemote(
        remoteFlow: StateFlow<Remote?>,
        appRootFlow: StateFlow<AppRootViewModel>,
        timeoutMs: Long = BACKGROUND_REMOTE_WAIT_TIMEOUT_MS,
    ): Remote? {
        val result = withTimeoutOrNull(timeoutMs) {
            combine(remoteFlow, appRootFlow) { remote, root -> remote to root }
                .first { (remote, root) ->
                    remote != null || root.stage != AppRootStage.APP_ROOT_STAGE_READY
                }
        } ?: return null
        val (remote, root) = result
        if (remote != null) return remote
        if (root.stage == AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR) {
            throw IllegalStateException("account bootstrap failed or keystore locked")
        }
        return null
    }

    /**
     * Ensures the shared singleton [CoreHost] (initialized via [ensureForegroundCoreHost]) and
     * [Remote] are ready for post-unlock background actions (notification quick-approval).
     * Keystore unlock failure when locked propagates so callers retry after unlock; empty store
     * returns null. Never called by lock-screen push display.
     */
    suspend fun ensureRemoteForBackgroundWork(
        timeoutMs: Long = BACKGROUND_REMOTE_WAIT_TIMEOUT_MS,
    ): Remote? {
        _remote.value?.let { return it }
        if (testSecurityStore == null && !vault.hasAccount()) return null
        if (isDeviceLocked()) throw IllegalStateException("device locked")
        val wasDispatched = clientInitDispatched
        val host = ensureForegroundCoreHost()
        val root = withTimeoutOrNull(timeoutMs) {
            if (wasDispatched && host.appRootView.value.isStorageBootstrapError()) {
                host.retryBootstrapAndAwait()
            } else {
                host.appRootView.first {
                    it.stage != AppRootStage.APP_ROOT_STAGE_LOADING &&
                        it.stage != AppRootStage.APP_ROOT_STAGE_UNSPECIFIED
                }
            }
        } ?: return null
        if (root.stage == AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR) {
            throw IllegalStateException("account bootstrap failed or keystore locked")
        }
        if (root.stage != AppRootStage.APP_ROOT_STAGE_READY) return null
        return awaitReadyRemote(_remote, host.appRootView, timeoutMs)
    }

    private suspend fun handleAccountRuntimeChanged(host: CoreHost, eff: AccountRuntimeChangedEffect) {
        accountLock.withLock {
            if (!eff.active) {
                if (!eff.removed) {
                    coreSecurityExecutor?.setDefaultAccount("", "")
                    val old = _remote.value
                    _remote.value = null
                    if (old != null) remoteLeases.detach(old)
                    Push.close()
                    io.github.lewin671.remoteagent.ui.SettingsExecutor.detach()
                    old?.closeAndDrainCache()
                }
                return@withLock
            }
            if (eff.server.isEmpty() || eff.deviceId.isEmpty()) return@withLock
            coreSecurityExecutor?.setDefaultAccount(eff.server, eff.deviceId)
            val cur = _remote.value
            if (cur != null &&
                cur.account.server == eff.server &&
                cur.account.deviceId == eff.deviceId &&
                cur.account.accountId == eff.accountId
            ) {
                return@withLock
            }
            _remote.value = null
            if (cur != null) remoteLeases.detach(cur)
            io.github.lewin671.remoteagent.ui.SettingsExecutor.detach()
            cur?.closeAndDrainCache()
            use(Account(eff.server, eff.deviceId, eff.accountId), host)
        }
    }

    private suspend fun handleClearAccountCaches(host: CoreHost, eff: ClearAccountCachesEffect) = finishAccountChange {
        var err = ""
        accountLock.withLock {
            erasePending = true
            if (eff.preserveServer.isNotEmpty()) lastServer = eff.preserveServer
            val leaving = _remote.value
            leaving?.let { if (lastServer.isEmpty()) lastServer = it.account.server }
            _remote.value = null
            if (leaving != null) remoteLeases.detach(leaving)
            Push.close()
            AccountMemory.clear()
            io.github.lewin671.remoteagent.ui.SettingsExecutor.detach()
            io.github.lewin671.remoteagent.ui.HomeScopes.clear(this@RaApp)
            getSystemService(NotificationManager::class.java).cancelAll()
            leaving?.closeAndDrainCache()
            host.clearAllDraftsAndWait()
            host.clearAllSharedFilesAndWait()
            try {
                withContext(Dispatchers.IO) {
                    if (testSecurityStore == null) vault.clear(notifyCallback = false)
                    everyStep(
                        { db.clearAllTables() },
                        { eventAccess.clear() },
                        { imageEnvelopes.clear() },
                        { attachments.clearAllOnDisk() },
                        { sharedFiles.clearAllOnDisk() },
                        { prefs.clear() },
                        { directPrefs.clear() },
                        { getSharedPreferences("schedule-seen", MODE_PRIVATE).edit().clear().commit() },
                        { connectionQualityStore.delete() },
                    )
                }
                erasePending = false
            } catch (e: Exception) {
                Log.w(TAG, "account erase failed: ${e.javaClass.simpleName}")
                err = sessionText(UiMessages.commonAndroidCouldNotClearTheAccountAndCacheOnThisPhone())
            }
        }
        host.sendAccountCachesCleared(eff.opId, err)
    }

    private suspend fun use(acct: Account, sharedHost: CoreHost) {
        val cacheDb = withContext(Dispatchers.IO) { db }
        val ownerKey = "${acct.server}\n${acct.deviceId}\n${acct.accountId}"
        if (cacheDb.ensureAccountOwner(ownerKey)) {
            withContext(Dispatchers.IO) { clearAuxiliaryAccountCachesSync() }
        }
        val cacheDao = testCacheDaoDecorator?.invoke(cacheDb.dao()) ?: cacheDb.dao()
        // Local drafts and pending sends belong to this account.
        AccountMemory.use("${acct.server} ${acct.deviceId}")
        val r =
            Remote(
                acct,
                http,
                RoomCache(cacheDao, eventAccess, imageEnvelopes, reclaim = cacheDb::reclaimSpace),
                onSessionRemoved = { sid ->
                    withContext(Dispatchers.IO) {
                        attachments.forgetSession(sid)
                        sharedFiles.forgetSession(sid)
                    }
                },
                monotonic = android.os.SystemClock::elapsedRealtime,
                devicePlatform = "android",
                deviceDescription = androidDeviceDescription(this),
                directLog = { msg -> Log.i("RemoteAgentDirect", msg) },
                securityStore = foregroundGatedSecurityStore,
                scheduleSeenStore = object : io.github.lewin671.remoteagent.core.ScheduleSeenStore {
                    private fun keyFor(machineId: String): String =
                        "ra-schedule-seen:" + org.json.JSONArray()
                            .put(acct.server)
                            .put(acct.deviceId)
                            .put(machineId)
                            .toString()

                    override fun load(machineId: String): List<io.github.lewin671.remoteagent.core.proto.ScheduleSeenToken>? {
                        val raw = getSharedPreferences("schedule-seen", MODE_PRIVATE)
                            .getString(keyFor(machineId), null) ?: return null
                        return try {
                            val arr = org.json.JSONArray(raw)
                            (0 until arr.length()).mapNotNull { i ->
                                val pair = arr.optJSONArray(i) ?: return@mapNotNull null
                                if (pair.length() < 2 || pair.isNull(0) || pair.isNull(1)) return@mapNotNull null
                                val task = pair.optString(0)
                                val run = pair.optString(1)
                                io.github.lewin671.remoteagent.core.proto.ScheduleSeenToken.newBuilder()
                                    .setTaskId(task)
                                    .setRunId(run)
                                    .build()
                            }
                        } catch (_: Exception) {
                            emptyList()
                        }
                    }

                    override fun save(
                        machineId: String,
                        tokens: List<io.github.lewin671.remoteagent.core.proto.ScheduleSeenToken>,
                    ) {
                        val json = org.json.JSONArray().apply {
                            for (tok in tokens) {
                                put(org.json.JSONArray().put(tok.taskId).put(tok.runId))
                            }
                        }.toString()
                        getSharedPreferences("schedule-seen", MODE_PRIVATE).edit().putString(keyFor(machineId), json).apply()
                    }

                    override fun delete(machineId: String) {
                        getSharedPreferences("schedule-seen", MODE_PRIVATE).edit().remove(keyFor(machineId)).apply()
                    }
                },
                onDismissScheduleNotifications = { runs ->
                    io.github.lewin671.remoteagent.push.Notifier.dismissScheduled(this@RaApp, runs)
                },
                connectionQualityStore = connectionQualityStore,
                log = { Log.i(TAG, it) },
                rtcFactory = testRtcFactory ?: rtcFactory,
                directPrefs = directPrefs,
                stunUrls = testStunUrls,
                sharedCoreHost = sharedHost,
            )
        r.homeScopeStore = io.github.lewin671.remoteagent.ui.HomeScopes.storeAdapter(this@RaApp)
        r.uiMessageResolver = { msg -> io.github.lewin671.remoteagent.ui.sessionText(msg) }
        io.github.lewin671.remoteagent.ui.ViewerImages.use(r)
        io.github.lewin671.remoteagent.ui.SettingsExecutor.attach(this@RaApp, r)
        attachments.attachRemote(r)
        sharedFiles.attachRemote(r)
        attachNetwork(r)
        Push.open()
        remoteLeases.withLock {
            _remote.value = r
            // Only in the foreground: a process started for a push just shows it.
            if (remoteLeases.isForeground) {
                r.start()
                r.renewLeaseIfNeeded()
            }
        }
    }

    companion object {
        const val TAG = "remote-agent"
        internal const val BACKGROUND_REMOTE_WAIT_TIMEOUT_MS = 15_000L
        lateinit var instance: RaApp
            private set

        /** The app's scope, or null outside the app (JVM tests). */
        fun scopeOrNull(): CoroutineScope? = if (::instance.isInitialized) instance.scope else null

        /** The app instance, or null outside the app (pure JVM tests). */
        fun instanceOrNull(): RaApp? = if (::instance.isInitialized) instance else null
    }
}

internal interface BackgroundRemoteLease : AutoCloseable {
    fun release()
    override fun close() = release()
}

/**
 * Thread-safe reference-counted lease manager coordinating foreground lifecycle transitions with
 * concurrent background workers (e.g. multiple [io.github.lewin671.remoteagent.push.ApprovalWorker]s)
 * sharing a single [Remote].
 *
 * Calls [start] only on `0 -> 1` while backgrounded, and calls [stop] only on `1 -> 0` (or when
 * entering background with count `0`) while backgrounded.
 */
internal class BackgroundRemoteLeaseManager<T : Any>(
    private val start: (T) -> Unit,
    private val stop: (T) -> Unit,
) {
    private val lock = Any()
    @Volatile var isForeground: Boolean = false
        private set
    private val counts = java.util.IdentityHashMap<T, Int>()

    fun <R> withLock(block: () -> R): R = synchronized(lock) { block() }

    fun setForeground(foreground: Boolean) {
        synchronized(lock) {
            isForeground = foreground
        }
    }

    fun onForegroundStop(currentProvider: () -> T?, onBackgrounded: (T) -> Unit = {}) {
        synchronized(lock) {
            isForeground = false
            val current = currentProvider()
            if (current != null) {
                onBackgrounded(current)
                if ((counts[current] ?: 0) == 0) {
                    stop(current)
                }
            }
        }
    }

    fun acquire(target: T, isActive: () -> Boolean = { true }): BackgroundRemoteLease {
        val acquired = synchronized(lock) {
            if (!isActive()) {
                false
            } else {
                val prev = counts[target] ?: 0
                counts[target] = prev + 1
                if (prev == 0 && !isForeground) {
                    try {
                        start(target)
                    } catch (t: Throwable) {
                        counts.remove(target)
                        throw t
                    }
                }
                true
            }
        }
        if (!acquired) {
            return object : BackgroundRemoteLease {
                override fun release() {}
            }
        }
        val released = java.util.concurrent.atomic.AtomicBoolean(false)
        return object : BackgroundRemoteLease {
            override fun release() {
                if (!released.compareAndSet(false, true)) return
                synchronized(lock) {
                    val prev = counts[target] ?: 0
                    if (prev <= 1) {
                        counts.remove(target)
                        if (prev == 1 && !isForeground && isActive()) {
                            stop(target)
                        }
                    } else {
                        counts[target] = prev - 1
                    }
                }
            }
        }
    }

    fun detach(target: T) {
        synchronized(lock) {
            counts.remove(target)
        }
    }

    fun clear() {
        synchronized(lock) {
            counts.clear()
        }
    }

    fun activeCount(target: T): Int = synchronized(lock) { counts[target] ?: 0 }
}
