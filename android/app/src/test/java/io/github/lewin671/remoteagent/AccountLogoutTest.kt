package io.github.lewin671.remoteagent

import android.app.Application
import android.app.NotificationManager
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.ProcessLifecycleOwner
import com.google.protobuf.ByteString
import com.google.firebase.messaging.RemoteMessage
import io.github.lewin671.remoteagent.core.CacheBlobKeys
import io.github.lewin671.remoteagent.core.MemorySecurityStoreV4
import io.github.lewin671.remoteagent.core.SecurityFailure
import io.github.lewin671.remoteagent.core.SecurityStoreV4
import io.github.lewin671.remoteagent.core.proto.AccountRuntimeChangedEffect
import io.github.lewin671.remoteagent.core.proto.AppRootStage
import io.github.lewin671.remoteagent.core.proto.CacheWriteEffect
import io.github.lewin671.remoteagent.core.proto.CacheWriteMachine
import io.github.lewin671.remoteagent.core.proto.ExitConfirmStep
import io.github.lewin671.remoteagent.core.proto.ExitIntentKind
import io.github.lewin671.remoteagent.core.proto.SecurityStorageEffect
import io.github.lewin671.remoteagent.core.proto.SecurityStorageOp
import io.github.lewin671.remoteagent.core.proto.SecurityStorageResultEvent
import io.github.lewin671.remoteagent.corebind.Corebind
import io.github.lewin671.remoteagent.data.BlobRow
import io.github.lewin671.remoteagent.data.CacheDao
import io.github.lewin671.remoteagent.data.EventRow
import io.github.lewin671.remoteagent.data.MachineRow
import io.github.lewin671.remoteagent.data.SessionRow
import io.github.lewin671.remoteagent.proto.NotifyKind
import io.github.lewin671.remoteagent.push.Push
import io.github.lewin671.remoteagent.push.RaMessagingService
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.io.File
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AccountLogoutTest {
    @get:org.junit.Rule val hangGuard = hangGuard()
    @get:org.junit.Rule val appFixture = RaAppTestRule()

    @Test
    fun lockScreenPushPathNeverInstantiatesCoreHost() = runBlocking {
        val context = RuntimeEnvironment.getApplication()
        val app = appFixture.app
        // Simulate cold-start FCM delivery while locked (account presence marker only, no Keystore unlock).
        val marker = File(context.noBackupFilesDir, "security-v4-buckets.bin")
        marker.writeBytes(byteArrayOf(0))
        app.prefs.update { it.copy(notifyAttention = true, notifyTurnEnded = true) }
        Push.createChannels(context)
        val service = Robolectric.buildService(RaMessagingService::class.java).create().get()
        val manager = context.getSystemService(NotificationManager::class.java)
        val process = ProcessLifecycleOwner.get().lifecycle as LifecycleRegistry
        process.currentState = Lifecycle.State.CREATED
        try {
            assertFalse("CoreHost must stay lazy on cold start", app.hasCoreHostForTest)
            for (kind in listOf(NotifyKind.NOTIFY_KIND_ATTENTION, NotifyKind.NOTIFY_KIND_SECURITY)) {
                manager.cancelAll()
                val msg = RemoteMessage.Builder("synthetic-sender")
                    .setData(mapOf("session" to "sess-1", "kind" to kind.number.toString(), "event" to "ev-1"))
                    .build()
                service.onMessageReceived(msg)
                assertEquals("Push notification must be posted for $kind", 1, shadowOf(manager).allNotifications.size)
                assertFalse("Lock-screen FCM delivery ($kind) must never instantiate CoreHost", app.hasCoreHostForTest)
            }
        } finally {
            marker.delete()
            manager.cancelAll()
            service.onDestroy()
        }
    }

    private fun <T> awaitFlow(flow: StateFlow<T>, timeoutMs: Long = 10_000L, predicate: (T) -> Boolean) {
        val signal = LinkedBlockingQueue<Unit>()
        val done = AtomicBoolean(false)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val job = scope.launch {
            flow.collect { v ->
                if (predicate(v)) done.set(true)
                signal.offer(Unit)
            }
        }
        val deadlineNs = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        try {
            while (!done.get()) {
                org.robolectric.shadows.ShadowLooper.idleMainLooper()
                if (done.get()) break
                if (System.nanoTime() >= deadlineNs) {
                    fail("Timed out after ${timeoutMs}ms waiting for StateFlow condition (last=${flow.value})")
                }
                signal.poll(20L, TimeUnit.MILLISECONDS)
            }
        } finally {
            job.cancel()
            scope.cancel()
        }
    }

    @Test
    fun lazySingletonCoreHostIsReusedAndResetsInPlaceOnExit() {
        val app = appFixture.app
        app.testSecurityStore = io.github.lewin671.remoteagent.core.MemorySecurityStoreV4()
        assertFalse(app.hasCoreHostForTest)
        val host1 = app.ensureForegroundCoreHost()
        val host2 = app.ensureForegroundCoreHost()
        assertTrue(app.hasCoreHostForTest)
        assertSame("RaApp must hold exactly one singleton CoreHost", host1, host2)

        awaitFlow(host1.appRootView) { it.stage == AppRootStage.APP_ROOT_STAGE_ONBOARDING }
        val scheduleSeen = app.getSharedPreferences("schedule-seen", android.content.Context.MODE_PRIVATE)
        assertTrue(scheduleSeen.edit().putString("ra-schedule-seen:test", "[\"tok-1\"]").commit())
        host1.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_SETUP_RESET, "https://relay.example.com")
        awaitFlow(host1.exitConfirmView) { it.step == ExitConfirmStep.EXIT_CONFIRM_STEP_AWAITING_CONFIRM }
        host1.exitConfirm(true)
        awaitFlow(host1.exitConfirmView) { it.step == ExitConfirmStep.EXIT_CONFIRM_STEP_CLOSED }
        assertSame("Exit must reset CoreHost in place without replacing it", host1, app.ensureForegroundCoreHost())
        assertEquals(AppRootStage.APP_ROOT_STAGE_ONBOARDING, host1.appRootView.value.stage)
        assertTrue("Exit must clear schedule-seen preferences", scheduleSeen.all.isEmpty())
    }

    private fun hexBytes(s: String): ByteArray = ByteArray(s.length / 2) { i -> s.substring(i * 2, i * 2 + 2).toInt(16).toByte() }

    private fun seedValidReadyAccountStore(): MemorySecurityStoreV4 {
        val vectorFile = listOf(
            File("../internal/deviceauth/testdata/domain-v4.json"),
            File("../../internal/deviceauth/testdata/domain-v4.json"),
        ).first { it.exists() }
        val v = Json.parseToJsonElement(vectorFile.readText()).jsonObject
        val genesisRaw = Base64.getDecoder().decode(v["genesis"]!!.jsonObject["state"]!!.jsonPrimitive.content)
        val addedRaw = Base64.getDecoder().decode(v["added"]!!.jsonObject["state"]!!.jsonPrimitive.content)
        val leaseBytes = Base64.getDecoder().decode(v["lease"]!!.jsonPrimitive.content)
        val domain = hexBytes(v["domain"]!!.jsonPrimitive.content)
        val genesisHash = hexBytes(v["genesis"]!!.jsonObject["hash"]!!.jsonPrimitive.content)
        val accountId = v["account"]!!.jsonPrimitive.content
        val phoneSeed = hexBytes(v["phone_seed"]!!.jsonPrimitive.content)
        val phoneX = hexBytes(v["phone_x"]!!.jsonPrimitive.content)
        val phoneMLKem = hexBytes(v["phone_mlkem"]!!.jsonPrimitive.content)
        val phoneMLKemPub = hexBytes(v["phone_mlkem_pub"]!!.jsonPrimitive.content)
        val phoneMLDSA = hexBytes(v["phone_mldsa"]!!.jsonPrimitive.content)
        val phoneMLDSAPub = hexBytes(v["phone_mldsa_pub"]!!.jsonPrimitive.content)
        val phoneEdPub = Corebind.ed25519PublicKey(phoneSeed)
        val digest = MessageDigest.getInstance("SHA-256").digest(phoneEdPub)
        val phoneId = digest.take(16).joinToString("") { "%02x".format(it) }
        val bos = ByteArrayOutputStream()
        DataOutputStream(bos).use { s ->
            fun lp(b: ByteArray) { s.writeInt(b.size); s.write(b) }
            fun ls(str: String) = lp(str.toByteArray(Charsets.UTF_8))
            s.write("RA4REC\u0000".toByteArray(Charsets.US_ASCII))
            s.writeInt(4)
            ls(accountId)
            s.write(domain)
            s.write(genesisHash)
            ls(phoneId)
            s.writeByte(1)
            ls("http://127.0.0.1:1")
            lp(ByteArray(0))
            s.writeInt(2)
            lp(genesisRaw); lp(ByteArray(0))
            lp(addedRaw); lp(ByteArray(0))
            lp(leaseBytes)
            s.writeLong(1L)
            s.writeInt(0)
            s.writeByte(0)
            s.writeByte(0)
            s.writeInt(0) // pendingRemoveDeviceIDs
            s.writeByte(1) // pq trailer version
            lp(phoneMLKemPub)
            lp(phoneMLDSAPub)
            s.writeLong(0L)
            s.writeLong(0L)
        }
        return MemorySecurityStoreV4().apply {
            seedTestRecord(
                phoneSeed,
                phoneEdPub,
                phoneX,
                Corebind.x25519PublicKey(phoneX),
                bos.toByteArray(),
                mlkemPrivate = phoneMLKem,
                mlkemPublic = phoneMLKemPub,
                mldsaPrivate = phoneMLDSA,
                mldsaPublic = phoneMLDSAPub,
            )
        }
    }

    private fun <T> runAwaitingMainLooper(timeoutMs: Long = 10_000L, block: suspend () -> T): T {
        val resultQueue = LinkedBlockingQueue<Result<T>>()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val job = scope.launch {
            resultQueue.offer(runCatching { block() })
        }
        val deadlineNs = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        try {
            while (true) {
                org.robolectric.shadows.ShadowLooper.idleMainLooper()
                val res = resultQueue.poll(10L, TimeUnit.MILLISECONDS)
                if (res != null) return res.getOrThrow()
                if (System.nanoTime() >= deadlineNs) {
                    throw AssertionError("Timed out after ${timeoutMs}ms awaiting main looper task")
                }
            }
        } finally {
            job.cancel()
            scope.cancel()
        }
    }

    @Test
    fun backgroundApprovalLockScreenNeverPollutesAppRootAndRecoversAfterUnlock() {
        val app = appFixture.app
        val backing = seedValidReadyAccountStore()
        val storeLocked = AtomicBoolean(true)
        app.testSecurityStore = object : SecurityStoreV4 by backing {
            override fun executeStorage(effect: SecurityStorageEffect): SecurityStorageResultEvent {
                if (storeLocked.get()) throw SecurityFailure("storage")
                return backing.executeStorage(effect)
            }
        }
        try {
            // 1. Keyguard locked: background work throws WITHOUT instantiating CoreHost or touching Keystore.
            app.testDeviceLocked = { true }
            try {
                runAwaitingMainLooper { app.ensureRemoteForBackgroundWork() }
                fail("expected locked device to throw")
            } catch (_: IllegalStateException) {
            }
            assertFalse("Locked background approval must never instantiate CoreHost", app.hasCoreHostForTest)

            // 2. Race where Keystore still throws storage error during background bootstrap -> BOOTSTRAP_ERROR (canReset=false).
            app.testDeviceLocked = { false }
            try {
                runAwaitingMainLooper { app.ensureRemoteForBackgroundWork() }
                fail("expected locked storage error to throw")
            } catch (_: IllegalStateException) {
            }
            val host = app.ensureCoreHost()
            assertEquals(AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR, host.appRootView.value.stage)
            assertFalse("Storage bootstrap error must not offer destructive reset", host.appRootView.value.bootstrapError.canReset)

            // 3. Unlock -> Worker retries ensureRemoteForBackgroundWork() -> automatically retries bootstrap and succeeds!
            storeLocked.set(false)
            val remote = runAwaitingMainLooper { app.ensureRemoteForBackgroundWork() }
            assertNotNull("Worker retry after unlock must succeed and return Remote", remote)
            assertEquals(AppRootStage.APP_ROOT_STAGE_READY, host.appRootView.value.stage)
        } finally {
            app.testDeviceLocked = null
        }
    }

    @Test
    fun foregroundOpenRecoversFromBackgroundStorageBootstrapError() {
        val app = appFixture.app
        val backing = seedValidReadyAccountStore()
        val storeLocked = AtomicBoolean(true)
        app.testSecurityStore = object : SecurityStoreV4 by backing {
            override fun executeStorage(effect: SecurityStorageEffect): SecurityStorageResultEvent {
                if (storeLocked.get()) throw SecurityFailure("storage")
                return backing.executeStorage(effect)
            }
        }
        app.testDeviceLocked = { false }
        val process = ProcessLifecycleOwner.get().lifecycle as LifecycleRegistry
        process.currentState = Lifecycle.State.CREATED
        try {
            // Background attempt hits STORAGE bootstrap error while locked.
            try {
                runAwaitingMainLooper { app.ensureRemoteForBackgroundWork() }
                fail("expected storage failure")
            } catch (_: IllegalStateException) {
            }
            val host = app.ensureCoreHost()
            assertEquals(AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR, host.appRootView.value.stage)

            // Unlock and open the app in foreground -> onForegroundStart() triggers appRootRetryBootstrap -> READY (never stuck).
            storeLocked.set(false)
            app.onForegroundStart()
            awaitFlow(host.appRootView) { it.stage == AppRootStage.APP_ROOT_STAGE_READY }
            awaitFlow(app.remote) { it != null }
            assertEquals(AppRootStage.APP_ROOT_STAGE_READY, host.appRootView.value.stage)
            assertNotNull(app.remote.value)
        } finally {
            app.testDeviceLocked = null
            process.currentState = Lifecycle.State.CREATED
        }
    }

    @Test
    fun logoutDrainsInFlightCacheWriteBeforeClearingRoomTablesAndBlocksOldAccountWrites() {
        val app = appFixture.app
        app.testSecurityStore = seedValidReadyAccountStore()
        app.testDeviceLocked = { false }
        val writeEntered = CompletableDeferred<Unit>()
        val releaseWrite = CompletableDeferred<Unit>()
        val writtenMachineIds = java.util.Collections.synchronizedList(mutableListOf<String>())
        app.testCacheDaoDecorator = { base ->
            object : CacheDao by base {
                override suspend fun put(m: MachineRow) {
                    writtenMachineIds += m.id
                    if (m.id == "m-in-flight") {
                        writeEntered.complete(Unit)
                        releaseWrite.await()
                    }
                    base.put(m)
                }
            }
        }
        try {
            val host = app.ensureForegroundCoreHost()
            awaitFlow(host.appRootView) { it.stage == AppRootStage.APP_ROOT_STAGE_READY }
            awaitFlow(app.remote) { it != null }

            val cqFile = java.io.File(java.io.File(app.filesDir, "diagnostics"), "connection-quality.json")
            app.connectionQualityStore.save("""{"v":1,"days":[]}""".toByteArray())
            assertTrue("connection-quality.json must exist before logout", cqFile.isFile)

            val capturedCacheWrite = host.onCacheWrite
            capturedCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-in-flight").setRaw(ByteString.copyFrom(byteArrayOf(1, 2, 3))))
                    .build(),
            )
            capturedCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-queued").setRaw(ByteString.copyFrom(byteArrayOf(4, 5, 6))))
                    .build(),
            )
            runAwaitingMainLooper { writeEntered.await() }

            host.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_LEAVE_ACCOUNT)
            awaitFlow(host.exitConfirmView) { it.step == ExitConfirmStep.EXIT_CONFIRM_STEP_AWAITING_CONFIRM }
            host.exitConfirm(true)

            // Wait until handleClearAccountCaches detaches the leaving Remote and enters closeAndDrainCache().
            awaitFlow(app.remote) { it == null }
            assertFalse(
                "Logout must not finish clearing tables while an in-flight cache write is still running",
                host.exitConfirmView.value.step == ExitConfirmStep.EXIT_CONFIRM_STEP_CLOSED,
            )

            // Late write attempted through the old account's captured callback during drain must be dropped.
            capturedCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-late").setRaw(ByteString.copyFrom(byteArrayOf(7, 8, 9))))
                    .build(),
            )

            releaseWrite.complete(Unit)
            awaitFlow(host.exitConfirmView) { it.step == ExitConfirmStep.EXIT_CONFIRM_STEP_CLOSED }
            awaitFlow(host.appRootView) { it.stage == AppRootStage.APP_ROOT_STAGE_ONBOARDING }

            val remainingMachines = runAwaitingMainLooper { app.db.dao().machines() }
            assertEquals(listOf("m-in-flight"), writtenMachineIds.toList())
            assertTrue("CacheDb machines table must be empty after logout", remainingMachines.isEmpty())
            assertTrue("EventAccess must be empty after logout", app.eventAccess.times().isEmpty())
            assertFalse("connection-quality.json must be deleted on logout", cqFile.exists())
        } finally {
            releaseWrite.complete(Unit)
            app.testCacheDaoDecorator = null
            app.testDeviceLocked = null
        }
    }

    @Test
    fun directAccountSwitchClearsOldAccountCiphertextAndPlaintextUsageBlobs() {
        val app = appFixture.app
        app.testSecurityStore = seedValidReadyAccountStore()
        app.testDeviceLocked = { false }
        try {
            val host = app.ensureForegroundCoreHost()
            awaitFlow(host.appRootView) { it.stage == AppRootStage.APP_ROOT_STAGE_READY }
            awaitFlow(app.remote) { it != null }

            val usageKey = CacheBlobKeys.usage("m-old", CacheBlobKeys.usagePresets.first())
            val scheduleSeen = app.getSharedPreferences("schedule-seen", android.content.Context.MODE_PRIVATE)
            val cqFile = java.io.File(java.io.File(app.filesDir, "diagnostics"), "connection-quality.json")
            runAwaitingMainLooper {
                app.db.dao().put(MachineRow("m-old", byteArrayOf(1, 2, 3)))
                app.db.dao().put(SessionRow("s-old", "m-old", byteArrayOf(4, 5, 6), listed = true))
                app.db.dao().put(listOf(EventRow("s-old", 1L, byteArrayOf(7, 8, 9))))
                app.db.dao().put(BlobRow(usageKey, "plaintext-usage-old".toByteArray()))
                app.eventAccess.opened("s-old", 1234L)
                app.imageEnvelopes.put("img-old", byteArrayOf(10, 11))
                app.connectionQualityStore.save("""{"v":1,"days":[]}""".toByteArray())
                assertTrue(scheduleSeen.edit().putString("ra-schedule-seen:old", "[\"t1\"]").commit())
            }
            assertTrue("connection-quality.json must exist before account switch", cqFile.isFile)

            // Switch directly to a different account without ClearAccountCachesEffect (or after a crash window).
            host.onAccountRuntimeChanged(
                AccountRuntimeChangedEffect.newBuilder()
                    .setActive(true)
                    .setServer("https://other.example.com")
                    .setDeviceId("dev-account-b")
                    .setAccountId("acct-b")
                    .build(),
            )
            awaitFlow(app.remote) { it?.account?.deviceId == "dev-account-b" }

            // New account must NEVER read old account's ciphertext or plaintext usage:* blob or aux caches.
            val newRemote = app.remote.value!!
            assertEquals("dev-account-b", newRemote.account.deviceId)
            val (machines, sessions, events, usageBlob) = runAwaitingMainLooper {
                val dao = app.db.dao()
                listOf(dao.machines(), dao.sessions(), dao.events("s-old"), dao.blob(usageKey))
            }
            assertTrue("Old account machines leaked to new account", (machines as List<*>).isEmpty())
            assertTrue("Old account sessions leaked to new account", (sessions as List<*>).isEmpty())
            assertTrue("Old account events leaked to new account", (events as List<*>).isEmpty())
            assertEquals("Old account plaintext usage:* blob leaked to new account", null, usageBlob)
            assertTrue("Old account EventAccess leaked to new account", app.eventAccess.times().isEmpty())
            assertEquals("Old account image envelope leaked to new account", null, app.imageEnvelopes.get("img-old"))
            assertTrue("Old account schedule-seen leaked to new account", scheduleSeen.all.isEmpty())
            assertFalse("Old account connection-quality.json leaked to new account", cqFile.exists())

            // Writing Account B data and re-attaching Account B (same account) preserves it.
            val usageKeyB = CacheBlobKeys.usage("m-b", CacheBlobKeys.usagePresets.first())
            runAwaitingMainLooper {
                app.db.dao().put(MachineRow("m-b", byteArrayOf(9, 9)))
                app.db.dao().put(BlobRow(usageKeyB, "usage-b".toByteArray()))
            }
            host.onAccountRuntimeChanged(
                AccountRuntimeChangedEffect.newBuilder().setActive(false).setRemoved(false).build(),
            )
            awaitFlow(app.remote) { it == null }
            host.onAccountRuntimeChanged(
                AccountRuntimeChangedEffect.newBuilder()
                    .setActive(true)
                    .setServer("https://other.example.com")
                    .setDeviceId("dev-account-b")
                    .setAccountId("acct-b")
                    .build(),
            )
            awaitFlow(app.remote) { it?.account?.deviceId == "dev-account-b" }
            val machinesB = runAwaitingMainLooper { app.db.dao().machines() }
            val usageB = runAwaitingMainLooper { app.db.dao().blob(usageKeyB) }
            assertEquals("Same-account restart must preserve machines", 1, machinesB.size)
            assertNotNull("Same-account restart must preserve usage blob", usageB)
        } finally {
            app.testDeviceLocked = null
        }
    }

    @Test
    fun vaultClearAllWipesCacheDbAndUsageBlobsEvenBeforeClearAccountCaches() {
        val app = appFixture.app
        val usageKey = CacheBlobKeys.usage("m-crash", CacheBlobKeys.usagePresets.first())
        val scheduleSeen = app.getSharedPreferences("schedule-seen", android.content.Context.MODE_PRIVATE)
        val cqFile = java.io.File(java.io.File(app.filesDir, "diagnostics"), "connection-quality.json")
        runAwaitingMainLooper {
            app.db.ensureAccountOwner("https://example.com\ndev-a\nacct-a")
            app.db.dao().put(MachineRow("m-crash", byteArrayOf(1, 2, 3)))
            app.db.dao().put(SessionRow("s-crash", "m-crash", byteArrayOf(4, 5, 6), listed = true))
            app.db.dao().put(listOf(EventRow("s-crash", 1L, byteArrayOf(7, 8, 9))))
            app.db.dao().put(BlobRow(usageKey, "plaintext-usage-crash".toByteArray()))
            app.eventAccess.opened("s-crash", 5678L)
            app.imageEnvelopes.put("img-crash", byteArrayOf(12, 13))
            app.connectionQualityStore.save("""{"v":1,"days":[]}""".toByteArray())
            assertTrue(scheduleSeen.edit().putString("ra-schedule-seen:crash", "[\"t2\"]").commit())
        }
        assertTrue("connection-quality.json must exist before vault CLEAR_ALL", cqFile.isFile)

        // Simulate crash immediately after Vault CLEAR_ALL (before ClearAccountCachesEffect runs).
        val testVault = app.createVault(deleteSecretKeysOverride = {}, syncDirectoryOverride = {})
        val res = testVault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_CLEAR_ALL)
                .build(),
        )
        assertEquals("", res.error)

        val (machines, sessions, events, usageBlob) = runAwaitingMainLooper {
            val dao = app.db.dao()
            listOf(dao.machines(), dao.sessions(), dao.events("s-crash"), dao.blob(usageKey))
        }
        assertTrue("Vault CLEAR_ALL must wipe machines immediately", (machines as List<*>).isEmpty())
        assertTrue("Vault CLEAR_ALL must wipe sessions immediately", (sessions as List<*>).isEmpty())
        assertTrue("Vault CLEAR_ALL must wipe events immediately", (events as List<*>).isEmpty())
        assertEquals("Vault CLEAR_ALL must wipe plaintext usage:* blob immediately", null, usageBlob)
        assertTrue("Vault CLEAR_ALL must wipe EventAccess immediately", app.eventAccess.times().isEmpty())
        assertEquals("Vault CLEAR_ALL must wipe image envelopes immediately", null, app.imageEnvelopes.get("img-crash"))
        assertFalse("Vault CLEAR_ALL must wipe connection-quality.json immediately", cqFile.exists())
        assertTrue("Vault CLEAR_ALL must wipe schedule-seen immediately", scheduleSeen.all.isEmpty())
    }

    @Test
    fun awaitReadyRemoteReturnsPromptlyOnStageLeaveErrorOrTimeout() = runBlocking {
        val app = appFixture.app
        val remoteFlow = kotlinx.coroutines.flow.MutableStateFlow<io.github.lewin671.remoteagent.core.Remote?>(null)
        val ready = io.github.lewin671.remoteagent.core.proto.AppRootViewModel.newBuilder()
            .setStage(AppRootStage.APP_ROOT_STAGE_READY)
            .build()
        val onboarding = io.github.lewin671.remoteagent.core.proto.AppRootViewModel.newBuilder()
            .setStage(AppRootStage.APP_ROOT_STAGE_ONBOARDING)
            .build()
        val bootErr = io.github.lewin671.remoteagent.core.proto.AppRootViewModel.newBuilder()
            .setStage(AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR)
            .build()

        // 1. Leaving READY while remote is null returns null immediately.
        val rootFlow1 = kotlinx.coroutines.flow.MutableStateFlow(ready)
        val waiter1 = async(Dispatchers.Default) { app.awaitReadyRemote(remoteFlow, rootFlow1, timeoutMs = 5_000L) }
        rootFlow1.value = onboarding
        assertEquals(null, waiter1.await())

        // 2. Transitioning to BOOTSTRAP_ERROR while remote is null throws IllegalStateException.
        val rootFlow2 = kotlinx.coroutines.flow.MutableStateFlow(ready)
        val waiter2 = async(Dispatchers.Default) {
            runCatching { app.awaitReadyRemote(remoteFlow, rootFlow2, timeoutMs = 5_000L) }.exceptionOrNull()
        }
        rootFlow2.value = bootErr
        assertTrue(waiter2.await() is IllegalStateException)

        // 3. Staying READY with null remote times out cleanly instead of hanging indefinitely.
        val rootFlow3 = kotlinx.coroutines.flow.MutableStateFlow(ready)
        assertEquals(null, app.awaitReadyRemote(remoteFlow, rootFlow3, timeoutMs = 60L))
    }

    @Test
    fun vaultClearWithNotifyCallbackFalseDoesNotDoubleInvokeOnClearAll() {
        val app = appFixture.app
        val callbacks = java.util.concurrent.atomic.AtomicInteger(0)
        val vault = io.github.lewin671.remoteagent.data.Vault(
            context = app,
            onClearAll = { callbacks.incrementAndGet() },
            deleteSecretKeysOverride = {},
            syncDirectoryOverride = {},
        )
        vault.clear(notifyCallback = false)
        assertEquals(0, callbacks.get())
        vault.clear(notifyCallback = true)
        assertEquals(1, callbacks.get())
    }
}
