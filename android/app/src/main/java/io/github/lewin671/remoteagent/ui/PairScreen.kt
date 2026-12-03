package io.github.lewin671.remoteagent.ui

import android.graphics.Bitmap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Checkbox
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
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AddDeviceActionKind
import io.github.lewin671.remoteagent.core.proto.AddDeviceStep
import io.github.lewin671.remoteagent.core.proto.AddDeviceViewModel
import io.github.lewin671.remoteagent.core.securityTime
import io.github.lewin671.remoteagent.data.Settings
import io.github.lewin671.remoteagent.proto.DeviceKind
import java.net.URI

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

/** A recovery code as the text the user writes down and a QR to photograph. */
@Composable
fun RecoveryCodeFigure(code: String) {
    val copy = uiText()
    val p = pal
    val bmp = remember(code) { qrBitmap(code) }
    Box(
        Modifier.padding(vertical = 10.dp)
            .size(170.dp)
            .clip(RoundedCornerShape(20.dp))
            .background(Color.White)
            .padding(10.dp),
    ) {
        Image(
            bmp.asImageBitmap(),
            copy(UiMessages.settingsAndroidRecoveryCodeQrCode()),
            Modifier.fillMaxSize(),
            filterQuality = FilterQuality.None,
        )
    }
    Text(
        code,
        style = T.mono12.copy(fontSize = 16.sp),
        color = p.ink,
        modifier = Modifier.fillMaxWidth().padding(vertical = 6.dp),
    )
    Hint(copy(UiMessages.securitySaveTheRecoveryCodeOfflineAnyoneWithItCan()))
}

/** The web client's address for the QR code: app.<domain> next to ra.<domain>. */
fun webOrigin(server: String, pref: String): String {
    if (pref.isNotEmpty()) return pref
    val u = URI(server)
    val host = u.host ?: return server
    return if (host.startsWith("ra.")) "https://app." + host.removePrefix("ra.") else server
}

/** 添加设备: Core drives AddDeviceViewModel (code, QR, SAS, replacement candidates, delivery). */
@Composable
fun PairScreen(replacesDeviceId: String = "") {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val settings by RaApp.instance.prefs.settings.collectAsState(Settings())
    val origin = remember(remote.account.server, settings.webOrigin) {
        webOrigin(remote.account.server, settings.webOrigin)
    }
    val vm by remote.coreHost.addDeviceView.collectAsState()
    AuthorityStartEffect(Pair(replacesDeviceId, origin)) {
        remote.coreHost.addDeviceOpen(replacesDeviceId = replacesDeviceId, webOrigin = origin, autoStart = true)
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
    onDone: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    PageScaffold(copy(UiMessages.homeAddDevice())) {
        FormColumn(
            Modifier.fillMaxWidth()
                .verticalScrollFaded(),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Hint(copy(UiMessages.securityComputerRunRemoteAgentAccountJoinAndEnterThe()))
            if (replacesDeviceId.isNotEmpty()) {
                val label = uiText(vm.replacesMachineName).ifEmpty { copy(UiMessages.commonUnknownComputer()) }
                Hint(
                    copy(UiMessages.settingsAndroidAllowTheOriginalComputerToResumeValue1SRetainedSessions(label)),
                )
            } else {
                Hint(copy(UiMessages.settingsAndroidToResumeARemovedComputerSSessionsOpenItsRetained()))
            }
            when (vm.step) {
                AddDeviceStep.ADD_DEVICE_STEP_UNSPECIFIED,
                AddDeviceStep.ADD_DEVICE_STEP_IDLE,
                AddDeviceStep.ADD_DEVICE_STEP_GENERATING -> Skeleton()

                AddDeviceStep.ADD_DEVICE_STEP_NOT_MANAGER -> {
                    val hint = uiText(vm.nonManagerHint)
                    if (hint.isNotEmpty()) Hint(hint)
                }

                AddDeviceStep.ADD_DEVICE_STEP_WAITING_JOINER -> {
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
                            copy(UiMessages.settingsAndroidPairingQrCode()),
                            Modifier.fillMaxSize(),
                            filterQuality = FilterQuality.None,
                        )
                    }
                    Text(
                        vm.formattedCode.ifEmpty { vm.rawCode.chunked(4).joinToString(" ") },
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
                    val validText = if (vm.expiresMs > 0L) {
                        copy(UiMessages.securityPairValidUntil(securityTime(vm.expiresMs, timeOnly = true, copy = copy)))
                    } else {
                        uiText(vm.validUntilText)
                    }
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
                        copy(UiMessages.settingsAndroidWaitingForANewDevice()),
                        p.ink2,
                        T.s13,
                        Modifier.padding(top = 10.dp),
                    )
                }

                AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS,
                AddDeviceStep.ADD_DEVICE_STEP_APPROVING,
                AddDeviceStep.ADD_DEVICE_STEP_DELIVERING -> {
                    val sending = vm.step != AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS
                    Column(
                        Modifier.padding(top = 14.dp)
                            .fillMaxWidth()
                            .clip(Radii.R14)
                            .background(p.gbg)
                            .padding(14.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Row(Modifier.fillMaxWidth()) {
                            Text(
                                if (vm.joinerKind == DeviceKind.DEVICE_KIND_MACHINE) copy(UiMessages.settingsAndroidNewComputer()) else copy(UiMessages.settingsAndroidNewDevice()),
                                style = T.s13b,
                                color = p.ink,
                            )
                            Text(copy(UiMessages.settingsAndroidRequestsToJoin()), style = T.s13, color = p.ink2)
                        }
                        Text(
                            vm.sasEmojiList.joinToString("  "),
                            fontSize = 30.sp,
                            modifier = Modifier.padding(top = 10.dp, bottom = 12.dp),
                        )
                        Text(
                            if (sending) copy(UiMessages.settingsAndroidCompareThese4PatternsOnTheNewDeviceAndConfirm())
                            else copy(UiMessages.securityCompareThe4PatternsOnTheNewDeviceConfirm()),
                            style = T.s13,
                            color = p.ink2,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.padding(bottom = 10.dp),
                        )
                        if (!sending && vm.replacementCandidatesList.isNotEmpty()) {
                            Column(
                                Modifier.fillMaxWidth()
                                    .padding(bottom = 12.dp)
                                    .clip(Radii.R12)
                                    .background(p.raised)
                                    .padding(10.dp),
                            ) {
                                Text(
                                    uiText(vm.replaceOldLabel).ifEmpty { copy(UiMessages.securityAlsoRemoveOldDevices()) },
                                    style = T.s15b,
                                    color = p.ink,
                                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp),
                                )
                                val hintStr = uiText(vm.replaceOldHint)
                                if (hintStr.isNotEmpty()) {
                                    Text(
                                        hintStr,
                                        style = T.s13,
                                        color = p.ink2,
                                        modifier = Modifier.padding(start = 8.dp, end = 8.dp, bottom = 6.dp),
                                    )
                                }
                                vm.replacementCandidatesList.forEach { cand ->
                                    val detail = uiText(cand.subtitle)
                                    Row(
                                        Modifier.fillMaxWidth()
                                            .clickable { onToggleRemoveCandidate(cand.deviceId, !cand.selected) }
                                            .padding(vertical = 2.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Checkbox(
                                            checked = cand.selected,
                                            onCheckedChange = { onToggleRemoveCandidate(cand.deviceId, it) },
                                        )
                                        Column(Modifier.weight(1f).padding(end = 8.dp)) {
                                            Text(cand.title, style = T.s13b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                            if (detail.isNotEmpty()) {
                                                Text(detail, style = T.s13, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                            }
                                        }
                                    }
                                }
                            }
                        }
                        Btns {
                            PillButton(
                                copy(UiMessages.approvalAndroidDenyDecision()),
                                onDeny,
                                Modifier.weight(1f),
                                ButtonKind.SECONDARY,
                                enabled = !sending,
                            )
                            PillButton(
                                if (sending) copy(UiMessages.settingsAndroidWaitingForTheNewDeviceToConfirm()) else copy(UiMessages.securityAllowToJoin()),
                                onApprove,
                                Modifier.weight(1f),
                                ButtonKind.INK,
                                enabled = !sending && vm.sasEmojiList.isNotEmpty(),
                            )
                        }
                    }
                }

                AddDeviceStep.ADD_DEVICE_STEP_DONE -> {
                    Notice(
                        copy(UiMessages.settingsAndroidNewDeviceJoined()),
                        Modifier.padding(top = 14.dp),
                        action = uiText(UiMessages.commonDone()),
                        onAction = onDone,
                        icon = Lucide.Check,
                    )
                    val warnText = uiText(vm.removeOldWarning)
                    if (warnText.isNotEmpty()) {
                        Notice(
                            warnText,
                            Modifier.padding(top = 10.dp),
                            tone = NoticeTone.WARN,
                        )
                    }
                }

                AddDeviceStep.ADD_DEVICE_STEP_FAILED -> {
                    val msg = uiText(vm.banner.text)
                    val tone = bannerTone(vm.banner.tone)
                    Notice(
                        msg,
                        Modifier.padding(top = 14.dp),
                        tone = tone,
                        action = if (vm.canRetry) uiText(UiMessages.commonRetry()) else copy(UiMessages.securityStartOver()),
                        onAction = onRetry,
                    )
                }

                else -> {}
            }
        }
    }
}
