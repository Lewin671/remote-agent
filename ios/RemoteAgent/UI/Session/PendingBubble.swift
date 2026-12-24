// A message that has not reached the CLI (docs/design-components.md 「待发流式气泡」): at the end of the chat while it
// waits, and in its place in the chat when it never went. It is the bubble of a sent message on a fainter ground, with
// a dot, where it stands and what can be done about it underneath. What it says and what it allows is Core's
// (`PBSessionPendingTrayView`, `PBSessionInputStateItem`).
import RACore
import RAProto
import SwiftUI

/// Something that can be done about a message that has not gone.
struct BubbleAction: Identifiable {
    enum Kind { case main, side, plain }

    let label: String
    let kind: Kind
    var symbol = ""
    var enabled = true
    let run: () -> Void

    var id: String { label }
}

/// The line under such a message. The actions stay together: they move under a long status as one.
struct BubbleFoot: View {
    let status: String
    let tone: PBSessionTrayTone
    var dot: PBSessionTrayDot = .still
    let actions: [BubbleAction]

    var body: some View {
        if !status.isEmpty || !actions.isEmpty {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { words; buttons }
                VStack(alignment: .trailing, spacing: 6) {
                    words.frame(idealWidth: 0, maxWidth: .infinity, alignment: .trailing)
                    HStack(spacing: 8) { buttons }
                }
                VStack(alignment: .trailing, spacing: 6) { words; buttons }
            }
            .bubbleNotePlace()
        }
    }

    @ViewBuilder private var words: some View {
        if !status.isEmpty {
            HStack(alignment: .firstTextBaseline, spacing: 5) {
                if dot != .unspecified {
                    BubbleDot(color: dotColor, pulsing: dot == .pulsing)
                        .alignmentGuide(.firstTextBaseline) { $0[.bottom] + 1 }
                }
                BubbleNote(status, color: wordColor)
            }
        }
    }

    private var buttons: some View {
        ForEach(actions) { BubbleButton(action: $0) }
    }

    private var wordColor: Color {
        switch tone {
        case .red: DS.red
        case .orange: DS.waitInk
        default: DS.ink2
        }
    }

    private var dotColor: Color {
        switch tone {
        case .red, .orange: wordColor
        default: dot == .pulsing ? DS.ink2 : DS.ink3
        }
    }
}

/// Before the words: still, or breathing while the message is on its way.
private struct BubbleDot: View {
    let color: Color
    let pulsing: Bool
    @State private var faint = false
    @Environment(\.accessibilityReduceMotion) private var still

    var body: some View {
        let breathes = pulsing && !still
        Dot(color, size: 6)
            .opacity(faint && breathes ? 0.3 : 1)
            .animation(breathes ? .easeInOut(duration: 0.8).repeatForever(autoreverses: true) : nil, value: faint)
            .onAppear { faint = breathes }
            .onChange(of: breathes) { _, breathes in faint = breathes }
    }
}

private struct BubbleButton: View {
    let action: BubbleAction
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        let wide = width == .regular
        Button {
            SessionHaptics.tap()
            action.run()
        } label: {
            HStack(spacing: 4) {
                if !action.symbol.isEmpty {
                    Image(systemName: action.symbol).scaledFont(11, weight: .medium, relativeTo: .footnote)
                }
                Text(action.label)
                    .scaledFont(wide ? 12 : 13, weight: action.kind == .main ? .medium : .regular, relativeTo: .footnote)
            }
            .foregroundStyle(action.kind == .main ? DS.ink : DS.ink2)
            .lineLimit(1).fixedSize()
            .padding(.horizontal, action.kind == .plain ? 6 : 10)
            .frame(minHeight: wide ? 26 : 28)
            .background {
                if action.kind != .plain {
                    Capsule().fill(action.kind == .main ? DS.sel : DS.soft)
                        .overlay { Capsule().strokeBorder(DS.hair, lineWidth: 0.5) }
                }
            }
            // 44 to the finger, without the line growing to it.
            .padding(.vertical, 8).contentShape(Rectangle())
        }
        .buttonStyle(PressScale())
        // A plain one has nothing around its words: they end where the line above them ends.
        .padding(.vertical, -8).padding(.trailing, action.kind == .plain ? -6 : 0)
        .disabled(!action.enabled)
        .opacity(action.enabled ? 1 : 0.4)
    }
}

/// The line before the messages that do not go into the running turn.
struct PendingRule: View {
    let sessionID: String
    let group: PBSessionTrayGroupView
    @Environment(AccountContext.self) private var context

    var body: some View {
        ChatSepLine(
            group.title.rendered(),
            action: group.canCancelAll ? L10n.queueCancelAll() : "", enabled: !group.cancelAllDisabled
        ) {
            Task { await context.coreHost.cancelAllPaused(sessionID: sessionID) }
        }
    }
}

struct PendingBubble: View {
    let sessionID: String
    let item: PBSessionTrayItemView
    let onTerminal: (@MainActor @Sendable () -> Void)?
    let onEdit: () -> Void
    @Environment(AccountContext.self) private var context

    var body: some View {
        let words = item.hasBodyText ? item.bodyText.rendered() : ""
        VStack(alignment: .trailing, spacing: 0) {
            PendingAttachments(items: item.localAttachments)
            if !words.isEmpty || item.clipCount > 0 {
                BubbleGround(faint: true) {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        if !words.isEmpty { Text(words).foregroundStyle(item.dimmed ? DS.ink2 : DS.ink) }
                        if item.clipCount > 0 { clip }
                    }
                }
            }
            BubbleFoot(
                status: item.hasStatusText ? item.statusText.rendered() : "",
                tone: item.tone, dot: item.dot, actions: actions
            )
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pending-\(item.requestID)")
    }

    private var clip: some View {
        HStack(spacing: 2) {
            Image(systemName: "paperclip").font(.caption)
            Text(verbatim: String(item.clipCount)).font(.footnote)
        }
        .foregroundStyle(DS.ink2)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(L10n.queueAttachmentsA11Y(count: Int(item.clipCount)))
    }

    private var actions: [BubbleAction] {
        let host = context.coreHost, sid = sessionID, id = item.requestID
        var out: [BubbleAction] = []
        if item.canPromote {
            out.append(BubbleAction(label: L10n.queueSendNow(), kind: .main, enabled: !item.promoteDisabled) {
                Task { await host.promoteTrayItem(sessionID: sid, requestID: id) }
            })
        }
        if item.canResume {
            out.append(BubbleAction(label: L10n.composerSend(), kind: .main, enabled: !item.resumeDisabled) {
                Task { await host.resumeTrayItem(sessionID: sid, requestID: id) }
            })
        }
        if item.canRetry {
            out.append(BubbleAction(label: L10n.commonRetry(), kind: .main, enabled: !item.retryDisabled) {
                Task { await host.retryTrayItem(sessionID: sid, requestID: id) }
            })
        }
        if item.canOpenTerminal, let onTerminal {
            out.append(BubbleAction(label: L10n.sessionGoTerminal(), kind: .main, enabled: !item.openTerminalDisabled) { onTerminal() })
        }
        if item.canRestore {
            out.append(BubbleAction(label: L10n.queueEdit(), kind: .side, symbol: "pencil", enabled: !item.restoreDisabled, run: onEdit))
        }
        if item.canCancel {
            out.append(BubbleAction(label: L10n.queueDelete(), kind: .plain, enabled: !item.cancelDisabled) {
                Task { await host.cancelTrayItem(sessionID: sid, requestID: id) }
            })
        }
        if item.canIgnore {
            out.append(BubbleAction(label: L10n.queueIgnore(), kind: .plain) {
                Task { await host.ignoreTrayItem(sessionID: sid, requestID: id) }
            })
        }
        return out
    }
}

/// What this device sent along, drawn from its own copies the way the chat will show it once the CLI has it.
private struct PendingAttachments: View {
    let items: [PBOutboxAttachmentSummary]
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let images = items.filter { $0.kind == .image }
        let files = items.filter { $0.kind != .image }
        if !images.isEmpty { PendingImageRow(images).padding(.bottom, 6) }
        if !files.isEmpty {
            VStack(alignment: .trailing, spacing: 6) {
                ForEach(files, id: \.itemID) { file in
                    TrailingFraction(fraction: 0.8, whole: typeSize.isAccessibilitySize) {
                        FileChip(name: file.displayName, sizeText: file.hasSizeText ? file.sizeText.rendered() : "", fills: false)
                    }
                }
            }
            .padding(.bottom, 6)
        }
    }
}

/// Asks what becomes of the words in the box when a waiting message is taken back into it: join them, or let them go.
struct TakeBackQuestion: ViewModifier {
    let sessionID: String
    let waiting: [PBSessionTrayItemView]
    /// The message asked about.
    @Binding var asking: String?
    let onChoose: (_ id: String, _ replaceDraft: Bool) -> Void
    @Environment(AccountContext.self) private var context

    func body(content: Content) -> some View {
        content
            .modifier(OverlayCover(isPresented: isPresented, alignment: .center, canDismiss: { true }) {
                DialogCard {
                    DialogWords(title: L10n.queueEditConflictTitle(), text: L10n.queueEditConflictBody())
                    VStack(spacing: 8) {
                        Btn(L10n.queueEditConflictMerge(), kind: .primary) { choose(false) }
                        Btn(L10n.queueEditConflictReplace()) { choose(true) }
                        Btn(L10n.commonCancel()) { asking = nil }
                    }
                }
            })
            // It went while the question was open: there is nothing left to take back.
            .onChange(of: waiting.map(\.requestID)) { _, ids in
                if let id = asking, !ids.contains(id) { asking = nil }
            }
            .debugSignal("session.cancel") {
                guard let item = waiting.first(where: { $0.canCancel && !$0.cancelDisabled }) else { return }
                Task { await context.coreHost.cancelTrayItem(sessionID: sessionID, requestID: item.requestID) }
            }
            .debugSignal("session.resume") {
                guard let item = waiting.first(where: { $0.canResume && !$0.resumeDisabled }) else { return }
                Task { await context.coreHost.resumeTrayItem(sessionID: sessionID, requestID: item.requestID) }
            }
    }

    private var isPresented: Binding<Bool> {
        Binding(get: { asking != nil }, set: { if !$0 { asking = nil } })
    }

    private func choose(_ replaceDraft: Bool) {
        guard let id = asking else { return }
        asking = nil
        onChoose(id, replaceDraft)
    }
}
