import RACore
import RAProto
import RAMarkdown
import RAMarkdownUI
import SwiftUI

struct SessionScheduleBar: View {
    let sessionID: String
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav

    var body: some View {
        let vm = context.core.scheduleStrips[sessionID] ?? PBScheduleSessionStripViewModel()
        SessionScheduleStripContent(vm: vm) { task in
            nav.open(.schedule(machine: task.machineID, id: task.taskID))
        }
    }
}

/// Follows the tasks that send into a conversation while its page is open. It goes on the page and not on the
/// bar above: the bar draws nothing until a task is known, and SwiftUI starts no `task` on a view that is empty.
struct SessionScheduleWatch: ViewModifier {
    let sessionID: String
    @Environment(AccountContext.self) private var context
    @State private var token: UUID?

    func body(content: Content) -> some View {
        content
            .task(id: sessionID) {
                if let prev = token {
                    token = nil
                    await context.coreHost.releaseScheduleStripWatch(prev)
                }
                token = await context.coreHost.acquireScheduleStripWatch(sessionID)
            }
            .onDisappear {
                let last = token
                token = nil
                Task { await context.coreHost.releaseScheduleStripWatch(last) }
            }
    }
}

struct SessionScheduleStripContent: View {
    let vm: PBScheduleSessionStripViewModel
    let onOpenTask: (PBScheduleSessionStripTaskView) -> Void
    @State private var picking = false

    var body: some View {
        if vm.visible && !vm.tasks.isEmpty {
            // A strip of glass under the session's title (design-system §6 「提示条」).
            GlassStrip(text: vm.summaryText.rendered(), symbol: "clock", action: L10n.scheduleManage()) {
                if let only = vm.tasks.first, vm.tasks.count == 1 {
                    onOpenTask(only)
                } else {
                    picking = true
                }
            }
            .kitSheet(isPresented: $picking) {
                SheetHead(L10n.scheduleThisConversationSScheduledTasks(), action: L10n.commonCancel()) { picking = false }
                SheetGroup {
                    ForEach(Array(vm.tasks.enumerated()), id: \.element.stripID) { idx, task in
                        if idx > 0 { RowSeparator().padding(.horizontal, 16) }
                        let when = [task.timingText.rendered(), task.nextRunText.rendered()].filter { !$0.isEmpty }.joined(separator: " · ")
                        GRow(task.title, sub: when) {
                            picking = false
                            onOpenTask(task)
                        }
                        .trailing {
                            HStack(spacing: 8) {
                                if task.hasUnread_p { UnreadDot(label: L10n.homeNewResults()) }
                                Arrow(DS.ink3)
                            }
                        }
                    }
                }
            }
        }
    }
}

private extension PBScheduleSessionStripTaskView {
    var stripID: String { "\(machineID)/\(taskID)" }
}

/// Keep whole blocks within roughly eight body lines, always showing the first.
/// An oversized first block is clipped by the view until expanded.
func scheduleResultBlockCount(_ heights: [CGFloat], budget: CGFloat) -> Int {
    var used: CGFloat = 0
    for (index, height) in heights.enumerated() {
        used += height + (index == 0 ? 0 : 16)
        if used > budget { return max(1, index) }
    }
    return heights.count
}

struct ScheduleResultCard: View {
    let card: PBScheduleResultCardView
    let open: () -> Void
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 7) {
                if card.unreadOnEntry { UnreadDot(label: L10n.scheduleUnreadOnEntry()) }
                Text(card.timeText.rendered()).scaledFont(13.5, relativeTo: .footnote).ink(DS.ink2)
                Spacer(minLength: 0)
                if card.showConversationAction && !card.sessionID.isEmpty { ScheduleConversationLink(open: open) }
            }
            .frame(minHeight: 24)
            if !card.resultTitle.isEmpty {
                Text(card.resultTitle).scaledFont(17, weight: .semibold, relativeTo: .body).ink(DS.ink)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            if card.resultLoading {
                LoadingRow(inset: 0)
            } else if !card.markdownBody.isEmpty {
                let doc = Markdown.resolved(card.markdownDocument, hasDocument: card.hasMarkdownDocument, fallback: card.markdownBody)
                ScheduleResultBody(blocks: doc.blocks, folds: sizeClass != .regular)
            } else {
                let fallback = card.fallbackReasonText.rendered()
                if !fallback.isEmpty {
                    ScheduleResultBody(blocks: Markdown.plain(fallback).blocks, folds: sizeClass != .regular)
                }
            }
        }
        .padding(.init(top: 15, leading: 16, bottom: 16, trailing: 16))
        .background { PageCardGround() }
        .padding(.horizontal, 16).padding(.bottom, 12)
    }
}

/// The way to a run's conversation, at the end of its card's first line: as high as the line, and 44 to the finger.
struct ScheduleConversationLink: View {
    let open: () -> Void

    var body: some View {
        TextAction(L10n.scheduleConversation(), style: .footnote.weight(.semibold), alignment: .trailing, arrow: true, action: open)
            .padding(.vertical, -10)
    }
}

struct ScheduleResultBody: View {
    let blocks: [PBMarkdownBlock]
    let folds: Bool
    @State private var expanded = false
    @State private var heights: [Int: CGFloat] = [:]
    @ScaledMetric(relativeTo: .body) private var lineHeight = DS.markdown.bodySize * DS.markdown.bodyLineHeight

    var body: some View {
        let measured = (0..<blocks.count).map { heights[$0] ?? lineHeight * 8 + 1 }
        let count = !folds || expanded ? blocks.count : scheduleResultBlockCount(measured, budget: lineHeight * 8)
        let clippedFirst = folds && !expanded && count == 1 && measured.first.map { $0 > lineHeight * 8 } == true
        VStack(alignment: .leading, spacing: 0) {
            MarkdownView(blocks: Array(blocks.prefix(count)))
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxHeight: clippedFirst ? lineHeight * 8 : nil, alignment: .top)
                .clipped()
            if folds && (count < blocks.count || clippedFirst) {
                Button { expanded = true } label: {
                    ArrowText(L10n.markdownExpand(), color: DS.link, style: .footnote.weight(.semibold), direction: .down)
                        .frame(minHeight: 44)
                }.buttonStyle(PressStyle())
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(alignment: .topLeading) {
            if folds && !expanded {
                VStack(spacing: 0) {
                    ForEach(Array(blocks.enumerated()), id: \.offset) { index, block in
                        MarkdownView(blocks: [block], selectable: false)
                            .fixedSize(horizontal: false, vertical: true)
                            .onGeometryChange(for: CGFloat.self) { g in
                                ChatDiagnosticRing.shared.measure(.scheduleBlock) { g.size.height }
                            } action: {
                                ChatDiagnosticRing.shared.record(.scheduleBlock, Double(index), Double($0))
                                heights[index] = $0
                            }
                    }
                }
                .hidden()
                .allowsHitTesting(false)
                .accessibilityHidden(true)
            }
        }
    }
}
