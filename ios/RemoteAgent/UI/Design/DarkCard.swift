// The card of what waits for you (design-system §6 「终端卡」): the one thing
// on a page that floats, white in the light theme and a raised grey in the
// dark, never dark by itself. Its parts are here so that every place that
// shows an approval (the home page, the session's dock, the approval page)
// draws the same card: the shell, the head, the command block and the card's
// buttons. What a card says and does is its user's.
import SwiftUI

/// The card's shell: `floatCard`, a radius of 24, a 0.5 line, its own soft shadow. Blocks (the command, option rows,
/// buttons, a field) are 12 from its edge, which is concentric with the 24 corner; its words (`.cardText()`) are 4 further in.
struct WaitingCard<Content: View>: View {
    private let content: Content

    init(@ViewBuilder content: () -> Content) {
        self.content = content()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) { content }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .waitingCardGround(RoundedRectangle(cornerRadius: DS.Radius.darkCard, style: .continuous))
    }
}

private struct WaitingGround<S: InsettableShape>: ViewModifier {
    let shape: S
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let dark = scheme == .dark
        // The shadows belong to the card's own shape, not to what is drawn on it: a shadow on the whole view would give the command slot, the buttons and every word a shadow of their own.
        content
            .background {
                shape.fill(width == .regular ? DS.floatCardWide : DS.floatCard)
                    .shadow(color: .black.opacity(dark ? 0.45 : 0.09), radius: 15, y: 10)
                    .shadow(color: .black.opacity(dark ? 0 : 0.04), radius: 1, y: 1)
            }
            .overlay { shape.strokeBorder(DS.floatCardLine, lineWidth: 0.5) }
    }
}

extension View {
    /// The ground of the card that waits for you: its colour, line and shadow, in any shape (the card, its single-line capsule).
    func waitingCardGround<S: InsettableShape>(_ shape: S) -> some View { modifier(WaitingGround(shape: shape)) }

    /// A card's words (head, title, note, question) sit 4 further in than its blocks.
    func cardText() -> some View { padding(.horizontal, 4) }
}

/// The card's head: the orange dot, the type word in ink, and at the right the
/// time left, `ink2`, orange only in its last minute (`hot`). The two go one
/// under the other when they do not fit side by side.
struct WaitingCardHead: View {
    let kind: String
    var right = ""
    var hot = false

    var body: some View {
        let type = HStack(spacing: 6) {
            StatusMark(.waiting)
            Text(kind).fontWeight(.semibold).foregroundStyle(DS.ink).lineLimit(1)
        }
        let time = Text(right).foregroundStyle(hot ? DS.orangeInk : DS.ink2)
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 8) {
                type
                Spacer(minLength: 0)
                time.lineLimit(1)
            }
            VStack(alignment: .leading, spacing: 2) {
                type
                time
            }
        }
        .font(.footnote)
        .cardText()
        .accessibilityElement(children: .combine)
    }
}

/// What would run: `cmdSlot`, a radius of 12, mono 13, an orange ❯ before
/// the first line; it breaks anywhere and never widens the card. `lines`
/// holds it to that many whole lines as laid out; `total` is told how many
/// lines it takes and `more` how many of them are past `lines`, both
/// counted on the screen: one long command is one line to count and
/// several to draw. Both stay 0 until it is laid out.
struct CommandBlock: View {
    private let text: String
    private let lines: Int?
    @Binding private var more: Int
    @Binding private var total: Int
    @State private var shown: CGFloat = 0
    @State private var whole: CGFloat = 0
    @State private var one: CGFloat = 0
    @State private var two: CGFloat = 0

    init(_ text: String, lines: Int? = nil, more: Binding<Int> = .constant(0), total: Binding<Int> = .constant(0)) {
        self.text = text
        self.lines = lines
        _more = more
        _total = total
    }

    var body: some View {
        // Held by height to whole lines, never cut in the middle of one with an ellipsis.
        let held = lines.flatMap { n in one > 0 && two > one ? one + (two - one) * CGFloat(n - 1) : nil }
        line(text)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxHeight: held, alignment: .top)
            .clipped()
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { shown = $0; count() }
            .background {
                // The whole text, one line and two, at the same width: measured, not drawn.
                ZStack {
                    line(text).fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { whole = $0; count() }
                    line("x").fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { one = $0; count() }
                    line("x\nx").fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { two = $0; count() }
                }
                .hidden()
                .accessibilityHidden(true)
            }
            .padding(.horizontal, 14).padding(.vertical, 12)
            .background(DS.cmdSlot, in: RoundedRectangle(cornerRadius: DS.Radius.command, style: .continuous))
    }

    private func count() {
        guard one > 0, two > one, whole > 0 else { return }
        // One line is past none of them.
        let all = max(1, linesPast(0, whole: whole, one: one, two: two))
        let past = whole > shown + 0.5 ? max(0, all - (lines ?? all)) : 0
        if all != total { total = all }
        if past != more { more = past }
    }

    private func line(_ text: String) -> some View {
        Text("\(Text("❯ ").foregroundStyle(DS.ink3))\(Text(text).foregroundStyle(DS.ink))")
            .font(.footnote.monospaced())
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// How many lines of a block `whole` tall lie past the first `lines`, where
/// the same block is `one` tall with one line and `two` with two.
func linesPast(_ lines: Int, whole: CGFloat, one: CGFloat, two: CGFloat) -> Int {
    let step = two - one
    guard step > 0, whole > one else { return 0 }
    return max(0, Int(((whole - one) / step).rounded()) + 1 - lines)
}

/// A question's options on the card: one list of `fill`, radius 12, a hairline between rows, not loose blocks.
struct OptionGroup<Content: View>: View {
    private let content: Content

    init(@ViewBuilder content: () -> Content) { self.content = content() }

    var body: some View {
        VStack(spacing: 0) { content }
            .background(DS.fill)
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous))
    }
}

/// The hairline above a row of an `OptionGroup` that follows another.
struct OptionDivider: View {
    var body: some View { Rectangle().fill(DS.sep).frame(height: 0.5).accessibilityHidden(true) }
}

/// The card's buttons: the screen's main button (`btn`) and the second one (`fill2`), as everywhere,
/// rounded rectangles of radius 12 (concentric with the card's 24), 48 tall; disabled, 40 %.
struct WaitingCardButtonStyle: ButtonStyle {
    var primary = false
    @Environment(\.isEnabled) private var enabled

    private let shape = RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous)

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.headline)
            .multilineTextAlignment(.center)
            .foregroundStyle(primary ? DS.btnFg : DS.ink)
            .padding(.horizontal, 14).padding(.vertical, 6)
            .frame(maxWidth: .infinity, minHeight: 48)
            .background(primary ? DS.btn : DS.fill2, in: shape)
            .contentShape(shape)
            .opacity(enabled ? (configuration.isPressed ? 0.7 : 1) : 0.4)
    }
}

extension ButtonStyle where Self == WaitingCardButtonStyle {
    /// A button on the card; `primary` for 允许, 批准, 提交.
    static func waitingCard(primary: Bool = false) -> WaitingCardButtonStyle { WaitingCardButtonStyle(primary: primary) }
}
