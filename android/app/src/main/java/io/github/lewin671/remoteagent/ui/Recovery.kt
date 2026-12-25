package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AccountSecurityActionKind
import io.github.lewin671.remoteagent.core.proto.AccountSecurityBannerAction
import io.github.lewin671.remoteagent.core.proto.AccountSecuritySubpage
import io.github.lewin671.remoteagent.core.proto.AccountSecurityViewModel
import io.github.lewin671.remoteagent.core.proto.CreateAccountStep
import io.github.lewin671.remoteagent.core.proto.OnboardingRecoveryActionKind
import io.github.lewin671.remoteagent.core.proto.SecurityBannerTone
import io.github.lewin671.remoteagent.core.proto.SecurityRecoveryPhase

@Composable
internal fun PendingSecurityOperationPage(
    vm: AccountSecurityViewModel,
    onBack: () -> Unit = {},
    onContinue: () -> Unit = {},
    onDiscard: (abandonHandoff: Boolean) -> Unit = {},
) {
    val copy = uiText()
    val op = vm.pendingOp
    var confirmAbandonOffer by remember { mutableStateOf(false) }
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    PageScaffold(copy(UiMessages.securityUnfinishedSecurityOperation()), onBack = onBack) {
        FormColumn(Modifier.fillMaxWidth().verticalScrollFaded().padding(top = 8.dp, bottom = 24.dp)) {
            Prose(uiText(op.description))
            PillButton(
                uiText(op.continueLabel),
                onContinue,
                Modifier.fillMaxWidth().padding(top = 16.dp),
                ButtonKind.INK,
                enabled = op.canContinue,
            )
            if (op.showDiscard) {
                PillButton(
                    uiText(op.discardLabel),
                    {
                        if (op.discardRequiresConfirm) confirmAbandonOffer = true
                        else onDiscard(false)
                    },
                    Modifier.fillMaxWidth().padding(top = 10.dp),
                    ButtonKind.SECONDARY,
                    enabled = op.discardEnabled,
                )
            }
            if (err.isNotEmpty()) Notice(err, Modifier.padding(top = 12.dp), tone = bannerTone(vm.errorBanner.tone))
        }
    }
    if (confirmAbandonOffer) {
        Alert(
            uiText(op.discardConfirmTitle),
            uiText(op.discardConfirmBody),
            uiText(op.discardConfirmOk),
            danger = true,
            onDismiss = { confirmAbandonOffer = false },
        ) {
            confirmAbandonOffer = false
            onDiscard(op.discardRequiresConfirm)
        }
    }
}

/**
 * 管理端 · 恢复: Core drives AccountSecurityViewModel (overview, pending op, recovery rotation)
 * and HandoffViewModel (transfer / takeover).
 */
@Composable
fun RecoveryScreen() {
    val copy = uiText()
    val remote = LocalRemote.current
    val host = remote.coreHost
    val vm by host.accountSecurityView.collectAsState()
    var showHandoff by remember { mutableStateOf(false) }

    LaunchedEffect(host) {
        host.accountSecurityOpen(AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_OVERVIEW)
    }
    DisposableEffect(host) {
        onDispose { host.accountSecurityClose() }
    }

    val onSubpageBack: () -> Unit = {
        if (showHandoff) {
            showHandoff = false
        } else {
            host.accountSecurityAction(
                AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
                subpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
            )
        }
    }

    val inSubpage = showHandoff || vm.subpage != AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
    if (inSubpage) BackHandler { onSubpageBack() }

    when {
        showHandoff -> {
            if (!vm.isManager) {
                HandoffPreparation { showHandoff = false }
            } else {
                PageScaffold(copy(UiMessages.securityTransferManagement()), onBack = { showHandoff = false }) {
                    Column(Modifier.fillMaxWidth().verticalScrollFaded().padding(top = 8.dp, bottom = 24.dp)) { HandoffControls() }
                }
            }
        }
        vm.subpage == AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY -> {
            RotateRecoveryScreen { onSubpageBack() }
        }
        vm.subpage == AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_PENDING_OP -> {
            PendingSecurityOperationPage(
                vm = vm,
                onBack = onSubpageBack,
                onContinue = {
                    host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_CONTINUE_PENDING)
                },
                onDiscard = { abandonHandoff ->
                    host.accountSecurityAction(
                        AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_DISCARD_PENDING,
                        flag = abandonHandoff,
                    )
                },
            )
        }
        else -> {
            AccountSecurityContent(
                vm = vm,
                onRetryPendingRemove = {
                    host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_RETRY_PENDING_REMOVE)
                },
                onPending = {
                    host.accountSecurityAction(
                        AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
                        subpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_PENDING_OP,
                    )
                },
                onRecovery = {
                    host.accountSecurityAction(
                        AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
                        subpage = AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY,
                    )
                },
                onHandoff = { showHandoff = true },
                onRenew = {
                    host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE)
                },
            )
        }
    }
}

@Composable
internal fun AccountSecurityContent(
    vm: AccountSecurityViewModel,
    onRetryPendingRemove: () -> Unit = {},
    onPending: () -> Unit = {},
    onRecovery: () -> Unit = {},
    onHandoff: () -> Unit = {},
    onRenew: () -> Unit = {},
) {
    val copy = uiText()
    val managerName = uiText(vm.managerDisplay)
    val leaseExpiry = uiText(vm.leaseExpiryText)
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    val success = uiText(vm.successNotice)
    PageScaffold(copy(UiMessages.securityAccountSecurity())) {
        Column(Modifier.fillMaxWidth().verticalScrollFaded().padding(top = 8.dp, bottom = 24.dp)) {
            for (b in vm.overviewBannersList) {
                val actionCallback: (() -> Unit)? = when (b.action) {
                    AccountSecurityBannerAction.ACCOUNT_SECURITY_BANNER_ACTION_OPEN_ROTATE_RECOVERY -> onRecovery
                    AccountSecurityBannerAction.ACCOUNT_SECURITY_BANNER_ACTION_RETRY_PENDING_REMOVE -> onRetryPendingRemove
                    else -> null
                }
                Notice(
                    uiText(b.text),
                    Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                    bannerTone(b.tone),
                    action = if (actionCallback != null) uiText(b.actionLabel) else null,
                    onAction = actionCallback,
                )
            }
            if (success.isNotEmpty()) Notice(success, Modifier.padding(16.dp), NoticeTone.PLAIN)
            if (err.isNotEmpty()) Notice(err, Modifier.padding(16.dp), bannerTone(vm.errorBanner.tone))
            if (vm.hasPendingOp) {
                Group(rows = listOf({ GRow(copy(UiMessages.securityUnfinishedSecurityOperation()), chevron = true, onClick = onPending) }))
            }
            Group(
                rows = listOf<@Composable () -> Unit>(
                    { GRow(copy(UiMessages.securityCurrentManagingClient()), managerName) },
                    { GRow(copy(UiMessages.securityRemoteControlExpiry()), leaseExpiry) },
                ) + if (vm.isManager) listOf<@Composable () -> Unit>({ GRow(copy(UiMessages.securityRenewNow()), action = true, enabled = vm.canRenewNow, onClick = onRenew) }) else emptyList(),
            )
            GroupNote(
                copy(UiMessages.securityAndroidRenewsAutomaticallyWhenYouReturnToTheManagingClientAfter()),
                if (vm.isManager) "" else uiText(vm.leaseRenewalAdvice),
            )
            val actionRows = buildList<@Composable () -> Unit> {
                if (vm.canOpenRecovery) {
                    add { GRow(copy(UiMessages.securityRecoveryCode()), chevron = true, onClick = onRecovery) }
                }
                if (vm.canOpenHandoff) {
                    val label = if (vm.isManager) {
                        copy(UiMessages.securityTransferManagement())
                    } else {
                        copy(UiMessages.securityTakeOverManagement())
                    }
                    add { GRow(label, chevron = true, onClick = onHandoff) }
                }
            }
            if (actionRows.isNotEmpty()) {
                Group(rows = actionRows)
            }
            val pqStatus = uiText(vm.pqProtectionStatus)
            if (pqStatus.isNotEmpty()) {
                Group(rows = listOf { GRow(copy(UiMessages.securityPqUpgradeTitle()), sub = pqStatus) })
            }
        }
    }
}

/** 紧急恢复: Core drives EmergencyRecoveryView and SecurityRecoveryPhase. */
@Composable
fun RecoverScreen(
    coreHost: CoreHost,
    onBack: (() -> Unit)? = null,
) {
    val copy = uiText()
    val ob by coreHost.onboardingView.collectAsState()
    val rec = ob.recovery
    val inForm = rec.phase == SecurityRecoveryPhase.SECURITY_RECOVERY_PHASE_FORM ||
        rec.phase == SecurityRecoveryPhase.SECURITY_RECOVERY_PHASE_UNSPECIFIED

    var oldCode by remember { mutableStateOf("") }
    val settledEditSeq by coreHost.settledOnboardingEditSeq.collectAsState()
    var serverWaitSeq by remember { mutableStateOf(0L) }
    val bannerErr = if (rec.banner.visible) uiText(rec.banner.text) else ""
    val statusHint = uiText(rec.statusHintText)
    val backupStatus = uiText(rec.backupStatusText)
    val runAction: (OnboardingRecoveryActionKind) -> Unit = { kind ->
        if (rec.needsOldCodeInput && kind == rec.primaryAction) {
            val codeToSubmit = oldCode
            oldCode = ""
            coreHost.onboardingRecoveryAction(kind = kind, serverInput = rec.serverInput.trim(), oldCode = codeToSubmit)
        } else {
            if (kind == OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_UNSIGNED ||
                kind == OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_REJECTED
            ) oldCode = ""
            coreHost.onboardingRecoveryAction(kind = kind)
        }
    }

    FirstRunPage(copy(UiMessages.securityRecoverManagementWithARecoveryCode()), onBack) {
        LegacyRepairBanner(ob.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
        FormColumn(Modifier.fillMaxWidth()) {
            if (rec.newRecoveryCode.isNotEmpty()) {
                RecoveryCodeFigure(rec.newRecoveryCode)
            }
            if (backupStatus.isNotEmpty()) Hint(backupStatus, Modifier)
            if (statusHint.isNotEmpty()) {
                if (rec.statusTone == SecurityBannerTone.SECURITY_BANNER_TONE_WARN ||
                    rec.statusTone == SecurityBannerTone.SECURITY_BANNER_TONE_ERROR
                ) {
                    Notice(statusHint, Modifier.padding(vertical = 8.dp), bannerTone(rec.statusTone))
                } else {
                    Prose(statusHint, Modifier.padding(top = 8.dp, bottom = 12.dp))
                }
            }
            if (inForm) {
                SecurityField(
                    copy(UiMessages.securityServer()),
                    rec.serverInput,
                    { serverWaitSeq = coreHost.onboardingRecoveryEdit(serverInput = it) },
                    "https://",
                    editPending = settledEditSeq < serverWaitSeq,
                )
            }
            if (rec.needsOldCodeInput) {
                SecurityField(copy(UiMessages.securityOriginalRecoveryCode()), oldCode, { oldCode = it }, "XXXX-XXXX-…", lines = 3)
            }
            if (rec.primaryAction != OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_UNSPECIFIED) {
                // As when an account is created: pressing the button is what says that the new code is kept.
                val keeps = rec.needsCodeConfirm && rec.primaryAction == OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT
                PillButton(
                    if (keeps && !rec.busy) copy(UiMessages.securityAndroidSavedSubmitRecoveryRequest()) else uiText(rec.primaryActionLabel),
                    {
                        if (keeps) coreHost.onboardingRecoveryEdit(codeSavedChecked = true)
                        runAction(rec.primaryAction)
                    },
                    Modifier.fillMaxWidth().padding(top = 10.dp),
                    if (rec.phase == SecurityRecoveryPhase.SECURITY_RECOVERY_PHASE_REJECTED) ButtonKind.SECONDARY else ButtonKind.INK,
                    enabled = if (keeps) !rec.busy else rec.canPrimaryAction && (!rec.needsOldCodeInput || oldCode.isNotBlank()),
                )
            }
            if (rec.secondaryAction != OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_UNSPECIFIED) {
                TextAction(
                    uiText(rec.secondaryActionLabel),
                    { runAction(rec.secondaryAction) },
                    enabled = rec.canSecondaryAction,
                    alignment = Alignment.CenterStart,
                )
            }
            if (bannerErr.isNotEmpty()) Notice(bannerErr, Modifier.padding(top = 12.dp), bannerTone(rec.banner.tone))
            if (rec.showSetupReset && !rec.busy) DiscardSetup(coreHost)
        }
    }
}

/** 新账户: Core drives CreateAccountView; setup token stays transient in Compose state only. */
@Composable
fun CreateAccountScreen(
    coreHost: CoreHost,
    onBack: (() -> Unit)? = null,
) {
    val copy = uiText()
    val p = pal
    val ob by coreHost.onboardingView.collectAsState()
    val cv = ob.create
    var setupToken by remember { mutableStateOf("") }
    val settledEditSeq by coreHost.settledOnboardingEditSeq.collectAsState()
    var serverWaitSeq by remember { mutableStateOf(0L) }
    val err = if (cv.banner.visible) uiText(cv.banner.text) else ""
    val backup = cv.step == CreateAccountStep.CREATE_ACCOUNT_STEP_BACKUP_CODE
    val missing = cv.step == CreateAccountStep.CREATE_ACCOUNT_STEP_MISSING_CODE_ACK
    val begun = cv.hasPendingCreate || backup || missing

    FirstRunPage(copy(UiMessages.securityCreateAccount()), onBack) {
        LegacyRepairBanner(ob.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
        FormColumn(Modifier.fillMaxWidth()) {
            when {
                backup -> RecoveryCodeFigure(cv.recoveryCode, copy(UiMessages.securityRecoveryCodeShownOnlyOnce()))
                cv.hasResumed() -> Notice(uiText(cv.resumed.text), tone = bannerTone(cv.resumed.tone))
                else -> Prose(copy(UiMessages.securityAndroidThisPhoneWillBecomeTheManagingClientTheAccountRoot()), Modifier.padding(top = 8.dp))
            }
            Spacer(Modifier.height(12.dp))
            if (!begun) {
                SecurityField(
                    copy(UiMessages.securityServer()),
                    cv.serverInput,
                    { serverWaitSeq = coreHost.onboardingCreateEdit(serverInput = it) },
                    "https://",
                    editPending = settledEditSeq < serverWaitSeq,
                )
            }
            if (cv.showSetupToken) {
                SecurityField(copy(UiMessages.securitySetupTokenIfRequiredByTheServer()), setupToken, { setupToken = it }, copy(UiMessages.securityOptional()))
            }
            PillButton(
                when {
                    cv.busy -> copy(if (backup) UiMessages.securityAndroidSaving() else UiMessages.scheduleCreating())
                    backup -> copy(UiMessages.securityAndroidISavedItStartUsingTheApp())
                    missing -> copy(UiMessages.securityEnterTheAccount())
                    begun -> copy(UiMessages.securityContinueCreation())
                    else -> copy(UiMessages.securityCreateAccount())
                },
                { coreHost.onboardingCreateSubmit(serverInput = cv.serverInput.trim(), setupToken = setupToken.trim(), confirmCodeSaved = backup) },
                Modifier.fillMaxWidth(),
                ButtonKind.INK,
                // Pressing the button on the backup step is what says that the code is kept.
                enabled = if (backup) !cv.busy else cv.canSubmit,
            )
            if (err.isNotEmpty()) Notice(err, Modifier.padding(top = 12.dp), bannerTone(cv.banner.tone))
            if (cv.showSetupReset && !cv.busy) DiscardSetup(coreHost)
        }
    }
}

/** 更换恢复码: Core drives preparedCode / publish / error state. */
@Composable
fun RotateRecoveryScreen(onBack: () -> Unit = {}) {
    val remote = LocalRemote.current
    val host = remote.coreHost
    val vm by host.accountSecurityView.collectAsState()
    RotateRecoveryContent(
        vm = vm,
        onPrepare = { host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_PREPARE_ROTATION) },
        onPublish = {
            host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_SET_ROTATION_SAVED, flag = true)
            host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_PUBLISH_ROTATION)
        },
        onCancelPrepared = {
            host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_DISCARD_PENDING, flag = false)
        },
        onBack = onBack,
    )
}

@Composable
internal fun RotateRecoveryContent(
    vm: AccountSecurityViewModel,
    onPrepare: () -> Unit,
    onPublish: () -> Unit,
    onCancelPrepared: () -> Unit = {},
    onBack: () -> Unit,
) {
    val copy = uiText()
    val p = pal
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    val success = uiText(vm.successNotice)
    val rotationNotice = uiText(vm.rotationNotice)
    PageScaffold(copy(UiMessages.securityRecoveryCode()), onBack = onBack) {
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded()
                .imePadding(),
        ) {
            if (rotationNotice.isNotEmpty()) {
                Notice(rotationNotice, Modifier.padding(vertical = 8.dp), NoticeTone.WARN)
            }
            if (success.isNotEmpty()) {
                Notice(success, Modifier.padding(vertical = 8.dp), NoticeTone.PLAIN)
            }
            if (vm.preparedCode.isEmpty()) {
                Hint(copy(UiMessages.securityReplacingTheRecoveryCodeImmediatelyInvalidatesTheOldCode()), Modifier.padding(bottom = 10.dp))
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
                PillButton(
                    if (vm.busy) copy(UiMessages.securityAndroidGenerating()) else copy(UiMessages.securityGenerateNewRecoveryCode()),
                    onPrepare,
                    Modifier.fillMaxWidth().padding(top = 8.dp),
                    ButtonKind.INK,
                    enabled = vm.canPrepareRotation && !vm.busy,
                )
            } else {
                RecoveryCodeFigure(vm.preparedCode)
                Hint(copy(UiMessages.securityPublishingInvalidatesTheOldCodeLeavingKeepsIt()), Modifier)
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
                PillButton(
                    if (vm.busy) copy(UiMessages.securityAndroidPublishing()) else copy(UiMessages.securitySavedPublishReplacement()),
                    onPublish,
                    Modifier.fillMaxWidth().padding(top = 12.dp),
                    ButtonKind.INK,
                    enabled = !vm.busy,
                )
                PillButton(
                    copy(UiMessages.securityAndroidDoNotPublishYet()),
                    onCancelPrepared,
                    Modifier.fillMaxWidth().padding(top = 6.dp),
                    ButtonKind.SECONDARY,
                    enabled = !vm.busy,
                )
            }
        }
    }
}
