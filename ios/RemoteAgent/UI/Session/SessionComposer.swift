// The message box of a session (docs/design-system.md §6 「输入框」): a plus that
// adds images, the text from one line up to six, and one button at the right
// rendered from Core's `PBSessionComposerView` and submitted via `CoreHost`.
import RACore
import RAProto
import SwiftUI
import UIKit

/// Compact monochrome toggle pill for one-shot Antigravity Swarm mode.
struct SwarmTogglePill: View {
    let isOn: Bool
    let label: String
    let a11yLabel: String
    var enabled: Bool = true
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            HStack(spacing: 5) {
                Circle()
                    .fill(isOn ? DS.ink : DS.ink3.opacity(0.55))
                    .frame(width: 6, height: 6)
                Text(label)
                    .font(.footnote.weight(isOn ? .semibold : .medium))
                    .foregroundStyle(isOn ? DS.ink : DS.ink2)
                    .lineLimit(1)
                    // The model's name beside it gives way.
                    .fixedSize()
            }
            .padding(.horizontal, 10)
            .frame(height: 32)
            .background(isOn ? DS.sel : Color.clear, in: Capsule())
            .frame(minHeight: DS.minHit)
            .contentShape(Capsule())
        }
        .buttonStyle(PressScale())
        .disabled(!enabled)
        .opacity(enabled ? 1 : 0.4)
        .accessibilityLabel(a11yLabel)
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }
}

/// The other moment a message can go at while a turn runs: held down on ↑, or ⌥↩.
struct AlternateSend {
    let label: String
    let send: () -> Void
}

/// The box itself, without what it sends to.
struct SessionComposeBox<Top: View>: View {
    @Binding var text: String
    let placeholder: String
    let canSend: Bool
    let onSend: () -> Void
    let attach: AttachMenu
    var alternate: AlternateSend?
    var onInterrupt: (() -> Void)?
    var canInterrupt = false
    var hasDraft: Bool
    /// A pending card is open in the dock above: the ↑ / ■ button yields to it.
    var dockOpen = false
    var supportsSwarm = false
    var swarmEnabled = false
    var swarmLabel = ""
    var swarmA11yLabel = ""
    var swarmInteractive = true
    var onToggleSwarm: (() -> Void)?
    var focus: FocusState<Bool>.Binding
    var sendHint = ""
    @ViewBuilder var top: Top

    private enum Kind { case interrupt, send }
    private var kind: Kind {
        if !hasDraft, onInterrupt != nil { .interrupt } else { .send }
    }

    private var twoRows: Bool { text.contains("\n") || text.count > 20 }

    private var button: some View {
        HStack(spacing: 6) {
            if supportsSwarm, let onToggleSwarm {
                SwarmTogglePill(
                    isOn: swarmEnabled,
                    label: swarmLabel.isEmpty ? L10n.composerSwarmLabel() : swarmLabel,
                    a11yLabel: swarmA11yLabel.isEmpty ? L10n.composerSwarmA11Y() : swarmA11yLabel,
                    enabled: swarmInteractive,
                    action: onToggleSwarm
                )
                .accessibilityIdentifier("session-swarm")
            }
            ZStack { choice.id(kind).transition(.opacity) }
                .animation(Motion.enter(Motion.fast), value: kind)
        }
    }

    @ViewBuilder private var choice: some View {
        if !hasDraft, let onInterrupt {
            Button(action: onInterrupt) { InkCircle(symbol: "stop.fill", enabled: canInterrupt, yielding: true) }
                .buttonStyle(PressScale())
                .disabled(!canInterrupt)
                .accessibilityLabel(L10n.sessionInterrupt())
        } else {
            send
                .buttonStyle(PressScale())
                .disabled(!canSend)
                .accessibilityLabel(L10n.composerSend())
                .accessibilityIdentifier("session-send")
                .accessibilityHint(sendHint)
        }
    }

    @ViewBuilder private var send: some View {
        let circle = InkCircle(symbol: "arrow.up", enabled: canSend, yielding: dockOpen)
        if let alternate {
            Menu {
                Button(alternate.label, action: alternate.send)
            } label: {
                circle
            } primaryAction: {
                onSend()
            }
            .menuStyle(.button)
            .accessibilityAction(named: alternate.label, alternate.send)
        } else {
            Button(action: onSend) { circle }
        }
    }

    var body: some View {
        MessageCapsule(
            text: $text,
            placeholder: placeholder,
            label: L10n.composerMessage(),
            focus: focus,
            heightChanges: "\(twoRows)\(hasDraft)\(text)",
            twoRows: twoRows
        ) {
            top
        } plus: {
            attach
        } trailing: {
            button
        }
        .background {
            Group {
                Button(L10n.composerSend(), action: onSend).keyboardShortcut(.return, modifiers: .command).disabled(!canSend)
                if let alternate {
                    Button(alternate.label, action: alternate.send).keyboardShortcut(.return, modifiers: .option).disabled(!canSend)
                }
            }
            .opacity(0).accessibilityHidden(true)
        }
    }
}

/// ＋ at the left of a message box.
struct AttachMenu: View {
    let images: ComposerAttachments

    var body: some View {
        let files = images.filesOffered
        let paste = images.clipboardHasImage
        if !images.canAttach || (!files && !paste) {
            Button { images.pickLibrary() } label: { PlusCircle(dimmed: !images.canAttach) }
                .buttonStyle(.plain)
                .disabled(images.restoring)
                .accessibilityLabel(L10n.imageAdd())
        } else {
            Menu {
                Button { images.pickLibrary() } label: { Label(files ? L10n.attachmentPhotosVideos() : L10n.attachmentIosPhotos(), systemImage: "photo") }
                if files {
                    Button { images.pickFiles() } label: { Label(L10n.attachmentFile(), systemImage: "doc") }
                }
                if paste {
                    Button { images.paste() } label: { Label(L10n.attachmentIosPasteImage(), systemImage: "doc.on.clipboard") }
                }
                if files, !images.fileMetadataNotice.isEmpty {
                    Section { Text(images.fileMetadataNotice) }
                }
            } label: {
                PlusCircle()
            }
            .menuOrder(.fixed)
            .accessibilityLabel(L10n.newSessionIosAttach())
        }
    }
}

/// The message box of a session, wired to `PBSessionViewModel` and `CoreHost`.
struct SessionComposer: View {
    let sessionID: String
    let header: PBSessionHeaderView
    let composer: PBSessionComposerView
    let actions: PBSessionActionsView
    var focus: FocusState<Bool>.Binding
    var dockOpen = false
    /// A message is being sent from this box, with or without attachments.
    var onSent: () -> Void = {}
    @Environment(AccountContext.self) private var context
    @State private var textSync = DraftTextSync()
    @State private var textRelay = DraftTextRelay()

    private var scope: PBDraftScope { .session(sessionID) }
    private var draft: PBAttachmentDraftView { context.core.sessionDrafts[sessionID] ?? composer.draft }

    private var images: ComposerAttachments {
        ComposerAttachments(context: context, scope: scope, draft: draft)
    }

    private func setDraftInput(_ next: String) {
        guard textSync.applyLocalEdit(next) else { return }
        textRelay.send(scope: scope, text: next, host: context.coreHost)
    }

    private func send(_ mode: PBSendMode) {
        guard composer.canSend else { return }
        let currentText = textSync.text
        Haptics.light()
        onSent()
        let host = context.coreHost
        let sid = sessionID
        let scope = self.scope
        textRelay.flushAndRun {
            await host.setDraftText(scope: scope, text: currentText)
            await host.sendSessionDraft(sessionID: sid, mode: mode)
        }
    }

    private var alternate: AlternateSend? {
        switch composer.alternateSendMode {
        case .steer: AlternateSend(label: L10n.composerAltSteer()) { send(.steer) }
        case .queue: AlternateSend(label: L10n.composerAltQueue()) { send(.queue) }
        default: nil
        }
    }

    private func sendInterrupt() {
        Task {
            await context.coreHost.sessionSimpleCommand(sessionID: sessionID, kind: .interrupt)
        }
    }

    var body: some View {
        let draft = self.draft
        let images = self.images
        let text = textSync.text
        let hasDraft = draft.hasUnsavedContent_p || !text.allSatisfy(\.isWhitespace)
        let canSend = composer.canSend
        let placeholder = composer.hasPlaceholder ? composer.placeholder.rendered() : L10n.composerMessage()
        let interruptError = composer.hasInterruptError ? composer.interruptError.rendered() : ""
        let sendHint: String = {
            if !composer.enabled {
                return composer.hasDisabledReason ? composer.disabledReason.rendered() : L10n.composerIosConnectSend()
            }
            if !canSend && draft.hasSendBlockedReason {
                return draft.sendBlockedReason.rendered()
            }
            return ""
        }()
        let waitNote = composer.imagesWaitIdle && composer.hasImagesWaitIdleText ? composer.imagesWaitIdleText.rendered() : ""
        VStack(spacing: 0) {
            SessionComposeBox(
                text: Binding(get: { textSync.text }, set: { setDraftInput($0) }),
                placeholder: placeholder,
                canSend: canSend,
                onSend: { send(composer.defaultSendMode) },
                attach: AttachMenu(images: images),
                alternate: alternate,
                onInterrupt: composer.interruptVisible ? { sendInterrupt() } : nil,
                canInterrupt: composer.canInterrupt,
                hasDraft: hasDraft,
                dockOpen: dockOpen,
                supportsSwarm: composer.supportsSwarm,
                swarmEnabled: composer.swarmEnabled,
                swarmLabel: composer.hasSwarmLabel ? composer.swarmLabel.rendered() : L10n.composerSwarmLabel(),
                swarmA11yLabel: composer.hasSwarmA11YLabel ? composer.swarmA11YLabel.rendered() : L10n.composerSwarmA11Y(),
                swarmInteractive: composer.enabled,
                onToggleSwarm: {
                    let next = !composer.swarmEnabled
                    Task {
                        await context.coreHost.setSessionSwarm(sessionID: sessionID, enabled: next)
                    }
                },
                focus: focus,
                sendHint: sendHint
            ) {
                if !waitNote.isEmpty {
                    Text(waitNote).font(.footnote).foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 16).padding(.top, 10)
                }
                images.strip(focus: focus)
            }
            Color.clear.frame(height: 0)
                .debugSignal("session.draft") { setDraftInput(SessionDebug.text) }
                .debugSignal("session.send") { send(composer.defaultSendMode) }
                .debugSignal("session.queue") { alternate?.send() }
                .debugSignal("session.interrupt") { sendInterrupt() }
            if !interruptError.isEmpty {
                Notice(interruptError, tone: .error).padding(.horizontal, DS.Space.m).padding(.bottom, 6)
            }
            if draft.items.isEmpty && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && composer.showSlashWarning {
                let warningText = composer.hasSlashWarningText ? composer.slashWarningText.rendered() : L10n.composerSlashNote()
                Text(warningText).font(.footnote).foregroundStyle(DS.waitInk)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, DS.Space.xl).padding(.bottom, 6)
            }
        }
        .onAppear {
            textSync.seed(coreText: draft.text, coreRevision: draft.textRevision)
        }
        .onChange(of: sessionID) { _, _ in
            textSync = DraftTextSync()
            textSync.seed(coreText: draft.text, coreRevision: draft.textRevision)
        }
        .onChange(of: draft.textRevision) { _, _ in
            textSync.reconcile(coreText: draft.text, coreRevision: draft.textRevision)
        }
        .onChange(of: draft.text) { _, coreText in
            textSync.reconcile(coreText: coreText, coreRevision: draft.textRevision)
        }
        .onChange(of: focus.wrappedValue) { _, isFocused in
            if !isFocused {
                let host = context.coreHost
                let scope = self.scope
                textRelay.flushAndRun {
                    await host.flushDraft(scope: scope)
                }
            }
        }
    }
}
