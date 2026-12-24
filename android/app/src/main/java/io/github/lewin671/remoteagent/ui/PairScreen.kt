package io.github.lewin671.remoteagent.ui

import android.graphics.Bitmap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AddDeviceActionKind
import io.github.lewin671.remoteagent.core.proto.AddDeviceStep
import io.github.lewin671.remoteagent.core.proto.AddDeviceViewModel

fun qrBitmap(text: String, size: Int = 512): Bitmap {
    val m =
        QRCodeWriter()
            .encode(
                text,
                BarcodeFormat.QR_CODE,
                size,
                size,
                mapOf(
                    EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.M,
                    EncodeHintType.MARGIN to 1,
                ),
            )
    val px =
        IntArray(size * size) { i ->
            if (m.get(i % size, i / size)) 0xFF000000.toInt() else 0xFFFFFFFF.toInt()
        }
    return Bitmap.createBitmap(px, size, size, Bitmap.Config.ARGB_8888)
}

/** A recovery code the one time it is shown: in one card as a QR to photograph and as text to copy, then how to keep it. */
@Composable
fun RecoveryCodeFigure(code: String, title: String? = null) {
    val copy = uiText()
    val bmp = remember(code) { qrBitmap(code.replace('\n', ' ')) }
    SectionLabel(title ?: copy(UiMessages.securityNewRecoveryCodeShownOnlyOnce()))
    GroupCard(
        rows = listOf {
            Column(Modifier.fillMaxWidth().padding(16.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Image(
                    bmp.asImageBitmap(),
                    copy(UiMessages.settingsAndroidRecoveryCodeQrCode()),
                    Modifier.size(170.dp).clip(Radii.R16).background(Color.White).padding(12.dp),
                    filterQuality = FilterQuality.None,
                )
                SelectionContainer {
                    Text(code, style = T.mono12.copy(fontSize = 15.sp, lineHeight = 22.sp), color = pal.ink, modifier = Modifier.fillMaxWidth().padding(top = 16.dp))
                }
            }
        },
    )
    Hint(copy(UiMessages.securitySaveTheRecoveryCodeOfflineAnyoneWithItCan()))
}

/** 添加设备: Core drives AddDeviceViewModel (code, QR, SAS, replacement candidates, delivery). */
@Composable
fun PairScreen(replacesDeviceId: String = "") {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val vm by remote.coreHost.addDeviceView.collectAsState()
    AuthorityStartEffect(replacesDeviceId) {
        remote.coreHost.addDeviceOpen(replacesDeviceId = replacesDeviceId, autoStart = true)
    }
    DisposableEffect(replacesDeviceId) {
        onDispose { remote.coreHost.addDeviceClose(replacesDeviceId) }
    }
    PairScreenContent(
        vm = vm,
        replacesDeviceId = replacesDeviceId,
        onToggleRemoveCandidate = { id, checked ->
            remote.coreHost.addDeviceAction(
                AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_TOGGLE_REMOVE_CANDIDATE,
                flag = checked,
                deviceId = id,
            )
        },
        onApprove = {
            remote.coreHost.addDeviceAction(AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_SET_SAS_CONFIRMED, flag = true)
            remote.coreHost.addDeviceAction(AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_APPROVE)
        },
        onDeny = {
            remote.coreHost.addDeviceAction(AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_CANCEL)
            nav.back()
        },
        onRetry = {
            remote.coreHost.addDeviceAction(AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_RETRY)
        },
        onAddAnother = {
            remote.coreHost.addDeviceAction(AddDeviceActionKind.ADD_DEVICE_ACTION_KIND_GENERATE)
        },
        onDone = nav.back,
    )
}

@Composable
internal fun PairScreenContent(
    vm: AddDeviceViewModel,
    replacesDeviceId: String = "",
    onToggleRemoveCandidate: (String, Boolean) -> Unit = { _, _ -> },
    onApprove: () -> Unit = {},
    onDeny: () -> Unit = {},
    onRetry: () -> Unit = {},
    onAddAnother: () -> Unit = {},
    onDone: () -> Unit = {},
) {
    val copy = uiText()
    PageScaffold(
        if (replacesDeviceId.isNotEmpty()) copy(UiMessages.securityRejoinAndResumeSessions())
        else copy(UiMessages.homeAddDevice()),
    ) {
        // Read after PageScaffold's own GroupedSurface is installed, not before it, so a grey card
        // here (the SAS pattern comparison) sits white on grey like the rest of a grouped page.
        val p = pal
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded(),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            val howTo = uiText(vm.howTo)
            if (howTo.isNotEmpty()) Prose(howTo, Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 12.dp))
            when (vm.step) {
                AddDeviceStep.ADD_DEVICE_STEP_UNSPECIFIED,
                AddDeviceStep.ADD_DEVICE_STEP_IDLE,
                AddDeviceStep.ADD_DEVICE_STEP_GENERATING -> Skeleton()

                AddDeviceStep.ADD_DEVICE_STEP_NOT_MANAGER -> {
                    val hint = uiText(vm.nonManagerHint)
                    if (hint.isNotEmpty()) Hint(hint)
                }

                AddDeviceStep.ADD_DEVICE_STEP_WAITING_JOINER -> {
                    if (vm.qrUrl.isNotEmpty()) {
                        val bmp = remember(vm.qrUrl) { qrBitmap(vm.qrUrl) }
                        Box(
                            Modifier.padding(top = 14.dp, bottom = 10.dp)
                                .size(170.dp)
                                .clip(RoundedCornerShape(20.dp))
                                .background(Color.White)
                                .padding(12.dp),
                        ) {
                            Image(
                                bmp.asImageBitmap(),
                                copy(UiMessages.securityQrCodeForAddingADevice()),
                                Modifier.fillMaxSize(),
                                filterQuality = FilterQuality.None,
                            )
                        }
                    }
                    Text(
                        vm.formattedCode,
                        style =
                            TextStyle(
                                fontFamily = MonoFamily,
                                fontWeight = FontWeight.SemiBold,
                                fontSize = 40.sp,
                                lineHeight = 44.sp,
                                letterSpacing = 2.4.sp,
                            ),
                        color = p.ink,
                    )
                    val validText = uiText(vm.validUntilText)
                    if (validText.isNotEmpty()) {
                        Text(
                            validText,
                            style = T.s13,
                            color = p.ink2,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.padding(top = 10.dp),
                        )
                    }
                    IconText(
                        Lucide.LoaderCircle,
                        copy(UiMessages.securityWaitingForTheNewDeviceToEnterThePairing()),
                        p.ink2,
                        T.s15,
                        Modifier.padding(top = 14.dp),
                    )
                }

                AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS,
                AddDeviceStep.ADD_DEVICE_STEP_APPROVING,
                AddDeviceStep.ADD_DEVICE_STEP_DELIVERING -> {
                    val msg = if (vm.banner.visible) uiText(vm.banner.text) else ""
                    // Let in and then held up, there is nothing left to wait for or to compare: only what went wrong.
                    if (msg.isEmpty() || vm.step == AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS) {
                        JoinRequest(vm, onToggleRemoveCandidate, onApprove, onDeny)
                    }
                    if (msg.isNotEmpty()) {
                        Notice(
                            msg,
                            Modifier.padding(top = 12.dp),
                            tone = bannerTone(vm.banner.tone),
                            action = uiText(vm.banner.actionLabel).ifEmpty { null },
                            onAction = onRetry,
                        )
                    }
                }

                AddDeviceStep.ADD_DEVICE_STEP_DONE -> {
                    DoneFigure(copy(UiMessages.securityDeviceJoined()))
                    val warnText = uiText(vm.removeOldWarning)
                    if (warnText.isNotEmpty()) Notice(warnText, Modifier.padding(bottom = 12.dp), tone = NoticeTone.WARN)
                    PillButton(uiText(UiMessages.commonDone()), onDone, Modifier.fillMaxWidth().padding(top = 8.dp), ButtonKind.INK)
                    if (replacesDeviceId.isEmpty()) {
                        TextAction(copy(UiMessages.securityAddAnotherDevice()), onAddAnother, Modifier.fillMaxWidth().padding(top = 4.dp), style = T.s15b, enabled = vm.canGenerate, alignment = Alignment.Center)
                    }
                }

                AddDeviceStep.ADD_DEVICE_STEP_FAILED ->
                    Notice(uiText(vm.banner.text), tone = bannerTone(vm.banner.tone), action = uiText(vm.banner.actionLabel).ifEmpty { null }, onAction = onRetry)

                else -> {}
            }
        }
    }
}

/** A device asking to join: its 4 patterns, then letting it in; once let in, the wait for it to confirm them itself. */
@Composable
private fun JoinRequest(
    vm: AddDeviceViewModel,
    onToggleRemoveCandidate: (String, Boolean) -> Unit,
    onApprove: () -> Unit,
    onDeny: () -> Unit,
) {
    val copy = uiText()
    val p = pal
    val allowed = vm.step != AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS
    // A page opened again while the device is still on its way has no patterns to show.
    if (vm.sasEmojiCount > 0) {
        PatternFigure(
            vm.sasEmojiList,
            if (allowed) copy(UiMessages.securityApprovedConfirmThePatternsOnTheNewDevice())
            else copy(UiMessages.securityCompareThe4PatternsOnTheNewDeviceConfirm()),
        )
    }
    if (allowed) {
        IconText(
            Lucide.LoaderCircle,
            copy(UiMessages.securityApprovedWaitingForTheNewDeviceToFinishBinding()),
            p.ink2,
            T.s15,
            Modifier.padding(vertical = 12.dp),
        )
        return
    }
    if (vm.replacementCandidatesList.isNotEmpty()) {
        val hint = uiText(vm.replaceOldHint)
        GroupCard(
            Modifier.padding(bottom = 16.dp),
            rows = listOf<@Composable () -> Unit>({
                Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp)) {
                    Text(uiText(vm.replaceOldLabel), style = T.s17, color = p.ink)
                    if (hint.isNotEmpty()) Text(hint, style = T.s13, color = p.ink2)
                }
            }) + vm.replacementCandidatesList.map { cand ->
                {
                    val detail = uiText(cand.subtitle)
                    Row(
                        Modifier.fillMaxWidth()
                            .heightIn(min = 54.dp)
                            .toggleable(
                                value = cand.selected,
                                role = Role.Checkbox,
                                onValueChange = { onToggleRemoveCandidate(cand.deviceId, it) },
                            )
                            .padding(horizontal = 16.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        CircleCheck(checked = cand.selected, enabled = true)
                        Column(Modifier.weight(1f)) {
                            Text(cand.title, style = T.s17, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (detail.isNotEmpty()) {
                                Text(detail, style = T.s13, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
            },
        )
    }
    Btns {
        PillButton(copy(UiMessages.approvalAndroidDenyDecision()), onDeny, Modifier.weight(1f), ButtonKind.SECONDARY)
        PillButton(copy(UiMessages.securityAllowToJoin()), onApprove, Modifier.weight(1f), ButtonKind.INK, enabled = vm.sasEmojiCount > 0)
    }
}

/** The 4 patterns two devices compare, the same picture on both, with what to do about them under it. */
@Composable
internal fun PatternFigure(emoji: List<String>, text: String) {
    val size = (40f * minOf(1f, 1.6f / LocalDensity.current.fontScale)).sp
    Row(
        Modifier.fillMaxWidth().padding(top = 28.dp, bottom = 12.dp).semantics(mergeDescendants = true) {},
        horizontalArrangement = Arrangement.spacedBy(12.dp, Alignment.CenterHorizontally),
    ) {
        emoji.forEach { Text(it, fontSize = size, lineHeight = size * 1.2f) }
    }
    Text(
        text,
        style = T.s13.copy(lineBreak = LineBreak.Heading),
        color = pal.ink2,
        textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(horizontal = LocalHintInset.current).padding(bottom = 16.dp),
    )
}

/** What a pairing ends on: a check, and what has come of it. */
@Composable
private fun DoneFigure(text: String) {
    val p = pal
    val side = with(LocalDensity.current) { 52.sp.toDp() }.coerceIn(52.dp, 76.dp)
    Column(
        Modifier.fillMaxWidth().padding(start = 8.dp, end = 8.dp, top = 28.dp, bottom = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Box(Modifier.size(side).clip(CircleShape).background(p.pri), contentAlignment = Alignment.Center) { Ic(Lucide.Check, side * .5f, p.priInk) }
        Text(text, style = T.s17b, color = p.ink, textAlign = TextAlign.Center)
    }
}
