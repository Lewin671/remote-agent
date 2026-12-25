package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.OffsetMapping
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.TransformedText
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.CoreHost
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ExitIntentKind
import io.github.lewin671.remoteagent.core.proto.JoinPairingStep
import io.github.lewin671.remoteagent.core.proto.OnboardingMode
import io.github.lewin671.remoteagent.core.proto.OnboardingViewModel
import io.github.lewin671.remoteagent.core.proto.RemovedDeviceView
import io.github.lewin671.remoteagent.core.proto.RetainedDeniedView
import io.github.lewin671.remoteagent.core.proto.SecurityBannerTone

/** The server turned this device away: nothing of the account is shown until it joins again. */
@Composable
fun RemovedScreen(
    view: RemovedDeviceView,
    coreHost: CoreHost,
    remote: Remote? = null,
) {
    val copy = uiText()
    val p = pal
    val exitView by coreHost.exitConfirmView.collectAsState()
    Column(
        Modifier.fillMaxSize().pageWall(WallKind.HOME).readableColumn(420.dp).padding(horizontal = 24.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(uiText(view.title), style = T.s17b, color = p.ink, textAlign = TextAlign.Center)
        Text(
            uiText(view.body),
            style = T.s13,
            color = p.ink2,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 8.dp, bottom = 20.dp),
        )
        PillButton(
            copy(UiMessages.settingsRejoinAccount()),
            { coreHost.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_REJOIN_PAIRING, view.server) },
            Modifier.fillMaxWidth(),
            ButtonKind.INK,
            enabled = !exitView.busy,
        )
        ExitConfirmDialog(view = exitView, onConfirm = coreHost::exitConfirm)
        if (view.hasPendingOp) {
            TextAction(
                uiText(view.verifyPendingLabel),
                { coreHost.appRootVerifyPendingOp() },
                enabled = view.canVerifyPending,
            )
        }
        val verifyResult = uiText(view.verifyResultText)
        if (verifyResult.isNotEmpty()) Hint(verifyResult)
        Text(
            copy(UiMessages.securityAndroidFirstDeleteTheAccountKeysAndCacheOnThisDevice()),
            style = T.s13,
            color = p.ink2,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 10.dp, bottom = 4.dp),
        )
        if (view.canRetryLogin && remote != null) {
            TextAction(
                copy(UiMessages.sessionTryAgain()),
                { remote.retryLogin() },
                alignment = Alignment.Center,
            )
        }
    }
}

@Composable
fun RetainedDeniedScreen(
    view: RetainedDeniedView,
    coreHost: CoreHost,
) {
    val copy = uiText()
    val p = pal
    val exitView by coreHost.exitConfirmView.collectAsState()
    Column(
        Modifier.fillMaxSize().pageWall(WallKind.HOME).readableColumn(420.dp).padding(24.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        LegacyRepairBanner(view.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
        Text(
            copy(UiMessages.securityTheServerDoesNotRecognizeThisDevice()),
            style = T.s17b,
            color = p.ink,
        )
        Hint(
            copy(UiMessages.securityItMayHaveBeenRemovedOrTheServiceMay()),
            inset = 0.dp,
        )
        PillButton(
            copy(UiMessages.securityRejoinWithAPairingCode()),
            { coreHost.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_REJOIN_PAIRING, view.server) },
            Modifier.fillMaxWidth(),
            ButtonKind.INK,
            enabled = !exitView.busy,
        )
        ExitConfirmDialog(view = exitView, onConfirm = coreHost::exitConfirm)
        Hint(copy(UiMessages.securityAndroidFirstDeleteTheAccountKeysAndCacheOnThisPhone()), inset = 0.dp)
    }
}

@Composable
internal fun LegacyRepairBanner(
    visible: Boolean,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
) {
    if (!visible) return
    val copy = uiText()
    Notice(
        copy(UiMessages.securityUpgradeRepairTitle()) + "\n" + copy(UiMessages.securityUpgradeRepairNotice()),
        modifier,
        NoticeTone.WARN,
        action = copy(UiMessages.commonGotIt()),
        onAction = onDismiss,
    )
}

/** First run: join the account with a pairing code or scanned QR code, or create/recover. */
@Composable
fun JoinScreen(
    app: RaApp,
    coreHost: CoreHost = remember(app) { app.ensureForegroundCoreHost() },
) {
    val vm by coreHost.onboardingView.collectAsState()
    OnboardingContent(
        vm = vm,
        coreHost = coreHost,
    )
}

@Composable
internal fun OnboardingContent(
    vm: OnboardingViewModel,
    coreHost: CoreHost,
) {
    val copy = uiText()
    val p = pal
    val mode = vm.mode
    if (mode == OnboardingMode.ONBOARDING_MODE_ENTRY || mode == OnboardingMode.ONBOARDING_MODE_UNSPECIFIED) {
        BoxWithConstraints(Modifier.fillMaxSize().pageWall(WallKind.HOME)) {
            val minH = maxHeight
            Column(
                Modifier
                    .fillMaxSize()
                    .verticalScrollFaded()
                    .heightIn(min = minH)
                    .readableColumn(512.dp)
                    .padding(vertical = 24.dp),
                verticalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(
                    Modifier.fillMaxWidth().padding(start = 32.dp, end = 32.dp, top = 64.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    AppMarkBadge(size = 58.dp, corner = 16.dp)
                    Spacer(Modifier.height(16.dp))
                    Text("remote-agent", style = ts(28.sp, FontWeight.Bold, 1.2f), color = p.ink, textAlign = TextAlign.Center)
                    Spacer(Modifier.height(8.dp))
                    Text(
                        copy(UiMessages.securityControlAiCodingClisOnYourComputerFromAny()),
                        style = T.s16.copy(lineHeight = 24.sp, lineBreak = LineBreak.Heading),
                        color = p.ink2,
                        textAlign = TextAlign.Center,
                    )
                }
                LegacyRepairBanner(vm.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
                Column(Modifier.fillMaxWidth().padding(top = 28.dp)) {
                    Group(rows = listOf(
                        {
                            EntryRow(
                                copy(UiMessages.securityCreateAccount()),
                                copy(UiMessages.securityThisDeviceBecomesTheManagingClient()),
                            ) { coreHost.onboardingSetMode(OnboardingMode.ONBOARDING_MODE_CREATE) }
                        },
                        {
                            EntryRow(
                                copy(UiMessages.securityJoinAnExistingAccount()),
                                copy(UiMessages.securityJoinWithACodeFromTheManagingClient()),
                            ) { coreHost.onboardingSetMode(OnboardingMode.ONBOARDING_MODE_JOIN) }
                        },
                        {
                            EntryRow(
                                copy(UiMessages.securityRecoverManagementWithARecoveryCode()),
                                copy(UiMessages.securityUseWhenTheManagingClientIsLost()),
                            ) { coreHost.onboardingSetMode(OnboardingMode.ONBOARDING_MODE_RECOVERY) }
                        },
                    ))
                    Text(
                        copy(UiMessages.securityEntryE2EeNote()),
                        style = T.s13,
                        color = p.ink2,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 4.dp),
                    )
                }
            }
        }
        return
    }

    // Back to the entry, for as long as the core offers it.
    val back: (() -> Unit)? =
        if (!vm.canBack) null
        else {
            {
                val toJoin = mode == OnboardingMode.ONBOARDING_MODE_RECOVERY && vm.join.isExistingRepair
                coreHost.onboardingSetMode(if (toJoin) OnboardingMode.ONBOARDING_MODE_JOIN else OnboardingMode.ONBOARDING_MODE_ENTRY)
            }
        }
    if (mode == OnboardingMode.ONBOARDING_MODE_CREATE) {
        CreateAccountScreen(
            coreHost = coreHost,
            onBack = back,
        )
        return
    }
    if (mode == OnboardingMode.ONBOARDING_MODE_RECOVERY) {
        RecoverScreen(coreHost = coreHost, onBack = back)
        return
    }

    // ONBOARDING_MODE_JOIN
    val j = vm.join
    var scanning by remember { mutableStateOf(false) }
    val step = j.step

    BackHandler(enabled = scanning) { scanning = false }
    BackHandler(enabled = !scanning && step != JoinPairingStep.JOIN_PAIRING_STEP_FORM && j.canCancel) {
        coreHost.onboardingJoinCancel()
    }

    if (scanning) {
        QrScanner(
            onResult = { text ->
                if (!scanning) return@QrScanner
                scanning = false
                coreHost.onboardingJoinSubmit(rawLink = text)
            },
            onCancel = { scanning = false },
        )
        return
    }

    val comparing = step == JoinPairingStep.JOIN_PAIRING_STEP_COMPARE_SAS || step == JoinPairingStep.JOIN_PAIRING_STEP_WAITING_APPROVAL
    FirstRunPage(
        when {
            comparing -> copy(UiMessages.securityComparePatterns())
            j.isExistingRepair -> copy(UiMessages.securityOneTimeSecuritySetup())
            else -> copy(UiMessages.securityJoinAnExistingAccount())
        },
        back,
    ) {
        when (step) {
            JoinPairingStep.JOIN_PAIRING_STEP_COMPARE_SAS,
            JoinPairingStep.JOIN_PAIRING_STEP_WAITING_APPROVAL -> {
                val awaitingConfirm = step == JoinPairingStep.JOIN_PAIRING_STEP_COMPARE_SAS
                PatternFigure(j.sasEmojiList, copy(UiMessages.securityCompareTheManagingClientS4PatternsIfThey()))
                if (awaitingConfirm && j.canConfirmSas) {
                    PillButton(
                        copy(UiMessages.securityPatternsMatchTrustAndContinue()),
                        { coreHost.onboardingJoinConfirmSas() },
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                        ButtonKind.INK,
                    )
                }
                IconText(
                    Lucide.LoaderCircle,
                    if (awaitingConfirm) copy(UiMessages.securityConfirmThePatternsOnThisDeviceFirst())
                    else copy(UiMessages.securityConfirmedHereWaitingForManagingClientApprovalAndBinding()),
                    p.ink2,
                    T.s15,
                    Modifier.fillMaxWidth().padding(vertical = 20.dp).wrapContentWidth(),
                )
                JoinBannerNotice(j, coreHost, Modifier.padding(horizontal = 16.dp, vertical = 10.dp))
                PillButton(
                    copy(UiMessages.securityPatternsDifferReturnToCodeEntry()),
                    { coreHost.onboardingJoinCancel() },
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                    enabled = j.canCancel,
                )
                Text(
                    copy(UiMessages.securityReturningStopsThisWaitRejectTheOldRequestOn()),
                    style = T.s13.copy(lineBreak = LineBreak.Heading),
                    color = p.ink2,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 8.dp, bottom = 16.dp),
                )
            }

            JoinPairingStep.JOIN_PAIRING_STEP_WORKING -> {
                IconText(
                    Lucide.LoaderCircle,
                    copy(UiMessages.securityConnecting()),
                    p.ink2,
                    T.s15,
                    Modifier.padding(horizontal = LocalHintInset.current),
                )
                JoinBannerNotice(j, coreHost, Modifier.padding(horizontal = 16.dp, vertical = 10.dp))
                if (j.canCancel) {
                    PillButton(copy(UiMessages.commonCancel()), { coreHost.onboardingJoinCancel() }, Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(top = 14.dp))
                }
            }

            else -> { // FORM
                LegacyRepairBanner(vm.showLegacyRepairBanner, coreHost::appRootDismissUpgradeNotice)
                Prose(
                    if (j.isExistingRepair)
                        copy(UiMessages.securityTheOriginalDeviceIdentityKeysAndHistoryAreKeptScan())
                    else copy(UiMessages.securityOnTheManagingClientOpenSettingsAddDeviceScan()),
                    Modifier.padding(top = 8.dp, bottom = 12.dp),
                )
                JoinBannerNotice(j, coreHost, Modifier.padding(horizontal = 16.dp).padding(bottom = 10.dp))
                val settledEditSeq by coreHost.settledOnboardingEditSeq.collectAsState()
                var codeWaitSeq by remember { mutableStateOf(0L) }
                val code = rememberCoreField(j.formattedCode.replace(" ", ""), settledEditSeq < codeWaitSeq)
                androidx.compose.foundation.text.BasicTextField(
                    code.shown,
                    { next -> code.type(next) { codeWaitSeq = coreHost.onboardingJoinEdit(codeInput = it) } },
                    Modifier.fillMaxWidth()
                        .padding(horizontal = 16.dp)
                        .padding(bottom = 10.dp)
                        .testTag("join-pairing-code"),
                    textStyle =
                        if (code.shown.text.isEmpty()) T.s15.copy(color = p.ink)
                        else TextStyle(
                            fontFamily = MonoFamily,
                            fontWeight = FontWeight.SemiBold,
                            fontSize = 22.sp,
                            letterSpacing = 4.sp,
                            textAlign = TextAlign.Center,
                            color = p.ink,
                        ),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    singleLine = true,
                    visualTransformation = PairingCodeSpacing,
                    cursorBrush = androidx.compose.ui.graphics.SolidColor(p.link),
                    decorationBox = { inner ->
                        FieldBox {
                            PairingCodeLine(copy(UiMessages.securityEnterThe8DigitPairingCode()).takeIf { code.shown.text.isEmpty() }, inner)
                        }
                    },
                )
                var serverWaitSeq by remember { mutableStateOf(0L) }
                SecurityField(
                    copy(UiMessages.securityServer()),
                    j.serverInput,
                    {
                        if (j.serverEditable) {
                            serverWaitSeq = coreHost.onboardingJoinEdit(serverInput = it)
                        }
                    },
                    "https://",
                    horizontalPadding = 16.dp,
                    keyboard = KeyboardType.Uri,
                    readOnly = !j.serverEditable,
                    editPending = settledEditSeq < serverWaitSeq,
                    fieldTestTag = "join-server-input",
                )
                PillButton(
                    uiText(j.primaryActionLabel),
                    { coreHost.onboardingJoinSubmit() },
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                    ButtonKind.INK,
                    enabled = j.canSubmit,
                )
                JoinLink(copy(UiMessages.securityScanQrCode())) {
                    scanning = true
                }
                if (j.isExistingRepair) {
                    JoinLink(copy(UiMessages.securityRecoverManagementWithARecoveryCode())) {
                        coreHost.onboardingSetMode(OnboardingMode.ONBOARDING_MODE_RECOVERY)
                    }
                }
            }
        }
        if (j.showSetupReset) DiscardSetup(coreHost)
    }
}

/** A page pushed from the first-run entry: its name in the bar, and the way back for as long as the core offers one. */
@Composable
internal fun FirstRunPage(title: String, onBack: (() -> Unit)?, content: @Composable ColumnScope.() -> Unit) {
    if (onBack != null) BackHandler(onBack = onBack)
    Column(Modifier.fillMaxSize().pageWall(WallKind.READ).imePadding()) {
        PageBar(title, onBack, wrapTitle = true)
        Column(Modifier.fillMaxWidth().verticalScrollFaded().readableColumn(512.dp), content = content)
    }
}

internal fun bannerTone(tone: SecurityBannerTone): NoticeTone = when (tone) {
    SecurityBannerTone.SECURITY_BANNER_TONE_ERROR -> NoticeTone.ERROR
    SecurityBannerTone.SECURITY_BANNER_TONE_WARN -> NoticeTone.WARN
    else -> NoticeTone.PLAIN
}

@Composable
private fun JoinLink(text: String, onClick: () -> Unit) {
    Box(
        Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable(onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, style = T.s13, color = pal.link)
    }
}

@Composable
private fun JoinBannerNotice(
    j: io.github.lewin671.remoteagent.core.proto.JoinPairingView,
    coreHost: CoreHost,
    modifier: Modifier,
) {
    if (!j.banner.visible) return
    val text = uiText(j.banner.text)
    if (text.isEmpty()) return
    val actionLabel = uiText(j.banner.actionLabel)
    Notice(
        text, modifier, tone = bannerTone(j.banner.tone),
        action = actionLabel.ifEmpty { null },
        onAction = if (actionLabel.isNotEmpty()) ({ coreHost.onboardingJoinBannerAction() }) else null,
    )
}

/**
 * Shows the eight digits as 「1234 5678」. The space is only drawn: writing it into the field restarts the keyboard's
 * connection, and what is typed in that moment is lost.
 */
private object PairingCodeSpacing : VisualTransformation {
    override fun filter(text: AnnotatedString): TransformedText {
        if (text.length <= 4) return TransformedText(text, OffsetMapping.Identity)
        return TransformedText(
            AnnotatedString(text.text.take(4) + " " + text.text.drop(4)),
            object : OffsetMapping {
                override fun originalToTransformed(offset: Int) = if (offset <= 4) offset else offset + 1
                override fun transformedToOriginal(offset: Int) = if (offset <= 4) offset else offset - 1
            },
        )
    }
}

/** The code in the middle of its field. While that is empty [words] stand there, with the cursor before them as on iOS. */
@Composable
private fun PairingCodeLine(words: String?, inner: @Composable () -> Unit) {
    val p = pal
    Layout({
        // The space after the last digit belongs to the line too; the same before the first keeps the code centred.
        Box(Modifier.padding(start = if (words == null) 4.dp else 0.dp), propagateMinConstraints = true) { inner() }
        if (words != null) Text(words, style = T.s15, color = p.ink2)
    }) { parts, limits ->
        val hint = parts.getOrNull(1)?.measure(limits.copy(minWidth = 0, minHeight = 0))
        val width = hint?.width ?: limits.maxWidth
        val line = parts[0].measure(limits.copy(minWidth = width, maxWidth = width, minHeight = 0))
        // As high for the words as for the larger digits, so that the field does not grow with the first of them.
        val height = maxOf(line.height, hint?.height ?: 0, 30.sp.roundToPx())
        layout(limits.maxWidth, height) {
            for (part in listOfNotNull(line, hint)) part.place((limits.maxWidth - width) / 2, (height - part.height) / 2)
        }
    }
}

/** The text of a field whose value Core keeps. */
private class CoreField(value: String) {
    var shown by mutableStateOf(TextFieldValue(value, TextRange(value.length)))
        private set
    private var synced by mutableStateOf(value)
    private var typed by mutableStateOf(false)

    fun type(next: TextFieldValue, onText: (String) -> Unit) {
        val changed = next.text != shown.text
        shown = next
        if (changed) {
            typed = true
            onText(next.text)
        }
    }

    /** Core has seen all that was typed: its [value] takes the place of that where the two differ. */
    fun settle(value: String) {
        if (!typed && value == synced) return
        if (shown.text != value) {
            val end = value.length
            val at = shown.selection
            shown = TextFieldValue(value, if (typed) TextRange(at.start.coerceAtMost(end), at.end.coerceAtMost(end)) else TextRange(end))
        }
        synced = value
        typed = false
    }
}

@Composable
private fun rememberCoreField(value: String, editPending: Boolean): CoreField {
    val field = remember { CoreField(value) }
    if (!editPending) field.settle(value)
    return field
}

/** Shared labeled input field for join, recovery, and account creation forms. */
@Composable
internal fun SecurityField(
    label: String,
    value: String,
    onValue: (String) -> Unit,
    placeholder: String,
    lines: Int = 1,
    horizontalPadding: androidx.compose.ui.unit.Dp = 0.dp,
    keyboard: KeyboardType = if (lines == 1) KeyboardType.Uri else KeyboardType.Text,
    readOnly: Boolean = false,
    editPending: Boolean = false,
    fieldTestTag: String? = null,
) {
    val p = pal
    val field = rememberCoreField(value, editPending)
    androidx.compose.foundation.text.BasicTextField(
        field.shown,
        { next -> field.type(next, onValue) },
        Modifier.fillMaxWidth()
            .padding(horizontal = horizontalPadding)
            .padding(bottom = 10.dp)
            .then(if (fieldTestTag != null) Modifier.testTag(fieldTestTag) else Modifier),
        readOnly = readOnly,
        textStyle = (if (lines > 1) T.mono12 else T.s15).copy(color = p.ink),
        singleLine = lines == 1,
        minLines = lines,
        keyboardOptions = KeyboardOptions(keyboardType = keyboard),
        cursorBrush = androidx.compose.ui.graphics.SolidColor(p.link),
        decorationBox = { inner ->
            FieldBox {
                Column {
                    Text(label, style = T.s12, color = p.ink2, modifier = Modifier.padding(bottom = 2.dp))
                    Box {
                        if (field.shown.text.isEmpty()) Text(placeholder, style = T.s15, color = p.ink2)
                        inner()
                    }
                }
            }
        },
    )
}

@Composable
private fun EntryRow(title: String, subtitle: String, onClick: () -> Unit) {
    val p = pal
    Row(
        Modifier.fillMaxWidth().heightIn(min = 54.dp).rowClickable(minHeight = 54.dp, onClick = onClick)
            .padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, style = T.s17, color = p.ink)
            Text(subtitle, style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 2.dp))
        }
        Arrow(p.ink3, T.s15)
    }
}
