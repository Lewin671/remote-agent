package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AttachmentStorageView
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

@Composable
fun MachineAttachmentStorageScreen(id: String) {
    val remote = LocalRemote.current
    val initialVm = remember(remote, id) { remote.coreHost.snapshotMachineSettingsView(id) }
    val rawVm by remote.machineSettingsView.collectAsState()
    val vm = if (rawVm.machineId == id) rawVm else initialVm
    LaunchedEffect(id) { remote.coreHost.openMachineSettings(id) }
    MachineAttachmentStorageScreenContent(
        vm = vm,
        onRetry = { remote.coreHost.openMachineSettings(id) },
        onQuota = { bytes -> remote.coreHost.updateMachineDaemonSettings(id, imageUploadQuotaBytes = bytes) },
        onClean = { remote.coreHost.updateMachineDaemonSettings(id, cleanImages = true) },
    )
}

@Composable
internal fun MachineAttachmentStorageScreenContent(
    vm: MachineSettingsViewModel,
    onRetry: () -> Unit = {},
    onQuota: (Long) -> Unit = {},
    onClean: () -> Unit = {},
) {
    val copy = uiText()
    val subtitle = vm.name.ifEmpty { null }
    PageScaffold(copy(UiMessages.settingsAttachmentStorage()), subtitle = subtitle) {
        if (!vm.found && vm.loading) {
            PageNote(copy(UiMessages.commonLoading()))
            return@PageScaffold
        }
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded()) {
            val removedText = uiText(vm.removedBanner)
            val offlineOrMismatch = uiText(vm.offlineOrMismatchBanner)
            if (removedText.isNotEmpty()) {
                Notice(removedText, Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp))
            } else if (offlineOrMismatch.isNotEmpty()) {
                Notice(offlineOrMismatch, Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp))
            }
            val saveErr = uiText(vm.saveError)
            if (saveErr.isNotEmpty()) {
                Notice(saveErr, Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp), NoticeTone.ERROR)
            }
            val readError = uiText(vm.settingsError)
            val editableControls = vm.online && vm.editable && !vm.savePending
            if (!vm.attachmentStorage.loaded) {
                if (readError.isNotEmpty()) {
                    Notice(
                        readError,
                        Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp),
                        NoticeTone.ERROR,
                        action = copy(UiMessages.commonRetry()),
                        onAction = onRetry,
                    )
                } else if (!vm.online) {
                    PageNote(copy(UiMessages.settingsAndroidValue1IsOfflineConnectToReadAndEditNewSession(vm.name.ifEmpty { vm.machineId })))
                } else {
                    PageNote(copy(UiMessages.commonLoading()))
                }
            } else {
                MachineAttachmentStorage(
                    storage = vm.attachmentStorage,
                    enabled = editableControls && !vm.attachmentStorage.cleaning,
                    onQuota = onQuota,
                    onClean = onClean,
                )
            }
            Spacer(Modifier.height(24.dp))
        }
    }
}

@Composable
internal fun MachineAttachmentStorage(
    storage: AttachmentStorageView,
    enabled: Boolean,
    onQuota: (Long) -> Unit,
    onClean: () -> Unit,
) {
    val copy = uiText()
    val p = pal
    var clean by remember { mutableStateOf(false) }
    var limit by remember { mutableStateOf(false) }
    val uploaded = uiText(storage.uploadedText).ifEmpty {
        if (storage.loaded) "0 B" else copy(UiMessages.projectsReadingDirectory())
    }
    val detail = uiText(storage.uploadedDetail)
    val uploadedValue = listOf(uploaded, detail).filter { it.isNotEmpty() }.joinToString(" · ")
    val quotaLabel =
        storage.quotaChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) }
            ?: uiText(storage.limitLabel)
    val previewCache = uiText(storage.previewCacheText).ifEmpty { "—" }
    val emergencyText = uiText(storage.emergencyReserveText)
    val clearLabel = uiText(storage.clearButtonLabel)
    val usedTotal = uiText(storage.usedTotalText).ifEmpty { "—" }
    val limitHeadline = uiText(storage.limitLabel).ifEmpty { quotaLabel }.ifEmpty { "—" }

    val upPct = storage.uploadedPercent.coerceIn(0, 100)
    val prePct = storage.previewPercent.coerceIn(0, 100 - upPct)
    val resPct = storage.reservePercent.coerceIn(0, 100 - upPct - prePct)
    val remPct = (100 - upPct - prePct - resPct).coerceAtLeast(0)

    // Composition stacked bar card
    Column(
        Modifier.fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
            .clip(Radii.R18)
            .background(p.gbg)
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Bottom) {
            Text(
                copy(UiMessages.settingsStorageUsedHeadline(usedTotal)),
                style = T.s17b.digits(),
                color = p.ink,
                modifier = Modifier.weight(1f),
            )
            Text(
                copy(UiMessages.settingsStorageLimitHeadline(limitHeadline)),
                style = T.s13.digits(),
                color = p.ink2,
            )
        }
        Box(
            Modifier.fillMaxWidth()
                .height(10.dp)
                .clip(RoundedCornerShape(5.dp))
                .background(p.fill2),
        ) {
            Row(Modifier.fillMaxSize()) {
                if (upPct > 0) Box(Modifier.weight(upPct.toFloat()).fillMaxHeight().background(p.ink))
                if (prePct > 0) Box(Modifier.weight(prePct.toFloat()).fillMaxHeight().background(p.ink3))
                if (resPct > 0) Box(Modifier.weight(resPct.toFloat()).fillMaxHeight().background(p.orange))
                if (remPct > 0) Spacer(Modifier.weight(remPct.toFloat()))
            }
        }
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            StorageLegendDot(p.ink, copy(UiMessages.settingsStorageLegendUploaded()))
            StorageLegendDot(p.ink3, copy(UiMessages.settingsStorageLegendPreview()))
            if (storage.showEmergencyReserve || resPct > 0) {
                StorageLegendDot(p.orange, copy(UiMessages.settingsStorageLegendReserve()))
            }
        }
    }

    SectionLabel(copy(UiMessages.settingsStorageSectionDetails()))
    Group(
        rows = buildList {
            add { GRow(copy(UiMessages.settingsUploadedImagesAndFiles()), uploadedValue, singleLineValue = true) }
            add { GRow(copy(UiMessages.settingsPreviewCache()), previewCache, singleLineValue = true) }
            if (storage.showEmergencyReserve && emergencyText.isNotEmpty()) {
                add {
                    Column(Modifier.fillMaxWidth().padding(start = 18.dp, end = 16.dp, top = 11.dp, bottom = 11.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            Text(copy(UiMessages.machineStatusEmergencyReserve()), style = T.s17, color = p.ink, modifier = Modifier.weight(1f))
                            Text(emergencyText, style = T.s17.digits(), color = p.ink2)
                        }
                        Text(copy(UiMessages.machineStatusEmergencyReserveNote()), style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 2.dp))
                    }
                }
            }
            add {
                GRow(
                    copy(UiMessages.settingsStorageLimitRow()),
                    quotaLabel,
                    singleLineValue = true,
                    onClick = if (enabled && storage.quotaChoicesList.isNotEmpty()) ({ limit = true }) else null,
                    chevron = true,
                )
            }
        },
    )

    Group(
        rows = listOf {
            GRow(
                copy(UiMessages.settingsStorageClearRow()),
                clearLabel,
                singleLineValue = true,
                onClick = if (enabled && storage.canClear && !storage.cleaning) ({ clean = true }) else null,
                action = true,
                enabled = enabled && storage.canClear && !storage.cleaning,
            )
        },
    )
    Hint(copy(UiMessages.settingsStoragePageFooter()), Modifier.padding(bottom = 12.dp), inset = 32.dp)

    if (limit && storage.quotaChoicesList.isNotEmpty()) {
        ChoiceSheet(
            copy(UiMessages.settingsStorageLimitRow()),
            storage.quotaChoicesList.map { uiText(it.label) to null },
            storage.quotaChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            onPick = { i ->
                limit = false
                onQuota(storage.quotaChoicesList[i].bytes)
            },
            onClose = { limit = false },
        )
    }
    if (clean) {
        Confirm(
            copy(UiMessages.settingsAndroidCleanUpReclaimableImages()),
            copy(UiMessages.settingsAndroidRemoveReclaimableOriginalsAndCacheLargeImagesNotYetSynced()),
            copy(UiMessages.settingsClearSettings()),
            onDismiss = { clean = false },
        ) {
            clean = false
            onClean()
        }
    }
}

@Composable
private fun StorageLegendDot(color: Color, label: String) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
        Box(Modifier.size(7.dp).clip(CircleShape).background(color))
        Text(label, style = T.s12, color = pal.ink2, maxLines = 1)
    }
}

/**
 * 附件存储 · 这台手机 (Android): drafts and the viewing cache, limited apart; clearing the cache keeps
 * drafts.
 */
@Composable
fun PhoneImageStoragePage(onBack: () -> Unit) {
    val copy = uiText()
    val app = RaApp.instance
    val p = pal
    val action = rememberAction()
    var stamp by remember { mutableStateOf(0) }
    var used by remember { mutableStateOf(0L) }
    var cache by remember { mutableStateOf(0L) }
    var received by remember { mutableStateOf(0L) }
    LaunchedEffect(stamp) {
        withContext(Dispatchers.IO) {
            used = app.attachments.usedBytes()
            cache = app.imageEnvelopes.used
            received = app.sharedFiles.usedBytes()
        }
    }
    CompositionLocalProvider(LocalOnSoft provides false) {
        Column(Modifier.fillMaxSize().background(p.paper)) {
            PageBar(copy(UiMessages.commonSettings()), onBack)
            GLabel(copy(UiMessages.settingsAndroidAttachmentStorageThisPhone()))
            Group(
                rows =
                    listOf(
                        { GRow(copy(UiMessages.settingsAndroidPendingAndUnconfirmedAttachments()), "${imageBytes(used)} / 256 MiB") },
                        {
                            Text(
                                copy(UiMessages.settingsAndroidImageDraftsAndFileSourceInformationAreClearedAfter7()),
                                style = T.s12,
                                color = p.ink2,
                                modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
                            )
                        },
                        { GRow(copy(UiMessages.settingsAndroidViewingCache()), "${imageBytes(cache)} / 150 MiB") },
                        { GRow(copy(UiMessages.sharedFileStorageReceivedFiles()), imageBytes(received)) },
                        {
                            GRow(
                                if (action.running) copy(UiMessages.settingsAndroidCleaning()) else copy(UiMessages.settingsAndroidClearViewingCache()),
                                onClick = {
                                    action.run(
                                        {
                                            withContext(Dispatchers.IO) {
                                                app.imageEnvelopes.clear()
                                                app.sharedFiles.clearAll()
                                            }
                                        },
                                    ) {
                                        stamp++
                                    }
                                },
                                action = true,
                                enabled = !action.running,
                            )
                        },
                    ),
            )
            if (action.error.isNotEmpty())
                Notice(action.error, Modifier.padding(horizontal = 16.dp), NoticeTone.ERROR)
        }
    }
}
