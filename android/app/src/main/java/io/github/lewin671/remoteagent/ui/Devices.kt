package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages

import android.widget.Toast
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.proto.ClientDetailViewModel
import io.github.lewin671.remoteagent.core.proto.ClientRowView
import io.github.lewin671.remoteagent.core.proto.DevicesViewModel

/**
 * 客户端: paired clients and unfinished pairings on this account. Computers are managed from Settings.
 */
@Composable
fun DevicesScreen() {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val initialVm = remember(remote) { remote.coreHost.snapshotDevicesView() }
    val rawVm by remote.devicesView.collectAsState()
    val vm = if (rawVm != DevicesViewModel.getDefaultInstance()) rawVm else initialVm
    LaunchedEffect(Unit) {
        remote.coreHost.openDevices()
        if (vm.online) remote.refreshDevices()
    }
    DisposableEffect(remote) {
        onDispose { remote.coreHost.clearDeviceAction("") }
    }
    DevicesScreenContent(
        vm = vm,
        onClientClick = { nav.client(it) },
        onPair = { nav.pair() },
    )
}

@Composable
internal fun DevicesScreenContent(
    vm: DevicesViewModel,
    onClientClick: (String) -> Unit = {},
    onPair: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    PageScaffold(copy(UiMessages.settingsClientsTitle())) {
        Column(
            Modifier.weight(1f)
                .settingsReadableColumn()
                .verticalScrollFaded(),
        ) {
            val err = uiText(vm.errorText)
            if (err.isNotEmpty()) PageNotice(err, NoticeTone.ERROR)
            val actErr = uiText(vm.deviceAction.errorText)
            if (actErr.isNotEmpty()) PageNotice(actErr, NoticeTone.ERROR)
            val actDone = uiText(vm.deviceAction.succeededText)
            if (actDone.isNotEmpty()) PageNotice(actDone)

            if (vm.unfinishedPairingsList.isNotEmpty()) {
                SectionLabel(uiText(vm.unfinishedGroupLabel))
                ClientsAlignedCard(
                    rows = vm.unfinishedPairingsList.map { u ->
                        @Composable { DeviceClientRow(u, onClick = { onClientClick(u.deviceId) }) }
                    },
                )
                GroupNote(uiText(vm.unfinishedGroupHint))
            }
            SectionLabel(
                uiText(vm.clientsGroupLabel),
                trailing = uiText(vm.clientCountText),
            )
            val pairedRows: List<@Composable () -> Unit> = buildList {
                for (c in vm.clientsList) {
                    add { DeviceClientRow(c, onClick = { onClientClick(c.deviceId) }) }
                }
                if (vm.canAddDevice) {
                    add {
                        AlignedNavRow(
                            onClick = onPair,
                            role = androidx.compose.ui.semantics.Role.Button,
                            leading = { Ic(Lucide.Plus, 18.dp, p.link) },
                        ) {
                            Text(copy(UiMessages.settingsClientsAddClient()), style = rowTitleStyle, color = p.link)
                        }
                    }
                }
            }
            if (pairedRows.isNotEmpty()) {
                ClientsAlignedCard(rows = pairedRows)
            }
            GroupNote(
                if (vm.canAddDevice) "" else uiText(vm.addDeviceHint),
                // The words at the right of this device's own row are not a time.
                if (vm.clientsList.any { !it.isSelf }) copy(UiMessages.settingsClientsFooterRedesign()) else "",
            )
            Spacer(Modifier.height(24.dp))
        }
    }
}

@Composable
internal fun ClientsAlignedCard(rows: List<@Composable () -> Unit>) {
    val p = pal
    val shape = if (wideWindow()) Radii.R16 else Radii.R26
    Column(
        Modifier.fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
            .clip(shape)
            .background(p.groupSurface())
            .rim(p.dark, shape),
    ) {
        rows.forEachIndexed { i, r ->
            Box(if (i > 0) Modifier.topLine(p.hair, start = 46.dp, end = 16.dp) else Modifier) { r() }
        }
    }
}

@Composable
private fun DeviceClientRow(c: ClientRowView, onClick: () -> Unit) {
    val p = pal
    val subtitle = uiText(c.subtitleText)
    val trailing = uiText(c.trailingText)
    AlignedNavRow(
        onClick = onClick,
        leading = { Ic(clientIconForKind(c.iconKind), 20.dp, p.ink2) },
        trailing = {
            if (trailing.isNotEmpty()) {
                Text(
                    trailing,
                    style = if (c.trailingWarning) T.s13b else T.s13,
                    color = if (c.trailingWarning) p.waitInk else p.ink2,
                    maxLines = 1,
                )
            }
            Arrow(p.ink3, T.s15)
        },
    ) {
        Text(c.displayName.ifEmpty { uiText(UiMessages.securityNewDevice()) }, style = T.s17m, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (subtitle.isNotEmpty()) {
            Text(
                subtitle,
                style = T.s13,
                color = p.ink2,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
    }
}

/** A client's details: its name for the whole account, its ID to compare, and removing it. */
@Composable
fun ClientScreen(id: String) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val ctx = LocalContext.current
    val initialVm = remember(remote, id) { remote.coreHost.snapshotClientDetailView(id) }
    val rawVm by remote.clientDetailView.collectAsState()
    val vm = if (rawVm.deviceId == id) rawVm else initialVm
    val doneMsg = uiText(vm.management.action.succeededText)
    val latestSucceeded by rememberUpdatedState(vm.management.action.succeededSeq > 0L)
    LaunchedEffect(remote, id) {
        remote.coreHost.clearClientRenameError(id)
        remote.coreHost.clearDeviceAction(id)
        remote.coreHost.openClientDetail(id)
    }
    DisposableEffect(remote, id) {
        onDispose {
            remote.coreHost.clearClientRenameError(id)
            if (!latestSucceeded) remote.coreHost.clearDeviceAction(id)
        }
    }
    ClientScreenContent(
        vm = vm,
        onSettings = { nav.settings() },
        onRename = { name, restoreDefault ->
            remote.coreHost.renameClient(id, name, restoreDefault)
        },
        onClearRenameError = {
            remote.coreHost.clearClientRenameError(id)
        },
        onRemove = {
            remote.coreHost.removeDevice(id)
        },
        onRemoved = {
            if (doneMsg.isNotEmpty()) Toast.makeText(ctx, doneMsg, Toast.LENGTH_SHORT).show()
            nav.back()
        },
    )
}

@Composable
internal fun ClientScreenContent(
    vm: ClientDetailViewModel,
    onSettings: () -> Unit = {},
    onRename: (name: String, restoreDefault: Boolean) -> Unit = { _, _ -> },
    onClearRenameError: () -> Unit = {},
    onRemove: () -> Unit = {},
    onRemoved: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    var editing by remember(vm.deviceId) { mutableStateOf(false) }
    var confirmRemove by remember(vm.deviceId) { mutableStateOf(false) }
    var handledRenameSeq by remember(vm.deviceId) { mutableLongStateOf(vm.renameSuccessSeq) }
    var wasSaving by remember(vm.deviceId) { mutableStateOf(false) }
    val renameBusy = vm.renameSaving
    val renameError = uiText(vm.renameError)
    LaunchedEffect(vm.deviceId, vm.renameSuccessSeq, renameBusy, renameError) {
        if (vm.renameSuccessSeq > handledRenameSeq) {
            handledRenameSeq = vm.renameSuccessSeq
            editing = false
        } else if (wasSaving && !renameBusy && renameError.isEmpty()) {
            editing = false
        }
        wasSaving = renameBusy
    }
    val mgmt = vm.management
    val removeBusy = mgmt.action.busy
    val removeError = uiText(mgmt.action.errorText)
    val removeDone = uiText(mgmt.action.succeededText)
    OnDeviceActionSucceeded(vm.deviceId, mgmt.action.succeededSeq, onRemoved)
    val canRemoveNow = mgmt.canRemove && !removeBusy
    PageScaffold(
        vm.displayName.ifEmpty { copy(UiMessages.securityNewDevice()) },
        subtitle = if (vm.found) uiText(vm.roleLabel).ifEmpty { null } else null,
    ) {
        if (!vm.found) {
            PageNote(removeDone.ifEmpty { uiText(vm.emptyText) })
            return@PageScaffold
        }
        val addedWord = uiText(vm.addedText)
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded().padding(top = 8.dp, bottom = 24.dp)) {
            Group(
                rows =
                    listOfNotNull<@Composable () -> Unit>(
                        if (vm.showNameRow) {
                            {
                                GRow(
                                    copy(UiMessages.settingsName()),
                                    vm.customName.ifEmpty { copy(UiMessages.settingsUnnamed()) },
                                    onClick = if (vm.canRename && !renameBusy) ({ onClearRenameError(); editing = true }) else null,
                                    chevron = vm.canRename,
                                )
                            }
                        } else null,
                        if (vm.canRestoreDefault) {
                            {
                                GRow(
                                    copy(UiMessages.settingsRestoreDefaultName()),
                                    vm.defaultName,
                                    onClick = { onRename("", true) },
                                    action = true,
                                    enabled = vm.canRename && !renameBusy,
                                )
                            }
                        } else null,
                        vm.description
                            .takeIf { it.isNotEmpty() }
                            ?.let { desc -> { GRow(copy(UiMessages.settingsRunsOn()), desc) } },
                        { GRow(copy(UiMessages.settingsLastUsed()), uiText(vm.lastUsedText)) },
                        addedWord
                            .takeIf { it.isNotEmpty() }
                            ?.let { added -> { GRow(copy(UiMessages.settingsAdded()), added) } },
                        {
                            GRow(
                                copy(UiMessages.settingsDeviceId()),
                                trailing = {
                                    Text(vm.shortId, style = T.mono13, color = p.ink2)
                                },
                            )
                        },
                    ),
            )
            if (renameError.isNotEmpty() && !editing)
                Notice(
                    renameError,
                    Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp),
                    NoticeTone.ERROR,
                )
            GroupNote(uiText(vm.managementHint))
            if (vm.showExitAction) {
                Group(rows = listOf { GRow(copy(UiMessages.securityAndroidExitAndDeleteLocalKeysInSettings()), chevron = true, onClick = onSettings) })
            } else if (mgmt.canRemove) {
                Group(rows = listOf { GRow(uiText(mgmt.removeLabel), onClick = { confirmRemove = true }, danger = true, enabled = canRemoveNow) })
                GroupNote(uiText(mgmt.explanationText))
            }
            if (removeError.isNotEmpty())
                Notice(removeError, Modifier.padding(16.dp), NoticeTone.ERROR)
            if (removeDone.isNotEmpty())
                Notice(removeDone, Modifier.padding(16.dp))
        }
    }
    if (confirmRemove && mgmt.canRemove) {
        Alert(
            uiText(mgmt.removeConfirmTitle),
            uiText(mgmt.removeConfirmText),
            uiText(mgmt.removeConfirmOk),
            danger = true,
            onDismiss = { confirmRemove = false },
        ) {
            confirmRemove = false
            onRemove()
        }
    }
    if (editing && vm.canRename)
        InputAlert(
            title = copy(UiMessages.settingsClientName()),
            initial = vm.customName,
            placeholder = vm.defaultName,
            note = copy(UiMessages.settingsSavingBlankUsesTheDefaultName()),
            confirm = copy(if (renameBusy) UiMessages.commonSaving() else UiMessages.commonSave()),
            onDismiss = {
                editing = false
                onClearRenameError()
            },
            error = renameError,
            busy = renameBusy,
            clean = { it.take(if (vm.maxNameLength > 0) vm.maxNameLength else 40) },
        ) { onRename(it, false) }
}

@Composable
internal fun OnDeviceActionSucceeded(deviceId: String, succeededSeq: Long, onSucceeded: () -> Unit) {
    val currentOnSucceeded by rememberUpdatedState(onSucceeded)
    var handledSeq by remember(deviceId) { mutableLongStateOf(succeededSeq) }
    LaunchedEffect(deviceId, succeededSeq) {
        if (succeededSeq > handledSeq) {
            handledSeq = succeededSeq
            currentOnSucceeded()
        }
    }
}
