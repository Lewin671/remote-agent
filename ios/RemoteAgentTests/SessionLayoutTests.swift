import RACore
import RAProto
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

/// What only a layout can tell: whether a row still fits when the text is large
/// (docs/design-system.md §6 「长内容、大量内容与大字号」).
@MainActor
@Suite(.serialized, .timeLimit(.minutes(1))) struct SessionLayoutTests {
    /// Lays `view` out in a window `width` wide and waits until `done` holds, or 5 seconds.
    private func show<V: View>(_ view: V, width: CGFloat, until done: @MainActor @escaping () -> Bool) async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let host = UIHostingController(rootView: view)
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: width, height: 700)
        window.rootViewController = host
        window.isHidden = false
        defer { window.isHidden = true }
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
        try await waitForLayout { done() }
    }

    private func dock(more: Int, size: DynamicTypeSize, brief: String, open: Bool = false, note: String = "", title: String? = nil) -> some View {
        PendingDock(
            label: title ?? L10n.listStateAgentAsking(agent: "Claude Code"),
            brief: brief,
            more: more,
            note: DockNote(text: note),
            open: .constant(open),
            onOpen: {},
            onPage: {},
            full: .never
        ) {
            EmptyView()
        } actions: { _ in
            EmptyView()
        }
        .environment(\.dynamicTypeSize, size)
    }

    @MainActor
    private final class Measured {
        var size: CGSize?
    }

    /// The size the dock takes in a window `width` wide: wider than that, something does not fit.
    /// `settle`: for a view that measures itself and then changes, wait until size stabilizes across frames.
    private func fitted(_ view: some View, width: CGFloat, settle: Bool = false) async throws -> CGSize {
        let measured = Measured()
        let root = view.onGeometryChange(for: CGSize.self) { $0.size } action: { measured.size = $0 }
            .frame(maxHeight: .infinity, alignment: .top)
        var last: CGSize?
        var stableFrames = 0
        try await show(root, width: width) {
            guard let current = measured.size else { return false }
            if !settle { return true }
            if let last, abs(current.width - last.width) < 0.5, abs(current.height - last.height) < 0.5 {
                stableFrames += 1
            } else {
                stableFrames = 0
            }
            last = current
            return stableFrames >= 3
        }
        return try #require(measured.size)
    }

    @Test func theDockLineStaysWithinANarrowScreenAtTheLargestTextSizes() async throws {
        let brief = "换成哪一种缓存？Redis 已经在用，内存 LRU 最简单"
        for size in [DynamicTypeSize.accessibility1, .accessibility3, .accessibility5] {
            for width in [320.0, 375, 402] {
                let took = try await fitted(dock(more: 12, size: size, brief: brief), width: width)
                #expect(took.width <= width + 0.5, "\(size) in \(width): 处理 is pushed off the screen")
            }
        }
    }

    @Test func theDockLineIsOneLineWhereItFits() async throws {
        let brief = "换成哪一种缓存？Redis 已经在用，内存 LRU 最简单，Memcached 要多一台机器"
        let took = try await fitted(dock(more: 2, size: .large, brief: brief), width: 390)
        // The summary gives way; the line does not grow past the 44 pt it is to the finger (and the 8 under the capsule).
        #expect(took.width <= 390.5 && took.height < 58)
        #expect(try await fitted(dock(more: 0, size: .large, brief: ""), width: 390).height < 58)
    }

    private struct ComposerHint: View {
        let hint: String
        var text = ""
        @FocusState private var focus: Bool

        var body: some View {
            MessageCapsule(text: .constant(text), placeholder: hint, label: hint, focus: $focus) {
                EmptyView()
            } plus: {
                PlusCircle()
            } trailing: {
                InkCircle(symbol: "arrow.up")
            }
        }
    }

    @Test func emptyComposerShowsTheWholeHintAndTypingReleasesItsSpace() async throws {
        let typed = try await fitted(ComposerHint(hint: "", text: "x"), width: 320)
        for hint in ["Add a follow-up note for after this answer…", L10n.composerPlanPlaceholder(locale: "en")] {
            let empty = try await fitted(ComposerHint(hint: hint), width: 320, settle: true)
            #expect(empty.width <= 320.5)
            #expect(empty.height > typed.height + 15)
            #expect(abs(try await fitted(ComposerHint(hint: hint, text: "x"), width: 320).height - typed.height) < 0.5)
        }
        let wideTyped = try await fitted(ComposerHint(hint: "", text: "x"), width: 390)
        for hint in [L10n.composerAnswerFirstPlaceholder(locale: "zh-CN"), L10n.composerPlanPlaceholder(locale: "zh-CN")] {
            #expect(abs(try await fitted(ComposerHint(hint: hint), width: 390).height - wideTyped.height) < 0.5)
        }
    }

    @Test func questionProgressAndTerminalLinkGrowWhenEnglishNeedsAnotherLine() async throws {
        // SwiftUI renders outside the caller's TaskLocal context: pass the fixed title/note explicitly.
        let title = L10n.listStateAgentAsking(agent: "Claude Code", locale: "en")
        let progress = "Question 1 of 2"
        let narrow = try await fitted(dock(more: 0, size: .large, brief: "", open: true, note: progress, title: title), width: 320, settle: true)
        let wide = try await fitted(dock(more: 0, size: .large, brief: "", open: true, note: progress, title: title), width: 600, settle: true)
        #expect(narrow.width <= 320.5 && narrow.height > wide.height + 1)
        var footHeights: [CGFloat] = []
        for locale in ["zh-CN", "en"] {
            footHeights.append(try await fitted(DockFoot(L10n.dockNoneFit(locale: locale),
                link: L10n.dockOtherTerminal(locale: locale), arrow: true) {}, width: 260).height)
        }
        #expect(footHeights[1] > footHeights[0] + 10)
    }

    @Test func scheduleHintsWrapWhileTheNameRemainsASingleLine() async throws {
        for hint in ["What to check; notify me when there are results.",
                     L10n.scheduleLeaveBlankToUseTheMessageSFirstSentence(locale: "en")] {
            let empty = try await fitted(InputField(text: .constant(""), placeholder: hint, wrapPlaceholder: true), width: 358, settle: true)
            let typed = try await fitted(InputField(text: .constant("x"), placeholder: hint, wrapPlaceholder: true), width: 358)
            let longName = try await fitted(InputField(text: .constant(String(repeating: "name ", count: 40)), placeholder: hint, wrapPlaceholder: true), width: 358)
            #expect(empty.height > typed.height + 15)
            #expect(abs(longName.height - typed.height) < 0.5)
        }
        for hint in ["想查什么，有结果通知你。",
                     L10n.scheduleLeaveBlankToUseTheMessageSFirstSentence(locale: "zh-CN")] {
            let original = try await fitted(InputField(text: .constant(""), placeholder: hint), width: 358)
            let wrapped = try await fitted(InputField(text: .constant(""), placeholder: hint, wrapPlaceholder: true), width: 358, settle: true)
            #expect(abs(original.height - wrapped.height) < 0.5)
        }
    }

    @Test func aCardsCommandKeepsFiveWholeLinesAndSaysHowManyMore() async throws {
        #expect(linesPast(5, whole: 14 + 10 * 18 - 4, one: 14 + 14, two: 14 + 32) == 5)
        #expect(linesPast(5, whole: 14 + 14, one: 14 + 14, two: 14 + 32) == 0)
        #expect(linesPast(5, whole: 100, one: 20, two: 20) == 0)
        let long = (1...10).map { "echo \($0)" }.joined(separator: "\n")
        let short = (1...4).map { "echo \($0)" }.joined(separator: "\n")
        let counts = Counts()
        let held = try await fitted(CountedCommand(text: long, lines: 5, counts: counts), width: 320, settle: true)
        #expect(counts.more == 5 && counts.total == 10)
        let whole = try await fitted(CommandBlock(long), width: 320)
        let five = try await fitted(CommandBlock((1...5).map { "echo \($0)" }.joined(separator: "\n")), width: 320)
        // Five whole lines: as tall as a command of five, shorter than all ten.
        #expect(held.height < whole.height && abs(held.height - five.height) < 0.5)
        // What fits is whole, with nothing past it.
        let fits = Counts()
        _ = try await fitted(CountedCommand(text: short, lines: 5, counts: fits), width: 320, settle: true)
        #expect(fits.more == 0 && fits.total == 4)
        // A command of one line is one line: whole, so 允许 can be offered (a count of 0 would keep it away).
        let one = Counts()
        _ = try await fitted(CountedCommand(text: "go test ./... -count=1", lines: 5, counts: one), width: 320, settle: true)
        #expect(one.total == 1 && one.more == 0)
        // One long command is one line to count and several on the screen.
        let wide = Counts()
        _ = try await fitted(CountedCommand(text: String(repeating: "x", count: 400), lines: 5, counts: wide), width: 320, settle: true)
        #expect(wide.total > 5 && wide.more == wide.total - 5)
    }

    @MainActor private final class Counts {
        var more = 0
        var total = 0
    }

    private struct CountedCommand: View {
        let text: String
        let lines: Int
        let counts: Counts
        @State private var more = 0
        @State private var total = 0

        var body: some View {
            CommandBlock(text, lines: lines, more: $more, total: $total)
                .onChange(of: more, initial: true) { _, n in counts.more = n }
                .onChange(of: total, initial: true) { _, n in counts.total = n }
        }
    }

    @Test func anOpenItemKeepsShortNotesInlineAndWrapsCompleteLongNotes() async throws {
        // Open, the line holds the type, how many more wait and the note, and 收起: the summary is not repeated under it.
        let open = dock(more: 3, size: .large, brief: "换成哪一种缓存？", open: true, note: "第 1 题，共 2 题 · 可多选")
        let took = try await fitted(open, width: 390, settle: true)
        // Long fixed progress is now complete rather than truncated to preserve one line.
        let title = L10n.listStateRequestCommandPlain()
        let bare = try await fitted(dock(more: 0, size: .large, brief: "", open: true, title: title), width: 390, settle: true)
        let short = try await fitted(dock(more: 0, size: .large, brief: "", open: true, note: "第 1 题，共 2 题", title: title), width: 390, settle: true)
        #expect(took.width <= 390.5 && took.height > bare.height + 1)
        #expect(abs(short.height - bare.height) < 0.5)
        let metrics = ["short": short.height, "bare": bare.height, "long": took.height]
        let directory = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        try JSONEncoder().encode(metrics).write(to: directory.appendingPathComponent("layout-progress.json"))
        for size in [DynamicTypeSize.accessibility1, .accessibility5] {
            let large = dock(more: 12, size: size, brief: "", open: true, note: "第 1 题，共 2 题 · 可多选")
            #expect(try await fitted(large, width: 320).width <= 320.5, "\(size): 收起 is pushed off the screen")
        }
    }

    @Test func choicesHeadingsAndQuotaRowsStayWithinTheScreenAtAccessibilitySizes() async throws {
        // The computer page used to grow wider than the screen at these sizes: its CLI picker has a fixed width.
        let names = ["Codex", "Claude Code", "Antigravity"]
        for size in [DynamicTypeSize.accessibility3, .accessibility5] {
            for width in [320.0, 390] {
                let pick = SegPick(names, selected: .constant(0)).environment(\.dynamicTypeSize, size)
                let picked = try await fitted(pick, width: width)
                #expect(picked.width <= width + 0.5, "\(size) in \(width): the CLI picker is wider than the screen")
                let heading = GroupLabel("Computer", trailing: "All devices").environment(\.dynamicTypeSize, size)
                #expect(try await fitted(heading, width: width).width <= width + 0.5, "\(size) in \(width): the heading")
                let row = GRow("Claude Code", value: "· 5 hr", chevron: true, valueLines: 1) {}
                    .valueLead { Text("8% left").font(.subheadline) }
                    .environment(\.dynamicTypeSize, size)
                #expect(try await fitted(row, width: width).width <= width + 0.5, "\(size) in \(width): the quota row")
            }
        }
        // At the regular size it is still one line.
        let regular = try await fitted(SegPick(names, selected: .constant(0)), width: 390)
        let one = try await fitted(SegPick(["Codex"], selected: .constant(0)), width: 390)
        #expect(abs(regular.height - one.height) < 0.5)
    }

    @Test func wideWaitingCardsRightAlignEqual132x40ButtonsWith44HitAndWrapWhenNarrow() async throws {
        func findButtons(_ view: UIView) -> [UIView] {
            var out: [UIView] = []
            let cls = NSStringFromClass(type(of: view))
            if view is UIControl || cls.contains("Button") {
                if view.bounds.height >= 43 && view.bounds.width >= 100 {
                    out.append(view)
                }
            }
            for sub in view.subviews { out += findButtons(sub) }
            return out
        }

        // Short labels clamp to minWidth 132 pt (`132 × 40` visual capsule inside `132 × 44` hit target).
        let widePrimarySize = try await fitted(
            Button("允许") {}.buttonStyle(.waitingCard(primary: true)).environment(\.horizontalSizeClass, .regular),
            width: 500
        )
        let wideSecondarySize = try await fitted(
            Button("拒绝") {}.buttonStyle(.waitingCard(primary: false)).environment(\.horizontalSizeClass, .regular),
            width: 500
        )
        #expect(abs(widePrimarySize.width - 132) <= 1.0 && abs(widePrimarySize.height - 44) <= 1.0)
        #expect(abs(wideSecondarySize.width - 132) <= 1.0 && abs(wideSecondarySize.height - 44) <= 1.0)

        // Longer plan labels expand horizontally beyond 132 pt without shrinking/truncation, keeping >= 44 pt hit height.
        let clearEnSize = try await fitted(
            Button("Execute plan with cleared context") {}.buttonStyle(.waitingCard()).environment(\.horizontalSizeClass, .regular),
            width: 680
        )
        let approveEnSize = try await fitted(
            Button("Approved plan execution") {}.buttonStyle(.waitingCard(primary: true)).environment(\.horizontalSizeClass, .regular),
            width: 680
        )
        let clearZhSize = try await fitted(
            Button("清空上下文后执行计划") {}.buttonStyle(.waitingCard()).environment(\.horizontalSizeClass, .regular),
            width: 680
        )
        let minClearEn: CGFloat = 230
        let minApproveEn: CGFloat = 180
        let minClearZh: CGFloat = 160
        #expect(clearEnSize.width >= minClearEn && abs(clearEnSize.height - 44) <= 1.5)
        #expect(approveEnSize.width >= minApproveEn && abs(approveEnSize.height - 44) <= 1.5)
        #expect(clearZhSize.width >= minClearZh && abs(clearZhSize.height - 44) <= 1.5)

        // Wide `DockActionsFlow`: 2 short 132x44 buttons fit on 680 pt right-aligned, and wrap downward when row is too narrow or at 200% Dynamic Type.
        let wideRowSize = try await fitted(
            DockActionsFlow {
                Button("拒绝") {}.buttonStyle(.waitingCard())
                Button("允许") {}.buttonStyle(.waitingCard(primary: true))
            }
            .environment(\.horizontalSizeClass, .regular),
            width: 680
        )
        #expect(abs(wideRowSize.height - 44) <= 1.5, "Two 132 pt wide dock buttons fit on one 44 pt row")

        let wrappedLongPlanA11ySize = try await fitted(
            DockActionsFlow {
                Button("Execute plan with cleared context") {}.buttonStyle(.waitingCard())
                Button("Approved plan execution") {}.buttonStyle(.waitingCard(primary: true))
            }
            .environment(\.horizontalSizeClass, .regular)
            .environment(\.dynamicTypeSize, .accessibility2),
            width: 680
        )
        let minWrappedA11yHeight: CGFloat = 96
        #expect(wrappedLongPlanA11ySize.height >= minWrappedA11yHeight, "Long plan buttons stack vertically right-aligned at 200% Dynamic Type")

        let wrappedRowSize = try await fitted(
            DockActionsFlow {
                Button("拒绝") {}.buttonStyle(.waitingCard())
                Button("允许") {}.buttonStyle(.waitingCard(primary: true))
            }
            .environment(\.horizontalSizeClass, .regular),
            width: 240
        )
        #expect(wrappedRowSize.height >= 44 * 2 + 7, "Wide dock buttons wrap downward when row width < 272 pt")

        // Phone (`.compact`) still stretches across full card width at 50 pt height.
        let phoneButtonSize = try await fitted(
            Button("允许") {}.buttonStyle(.waitingCard(primary: true)).environment(\.horizontalSizeClass, .compact),
            width: 340
        )
        #expect(phoneButtonSize.width >= 339 && abs(phoneButtonSize.height - 50) <= 1.5)
    }

    @Test func sessionHeaderSubtitleOmitsProjectNameAndKeepsStatusAndModeVisible() {
        let title = SessionTitle(
            title: "重构 API 层",
            status: "运行中",
            mode: "完全放行",
            danger: true,
            wide: false
        )
        #expect(title.subtitlePlainText == "运行中 · 完全放行")
        #expect(!title.subtitlePlainText.contains("foo"))

        let host = UIHostingController(rootView: title)
        let fitted = host.sizeThatFits(in: CGSize(width: 320, height: 60))
        #expect(fitted.width <= 320.5 && fitted.height > 20)
    }

    @Test func mainTabHeaderWrapsLongSubtitleWithoutCompressingTrailingActionAt320WidthAndEnglish() async throws {
        let oneLine = try await fitted(
            MainTabHeader(
                heading: "定时",
                subline: "2 个有新结果",
                trailingActionTitle: "全部标为已读",
                onSettings: {}
            ),
            width: 430
        )
        let narrowZh = try await fitted(
            MainTabHeader(
                heading: "定时",
                subline: "1 个停下了，2 个有新结果，3 个已暂停",
                trailingActionTitle: "全部标为已读",
                onSettings: {}
            ),
            width: 320
        )
        let narrowEn = try await fitted(
            MainTabHeader(
                heading: "Schedules",
                subline: "1 stopped, 2 with new results",
                trailingActionTitle: "Mark all as read",
                onSettings: {}
            ),
            width: 320
        )
        #expect(narrowZh.width <= 320.5 && narrowZh.height > oneLine.height + 10)
        #expect(narrowEn.width <= 320.5 && narrowEn.height > oneLine.height + 10)
    }

    private struct Pushed<P: View>: View {
        let page: P
        @State private var path: [Int] = []

        var body: some View {
            NavigationStack(path: $path) {
                Color.clear.navigationDestination(for: Int.self) { _ in page.navigationTitle("审批详情") }
            }
            .onAppear { path = [1] }
        }
    }

    /// 允许 waits for the whole command, on its page as in the dock. A page being pushed is laid out without its bars
    /// first, where the command may fit, and that must not count as seen.
    @Test(arguments: [480.0, 520]) func aCommandTallerThanItsPageIsNotSeenBeforeItIsScrolled(height: Double) async throws {
        var seen: [Bool] = []
        let page = WaitingPageCard(head: WaitingCardHead(kind: "审批"), onRead: { seen.append(!$0.overflows || $0.atBottom) }) {
            Color.clear.frame(height: height)
        } actions: { _ in
            Color.clear.frame(height: 50)
        }
        try await show(Pushed(page: page), width: 402) { !seen.isEmpty }
        try await waitForDisplayFrames(10)
        #expect(seen.allSatisfy { !$0 })
    }
}
