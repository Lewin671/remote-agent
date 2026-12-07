package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.HandoffActionKind
import io.github.lewin671.remoteagent.core.proto.HandoffViewModel
import io.github.lewin671.remoteagent.core.proto.JoinPairingStep
import io.github.lewin671.remoteagent.core.proto.OnboardingMode

/** The successor client only offers its public recovery key after explicit backup confirmation. */
@Composable
fun HandoffPreparation(onBack: (() -> Unit)? = null) {
    val copy = uiText()
    val remote = LocalRemote.current
    val host = remote.coreHost
    val vm by host.handoffView.collectAsState()
    var showRePair by remember { mutableStateOf(false) }
    LaunchedEffect(host) { host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_OPEN) }
    LaunchedEffect(vm.needsPublicProfileRestore) {
        if (!vm.needsPublicProfileRestore) showRePair = false
    }
    if (showRePair) {
        val onboardingVm by host.onboardingView.collectAsState()
        LaunchedEffect(host, remote.account.server) {
            host.onboardingSetMode(
                OnboardingMode.ONBOARDING_MODE_JOIN,
                existingRepair = true,
                existingServer = remote.account.server,
            )
        }
        DisposableEffect(host) {
            onDispose {
                val cur = host.onboardingView.value.join
                if (cur.step != JoinPairingStep.JOIN_PAIRING_STEP_FORM && cur.canCancel && !cur.pendingRegistration) {
                    host.onboardingJoinCancel()
                }
            }
        }
        BackHandler { showRePair = false }
        PageScaffold(copy(UiMessages.securityPairAgain()), onBack = { showRePair = false }) {
            OnboardingContent(vm = onboardingVm, coreHost = host)
        }
        return
    }
    HandoffPreparationContent(
        vm = vm,
        onPrepareCode = { host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_PREPARE_CODE) },
        onPublishOffer = {
            host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_SET_CODE_SAVED, flag = true)
            host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_PUBLISH_OFFER)
        },
        onRePair = { showRePair = true },
        onRestorePublicProfile = { code ->
            host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_RESTORE_PUBLIC_PROFILE, recoveryCode = code)
        },
        onBack = onBack,
    )
}

@Composable
internal fun HandoffPreparationContent(
    vm: HandoffViewModel,
    onPrepareCode: () -> Unit,
    onPublishOffer: () -> Unit,
    onRePair: () -> Unit = {},
    onRestorePublicProfile: (String) -> Unit = {},
    onBack: (() -> Unit)? = null,
) {
    val copy = uiText()
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    val msg = uiText(vm.messageBanner)
    var profileCode by remember { mutableStateOf("") }
    PageScaffold(copy(UiMessages.securityTakeOverManagement()), onBack = onBack) {
        FormColumn(Modifier.fillMaxWidth().verticalScrollFaded().padding(vertical = 16.dp)) {
            Text(
                copy(UiMessages.securitySaveTheNewRecoveryCodeFirstThenAskThe()),
                style = T.s13,
                color = pal.ink2,
            )
            when {
                vm.needsPublicProfileRestore -> {
                    GLabel(copy(UiMessages.securityRestoreAccountPublicKey()))
                    Hint(copy(UiMessages.securityBeforeSuccessionPairAgainAfterwardEnterTheNewRecovery()), Modifier)
                    PillButton(
                        copy(UiMessages.securityPairAgain()),
                        onRePair,
                        Modifier.fillMaxWidth().padding(top = 8.dp),
                        ButtonKind.SECONDARY,
                        enabled = !vm.busy,
                    )
                    SecurityField(
                        copy(UiMessages.securityRecoveryCodeForRestoringPublicInformation()),
                        profileCode,
                        { profileCode = it },
                        "XXXX-XXXX-…",
                        lines = 3,
                    )
                    PillButton(
                        copy(UiMessages.securityRestorePublicInformation()),
                        {
                            val code = profileCode
                            profileCode = ""
                            onRestorePublicProfile(code)
                        },
                        Modifier.fillMaxWidth().padding(top = 8.dp),
                        ButtonKind.INK,
                        enabled = !vm.busy && profileCode.isNotBlank(),
                    )
                }
                vm.preparedCode.isNotEmpty() -> {
                    RecoveryCodeFigure(vm.preparedCode)
                    PillButton(
                        copy(UiMessages.securitySavedNotifyManagingClient()),
                        onPublishOffer,
                        Modifier.fillMaxWidth().padding(top = 12.dp),
                        ButtonKind.INK,
                        enabled = !vm.busy,
                    )
                }
                vm.hasPublishedOffer -> {
                    Hint(copy(UiMessages.securityRecoveryCodeSavedAndConfirmedWaitingForTheCurrent()), Modifier.padding(vertical = 12.dp))
                }
                else -> {
                    PillButton(
                        copy(UiMessages.securityGenerateNewRecoveryCode()),
                        onPrepareCode,
                        Modifier.fillMaxWidth().padding(top = 12.dp),
                        ButtonKind.SECONDARY,
                        enabled = vm.canPrepareCode,
                    )
                }
            }
            if (msg.isNotEmpty()) Notice(msg, Modifier.padding(top = 12.dp), NoticeTone.PLAIN)
            if (err.isNotEmpty()) Notice(err, Modifier.padding(top = 12.dp), bannerTone(vm.errorBanner.tone))
        }
    }
}

/** The current authority authenticates the successor client through ordinary pairing first. */
@Composable
fun HandoffControls() {
    val remote = LocalRemote.current
    val host = remote.coreHost
    val vm by host.handoffView.collectAsState()
    LaunchedEffect(host) { host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_OPEN) }
    HandoffControlsContent(
        vm = vm,
        onRefresh = { host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_REFRESH_CANDIDATES) },
        onRequestTransfer = { id ->
            host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_REQUEST_TRANSFER, targetDeviceId = id)
        },
        onCancelTransfer = { host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_CANCEL_TRANSFER) },
        onConfirmTransfer = { id ->
            host.handoffAction(HandoffActionKind.HANDOFF_ACTION_KIND_CONFIRM_TRANSFER, targetDeviceId = id)
        },
    )
}

@Composable
internal fun HandoffControlsContent(
    vm: HandoffViewModel,
    onRefresh: () -> Unit = {},
    onRequestTransfer: (String) -> Unit = {},
    onCancelTransfer: () -> Unit = {},
    onConfirmTransfer: (String) -> Unit = {},
) {
    val copy = uiText()
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    val msg = uiText(vm.messageBanner)
    GLabel(copy(UiMessages.securityTransferManagement()))
    Hint(copy(UiMessages.securityOnceTheSuccessorDeviceJoinsAndConfirmsSavingIts()), Modifier)
    for (c in vm.candidatesList) {
        val label = uiText(c.displayName).ifEmpty { c.deviceId }
        PillButton(
            copy(UiMessages.securityAndroidTransferTo(label)),
            { onRequestTransfer(c.deviceId) },
            Modifier.fillMaxWidth().padding(top = 8.dp),
            ButtonKind.SECONDARY,
            enabled = vm.canTransfer && !vm.busy,
        )
    }
    if (vm.candidatesList.isEmpty()) {
        Hint(copy(UiMessages.securityWaitingForTheSuccessorDeviceToGenerateAndSave()), Modifier.padding(vertical = 8.dp))
    }
    if (vm.canRefresh) {
        TextAction(copy(UiMessages.securityRefreshSuccessorDevices()), onRefresh, enabled = !vm.busy)
    }
    if (msg.isNotEmpty()) Notice(msg, Modifier.padding(vertical = 8.dp), NoticeTone.PLAIN)
    if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
    if (vm.confirmingTargetId.isNotEmpty()) {
        val targetId = vm.confirmingTargetId
        Alert(
            copy(UiMessages.securityTransferManagement()),
            uiText(vm.confirmDialogBody),
            copy(UiMessages.securityConfirmTransfer()),
            danger = true,
            onDismiss = onCancelTransfer,
        ) {
            onConfirmTransfer(targetId)
        }
    }
}
