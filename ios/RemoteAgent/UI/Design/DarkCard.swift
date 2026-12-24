// The dock card of what waits for you:
// `DS.dock` ground, radius 28 on phone (22 on wide), 0.5 pt specular rim and float shadow,
// 26 pt orange CLI icon circle in the header, `DS.code` command slot (radius 14 / 10),
// and 50 pt (36 pt wide) `DS.soft` / `DS.pri` capsule buttons.
import RACore
import RAProto
import SwiftUI

extension EnvironmentValues {
    /// Active session's CLI agent, used by dock headers (`26 pt` `DS.waitGradient` CLI circle).
    @Entry var sessionAgent: PBAgent = defaultAgent
}

struct WaitingCard<Content: View>: View {
    private let content: Content
    @Environment(\.horizontalSizeClass) private var width

    init(@ViewBuilder content: () -> Content) {
        self.content = content()
    }

    var body: some View {
        let wide = width == .regular
        let radius: CGFloat = wide ? 22 : DS.Radius.dock
        VStack(alignment: .leading, spacing: 0) { content }
            .padding(wide ? 12 : 14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .waitingCardGround(RoundedRectangle(cornerRadius: radius, style: .continuous))
    }
}

private struct WaitingGround<S: InsettableShape>: ViewModifier {
    let shape: S

    func body(content: Content) -> some View {
        content
            .background {
                shape.fill(DS.dock)
            }
            .floatShadow(in: shape)
            .specularRim(shape)
    }
}

extension View {
    /// The ground of the card that waits for you: `DS.dock`, 0.5 pt specular rim, and drop shadow.
    func waitingCardGround<S: InsettableShape>(_ shape: S) -> some View { modifier(WaitingGround(shape: shape)) }

    /// A card's words (head, note, question) sit 2 pt further in than its inner blocks.
    func cardText() -> some View { padding(.horizontal, 2) }
}

/// What an open dock item says after its type, in place of the summary.
struct DockNote: Equatable {
    var text = ""
    var urgent = false

    /// The note at the end of `first`, in its own colour when it is urgent.
    func after(_ first: String) -> Text {
        Text(first + (first.isEmpty || text.isEmpty ? "" : " · ")).foregroundStyle(DS.ink2)
            + Text(text).foregroundStyle(urgent ? DS.waitInk : DS.ink2)
    }
}

/// A card's head on its own page: 26 pt orange CLI circle, 16 pt (15 pt wide) semibold kind title, and `right`, under
/// the title when it does not fit beside it.
struct WaitingCardHead: View {
    let kind: String
    var right = ""
    var note = DockNote()
    @Environment(\.sessionAgent) private var sessionAgent
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        let type = HStack(spacing: 9) {
            TileCliCircle(agent: sessionAgent, tone: .waiting, size: 26, glyphSize: 15)
            Text(kind)
                .scaledFont(width == .regular ? 15 : 16, weight: .semibold, relativeTo: .headline)
                .foregroundStyle(DS.ink)
                .lineLimit(1)
        }
        let rest = note.after(right).font(.footnote)
        let hasRest = !right.isEmpty || !note.text.isEmpty
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 9) {
                type
                Spacer(minLength: 0)
                if hasRest { rest.lineLimit(1) }
            }
            VStack(alignment: .leading, spacing: 1) {
                type
                if hasRest { rest.padding(.leading, 35) }
            }
        }
        .cardText()
        .accessibilityElement(children: .combine)
    }
}

/// What went wrong with an answer: red words on the card itself, and at their end what to do about it.
struct CardNote: View {
    let text: String
    var action: String?
    var actionEnabled = true
    var onAction: () -> Void = {}

    var body: some View {
        HStack(spacing: 12) {
            Text(text).font(.footnote).ink(DS.red).frame(maxWidth: .infinity, alignment: .leading)
            if let action {
                // 44 to the finger, not to the eye: its air is the card's own.
                TextAction(action, style: .footnote, enabled: actionEnabled, alignment: .trailing, action: onAction).padding(.vertical, -8)
            }
        }
        .cardText()
    }
}

/// Command block inside an approval dock:
/// `DS.code` ground, radius 14 on phone (`10` on wide), mono `14 pt` (`13 pt` wide).
struct CommandBlock: View {
    private let text: String
    private let lines: Int?
    @Binding private var more: Int
    @Binding private var total: Int
    @State private var shown: CGFloat = 0
    @State private var whole: CGFloat = 0
    @State private var one: CGFloat = 0
    @State private var two: CGFloat = 0
    @Environment(\.horizontalSizeClass) private var width

    init(_ text: String, lines: Int? = nil, more: Binding<Int> = .constant(0), total: Binding<Int> = .constant(0)) {
        self.text = text
        self.lines = lines
        _more = more
        _total = total
    }

    var body: some View {
        let wide = width == .regular
        let radius: CGFloat = wide ? 10 : DS.Radius.command
        let held = lines.flatMap { n in one > 0 && two > one ? one + (two - one) * CGFloat(n - 1) : nil }
        line(text, wide: wide)
            .fixedSize(horizontal: false, vertical: true)
            .frame(maxHeight: held, alignment: .top)
            .clipped()
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { shown = $0; count() }
            .background {
                ZStack {
                    line(text, wide: wide).fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { whole = $0; count() }
                    line("x", wide: wide).fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { one = $0; count() }
                    line("x\nx", wide: wide).fixedSize(horizontal: false, vertical: true)
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { two = $0; count() }
                }
                .hidden()
                .accessibilityHidden(true)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, wide ? 10 : 11)
            .background(DS.code, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
    }

    private func count() {
        guard one > 0, two > one, whole > 0 else { return }
        let all = max(1, linesPast(0, whole: whole, one: one, two: two))
        let past = whole > shown + 0.5 ? max(0, all - (lines ?? all)) : 0
        if all != total { total = all }
        if past != more { more = past }
    }

    private func line(_ value: String, wide: Bool) -> some View {
        let size: CGFloat = wide ? 13 : 14
        return Text(value)
            .scaledFont(size, design: .monospaced, relativeTo: .subheadline)
            .lineSpacing(wide ? 3 : 4)
            .foregroundStyle(DS.ink)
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

/// A question's options: one list of `DS.soft`, radius 14 (10 on wide), a hairline between rows.
struct OptionGroup<Content: View>: View {
    private let content: Content
    @Environment(\.horizontalSizeClass) private var width

    init(@ViewBuilder content: () -> Content) { self.content = content() }

    var body: some View {
        VStack(spacing: 0) { content }
            .background(DS.soft)
            .clipShape(RoundedRectangle(cornerRadius: width == .regular ? 10 : DS.Radius.small, style: .continuous))
    }
}

/// The hairline above a row of an `OptionGroup` that follows another.
struct OptionDivider: View {
    var body: some View { Rectangle().fill(DS.hair).frame(height: 0.5).padding(.horizontal, 14).accessibilityHidden(true) }
}

/// The card's buttons: primary (`pri`/`priInk`) and secondary (`soft`/`ink`).
/// - Phone: full-width equal capsules, 50 pt tall.
/// - Wide (`horizontalSizeClass == .regular`): minWidth 132 pt capsules growing with text, 40 pt tall (`44 pt` hit target), right-aligned.
struct WaitingCardButtonStyle: ButtonStyle {
    var primary = false
    @Environment(\.isEnabled) private var enabled
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        let wide = width == .regular
        let shape = Capsule()
        Group {
            if wide {
                configuration.label
                    .scaledFont(14, weight: .semibold, relativeTo: .body)
                    .multilineTextAlignment(.center)
                    .foregroundStyle(primary ? DS.priInk : DS.ink)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 6)
                    .frame(minWidth: 132, minHeight: 40)
                    .background(primary ? DS.pri : DS.soft, in: shape)
                    .padding(.vertical, 2)
                    .frame(minHeight: DS.minHit)
                    .contentShape(Rectangle())
            } else {
                configuration.label
                    .scaledFont(17, weight: .semibold, relativeTo: .body)
                    .multilineTextAlignment(.center)
                    .foregroundStyle(primary ? DS.priInk : DS.ink)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, minHeight: 50)
                    .background(primary ? DS.pri : DS.soft, in: shape)
                    .contentShape(shape)
            }
        }
        .opacity(enabled ? (configuration.isPressed && reduceMotion ? 0.7 : 1) : 0.4)
        .scaleEffect(configuration.isPressed && !reduceMotion ? Motion.pressScale : 1)
        .animation(Motion.enter(Motion.fast), value: configuration.isPressed)
    }
}

/// Lays out docked waiting-card action buttons:
/// - Phone: stretches across the card width, falling back to a full-width stack when labels exceed one line.
/// - Wide: right-aligned capsules (`minWidth 132 × 40`, `44 pt` hit height) with primary rightmost, stacking vertically (still right-aligned) when one line does not fit.
struct DockActionsFlow<Content: View>: View {
    private let content: Content
    @Environment(\.horizontalSizeClass) private var width

    init(@ViewBuilder content: () -> Content) {
        self.content = content()
    }

    var body: some View {
        if width == .regular {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) {
                    Spacer(minLength: 0)
                    content
                }
                VStack(alignment: .trailing, spacing: 8) {
                    content
                }
                .frame(maxWidth: .infinity, alignment: .trailing)
            }
        } else {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { content }
                VStack(spacing: 8) { content }
            }
        }
    }
}

extension ButtonStyle where Self == WaitingCardButtonStyle {
    /// A button on the card; `primary` for 允许, 批准, 提交.
    static func waitingCard(primary: Bool = false) -> WaitingCardButtonStyle { WaitingCardButtonStyle(primary: primary) }
}
