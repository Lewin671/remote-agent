package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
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
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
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
        FormColumn(Modifier.fillMaxWidth().padding(vertical = 16.dp)) {
            Hint(uiText(op.description))
            PillButton(
                uiText(op.continueLabel),
                onContinue,
                Modifier.fillMaxWidth(),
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
                    FormColumn(Modifier.fillMaxWidth().verticalScrollFaded().padding(vertical = 16.dp)) {
                        HandoffControls()
                    }
                }
            }
        }
        vm.subpage == AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY -> {
            RotateRecoveryScreen { onSubpageBack() }
        }
        vm.subpage == AccountSecuritySubpage.ACCOUNT_SECURITY_SUBPAGE_UPGRADE_PQ -> {
            UpgradePqScreen { onSubpageBack() }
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
                onPreparePqUpgrade = {
                    host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_PREPARE_PQ_UPGRADE)
                },
                onRemoveUnreadyDevice = { deviceId ->
                    host.accountSecurityAction(
                        AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_REMOVE_UNREADY_DEVICE,
                        deviceId = deviceId,
                    )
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
    onPreparePqUpgrade: () -> Unit = {},
    onRemoveUnreadyDevice: (String) -> Unit = {},
) {
    val copy = uiText()
    val managerName = uiText(vm.managerDisplay)
    val leaseExpiry = uiText(vm.leaseExpiryText)
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    val success = uiText(vm.successNotice)
    var removeUnreadyId by remember { mutableStateOf<String?>(null) }
    val removeUnready = if (vm.hasPqUpgrade()) {
        vm.pqUpgrade.unreadyDevicesList.firstOrNull { it.deviceId == removeUnreadyId && it.canRemove }
    } else {
        null
    }
    if (removeUnready != null) {
        Alert(
            uiText(removeUnready.removeConfirmTitle),
            uiText(removeUnready.removeConfirmText),
            uiText(removeUnready.removeConfirmOk),
            danger = true,
            onDismiss = { removeUnreadyId = null },
        ) {
            removeUnreadyId = null
            onRemoveUnreadyDevice(removeUnready.deviceId)
        }
    }
    PageScaffold(copy(UiMessages.securityAccountSecurity()), readable = true) {
        Column(Modifier.fillMaxWidth().verticalScrollFaded().padding(vertical = 16.dp)) {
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
            Hint(copy(UiMessages.securityAndroidRenewsAutomaticallyWhenYouReturnToTheManagingClientAfter()), Modifier.padding(bottom = 8.dp))
            val renewalAdvice = uiText(vm.leaseRenewalAdvice)
            if (!vm.isManager && renewalAdvice.isNotEmpty()) Hint(renewalAdvice, Modifier.padding(bottom = 8.dp))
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
            if (vm.hasPqUpgrade() && vm.pqUpgrade.visible) {
                val pq = vm.pqUpgrade
                val statusText = uiText(pq.statusText)
                val progressValue = if (!pq.upgraded && pq.totalCount > 0) "${pq.readyCount}/${pq.totalCount}" else ""
                val pqRows = buildList<@Composable () -> Unit> {
                    add { GRow(copy(UiMessages.securityPqUpgradeTitle()), progressValue) }
                    if (statusText.isNotEmpty()) add { PqCardNote(statusText) }
                    if (!pq.upgraded) {
                        if (pq.unreadyDevicesCount > 0) {
                            add { PqCardNote(uiText(pq.unreadySectionTitle), heading = true) }
                        }
                        for (dev in pq.unreadyDevicesList) {
                            add {
                                PqDeviceRow(
                                    uiText(dev.displayName),
                                    uiText(dev.subtitle),
                                    onRemove = if (dev.canRemove) {
                                        { removeUnreadyId = dev.deviceId }
                                    } else {
                                        null
                                    },
                                    removeEnabled = !vm.busy,
                                )
                            }
                        }
                        if (pq.readyDevicesCount > 0) {
                            add { PqCardNote(uiText(pq.readySectionTitle), heading = true) }
                        }
                        for (dev in pq.readyDevicesList) {
                            add { PqDeviceRow(uiText(dev.displayName), uiText(dev.subtitle)) }
                        }
                        if (pq.canStartUpgrade) {
                            add {
                                GRow(
                                    copy(UiMessages.securityPqUpgradeAction()),
                                    action = true,
                                    enabled = !vm.busy,
                                    onClick = onPreparePqUpgrade,
                                )
                            }
                        }
                    }
                }
                Group(rows = pqRows)
            }
        }
    }
}

/** A line of 13 muted text in the upgrade card: what the card says, or a list's heading. */
@Composable
private fun PqCardNote(text: String, heading: Boolean = false) {
    Text(
        text,
        style = T.s13,
        color = pal.ink2,
        modifier = Modifier.fillMaxWidth()
            .then(if (heading) Modifier.semantics { heading() } else Modifier)
            .padding(start = 18.dp, end = 16.dp, top = 10.dp, bottom = 10.dp),
    )
}

/** A member in the upgrade card: its name, when it was last online or that it is ready, and red 移除 where it can be removed. */
@Composable
private fun PqDeviceRow(name: String, subtitle: String, onRemove: (() -> Unit)? = null, removeEnabled: Boolean = true) {
    val p = pal
    val copy = uiText()
    Row(
        Modifier.fillMaxWidth().heightIn(min = 50.dp).padding(start = 18.dp, end = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f).padding(vertical = 10.dp)) {
            Text(name, style = T.s17, color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (subtitle.isNotEmpty()) {
                Text(subtitle, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
            }
        }
        if (onRemove != null) {
            TextAction(copy(UiMessages.commonRemove()), onRemove, color = p.red, style = T.s15, enabled = removeEnabled, alignment = Alignment.CenterEnd)
        }
    }
}

/** 紧急恢复: Core drives EmergencyRecoveryView and SecurityRecoveryPhase. */
@Composable
fun RecoverScreen(
    coreHost: CoreHost,
    onBack: () -> Unit = {},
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

    PageScaffold(copy(UiMessages.securityRecoverManagementWithARecoveryCode()), onBack = onBack, wrapTitle = true) {
        LegacyRepairBanner(ob.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
        if ((bannerErr.isNotEmpty() || rec.showSetupReset) && !rec.busy) DiscardSetup(coreHost)
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded()
                .imePadding(),
        ) {
            if (rec.newRecoveryCode.isNotEmpty()) {
                GLabel(copy(UiMessages.securityNewRecoveryCodeShownOnlyOnce()))
                RecoveryCodeFigure(rec.newRecoveryCode)
            }
            if (rec.canConfirmCodeSaved) {
                PillButton(
                    copy(UiMessages.securityAndroidISavedTheNewRecoveryCodeOffline()),
                    { coreHost.onboardingRecoveryAction(OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_CONFIRM_CODE_SAVED) },
                    Modifier.fillMaxWidth().padding(top = 8.dp),
                    ButtonKind.SECONDARY,
                    enabled = !rec.busy,
                )
            }
            if (backupStatus.isNotEmpty()) Hint(backupStatus, Modifier)
            if (statusHint.isNotEmpty()) {
                if (rec.statusTone == SecurityBannerTone.SECURITY_BANNER_TONE_WARN ||
                    rec.statusTone == SecurityBannerTone.SECURITY_BANNER_TONE_ERROR
                ) {
                    Notice(statusHint, Modifier.padding(vertical = 8.dp), bannerTone(rec.statusTone))
                } else {
                    Hint(statusHint, Modifier.padding(vertical = 8.dp))
                }
            }
            if (bannerErr.isNotEmpty()) Notice(bannerErr, Modifier.padding(vertical = 8.dp), bannerTone(rec.banner.tone))
            if (rec.needsOldCodeInput) {
                SecurityField(copy(UiMessages.securityOriginalRecoveryCode()), oldCode, { oldCode = it }, "XXXX-XXXX-…", lines = 3)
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
            if (rec.primaryAction != OnboardingRecoveryActionKind.ONBOARDING_RECOVERY_ACTION_KIND_UNSPECIFIED) {
                PillButton(
                    uiText(rec.primaryActionLabel),
                    { runAction(rec.primaryAction) },
                    Modifier.fillMaxWidth().padding(top = 10.dp),
                    if (rec.phase == SecurityRecoveryPhase.SECURITY_RECOVERY_PHASE_REJECTED) ButtonKind.SECONDARY else ButtonKind.INK,
                    enabled = rec.canPrimaryAction && (!rec.needsOldCodeInput || oldCode.isNotBlank()),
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
            if (inForm) {
                TextAction(copy(UiMessages.commonCancel()), onBack, alignment = Alignment.CenterStart)
            }
        }
    }
}

/** 新账户: Core drives CreateAccountView; setup token stays transient in Compose state only. */
@Composable
fun CreateAccountScreen(
    coreHost: CoreHost,
    onBack: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val ob by coreHost.onboardingView.collectAsState()
    val cv = ob.create
    var setupToken by remember { mutableStateOf("") }
    val settledEditSeq by coreHost.settledOnboardingEditSeq.collectAsState()
    var serverWaitSeq by remember { mutableStateOf(0L) }
    val err = if (cv.banner.visible) uiText(cv.banner.text) else ""
    val inForm = cv.step == CreateAccountStep.CREATE_ACCOUNT_STEP_FORM ||
        cv.step == CreateAccountStep.CREATE_ACCOUNT_STEP_UNSPECIFIED

    PageScaffold(copy(UiMessages.securityCreateAccount()), onBack = onBack) {
        LegacyRepairBanner(ob.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
        if ((err.isNotEmpty() || cv.showSetupReset) && !cv.busy) DiscardSetup(coreHost)
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded()
                .imePadding(),
        ) {
            if (inForm) {
                Text(
                    copy(UiMessages.securityAndroidThisPhoneWillBecomeTheManagingClientTheAccountRoot()),
                    style = T.s13,
                    color = p.ink2,
                    modifier = Modifier.padding(vertical = 10.dp),
                )
                if (err.isNotEmpty()) Notice(err, Modifier.padding(bottom = 10.dp), bannerTone(cv.banner.tone))
                SecurityField(
                    copy(UiMessages.securityServer()),
                    cv.serverInput,
                    { serverWaitSeq = coreHost.onboardingCreateEdit(serverInput = it) },
                    "https://",
                    editPending = settledEditSeq < serverWaitSeq,
                )
                SecurityField(copy(UiMessages.securityAndroidSetupTokenIfRequiredByTheServer()), setupToken, { setupToken = it }, copy(UiMessages.securityAndroidOptional()))
                PillButton(
                    if (cv.busy) copy(UiMessages.scheduleCreating()) else copy(UiMessages.securityAndroidCreateAccount()),
                    { coreHost.onboardingCreateSubmit(serverInput = cv.serverInput.trim(), setupToken = setupToken.trim(), confirmCodeSaved = false) },
                    Modifier.fillMaxWidth().padding(top = 8.dp),
                    ButtonKind.INK,
                    enabled = cv.canSubmit,
                )
            } else {
                if (cv.recoveryCode.isNotEmpty()) {
                    GLabel(copy(UiMessages.securityAndroidRecoveryCodeShownOnlyOnce()))
                    RecoveryCodeFigure(cv.recoveryCode)
                    Hint(copy(UiMessages.securityAndroidUseThisToRecoverManagementIfTheManagingClientIs()), Modifier)
                } else {
                    Hint(copy(UiMessages.securityTheOriginalCreationDraftIsPreservedContinueWithThe()), Modifier)
                }
                SecurityField(copy(UiMessages.securityAndroidSetupTokenIfRequiredByTheServer()), setupToken, { setupToken = it }, copy(UiMessages.securityAndroidOptional()))
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(cv.banner.tone))
                PillButton(
                    if (cv.busy) copy(UiMessages.securityAndroidSaving()) else copy(UiMessages.securityAndroidISavedItStartUsingTheApp()),
                    { coreHost.onboardingCreateSubmit(serverInput = cv.serverInput.trim(), setupToken = setupToken.trim(), confirmCodeSaved = true) },
                    Modifier.fillMaxWidth().padding(top = 12.dp),
                    ButtonKind.INK,
                    enabled = !cv.busy,
                )
            }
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
                Text(
                    copy(UiMessages.securityReplacingTheRecoveryCodeImmediatelyInvalidatesTheOldCode()),
                    style = T.s13,
                    color = p.ink2,
                    modifier = Modifier.padding(vertical = 10.dp),
                )
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
                PillButton(
                    if (vm.busy) copy(UiMessages.securityAndroidGenerating()) else copy(UiMessages.securityGenerateNewRecoveryCode()),
                    onPrepare,
                    Modifier.fillMaxWidth().padding(top = 8.dp),
                    ButtonKind.INK,
                    enabled = vm.canPrepareRotation && !vm.busy,
                )
            } else {
                GLabel(copy(UiMessages.securityNewRecoveryCodeShownOnlyOnce()))
                RecoveryCodeFigure(vm.preparedCode)
                Hint(copy(UiMessages.securityAndroidWriteItDownOrPhotographItBeforePublishingPublishingImmediately()), Modifier)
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

@Composable
fun UpgradePqScreen(onBack: () -> Unit = {}) {
    val copy = uiText()
    val remote = LocalRemote.current
    val host = remote.coreHost
    val vm by host.accountSecurityView.collectAsState()
    val err = if (vm.errorBanner.visible) uiText(vm.errorBanner.text) else ""
    PageScaffold(copy(UiMessages.securityPqUpgradeTitle()), onBack = onBack) {
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded()
                .imePadding(),
        ) {
            if (vm.preparedCode.isNotEmpty()) {
                GLabel(copy(UiMessages.securityNewRecoveryCodeShownOnlyOnce()))
                RecoveryCodeFigure(vm.preparedCode)
                Hint(copy(UiMessages.securityAndroidWriteItDownOrPhotographItBeforePublishingPublishingImmediately()), Modifier)
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
                PillButton(
                    if (vm.busy) copy(UiMessages.securityAndroidPublishing()) else copy(UiMessages.securityPqUpgradeConfirmPublish()),
                    {
                        host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_SET_PQ_UPGRADE_SAVED, flag = true)
                        host.accountSecurityAction(AccountSecurityActionKind.ACCOUNT_SECURITY_ACTION_KIND_PUBLISH_PQ_UPGRADE)
                    },
                    Modifier.fillMaxWidth().padding(top = 12.dp),
                    ButtonKind.INK,
                    enabled = !vm.busy,
                )
                PillButton(
                    copy(UiMessages.securityAndroidDoNotPublishYet()),
                    onBack,
                    Modifier.fillMaxWidth().padding(top = 6.dp),
                    ButtonKind.SECONDARY,
                    enabled = !vm.busy,
                )
            } else {
                Hint(copy(UiMessages.securityPqUpgradeReady()), Modifier.padding(vertical = 8.dp))
                if (err.isNotEmpty()) Notice(err, Modifier.padding(vertical = 8.dp), bannerTone(vm.errorBanner.tone))
            }
        }
    }
}
