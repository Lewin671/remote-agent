// The chat's rows, rendered directly from Core's `PBSessionTimelineItem`s.
// Markdown parsing is cached per item ID + Markdown source; UIKit
// `ChatCollection` owns virtualization and scroll preservation.
import Observation
import RACore
import RAMarkdown
import RAMarkdownUI
import RAProto
import SwiftUI
import UIKit

/// Timeline item with neighbour metadata so unchanged rows remain `Equatable`.
struct ChatTimelineRow: Identifiable, Equatable, Sendable {
    var id: String { item.id }
    let item: PBSessionTimelineItem
    /// Notify receipts in a row sit 4 apart (design-system §7), so a receipt knows its neighbours.
    var receiptBefore = false
    var receiptAfter = false
}

/// Shell environment needed by timeline rows.
struct ChatEnv: Equatable, Sendable {
    var agent = defaultAgent
    /// Shared files transfer context.
    var session = ""
}

/// Row actions routed through `ChatPane` into `Navigator` or `CoreHost`.
struct ChatActions: Sendable {
    var image: @MainActor (_ seq: UInt64, _ index: Int) -> Void = { _, _ in }
    var session: @MainActor (String) -> Void = { _ in }
    var putBack: @MainActor (_ requestId: String) -> Void = { _ in }
    var terminal: (@MainActor @Sendable () -> Void)?
    var toggleGroup: @MainActor (String) -> Void = { _ in }
    var select: @MainActor (String) -> Void = { _ in }
}

extension EnvironmentValues {
    @Entry var chatActions = ChatActions()
    /// The plan waiting for approval is open in the dock below: the same plan in the chat is only a line that opens it, not a second copy.
}

/// Which rows are opened in place, by row key. Uses per-key observable cells so
/// toggling one row only invalidates that row rather than every visible row.
@MainActor
@Observable
final class ChatOpen {
    @ObservationIgnored private let states = KeyedObservableMap<String, Bool>()
    @ObservationIgnored private var openCount = 0

    func isOpen(_ key: String) -> Bool { states[key] == true }

    func toggle(_ key: String) {
        if states[key] == true {
            states.removeValue(forKey: key)
            openCount = max(0, openCount - 1)
        } else {
            states[key] = true
            openCount += 1
        }
        ChatDiagnosticRing.shared.record(.collapseToggle, Double(openCount))
    }
}

let chatMargin: CGFloat = 20

// MARK: The row

struct ChatRowView: View, Equatable {
    let row: ChatTimelineRow
    let env: ChatEnv

    @Environment(\.chatActions) private var actions

    nonisolated static func == (a: ChatRowView, b: ChatRowView) -> Bool { a.row == b.row && a.env == b.env }

    var body: some View {
        rowBody(row.item)
    }

    @ViewBuilder private func rowBody(_ tlItem: PBSessionTimelineItem) -> some View {
        switch tlItem.kind {
        case .userMessage(let m):
            let caption: String? = m.hasOriginCaption ? { let s = m.originCaption.rendered(); return s.isEmpty ? nil : s }() : nil
            let displayText = userMessageDisplayText(m)
            // A scheduled task says the same thing every time it runs: its first lines are enough.
            ChatBubble(displayText, caption: caption, foldKey: m.isScheduled ? tlItem.id : nil) {
                if !m.imageViews.isEmpty {
                    ChatImageRow(m.imageViews) { actions.image(tlItem.seq, $0) }.padding(.bottom, 6)
                }
                FileChips(refs: m.files)
            }
            .messageMenu(m.text, actions: actions)
            .accessibilityElement(children: .combine)
            .accessibilityLabel((displayText ?? m.text).isEmpty ? (m.files.isEmpty ? L10n.imageTitle() : L10n.attachmentFile()) : (displayText ?? m.text))
            .accessibilityValue(caption ?? L10n.sessionIosYourMessage())

        case .agentMessage(let m):
            MarkdownView(Markdown.resolved(m.document, hasDocument: m.hasDocument, fallback: m.markdown), bleed: chatMargin, selectable: false)
                .padding(.horizontal, chatMargin).padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .messageMenu(m.markdown, actions: actions)
                .accessibilityElement(children: .contain)
                .accessibilityLabel(L10n.sessionIosAgentReply(agent: agentName(env.agent)))

        case .asyncQuestion(let m):
            VStack(alignment: .leading, spacing: 8) {
                ForEach(Array(m.questions.enumerated()), id: \.offset) { _, q in
                    if !q.header.isEmpty {
                        Text(verbatim: q.header).font(.body.weight(.semibold)).ink(DS.ink)
                    }
                    MarkdownView(Markdown.resolved(q.questionDocument, hasDocument: q.hasQuestionDocument, fallback: q.questionText), bleed: chatMargin)
                    ForEach(Array(q.options.enumerated()), id: \.offset) { _, o in
                        HStack(alignment: .top, spacing: 8) {
                            Text("•").font(.body).ink(DS.ink2)
                            (Text(verbatim: o.label).bold() + Text(verbatim: o.description_p.isEmpty ? "" : " · \(o.description_p)"))
                                .font(.body).ink(DS.ink)
                        }
                    }
                }
            }
            .padding(.horizontal, chatMargin).padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .contain)
            .accessibilityLabel(L10n.sessionIosAgentReply(agent: agentName(env.agent)))

        case .reasoning(let r):
            ChatExpandable(L10n.sessionThinking(), key: tlItem.id) {
                MarkdownView(
                    Markdown.resolved(r.document, hasDocument: r.hasDocument, fallback: r.markdown), tone: .secondary, bleed: chatMargin, selectable: false
                )
                .messageMenu(r.markdown, actions: actions)
            }

        case .toolCall(let t):
            let callKey = t.callID.isEmpty ? tlItem.id : t.callID
            VStack(alignment: .leading, spacing: 0) {
                TimelineToolRow(key: callKey, call: t)
                if !t.imageViews.isEmpty {
                    let callSeq = t.seq > 0 ? t.seq : tlItem.seq
                    ChatImageRow(t.imageViews) { actions.image(callSeq, $0) }.padding(.leading, chatMarkRoom).padding(.bottom, 6)
                }
            }
            .padding(.horizontal, chatMargin)

        case .sharedFiles(let s):
            SharedFilesRow(item: s, env: env)

        case .toolGroup(let g):
            ToolGroupRow(key: tlItem.id, seq: tlItem.seq, group: g).padding(.horizontal, chatMargin)

        case .generatedImages(let g):
            GeneratedCard(key: tlItem.id, item: g) { actions.image(tlItem.seq, $0) }

        case .note(let n):
            let text = n.text.rendered()
            if n.kind == .approval || n.kind == .question || n.kind == .interrupted {
                // Something decided, and by whom: a line like the tools' own. Only a command is set in mono.
                let mark: ChatToolMark = n.tone == .positive ? .completed : n.tone == .neutral ? .canceled : .failed
                ChatToolLine(mark, title: text, meta: n.hasMeta ? n.meta.rendered() : "", words: n.kind != .approval, spoken: text)
                    .padding(.horizontal, chatMargin)
            } else {
                ChatNote(text)
            }

        case .plan(let p):
            // One line, like the thinking: a plan still open is in the dock in full, one that was answered is a record.
            ChatExpandable(L10n.modesPlan(), key: tlItem.id) {
                MarkdownView(Markdown.resolved(p.document, hasDocument: p.hasDocument, fallback: p.markdown), bleed: chatMargin, selectable: false)
                    .messageMenu(p.markdown, actions: actions)
            }

        case .inputState(let u):
            let links: [BubbleAction] = {
                var out: [BubbleAction] = []
                if u.canOpenTerminal, let onTerminal = actions.terminal {
                    out.append(BubbleAction(label: L10n.sessionGoTerminal(), kind: .main, run: onTerminal))
                }
                if u.canRestore {
                    out.append(BubbleAction(label: L10n.composerRestore(), kind: .side) { actions.putBack(u.requestID) })
                }
                return out
            }()
            VStack(alignment: .trailing, spacing: 0) {
                BubbleGround(faint: true) {
                    Text(u.preview.isEmpty ? L10n.composerMessageFallback() : u.preview).foregroundStyle(u.preview.isEmpty ? DS.ink2 : DS.ink)
                }
                BubbleFoot(status: u.hasStatusText ? u.statusText.rendered() : "", tone: u.tone, actions: links)
            }
            .frame(maxWidth: .infinity, alignment: .trailing)
            .padding(.horizontal, chatMargin).padding(.vertical, 8)

        case .notifyReceipt(let r):
            NotifyReceiptRow(key: tlItem.id, item: r, before: row.receiptBefore, after: row.receiptAfter)

        case .turnEnd(let t):
            ChatSepLine(t.label.rendered())

        case .errorLine(let e):
            ChatNote(e.text.rendered(), color: DS.red)

        case .forkMarker(let f):
            ForkRow(item: f)

        case .quietScheduledGroup(let g):
            VStack(spacing: 0) {
                Button { actions.toggleGroup(g.groupID) } label: {
                    ArrowText(g.title.rendered(), color: DS.ink2, style: .footnote, direction: g.expanded ? .up : .down)
                        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).padding(.horizontal, chatMargin)
                }
                .buttonStyle(PressStyle())
                .accessibilityValue(g.expanded ? L10n.projectsIosExpanded() : L10n.sessionIosCollapsed())
                if g.expanded {
                    ForEach(g.items, id: \.id) { child in
                        AnyView(erasedBody(child))
                    }
                }
            }

        case .skeleton(let s):
            Text(s.text.rendered()).font(.footnote).ink(DS.ink2)
                .padding(.horizontal, chatMargin).padding(.vertical, 6)

        case nil:
            EmptyView()
        }
    }

    private func userMessageDisplayText(_ m: PBSessionUserMessageItem) -> String? {
        if !m.textSegments.isEmpty {
            let rendered = m.textSegments.map { seg -> String in
                switch seg.kind {
                case .text(let s)?: return s
                case .imageIndex?: return seg.imageLabel.rendered()
                case nil: return ""
                }
            }.joined()
            return rendered.allSatisfy(\.isWhitespace) && (!m.imageViews.isEmpty || !m.files.isEmpty) ? nil : rendered
        }
        return m.text.allSatisfy(\.isWhitespace) && (!m.imageViews.isEmpty || !m.files.isEmpty) ? nil : m.text
    }

    private func erasedBody(_ item: PBSessionTimelineItem) -> AnyView {
        AnyView(rowBody(item))
    }
}

extension View {
    @ViewBuilder fileprivate func messageMenu(_ text: String, actions: ChatActions) -> some View {
        if text.isEmpty {
            self
        } else {
            contextMenu {
                Button(L10n.commonCopy()) { UIPasteboard.general.string = text }
                Button(L10n.sessionIosSelectText()) { actions.select(text) }
            } preview: {
                MessageMenuPreview(text: text)
            }
            .accessibilityAction(named: L10n.commonCopy()) { UIPasteboard.general.string = text }
            .accessibilityAction(named: L10n.sessionIosSelectText()) { actions.select(text) }
        }
    }
}

// MARK: Messages

struct TrailingFraction: Layout {
    let fraction: CGFloat
    let whole: Bool

    private func width(_ proposal: ProposedViewSize) -> CGFloat? {
        proposal.width.map { whole ? $0 : $0 * fraction }
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let size = subviews.first?.sizeThatFits(ProposedViewSize(width: width(proposal), height: proposal.height)) ?? .zero
        return CGSize(width: proposal.width ?? size.width, height: size.height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews.first?.place(
            at: CGPoint(x: bounds.maxX, y: bounds.minY), anchor: .topTrailing,
            proposal: ProposedViewSize(width: width(ProposedViewSize(width: bounds.width, height: nil)), height: bounds.height))
    }
}

/// The ground your words stand on, the same size whether the message has gone or not: one that has not is fainter, with a hairline.
struct BubbleGround<Content: View>: View {
    var faint = false
    @ViewBuilder let content: Content
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        let wide = width == .regular
        let shape = RoundedRectangle(cornerRadius: wide ? 18 : 21, style: .continuous)
        TrailingFraction(fraction: 0.8, whole: typeSize.isAccessibilitySize) {
            content
                .scaledFont(wide ? 15 : 17, relativeTo: .body)
                .foregroundStyle(DS.ink)
                .padding(.horizontal, wide ? 15 : 16)
                .padding(.vertical, wide ? 7 : 8)
                .background(faint ? DS.soft.opacity(0.7) : DS.soft, in: shape)
                .overlay { if faint { shape.strokeBorder(DS.hair, lineWidth: 0.5) } }
        }
    }
}

/// Text cut after its first lines; `long` says whether that hides any of it.
struct FoldingText: View {
    let text: String
    let open: Bool
    @Binding var long: Bool
    @State private var cut: CGFloat = 0
    @State private var full: CGFloat = 0

    var body: some View {
        Text(text).lineLimit(open ? nil : 6)
            .onGeometryChange(for: CGFloat.self, of: \.size.height) { if !open { cut = $0 } }
            .background {
                Text(text).fixedSize(horizontal: false, vertical: true).hidden()
                    .onGeometryChange(for: CGFloat.self, of: \.size.height) { full = $0 }
            }
            .onChange(of: cut > 0 && full > cut + 1, initial: true) { long = $1 }
    }
}

struct ChatBubble<Top: View>: View {
    private let text: String?
    private let caption: String?
    private let foldKey: String?
    private let top: Top
    @State private var long = false
    @Environment(ChatOpen.self) private var open

    init(_ text: String?, caption: String? = nil, foldKey: String? = nil, @ViewBuilder top: () -> Top) {
        self.text = text
        self.caption = caption
        self.foldKey = foldKey
        self.top = top()
    }

    var body: some View {
        VStack(alignment: .trailing, spacing: 0) {
            top
            if let text {
                BubbleGround {
                    if let foldKey { FoldingText(text: text, open: open.isOpen(foldKey), long: $long) } else { Text(text) }
                }
            }
            if let foldKey, long { fold(foldKey) } else if let caption { BubbleNote(caption).bubbleNotePlace() }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
    }

    private func fold(_ key: String) -> some View {
        let isOpen = open.isOpen(key)
        return Button {
            open.toggle(key)
        } label: {
            HStack(spacing: 4) {
                BubbleNote([caption, isOpen ? L10n.markdownCollapse() : L10n.markdownExpand()].compactMap(\.self).joined(separator: " · "))
                Arrow(DS.ink2, style: .footnote, direction: isOpen ? .up : .down)
            }
            .padding(.vertical, 14).contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
        .padding(.vertical, -14)
        .bubbleNotePlace()
    }
}

extension ChatBubble where Top == EmptyView {
    init(_ text: String?, caption: String? = nil) {
        self.init(text, caption: caption) { EmptyView() }
    }
}

/// The line under a bubble: where the message came from, or where it stands.
struct BubbleNote: View {
    private let words: String
    private let color: Color

    init(_ words: String, color: Color = DS.ink2) {
        self.words = words
        self.color = color
    }

    var body: some View {
        Text(words)
            .chatNoteFont()
            .foregroundStyle(color)
            .multilineTextAlignment(.trailing)
            .contentTransition(.opacity)
            .animation(Motion.enter(Motion.fast), value: words)
    }
}

extension View {
    /// Where that line goes: a little in from the edge, which is round there.
    func bubbleNotePlace() -> some View { padding(.top, 6).padding(.trailing, 4) }
}

// MARK: Lines between turns

private struct Rule: View {
    var body: some View {
        RowSeparator()
    }
}

extension View {
    /// The words between messages and under them: 13, 12 where the window is wide.
    func chatNoteFont() -> some View { modifier(ChatNoteFont()) }
}

private struct ChatNoteFont: ViewModifier {
    @Environment(\.horizontalSizeClass) private var width

    func body(content: Content) -> some View {
        content.scaledFont(width == .regular ? 12 : 13, relativeTo: .footnote)
    }
}

/// Something that happened between turns, as a model changed or an error the CLI stopped at.
struct ChatNote: View {
    private let words: String
    private let color: Color

    init(_ words: String, color: Color = DS.ink2) {
        self.words = words
        self.color = color
    }

    var body: some View {
        Text(words).chatNoteFont().foregroundStyle(color).multilineTextAlignment(.center)
            .frame(maxWidth: .infinity)
            .padding(.horizontal, chatMargin).padding(.vertical, 10)
    }
}

struct ChatSepLine: View {
    private let text: String
    private let action: String
    private let enabled: Bool
    private let run: () -> Void

    /// `action`: something to do about what is under the line, after its words.
    init(_ text: String, action: String = "", enabled: Bool = true, run: @escaping () -> Void = {}) {
        self.text = text
        self.action = action
        self.enabled = enabled
        self.run = run
    }

    var body: some View {
        HStack(spacing: 8) {
            Rule().frame(minWidth: 16)
            Text(text).chatNoteFont().foregroundStyle(DS.ink2).multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true).layoutPriority(1)
            if !action.isEmpty {
                Button(action: run) {
                    Text(action).chatNoteFont().foregroundStyle(DS.link).lineLimit(1).fixedSize()
                        .padding(.vertical, 14).contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .padding(.vertical, -14)
                .disabled(!enabled)
                .opacity(enabled ? 1 : 0.4)
            }
            Rule().frame(minWidth: 16)
        }
        .padding(.horizontal, chatMargin).padding(.vertical, 12)
        .accessibilityElement(children: action.isEmpty ? .combine : .contain)
    }
}

private struct ForkRow: View {
    let item: PBSessionForkItem
    @Environment(\.chatActions) private var actions

    var body: some View {
        let label = item.text.rendered()
        HStack(spacing: 8) {
            Rule().frame(minWidth: 16)
            Group {
                if item.sourceSessionID.isEmpty {
                    Text(label).chatNoteFont().foregroundStyle(DS.ink2).lineLimit(1)
                } else {
                    Button {
                        actions.session(item.sourceSessionID)
                    } label: {
                        HStack(spacing: 4) {
                            Text(label).chatNoteFont().foregroundStyle(DS.link).lineLimit(1)
                            Image(systemName: "chevron.right").font(.caption2.weight(.semibold)).foregroundStyle(DS.link)
                        }
                        .padding(.vertical, 12).frame(minHeight: DS.minHit).contentShape(Rectangle())
                    }
                    .buttonStyle(PressStyle())
                }
            }
            .layoutPriority(1)
            Rule().frame(minWidth: 16)
        }
        .padding(.horizontal, chatMargin)
    }
}

// MARK: Tools

enum ChatToolMark {
    /// `waiting`: not over, but nothing here follows it, as a command left running in the background.
    case completed, failed, canceled, waiting, running

    init(_ status: PBSessionToolStatus, frozen: Bool) {
        self = switch status {
        case .running where !frozen: .running
        case .ok: .completed
        case .error, .denied: .failed
        default: .waiting
        }
    }

    @MainActor fileprivate var symbol: String {
        switch self {
        case .completed: "checkmark"
        case .failed: "xmark"
        case .canceled: "minus"
        case .waiting: "circle.dotted"
        case .running: Mark.progress
        }
    }

    fileprivate func label(for title: String) -> String {
        switch self {
        case .completed: L10n.toolsIosCompletedLabel(title: title)
        case .failed: L10n.toolsIosFailedLabel(title: title)
        case .canceled: title
        case .waiting, .running: L10n.toolsIosRunningLabel(title: title)
        }
    }
}

/// How far in the words of a quiet line start: its mark and the space after.
private let chatMarkRoom: CGFloat = 24

extension EnvironmentValues {
    @Entry fileprivate var chatMarkHidden = false
}

/// The mark in front of a quiet line, fainter than its words.
private struct ChatMark: View {
    private let symbol: String

    init(_ symbol: String) { self.symbol = symbol }

    var body: some View { Mark(symbol, color: symbol == Mark.progress ? DS.ink : DS.ink3, size: 16, relativeTo: .footnote) }
}

/// What the agent did, one line each (design-components 「对话里的行」): a command and how it ended, some of them
/// folded into one, or what was decided about one.
struct ChatToolLine: View {
    private let mark: ChatToolMark
    private let title: String
    private let meta: String
    private let words: Bool
    private let arrow: ArrowDirection?
    private let spoken: String?
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.chatMarkHidden) private var markHidden

    init(_ mark: ChatToolMark, title: String, meta: String = "", words: Bool = false, arrow: ArrowDirection? = nil, spoken: String? = nil) {
        self.mark = mark
        self.title = title
        self.meta = meta
        self.words = words
        self.arrow = arrow
        self.spoken = spoken
    }

    private var head: some View {
        HStack(spacing: 8) {
            if !markHidden { ChatMark(mark.symbol) }
            HStack(spacing: 4) {
                Text(title).font(words ? .footnote : .footnote.monospaced()).foregroundStyle(mark == .running ? DS.ink : DS.ink2)
                    .lineLimit(1).truncationMode(.tail)
                if let arrow { Arrow(DS.ink2, style: .footnote, direction: arrow) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    /// Half the line at most: a reason given with a decision can be long, and stands in full under the opened command.
    private var tail: some View { Text(meta).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1) }

    var body: some View {
        Group {
            if typeSize.isAccessibilitySize && !meta.isEmpty {
                VStack(alignment: .trailing, spacing: 0) { head; tail }
            } else {
                HStack(spacing: 8) {
                    head
                    if !meta.isEmpty { tail }
                }
            }
        }
        .padding(.vertical, 4)
        .frame(minHeight: 28)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(spoken ?? mark.label(for: title))
        .accessibilityValue(meta)
    }
}

/// One call, and under its line what it ran once that is opened.
private struct TimelineToolRow: View {
    let key: String
    let call: PBSessionToolCallItem
    /// Under the line that stands for all of them, which has the mark.
    var inGroup = false
    @Environment(ChatOpen.self) private var open
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private func toggle() {
        withAnimation(reduceMotion ? nil : Motion.enter()) { open.toggle("command/" + key) }
    }

    @ViewBuilder private var line: some View {
        let line = ChatToolLine(ChatToolMark(call.status, frozen: call.runningFrozen), title: call.line.rendered(), meta: call.meta.rendered())
        if call.status == .running {
            line.padding(.horizontal, 14).padding(.vertical, 6)
                .background(DS.card, in: RoundedRectangle(cornerRadius: DS.Radius.code, style: .continuous))
                .padding(.vertical, 6)
        } else {
            line.environment(\.chatMarkHidden, inGroup)
        }
    }

    var body: some View {
        let expanded = open.isOpen("command/" + key)
        VStack(alignment: .leading, spacing: 0) {
            Button(action: toggle) {
                line.frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .buttonStyle(PressStyle())
            .accessibilityValue(expanded ? L10n.projectsIosExpanded() : L10n.sessionIosCollapsed())
            if expanded {
                let command = call.commandText.or(call.line.rendered()), note = call.note.rendered()
                ToolSelectableCommand(text: command, onTap: toggle)
                    .codeCopyCornerMask()
                    .background(DS.code, in: RoundedRectangle(cornerRadius: DS.Radius.code, style: .continuous))
                    .overlay(alignment: .topTrailing) { CodeCopyButton(text: command, theme: DS.markdown) }
                if !note.isEmpty { Text(note).chatNoteFont().ink(DS.ink2).padding(.init(top: 8, leading: 14, bottom: 6, trailing: 14)) }
            }
        }
    }
}

/// UIKit owns selection and scrolling; a selection gesture never toggles the row.
private struct ToolSelectableCommand: UIViewRepresentable {
    let text: String
    let onTap: () -> Void

    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        var onTap: () -> Void
        init(onTap: @escaping () -> Void) { self.onTap = onTap }
        @objc func tap(_ gesture: UITapGestureRecognizer) {
            guard let view = gesture.view as? UITextView, view.selectedRange.length == 0 else { return }
            onTap()
        }
        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            (gestureRecognizer.view as? UITextView)?.selectedRange.length == 0
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(onTap: onTap) }

    func makeUIView(context: Context) -> UITextView {
        let view = UITextView()
        view.isEditable = false
        view.isSelectable = true
        view.backgroundColor = .clear
        view.textContainerInset = UIEdgeInsets(top: 12, left: 14, bottom: 12, right: 44)
        view.textContainer.lineFragmentPadding = 0
        view.textContainer.lineBreakMode = .byCharWrapping
        view.adjustsFontForContentSizeCategory = true
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        let tap = UITapGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.tap))
        tap.delegate = context.coordinator
        tap.cancelsTouchesInView = false
        for recognizer in view.gestureRecognizers ?? [] {
            if let other = recognizer as? UITapGestureRecognizer, other.numberOfTapsRequired > 1 {
                tap.require(toFail: other)
            }
        }
        view.addGestureRecognizer(tap)
        return view
    }

    func updateUIView(_ view: UITextView, context: Context) {
        let _ = DS.palette
        context.coordinator.onTap = onTap
        let font = UIFontMetrics(forTextStyle: .footnote).scaledFont(for: .monospacedSystemFont(ofSize: 13, weight: .regular))
        if view.text != text || view.font != font || view.textColor != UIColor(DS.ink) {
            let paragraph = NSMutableParagraphStyle()
            paragraph.lineBreakMode = .byCharWrapping
            paragraph.minimumLineHeight = font.pointSize * 1.6
            paragraph.maximumLineHeight = font.pointSize * 1.6
            view.attributedText = NSAttributedString(string: text, attributes: [.font: font, .foregroundColor: UIColor(DS.ink), .paragraphStyle: paragraph])
        }
        view.tintColor = UIColor(DS.link)
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: UITextView, context: Context) -> CGSize? {
        guard let width = proposal.width else { return nil }
        let height = uiView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height
        let line = (uiView.font?.pointSize ?? 13) * 1.6
        return CGSize(width: width, height: min(height, line * 12 + 24))
    }
}

private struct ToolGroupRow: View {
    let key: String
    let seq: UInt64
    let group: PBSessionToolGroupItem
    @Environment(ChatOpen.self) private var open
    @Environment(\.chatActions) private var actions

    var body: some View {
        let isOpen = open.isOpen(key)
        VStack(alignment: .leading, spacing: 0) {
            Button {
                open.toggle(key)
            } label: {
                ChatToolLine(ChatToolMark(group.status, frozen: true), title: group.summary.rendered(), words: true, arrow: isOpen ? .up : .down)
                    .padding(.vertical, 8).contentShape(Rectangle()).padding(.vertical, -8)
            }
            .buttonStyle(PressStyle())
            .accessibilityHint(isOpen ? L10n.markdownCollapse() : L10n.sessionIosExpand())
            if isOpen {
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(Array(group.calls.enumerated()), id: \.offset) { i, call in
                        let callKey = call.callID.isEmpty ? "\(key)/\(i)" : "\(key)/\(call.callID)"
                        TimelineToolRow(key: callKey, call: call, inGroup: true)
                        if !call.imageViews.isEmpty {
                            let callSeq = call.seq > 0 ? call.seq : seq
                            ChatImageRow(call.imageViews) { actions.image(callSeq, $0) }.padding(.bottom, 6)
                        }
                    }
                }
                .padding(.leading, chatMarkRoom)
            } else {
                let indexed: [(seq: UInt64, index: Int, image: PBSessionImageView)] = group.calls.flatMap { call in
                    let callSeq = call.seq > 0 ? call.seq : seq
                    return call.imageViews.enumerated().map { (callSeq, $0.offset, $0.element) }
                }
                if !indexed.isEmpty {
                    ChatImageRow(indexed.map(\.image)) { i in
                        guard indexed.indices.contains(i) else { return }
                        actions.image(indexed[i].seq, indexed[i].index)
                    }
                    .padding(.leading, chatMarkRoom).padding(.bottom, 6)
                }
            }
        }
    }
}

// MARK: Notify receipts

/// A scheduled run's push, left as one grey line (design-system §7): Core says what it shows;
/// the agent's longer texts open in place under a faint rule.
private struct NotifyReceiptRow: View {
    let key: String
    let item: PBSessionNotifyReceiptItem
    let before: Bool
    let after: Bool
    @Environment(ChatOpen.self) private var open

    var body: some View {
        let isOpen = item.expandable && open.isOpen("receipt/" + key)
        let detail = isOpen || item.preview.isEmpty ? item.time.rendered() : item.preview
        VStack(alignment: .leading, spacing: 0) {
            if item.expandable {
                Button { open.toggle("receipt/" + key) } label: {
                    line(detail, chevron: isOpen ? 180 : 0)
                        .padding(.vertical, 12).contentShape(Rectangle()).padding(.vertical, -12)
                }
                .buttonStyle(PressStyle())
                .accessibilityLabel(isOpen ? L10n.markdownCollapse() : L10n.sessionNotifyReceiptExpand())
                if isOpen {
                    HStack(spacing: 0) {
                        Rectangle().fill(DS.faint).frame(width: 2)
                        Text(verbatim: item.body).font(.subheadline).lineSpacing(2.5).ink(DS.ink2)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.leading, 14)
                    }
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.leading, 5).padding(.top, 8).padding(.bottom, 4)
                }
            } else {
                line(detail, chevron: nil).accessibilityElement(children: .combine)
            }
        }
        .padding(.horizontal, chatMargin).padding(.top, before ? 0 : 6).padding(.bottom, after ? 4 : 6)
    }

    private func line(_ detail: String, chevron: Double?) -> some View {
        HStack(spacing: 8) {
            ChatMark("bell")
            HStack(spacing: 4) {
                Text(verbatim: item.label.rendered() + " · " + detail).font(.footnote).ink(DS.ink2)
                    .lineLimit(1).truncationMode(.tail)
                if let chevron {
                    Arrow(DS.ink2, style: .footnote, direction: .down)
                        .rotationEffect(.degrees(chevron))
                        .animation(.easeOut(duration: 0.16), value: chevron)
                }
            }
            Spacer(minLength: 0)
        }
        .frame(minHeight: 20)
    }
}

// MARK: Things that open in place

struct ChatExpandable<Content: View>: View {
    private let title: String
    private let key: String
    private let content: Content
    @Environment(ChatOpen.self) private var open
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    init(_ title: String, key: String, @ViewBuilder content: () -> Content) {
        self.title = title
        self.key = key
        self.content = content()
    }

    var body: some View {
        let isOpen = open.isOpen(key)
        VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(reduceMotion ? nil : Motion.enter()) { open.toggle(key) }
            } label: {
                ArrowText(title, color: DS.ink2, style: .footnote, direction: isOpen ? .up : .down)
                    .frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
                    .padding(.vertical, 8).contentShape(Rectangle()).padding(.vertical, -8)
            }
            .buttonStyle(PressStyle())
            .accessibilityValue(isOpen ? L10n.projectsIosExpanded() : L10n.sessionIosCollapsed())
            if isOpen { content.padding(.vertical, 8) }
        }
        .padding(.horizontal, chatMargin)
    }
}
