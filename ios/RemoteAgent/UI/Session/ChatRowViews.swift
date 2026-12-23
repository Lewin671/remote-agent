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
    @Entry var planDockOpen = false
}

/// Which rows are opened in place, by row key.
@MainActor
@Observable
final class ChatOpen {
    private var keys = Set<String>()

    func isOpen(_ key: String) -> Bool { keys.contains(key) }

    func toggle(_ key: String) {
        if keys.remove(key) == nil { keys.insert(key) }
        ChatDiagnosticRing.shared.record(.collapseToggle, Double(keys.count))
    }
}

let chatMargin: CGFloat = 14

// MARK: The row

struct ChatRowView: View, Equatable {
    let row: ChatTimelineRow
    let env: ChatEnv

    @Environment(\.chatActions) private var actions
    @Environment(ChatOpen.self) private var open

    nonisolated static func == (a: ChatRowView, b: ChatRowView) -> Bool { a.row == b.row && a.env == b.env }

    var body: some View {
        rowBody(row.item)
    }

    @ViewBuilder private func rowBody(_ tlItem: PBSessionTimelineItem) -> some View {
        switch tlItem.kind {
        case .userMessage(let m):
            let caption: String? = m.hasOriginCaption ? { let s = m.originCaption.rendered(); return s.isEmpty ? nil : s }() : nil
            let displayText = userMessageDisplayText(m)
            if !m.scheduledRunID.isEmpty {
                ScheduledUserMessage(
                    text: displayText,
                    rawText: m.text,
                    caption: caption,
                    files: m.files,
                    images: m.imageViews,
                    seq: tlItem.seq
                )
            } else {
                ChatBubble(displayText, caption: caption) {
                    FileChips(refs: m.files)
                    if !m.imageViews.isEmpty {
                        ChatImageRow(m.imageViews) { actions.image(tlItem.seq, $0) }.padding(.bottom, 4)
                    }
                }
                .messageMenu(m.text, actions: actions)
                .accessibilityElement(children: .combine)
                .accessibilityLabel((displayText ?? m.text).isEmpty ? (m.files.isEmpty ? L10n.imageTitle() : L10n.attachmentFile()) : (displayText ?? m.text))
                .accessibilityValue(caption ?? L10n.sessionIosYourMessage())
            }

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
            ChatExpandable(L10n.sessionIosReasoning(), key: tlItem.id) {
                Text(r.markdown).font(.subheadline).ink(DS.ink2).padding(.bottom, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, chatMargin)

        case .toolCall(let t):
            let callKey = t.callID.isEmpty ? tlItem.id : t.callID
            VStack(alignment: .leading, spacing: 0) {
                ExpandableToolRow(key: callKey, text: t.commandText.isEmpty ? t.title : t.commandText) {
                    TimelineToolRow(call: t, env: env)
                }
                if !t.imageViews.isEmpty {
                    let callSeq = t.seq > 0 ? t.seq : tlItem.seq
                    ChatImageRow(t.imageViews) { actions.image(callSeq, $0) }.padding(.leading, 21).padding(.bottom, 6)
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
            let meta = n.hasMeta ? n.meta.rendered() : ""
            if n.kind == .approval || n.kind == .question || n.kind == .interrupted {
                let isFail = n.tone == .negative || n.tone == .warning
                ChatToolLine(
                    isFail ? .failed : .completed, color: DS.ink3, title: text, meta: meta,
                    metaColor: isFail ? DS.red : DS.ink2
                )
                .padding(.horizontal, chatMargin)
            } else {
                Text(text).font(.footnote).ink(DS.ink2).multilineTextAlignment(.center).lineLimit(2)
                    .frame(maxWidth: .infinity)
                    .padding(.horizontal, chatMargin).padding(.vertical, 10)
            }

        case .plan(let p):
            PlanCard(key: tlItem.id, plan: p)

        case .inputState(let u):
            let caption = u.hasStatusText ? u.statusText.rendered() : ""
            let bodyText = u.preview.isEmpty ? L10n.queueIosMessage() : u.preview
            let links: [ChatLink] = {
                var out: [ChatLink] = []
                if u.canOpenTerminal, let onTerminal = actions.terminal {
                    out.append(ChatLink(L10n.sessionGoTerminal(), action: onTerminal))
                }
                if u.canRestore {
                    out.append(ChatLink(L10n.composerRestore()) { actions.putBack(u.requestID) })
                }
                return out
            }()
            ChatBubble(
                bodyText,
                caption: caption.isEmpty ? nil : caption,
                captionColor: u.isError ? DS.red : DS.waitInk,
                bordered: true,
                links: links
            )

        case .notifyReceipt(let r):
            NotifyReceiptRow(key: tlItem.id, item: r, before: row.receiptBefore, after: row.receiptAfter)

        case .turnEnd(let t):
            ChatSepLine(t.label.rendered())

        case .errorLine(let e):
            Text(e.text.rendered()).font(.footnote).ink(DS.red).multilineTextAlignment(.center)
                .frame(maxWidth: .infinity)
                .padding(.horizontal, chatMargin).padding(.vertical, 10)

        case .forkMarker(let f):
            ForkRow(item: f)

        case .quietScheduledGroup(let g):
            VStack(spacing: 0) {
                Button { actions.toggleGroup(g.groupID) } label: {
                    HStack(spacing: 6) {
                        Text(g.title.rendered()).font(.footnote).ink(DS.ink2).multilineTextAlignment(.leading)
                        Arrow(DS.ink2, direction: g.expanded ? .up : .down)
                    }
                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading).padding(.horizontal, 16)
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
            Text(s.text.rendered()).font(.subheadline).ink(DS.ink2)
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

struct ChatLink: Identifiable {
    let label: String
    let action: @MainActor () -> Void

    var id: String { label }

    init(_ label: String, action: @escaping @MainActor () -> Void) {
        self.label = label
        self.action = action
    }
}

private struct TrailingFraction: Layout {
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

struct ChatBubble<Top: View>: View {
    private let text: String?
    private let caption: String?
    private let captionColor: Color
    private let bordered: Bool
    private let links: [ChatLink]
    private let top: Top
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.horizontalSizeClass) private var width

    init(
        _ text: String?, caption: String? = nil, captionColor: Color = DS.ink2, bordered: Bool = false, links: [ChatLink] = [],
        @ViewBuilder top: () -> Top
    ) {
        self.text = text
        self.caption = caption
        self.captionColor = captionColor
        self.bordered = bordered
        self.links = links
        self.top = top()
    }

    var body: some View {
        let wide = width == .regular
        let shape = RoundedRectangle(cornerRadius: wide ? 18 : 21, style: .continuous)
        VStack(alignment: .trailing, spacing: 0) {
            top
            if let text {
                TrailingFraction(fraction: 0.8, whole: typeSize.isAccessibilitySize) {
                    Text(text)
                        .scaledFont(wide ? 15 : 17, relativeTo: .body)
                        .foregroundStyle(DS.ink)
                        .padding(.horizontal, wide ? 15 : 16)
                        .padding(.vertical, wide ? 7 : 8)
                        .background(DS.soft, in: shape)
                        .overlay {
                            if bordered {
                                shape.strokeBorder(DS.hair, lineWidth: 0.5)
                            }
                        }
                }
            }
            if caption != nil || !links.isEmpty {
                ViewThatFits(in: .horizontal) {
                    HStack(alignment: .firstTextBaseline, spacing: 0) {
                        note
                        actions
                    }
                    VStack(alignment: .trailing, spacing: 4) {
                        note
                        HStack(spacing: 0) { actions }
                    }
                }
                .padding(.top, 2)
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
    }
}

extension ChatBubble {
    @ViewBuilder fileprivate var note: some View {
        if let caption {
            Text(caption).font(.footnote).foregroundStyle(captionColor).multilineTextAlignment(.trailing)
                .contentTransition(.opacity)
                .animation(Motion.enter(Motion.fast), value: caption)
        }
    }

    @ViewBuilder fileprivate var actions: some View {
        ForEach(links) { link in
            Button(action: link.action) {
                Text(link.label).font(.footnote.weight(.semibold)).foregroundStyle(DS.link).lineLimit(1).fixedSize()
                    .padding(.leading, 6).padding(.vertical, 14)
                    .contentShape(Rectangle())
            }
            .buttonStyle(PressStyle())
            .padding(.vertical, -14)
        }
    }
}

extension ChatBubble where Top == EmptyView {
    init(_ text: String?, caption: String? = nil, captionColor: Color = DS.ink2, bordered: Bool = false, links: [ChatLink] = []) {
        self.init(text, caption: caption, captionColor: captionColor, bordered: bordered, links: links) { EmptyView() }
    }
}

// MARK: Lines between turns

private struct Rule: View {
    var body: some View {
        RowSeparator()
    }
}

struct ChatSepLine: View {
    private let text: String

    init(_ text: String) { self.text = text }

    var body: some View {
        HStack(spacing: 8) {
            Rule().frame(minWidth: 16)
            Text(text).font(.footnote).foregroundStyle(DS.ink2).multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true).layoutPriority(1)
            Rule().frame(minWidth: 16)
        }
        .padding(.horizontal, chatMargin).padding(.vertical, 12)
        .accessibilityElement(children: .combine)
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
                    Text(label).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1)
                } else {
                    Button {
                        actions.session(item.sourceSessionID)
                    } label: {
                        HStack(spacing: 4) {
                            Text(label).font(.footnote).foregroundStyle(DS.link).lineLimit(1)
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
    case completed, failed, running

    @MainActor var symbol: String {
        switch self {
        case .completed: "checkmark"
        case .failed: "xmark"
        case .running: Mark.progress
        }
    }

    func label(for title: String) -> String {
        switch self {
        case .completed: L10n.toolsIosCompletedLabel(title: title)
        case .failed: L10n.toolsIosFailedLabel(title: title)
        case .running: L10n.toolsIosRunningLabel(title: title)
        }
    }
}

struct ChatToolLine<Trailing: View>: View {
    private let mark: ChatToolMark
    private let color: Color
    private let title: String
    private let meta: String
    private let metaColor: Color
    private let bold: Bool
    private let trailing: Trailing
    @Environment(\.dynamicTypeSize) private var typeSize

    init(
        _ mark: ChatToolMark, color: Color, title: String, meta: String = "", metaColor: Color = DS.ink2, bold: Bool = false,
        @ViewBuilder trailing: () -> Trailing
    ) {
        self.mark = mark
        self.color = color
        self.title = title
        self.meta = meta
        self.metaColor = metaColor
        self.bold = bold
        self.trailing = trailing()
    }

    private var name: some View {
        Text(title).font(bold ? .footnote : .footnote.monospaced()).foregroundStyle(DS.ink2)
            .lineLimit(1).truncationMode(.tail)
            .frame(maxWidth: .infinity, alignment: .leading)
    }

    var body: some View {
        Group {
            if typeSize.isAccessibilitySize && !meta.isEmpty {
                VStack(alignment: .trailing, spacing: 0) {
                    HStack(spacing: 8) {
                        Mark(mark.symbol, color: color)
                        name
                        trailing
                    }
                    Text(meta).font(.footnote).foregroundStyle(metaColor).lineLimit(1)
                }
            } else {
                HStack(spacing: 8) {
                    Mark(mark.symbol, color: color)
                    name
                    if !meta.isEmpty { Text(meta).font(.footnote).foregroundStyle(metaColor).lineLimit(1).fixedSize() }
                    trailing
                }
            }
        }
        .padding(.vertical, 4)
        .frame(minHeight: 20)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(mark.label(for: title))
        .accessibilityValue(meta)
    }
}

extension ChatToolLine where Trailing == EmptyView {
    init(_ mark: ChatToolMark, color: Color, title: String, meta: String = "", metaColor: Color = DS.ink2, bold: Bool = false) {
        self.init(mark, color: color, title: title, meta: meta, metaColor: metaColor, bold: bold) { EmptyView() }
    }
}

private struct ExpandableToolRow<Preview: View>: View {
    let key: String
    let text: String
    @ViewBuilder let preview: () -> Preview
    @Environment(ChatOpen.self) private var open
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private func toggle() {
        withAnimation(reduceMotion ? nil : Motion.enter()) { open.toggle("command/" + key) }
    }

    var body: some View {
        let expanded = open.isOpen("command/" + key)
        VStack(alignment: .leading, spacing: 0) {
            Button(action: toggle) {
                preview().frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .buttonStyle(PressStyle())
            .accessibilityValue(expanded ? L10n.projectsIosExpanded() : L10n.sessionIosCollapsed())
            if expanded {
                ToolSelectableCommand(text: text, onTap: toggle)
                    .codeCopyCornerMask()
                    .background(DS.code, in: RoundedRectangle(cornerRadius: DS.Radius.code, style: .continuous))
                    .overlay(alignment: .topTrailing) { CodeCopyButton(text: text, theme: DS.markdown) }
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
        if view.text != text || view.font != font || view.textColor != UIColor(DS.ink2) {
            let paragraph = NSMutableParagraphStyle()
            paragraph.lineBreakMode = .byCharWrapping
            paragraph.minimumLineHeight = font.pointSize * 1.5
            paragraph.maximumLineHeight = font.pointSize * 1.5
            view.attributedText = NSAttributedString(string: text, attributes: [.font: font, .foregroundColor: UIColor(DS.ink2), .paragraphStyle: paragraph])
        }
        view.tintColor = UIColor(DS.link)
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: UITextView, context: Context) -> CGSize? {
        guard let width = proposal.width else { return nil }
        let height = uiView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height
        let line = (uiView.font?.pointSize ?? 13) * 1.5
        return CGSize(width: width, height: min(height, line * 12 + 24))
    }
}

private struct TimelineToolRow: View {
    let call: PBSessionToolCallItem
    let env: ChatEnv

    var body: some View {
        let title = firstLine(call.title)
        let runningTitle = call.runningPreview.rendered().or(title)
        switch call.status {
        case .running:
            let meta = call.hasRunningMetaText ? call.runningMetaText.rendered() : ""
            ChatToolLine(.running, color: call.runningFrozen ? DS.faint : DS.ink, title: runningTitle, meta: meta)
                .padding(.horizontal, 12).padding(.vertical, 6)
                .background(DS.soft, in: RoundedRectangle(cornerRadius: DS.Radius.notice, style: .continuous))
        case .background:
            let label = call.hasBackgroundLabel ? call.backgroundLabel.rendered() : ""
            ChatToolLine(.running, color: DS.ink, title: title, meta: label.isEmpty ? L10n.toolsBackground() : label)
        case .unconfirmed:
            let meta = call.hasStatusLabel ? call.statusLabel.rendered() : ""
            ChatToolLine(.running, color: DS.ink, title: runningTitle, meta: meta)
        default:
            let ok = call.status == .ok
            // A refusal is a decision, not a failure: ✕ and its words in the quiet inks, no spinner and no red (§2).
            let denied = call.status == .denied
            let meta = call.completedMetaText.rendered()
            ChatToolLine(
                ok ? .completed : .failed, color: ok || denied ? DS.ink3 : DS.red,
                title: title, meta: meta,
                metaColor: !ok && !denied ? DS.red : DS.ink2
            )
        }
    }
}

private struct ToolGroupRow: View {
    let key: String
    let seq: UInt64
    let group: PBSessionToolGroupItem
    @Environment(ChatOpen.self) private var open
    @Environment(\.chatActions) private var actions

    private var groupMark: (ChatToolMark, Color) {
        switch group.status {
        case .error, .denied: (.failed, DS.red)
        case .running, .unconfirmed, .background: (.running, DS.ink3)
        default: (.completed, DS.ink3)
        }
    }

    var body: some View {
        let isOpen = open.isOpen(key)
        let (kind, color) = groupMark
        VStack(alignment: .leading, spacing: 0) {
            Button {
                open.toggle(key)
            } label: {
                ChatToolLine(kind, color: color, title: group.summary.rendered(), bold: true) {
                    Arrow(DS.ink2, style: .subheadline, direction: isOpen ? .up : .down)
                }
                .frame(minHeight: 28)
                .padding(.vertical, 8).contentShape(Rectangle()).padding(.vertical, -8)
            }
            .buttonStyle(PressStyle())
            .accessibilityHint(isOpen ? L10n.markdownCollapse() : L10n.sessionIosExpand())
            if isOpen {
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(Array(group.calls.enumerated()), id: \.offset) { i, call in
                        let callKey = call.callID.isEmpty ? "\(key)/\(i)" : "\(key)/\(call.callID)"
                        ExpandableToolRow(key: callKey, text: call.commandText.isEmpty ? call.title : call.commandText) {
                            Text(firstLine(call.title))
                                .font(.footnote.monospaced()).ink(DS.ink2).lineLimit(1)
                                .frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
                        }
                        if !call.imageViews.isEmpty {
                            let callSeq = call.seq > 0 ? call.seq : seq
                            ChatImageRow(call.imageViews) { actions.image(callSeq, $0) }.padding(.leading, 21).padding(.bottom, 6)
                        }
                    }
                }
                .padding(.leading, 12)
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
                    .padding(.leading, 21).padding(.bottom, 6)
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
            Mark("bell", color: DS.ink3)
            HStack(spacing: 4) {
                Text(verbatim: item.label.rendered() + " · " + detail).font(.footnote).ink(DS.ink2)
                    .lineLimit(1).truncationMode(.tail)
                if let chevron {
                    Arrow(DS.ink3, style: .footnote, direction: .down)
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
                ArrowText(isOpen ? L10n.sessionIosCollapseTitle(title: title) : title, color: DS.ink2, style: .subheadline, direction: isOpen ? .up : .down)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.vertical, 6).contentShape(Rectangle()).padding(.vertical, -6)
            }
            .buttonStyle(PressStyle())
            if isOpen { content }
        }
    }
}

private struct PlanCard: View {
    let key: String
    let plan: PBSessionPlanItem
    @Environment(ChatOpen.self) private var open
    @Environment(\.planDockOpen) private var inDock

    var body: some View {
        let folds = plan.hasFoldedDocument
        let isOpen = open.isOpen(key)
        if inDock && !isOpen {
            Button {
                open.toggle(key)
            } label: {
                ArrowText(L10n.modesPlan(), color: DS.ink2, style: .footnote, direction: .down)
                    .padding(.vertical, 8).contentShape(Rectangle())
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .buttonStyle(PressStyle())
            .padding(.horizontal, chatMargin)
            .accessibilityHint(L10n.sessionIosExpand())
        } else {
            card(folds: folds, isOpen: isOpen)
        }
    }

    @ViewBuilder private func card(folds: Bool, isOpen: Bool) -> some View {
        let doc = (folds && !isOpen)
            ? plan.foldedDocument
            : Markdown.resolved(plan.document, hasDocument: plan.hasDocument, fallback: plan.markdown)
        VStack(alignment: .leading, spacing: 0) {
            Text(L10n.modesPlan()).font(.subheadline.weight(.semibold)).ink(DS.ink2).accessibilityAddTraits(.isHeader)
            MarkdownView(doc)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.top, 4)
            if folds || inDock {
                Button {
                    open.toggle(key)
                } label: {
                    ArrowText(isOpen ? L10n.markdownCollapse() : L10n.markdownExpand(), style: .subheadline.weight(.semibold), direction: isOpen ? .up : .down)
                        .padding(.top, 4).padding(.vertical, 10).contentShape(Rectangle()).padding(.vertical, -10)
                }
                .buttonStyle(PressStyle())
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(DS.card, in: RoundedRectangle(cornerRadius: DS.Radius.code, style: .continuous))
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
    }
}

private func firstLine(_ s: String) -> String { String(s.prefix(while: { !$0.isNewline })) }

struct ScheduledUserMessage: View {
    let text: String?
    let rawText: String
    var caption: String? = nil
    var files: [PBSessionFileRefView] = []
    var images: [PBSessionImageView] = []
    var seq: UInt64 = 0
    @Environment(\.chatActions) private var actions
    @Environment(\.dynamicTypeSize) private var typeSize
    var body: some View {
        VStack(alignment: .trailing, spacing: 0) {
            FileChips(refs: files)
            if !images.isEmpty {
                ChatImageRow(images) { actions.image(seq, $0) }.padding(.bottom, 4)
            }
            if let text, !text.isEmpty {
                TrailingFraction(fraction: 0.8, whole: typeSize.isAccessibilitySize) {
                    ScheduleMessageText(text: text, caption: caption, bubble: true)
                }
            } else if let caption {
                Text(caption).font(.footnote).ink(DS.ink2).padding(.top, 4)
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
        .messageMenu(rawText, actions: actions)
        .accessibilityElement(children: .combine)
        .accessibilityLabel((text ?? rawText).isEmpty ? (files.isEmpty ? L10n.imageTitle() : L10n.attachmentFile()) : (text ?? rawText))
        .accessibilityValue(caption ?? L10n.sessionIosYourMessage())
    }
}
