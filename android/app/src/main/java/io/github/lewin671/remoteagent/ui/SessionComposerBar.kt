package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.draftScopeStorageKey
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.sessionDraftScope
import io.github.lewin671.remoteagent.proto.SendMode

@Composable
internal fun BottomArea(
    sid: String,
    vm: SessionViewModel,
    onTerminal: () -> Unit,
    onPlan: () -> Unit,
    onQuestion: (String) -> Unit,
    onApproval: (String) -> Unit,
    onSent: () -> Unit,
    onFocus: (Boolean) -> Unit,
    onDraftHasContent: (Boolean) -> Unit = {},
    onEditLatest: () -> Unit = {},
) {
    val p = pal
    val remote = LocalRemote.current

    if (vm.bottomCard.visible) {
        val card = vm.bottomCard
        val err = if (card.hasErrorText()) uiText(card.errorText) else ""
        EndCard(
            uiText(card.title),
            if (card.hasBody()) uiText(card.body) else "",
            running = card.running,
        ) {
            if (card.showResumeAction) {
                PillButton(
                    uiText(card.resumeLabel),
                    { remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_RESUME) },
                    Modifier.fillMaxWidth().padding(top = 14.dp),
                    if (card.resumePrimary) ButtonKind.INK else ButtonKind.SECONDARY,
                )
            }
            if (err.isNotEmpty()) {
                Text(err, color = p.red, style = T.s13, modifier = Modifier.padding(top = 8.dp))
            }
        }
        return
    }

    var dockDenying by remember(sid) { mutableStateOf(false) }
    var dockOpen by remember(sid) { mutableStateOf(false) }
    val showDock = vm.dock.hasItem || vm.dock.hasExternalResolution()

    Reveal(
        visible = showDock || dockDenying,
        enter = Motion.appear(Motion.BASE, riseDp = Motion.DOCK_RISE_DP, grow = true),
        exit = Motion.vanish(Motion.BASE),
    ) {
        SessionDock(
            vm,
            onTerminal = onTerminal,
            onPlan = onPlan,
            onQuestion = onQuestion,
            onApproval = onApproval,
            onDenyingChange = { dockDenying = it },
            onOpenChange = { dockOpen = it },
        )
    }

    // The box goes while the card's own takes its place, and does not say that it lost the focus.
    LaunchedEffect(dockDenying) { if (dockDenying) onFocus(false) }
    if (!dockDenying) {
        Composer(
            sid = sid,
            vm = vm,
            onSent = onSent,
            onFocus = onFocus,
            onDraftHasContent = onDraftHasContent,
            onEditLatest = onEditLatest,
            demoted = showDock && dockOpen,
        )
    }
}

@Composable
private fun EndCard(
    title: String,
    text: String,
    running: Boolean = false,
    actions: @Composable () -> Unit,
) {
    val p = pal
    val wide = wideWindow()
    val shape = if (wide) Radii.R22 else Radii.R28
    Box(Modifier.fillMaxWidth().padding(horizontal = if (wide) 16.dp else 12.dp), contentAlignment = Alignment.TopCenter) {
        Column(
            Modifier.widthIn(max = ChatMax).fillMaxWidth()
                .padding(top = 6.dp, bottom = 12.dp)
                .floating(p, shape)
                .clip(shape)
                .background(p.dock)
                .rim(p.dark, shape)
                .padding(if (wide) 12.dp else 14.dp),
        ) {
            // The card's 24 less a 12 margin is the button's 12; the words sit 16 in.
            Row(Modifier.padding(start = 4.dp, end = 4.dp, top = 6.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (running) Spinner(p.ink2, size = 15.dp) else StatusMark(MarkKind.OFF)
                Text(title, style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (text.isNotEmpty()) Text(text, style = T.s15, color = p.ink2, modifier = Modifier.padding(start = 4.dp, end = 4.dp, top = 6.dp))
            actions()
        }
    }
}

@Composable
internal fun Composer(
    sid: String,
    vm: SessionViewModel,
    onSent: () -> Unit,
    onFocus: (Boolean) -> Unit,
    onDraftHasContent: (Boolean) -> Unit = {},
    onEditLatest: () -> Unit = {},
    demoted: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    val remote = LocalRemote.current
    val view = LocalView.current
    val header = vm.header
    val composer = vm.composer
    val scope = remember(sid) { sessionDraftScope(sid) }
    val scopeKey = remember(scope) { draftScopeStorageKey(scope) }
    val fallbackDraft = if (composer.hasDraft()) composer.draft else AttachmentDraftView.getDefaultInstance()
    val watchedDraft by remember(remote, scopeKey) {
        remote.coreHost.watchAttachmentDraft(scope)
    }.collectAsState(initial = fallbackDraft)
    val draft = if (watchedDraft != AttachmentDraftView.getDefaultInstance() || !composer.hasDraft()) {
        watchedDraft
    } else {
        fallbackDraft
    }

    val (text, onText) = rememberDraftTextState(scopeKey, draft.text, draft.textRevision) { next ->
        remote.setDraftText(scope, next)
    }
    val composerFocus = remember(sid) { FocusRequester() }
    LaunchedEffect(remote, sid) {
        remote.restoreComposerEvents(sid).collect {
            runCatching { composerFocus.requestFocus() }
        }
    }
    val pick = rememberImagePicker(draft, scope, remote)
    val docPicker = rememberDocumentPicker(draft, scope, remote, supportsFiles = header.capabilities.supportsFiles)

    fun send(requestedMode: SendMode? = null) {
        val mode = requestedMode ?: composer.defaultSendMode
        if (!composer.canSend) return
        Motion.tap(view)
        remote.sendDraftSession(sid, mode)
        onSent()
    }

    val placeholder = uiText(composer.placeholder)
    val hasDraftContent = text.isNotBlank() || draft.itemsCount > 0 || draft.hasPendingPicks
    SideEffect { onDraftHasContent(hasDraftContent) }

    val altMode = composer.alternateSendMode
    val hasAltMode = altMode != SendMode.SEND_MODE_UNSPECIFIED
    val altLabel = if (altMode == SendMode.SEND_MODE_STEER) {
        copy(UiMessages.composerAltSteer())
    } else {
        copy(UiMessages.composerAltQueue())
    }
    val waitNote = if (composer.imagesWaitIdle && composer.hasImagesWaitIdleText()) {
        uiText(composer.imagesWaitIdleText)
    } else {
        ""
    }

    ComposeBox(
        text = text,
        onText = onText,
        placeholder = placeholder,
        canSend = composer.canSend,
        onSend = { send() },
        onPlus = pick,
        onPlusBlocked = if (!draft.restoring) ({ showAttachmentBlockedNotice(draft, scope, remote, copy = copy) }) else null,
        onFile = docPicker,
        fileMetadataNotice = uiText(draft.fileMetadataNotice),
        plusEnabled = draft.canAttach,
        focusRequester = composerFocus,
        waitNote = waitNote,
        onAlternateSend = if (hasAltMode) ({ send(altMode) }) else null,
        alternateSendLabel = if (hasAltMode) altLabel else "",
        onEditLatest = onEditLatest,
        onInterrupt = if (composer.interruptVisible) ({
            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_INTERRUPT)
        }) else null,
        canInterrupt = composer.canInterrupt,
        hasDraft = hasDraftContent,
        demoted = demoted,
        trailingAccessory = if (composer.supportsSwarm) ({
            SwarmToggleChip(
                enabled = composer.swarmEnabled,
                label = if (composer.hasSwarmLabel()) uiText(composer.swarmLabel) else uiText(UiMessages.composerSwarmLabel()),
                a11yLabel = if (composer.hasSwarmA11YLabel()) uiText(composer.swarmA11YLabel) else uiText(UiMessages.composerSwarmA11Y()),
                clickableEnabled = composer.enabled,
                onToggle = { remote.setSessionSwarm(sid, !composer.swarmEnabled) },
                modifier = Modifier.testTag("session-swarm-toggle"),
            )
        }) else null,
        onFocus = onFocus,
        top = { AttachmentDraftStrip(draft = draft, scope = scope, remote = remote) },
    )
    if (composer.hasInterruptError()) {
        Notice(uiText(composer.interruptError), Modifier.padding(horizontal = 12.dp).padding(bottom = 8.dp), NoticeTone.ERROR)
    }
    if (composer.showDisabledReason && composer.hasDisabledReason()) {
        Hint(uiText(composer.disabledReason), Modifier.padding(horizontal = ChatSide), inset = 0.dp)
    }
    if (draft.itemsCount == 0 && needsSlashWarning(text, composer.promptSlashCommandsList)) {
        val warn = uiText(composer.slashWarningText)
        if (warn.isNotEmpty()) {
            Text(warn, Modifier.padding(horizontal = ChatSide).padding(bottom = 8.dp), style = T.s13, color = p.waitInk)
        }
    }
}
