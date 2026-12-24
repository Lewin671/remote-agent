import RACore
import SwiftUI

private let waitingScrollSpaceID = "waitingScroll"
private let waitingEndID = "waitingEnd"

/// Whether a waiting item's words are taller than their place, and whether their end shows.
struct WaitingReading: Equatable {
    var overflows: Bool
    var atBottom: Bool
}

/// A waiting item on a page of its own: the card is as tall as it needs to be, up to the screen.
struct WaitingPageCard<Content: View, Actions: View>: View {
    private let head: WaitingCardHead
    private let onRead: ((WaitingReading) -> Void)?
    private let content: Content
    private let actions: (_ toEnd: @escaping () -> Void) -> Actions

    init(
        head: WaitingCardHead, onRead: ((WaitingReading) -> Void)? = nil,
        @ViewBuilder content: () -> Content, @ViewBuilder actions: @escaping (_ toEnd: @escaping () -> Void) -> Actions
    ) {
        self.head = head
        self.onRead = onRead
        self.content = content()
        self.actions = actions
    }

    var body: some View {
        WaitingCard {
            head.fixedSize(horizontal: false, vertical: true)
            WaitingBody(onRead: onRead) { content } actions: { actions($0) }
        }
        .padding(.horizontal, DS.Space.card).padding(.top, 8).padding(.bottom, 16)
        .readableColumn()
        .frame(maxHeight: .infinity, alignment: .top)
    }
}

/// What a waiting card holds under its head, in the dock and on its page: the words, which scroll when they do not fit,
/// and the buttons, which stay in view.
struct WaitingBody<Content: View, Actions: View>: View {
    private let most: CGFloat?
    private let resetID: String
    private let onRead: ((WaitingReading) -> Void)?
    private let content: Content
    private let actions: (_ toEnd: @escaping () -> Void) -> Actions
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    /// The words take what the head, the buttons and the screen leave them, up to `most`. They start at their top again when `resetID` changes.
    init(
        most: CGFloat? = nil, resetID: String = "", onRead: ((WaitingReading) -> Void)? = nil,
        @ViewBuilder content: () -> Content, @ViewBuilder actions: @escaping (_ toEnd: @escaping () -> Void) -> Actions
    ) {
        self.most = most
        self.resetID = resetID
        self.onRead = onRead
        self.content = content()
        self.actions = actions
    }

    var body: some View {
        ScrollViewReader { proxy in
            VStack(spacing: 0) {
                WaitingWords(most: most, onRead: onRead) { content }
                    .id(resetID)
                VStack(alignment: .leading, spacing: 0) {
                    actions { withAnimation(reduceMotion ? nil : Motion.enter()) { proxy.scrollTo(waitingEndID, anchor: .bottom) } }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.vertical, 4)
                .fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

private struct WaitingWords<Content: View>: View {
    private struct Look: Equatable {
        var reading: WaitingReading?
        var number: Int
    }

    let most: CGFloat?
    let onRead: ((WaitingReading) -> Void)?
    @ViewBuilder let content: Content
    @State private var last: WaitingReading?
    @State private var looks = 0

    var body: some View {
        FitHeight(most: most) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    VStack(alignment: .leading, spacing: 0) { content }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.top, 8).padding(.bottom, 6)
                    Color.clear.frame(height: 1).id(waitingEndID)
                }
                .onGeometryChange(for: Look.self) { [looks] g in
                    let shown = ChatDiagnosticRing.shared.measure(.dockBody) { g.bounds(of: .named(waitingScrollSpaceID)) }
                    return Look(
                        reading: shown.map {
                            WaitingReading(overflows: g.size.height > $0.height + 4, atBottom: $0.maxY >= g.size.height - 8)
                        },
                        number: looks
                    )
                } action: { look in
                    if let reading = look.reading { read(reading) }
                }
            }
            .coordinateSpace(.named(waitingScrollSpaceID))
            .scrollBounceBehavior(.basedOnSize)
            .scrollDismissesKeyboard(.interactively)
            .scrollEdgeFades()
        }
    }

    /// A reading counts once the next look says the same: SwiftUI leaves out a change that follows another in the same
    /// frame, and a page being pushed is laid out without its bars first, where a long command may fit.
    private func read(_ reading: WaitingReading) {
        if reading == last {
            onRead?(reading)
        } else {
            last = reading
            Task { looks += 1 }
        }
    }
}

/// As tall as what it holds, up to the room there is and `most`. It is worked out in the layout: a height read back
/// into the state is lost when what is shown changes in the same frame.
private struct FitHeight: Layout {
    let most: CGFloat?

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let whole = subviews.first?.sizeThatFits(ProposedViewSize(width: proposal.width, height: nil)) ?? .zero
        return CGSize(width: proposal.width ?? whole.width, height: min(whole.height, most ?? .infinity, proposal.height ?? .infinity))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        subviews.first?.place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
    }
}
