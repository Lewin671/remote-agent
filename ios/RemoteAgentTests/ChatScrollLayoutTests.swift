import RACore
import RAProto
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

@MainActor
@Observable
private final class SessionHolder {
    var vm: PBSessionViewModel

    init(vm: PBSessionViewModel) {
        self.vm = vm
    }
}

private struct ChatPaneTestHost: View {
    let sessionID: String
    var holder: SessionHolder

    var body: some View {
        ChatPane(
            sessionID: sessionID,
            vm: holder.vm,
            onTerminal: {},
            onLoadEarlier: { _, _ in },
            onToggleGroup: { _ in }
        )
    }
}

private func sessionViewModel(
    sessionID: String,
    items: [PBSessionTimelineItem],
    totalCount: Int,
    loaded: Bool,
    dock: PBSessionDockView? = nil
) -> PBSessionViewModel {
    let firstSeq = items.first?.seq ?? 0
    return .with {
        $0.sessionID = sessionID
        $0.header = .with {
            $0.found = true
            $0.machineID = "m1"
            $0.computerOnline = true
            $0.agent = .claude
        }
        $0.timeline = .with {
            $0.items = items
            $0.windowFirstSeq = firstSeq
            $0.totalItems = Int32(totalCount)
            $0.loaded = loaded
            $0.canLoadEarlier = !loaded && firstSeq > 1
            $0.canAutoLoadEarlier = !loaded && firstSeq > 1
            if !loaded && firstSeq > 1 {
                $0.loadEarlierLabel = .with { $0.key = "session.load_earlier_messages" }
            }
        }
        if let dock {
            $0.dock = dock
        }
    }
}

/// A chat pane over the demo account, in a window of its own.
@MainActor
private struct ShownPane {
    let context: AccountContext
    let sessionID: String
    let holder: SessionHolder
    let window: UIWindow

    var scrollViews: [UIScrollView] {
        func below(_ view: UIView) -> [UIView] { [view] + view.subviews.flatMap(below) }
        return below(window).compactMap { $0 as? UIScrollView }
    }

    /// What scrolls in the open dock.
    var dockWords: UIScrollView? {
        scrollViews.first { !($0 is UICollectionView) && !($0 is UITextView) && $0.bounds.height > 10 }
    }
}

@MainActor
private func withPane(
    height: CGFloat = 844, size: DynamicTypeSize = .large, scheme: ColorScheme? = nil,
    first: (_ sessionID: String) -> PBSessionViewModel, _ run: (ShownPane) async throws -> Void
) async throws {
    await WindowTestGate.shared.acquire()
    defer { WindowTestGate.shared.release() }
    let world = Demo.world(.everyday, now: 1_791_000_000_000)
    let defaultsName = "chat-pane-\(UUID().uuidString)"
    let defaults = try #require(UserDefaults(suiteName: defaultsName))
    defer { defaults.removePersistentDomain(forName: defaultsName) }
    let model = AppModel(settings: SettingsStore(defaults: defaults))
    model.showDemo(account: Demo.account, remote: Demo.remote(), world: world, events: [:])
    try await withAsyncCleanup({ await model.closeAsyncForTest() }) {
        let context = try #require(model.context)
        let sessionID = try #require(world.sessions["api"]).sessionID
        let holder = SessionHolder(vm: first(sessionID))
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 390, height: height)
        window.rootViewController = UIHostingController(rootView:
            ChatPaneTestHost(sessionID: sessionID, holder: holder)
                .environment(model).environment(context).environment(Navigator())
                .environment(\.dynamicTypeSize, size).preferredColorScheme(scheme)
                // A window made short stands for a phone with its keyboard up, which is still a tall one.
                .transformEnvironment(\.verticalSizeClass) { if height < 844 { $0 = .regular } })
        let previousKey = scene.windows.first { $0.isKeyWindow }
        window.makeKeyAndVisible()
        defer {
            window.isHidden = true
            window.rootViewController = nil
            if let previousKey, !previousKey.isHidden { previousKey.makeKey() }
        }
        try await run(ShownPane(context: context, sessionID: sessionID, holder: holder, window: window))
        window.isHidden = true
        window.rootViewController = nil
        await model.logout()
    }
}

@MainActor
@Suite(.timeLimit(.minutes(1))) struct ChatScrollLayoutTests {
    /// Exercises the actual collection-backed chat, including its geometry callbacks. Pure
    /// tracker tests cannot detect a layout that never returns to the run loop.
    @Test(.timeLimit(.minutes(1)))
    func scrollingWhileHistoryAndRepliesArrive() async throws {
        var items: [PBSessionTimelineItem] = (1...120).map { n in
            .with {
                $0.id = "e\(n)"
                $0.seq = UInt64(n)
                if n.isMultiple(of: 2) {
                    $0.agentMessage = .with {
                        $0.markdown = String(repeating: "A reply with **variable height** and `code`.\n\n", count: n % 7 + 1)
                    }
                } else {
                    $0.userMessage = .with {
                        $0.text = "Message \(n)"
                        if n == 81 { $0.scheduledRunID = "target-run" }
                    }
                }
            }
        }
        try await withPane(first: {
            sessionViewModel(sessionID: $0, items: Array(items.suffix(20)), totalCount: items.count, loaded: false)
        }) { pane in
            let (holder, sessionID) = (pane.holder, pane.sessionID)
            try await waitForLayout {
                guard let scroll = pane.scrollViews.first else { return false }
                return scroll.bounds.height > 0 && scroll.contentSize.height > scroll.bounds.height
            }
            let scroll = try #require(pane.scrollViews.first)
            for n in 0..<10 {
                let bottom = max(0, scroll.contentSize.height - scroll.bounds.height)
                let fraction = CGFloat(n % 5) / 4
                scroll.setContentOffset(CGPoint(x: 0, y: bottom * fraction), animated: false)
                if n < 4 {
                    holder.vm = sessionViewModel(
                        sessionID: sessionID,
                        items: Array(items.suffix(20 + (n + 1) * 25)),
                        totalCount: items.count,
                        loaded: false
                    )
                } else {
                    let seq = UInt64(items.count + 1)
                    items.append(.with {
                        $0.id = "e\(seq)"
                        $0.seq = seq
                        $0.agentMessage = .with {
                            $0.markdown = "Streaming reply \(n)\n\n" + String(repeating: "More text.\n\n", count: n % 5 + 1)
                        }
                    })
                    holder.vm = sessionViewModel(sessionID: sessionID, items: items, totalCount: items.count, loaded: true)
                }
                try await waitForDisplayFrames(2)
            }
            #expect(scroll.contentSize.height.isFinite && scroll.contentSize.height > scroll.bounds.height)
            let collection = try #require(scroll as? UICollectionView)
            let source = try #require(collection.dataSource as? UICollectionViewDiffableDataSource<Int, String>)
            // The seq fallback deliberately cannot match: this must find the
            // scheduled-run user row and position it at the viewport's top.
            pane.context.sessionStore.jumpToScheduledRun(sessionID, runID: "target-run", seq: 999_999)
            try await waitForLayout {
                guard let index = source.indexPath(for: "e81"),
                      let frame = collection.layoutAttributesForItem(at: index)?.frame
                else { return false }
                return abs(frame.minY - collection.contentOffset.y) < 1
            }
            let index = try #require(source.indexPath(for: "e81"))
            let frame = try #require(collection.layoutAttributesForItem(at: index)).frame
            #expect(abs(frame.minY - collection.contentOffset.y) < 1)
        }
    }

    /// A baseline for the recurring watchdog investigation, not a reproduction
    /// of the freeze. Include the rows that measure themselves (plan previews
    /// and Markdown tables), an open dock, and changes to the viewport. Moving
    /// UIScrollView here does not exercise touch tracking or deceleration.
    @Test(.timeLimit(.minutes(1)), arguments: [(DynamicTypeSize.large, ColorScheme.light), (.accessibility3, .dark)])
    func mixedRowsSettleAfterHistoryStreamingAndViewportChanges(size: DynamicTypeSize, scheme: ColorScheme) async throws {
        var items: [PBSessionTimelineItem] = (1...80).map { n in
            .with {
                $0.id = "m\(n)"
                $0.seq = UInt64(n)
                switch n % 4 {
                case 0:
                    $0.plan = .with {
                        $0.markdown = String(repeating: "A plan that wraps beyond the preview. ", count: n % 9 + 6)
                    }
                case 1:
                    $0.userMessage = .with { $0.text = "Message \(n)" }
                case 2:
                    $0.agentMessage = .with {
                        $0.markdown = "| Column | Value |\n| --- | --- |\n| A wrapping table cell with `code` | \(n) |\n\n"
                            + String(repeating: "A reply with **variable height**.\n\n", count: n % 7 + 1)
                    }
                default:
                    $0.toolCall = .with {
                        $0.callID = "call-\(n)"
                        $0.line = .with { $0.literal = "echo example" }
                        $0.status = .ok
                    }
                }
            }
        }
        // The open question dock also has a scroll body of its own.
        let questionDock = PBSessionDockView.with {
            $0.hasItem_p = true
            $0.kind = .question
            $0.itemID = "question"
            $0.title = .with { $0.literal = "Question" }
            $0.question = .with {
                $0.questionID = "question"
                $0.totalQuestions = 1
                $0.question = .with {
                    $0.questionText = String(repeating: "Choose an option. ", count: 30)
                    $0.header = "Option"
                }
            }
        }
        try await withPane(size: size, scheme: scheme, first: {
            sessionViewModel(sessionID: $0, items: Array(items.suffix(21)), totalCount: items.count, loaded: false, dock: questionDock)
        }) { pane in
            let (holder, sessionID, window) = (pane.holder, pane.sessionID, pane.window)
            try await waitForLayout {
                guard let scroll = pane.scrollViews.max(by: { $0.contentSize.height < $1.contentSize.height }) else { return false }
                return scroll.bounds.height > 0 && scroll.contentSize.height > scroll.bounds.height
            }
            let scroll = try #require(pane.scrollViews.max { $0.contentSize.height < $1.contentSize.height })
            for n in 0..<12 {
                let bottom = max(0, scroll.contentSize.height - scroll.bounds.height)
                scroll.setContentOffset(CGPoint(x: 0, y: bottom * CGFloat(n % 5) / 4), animated: false)
                if n < 4 {
                    holder.vm = sessionViewModel(
                        sessionID: sessionID,
                        items: Array(items.suffix(21 + (n + 1) * 15)),
                        totalCount: items.count,
                        loaded: false,
                        dock: questionDock
                    )
                } else {
                    // Grow the same last row: following must also work when IDs and
                    // row count stay unchanged, not just when new rows are appended.
                    if n == 4 {
                        items.append(.with {
                            $0.id = "m82"
                            $0.seq = 82
                            $0.agentMessage = .with { $0.markdown = "Streaming reply" }
                        })
                    }
                    items[items.count - 1].agentMessage.markdown += "\n\nMore streaming text with `code`."
                    holder.vm = sessionViewModel(sessionID: sessionID, items: items, totalCount: items.count, loaded: true, dock: questionDock)
                }
                if n.isMultiple(of: 4) {
                    window.frame.size = n.isMultiple(of: 8)
                        ? CGSize(width: 700, height: 390) : CGSize(width: 390, height: 844)
                }
                try await waitForDisplayFrames(2)
            }
            // With all external inputs stopped, size and position must settle across frames.
            var lastSize = CGSize.zero
            var lastOffset = CGPoint.zero
            var stableFrames = 0
            try await waitForLayout {
                let size = scroll.contentSize
                let offset = scroll.contentOffset
                if abs(size.height - lastSize.height) < 0.5 && abs(offset.y - lastOffset.y) < 0.5 {
                    stableFrames += 1
                } else {
                    stableFrames = 0
                }
                lastSize = size
                lastOffset = offset
                return stableFrames >= 3
            }
            #expect(scroll.contentSize.height.isFinite && scroll.contentSize.height > scroll.bounds.height)
        }
    }

    /// The next question, and the command its placeholder stood for, are each shown whole.
    @Test(arguments: [PBSessionDockKind.question, .approval])
    func whatComesNextInTheDockGetsItsOwnHeight(kind: PBSessionDockKind) async throws {
        func dock(_ step: Int32) -> PBSessionDockView {
            .with {
                $0.hasItem_p = true
                $0.kind = kind
                $0.itemID = "item"
                $0.foldKey = "item"
                if kind == .question {
                    $0.question = .with {
                        $0.questionID = "item"
                        $0.activeIndex = step
                        $0.question.options = (0...step * 3).map { n in .with { $0.label = "Option \(n)" } }
                    }
                } else {
                    $0.isSkeleton = step == 0
                    $0.approval = .with {
                        $0.approvalID = "item"
                        $0.body = step == 0 ? "" : String(repeating: "echo\n", count: 6)
                        $0.dockActions.bodyVersion = step == 0 ? "skeleton" : "read"
                    }
                }
            }
        }
        let items: [PBSessionTimelineItem] = [.with { $0.id = "m1"; $0.seq = 1; $0.userMessage.text = "Hello" }]
        try await withPane(first: {
            sessionViewModel(sessionID: $0, items: items, totalCount: 1, loaded: true, dock: dock(0))
        }) { pane in
            /// How tall the words are, once they all show.
            @MainActor func whole() -> CGFloat? {
                pane.dockWords.flatMap { abs($0.bounds.height - $0.contentSize.height) < 1 ? $0.bounds.height : nil }
            }
            try await waitForLayout { whole() != nil }
            let first = try #require(whole())
            pane.holder.vm.dock = dock(1)
            try await waitForLayout { whole().map { $0 > first + 40 } == true }
        }
    }

    /// Writing why not, in what a keyboard leaves of a small screen: the command gives up its room, not the box and the buttons.
    @Test func aLongCommandLeavesRoomForTheReason() async throws {
        let dock = PBSessionDockView.with {
            $0.hasItem_p = true
            $0.kind = .approval
            $0.itemID = "item"
            $0.foldKey = "item"
            // Being sent, the box takes no typing, so no keyboard comes up over the test.
            $0.command.busy = true
            $0.approval = .with {
                $0.approvalID = "item"
                $0.body = String(repeating: "echo\n", count: 40)
                $0.dockActions = .with { $0.bodyVersion = "read"; $0.showDenyForm = true }
            }
        }
        let items: [PBSessionTimelineItem] = [.with { $0.id = "m1"; $0.seq = 1; $0.userMessage.text = "Hello" }]
        try await withPane(height: 340, first: {
            sessionViewModel(sessionID: $0, items: items, totalCount: 1, loaded: true, dock: dock)
        }) { pane in
            try await waitForLayout { pane.dockWords != nil }
            try await waitForDisplayFrames(10)
            let words = try #require(pane.dockWords)
            let place = words.convert(words.bounds, to: pane.window)
            #expect(place.minY > 40 && place.maxY < 340 - 48 - 50, "\(place)")
        }
    }
}
