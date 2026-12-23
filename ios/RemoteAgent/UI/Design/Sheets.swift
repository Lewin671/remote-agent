import RACore
// Bottom sheets (docs/design-system.md §6): the system's sheet, with its
// grabber, swipe to dismiss and detents, on the theme's card with the top
// corners of r-lg. A sheet is as tall as what it holds unless told
// otherwise, as Android's are, and scrolls once that is more than the
// screen.
import SwiftUI

enum SheetSize: Sendable {
    /// As tall as its content, up to the whole screen.
    case fit
    /// Half the screen, and the whole of it when pulled up.
    case mediumOrLarge
    /// The whole screen.
    case large
}

/// Content that lays out its own scroll and keeps its head and foot in place (the folder picker) says so
/// with `sheetPinned()`: the sheet is then the whole screen and does not scroll its content.
private struct SheetPinnedKey: PreferenceKey {
    static let defaultValue = false
    static func reduce(value: inout Bool, nextValue: () -> Bool) { value = value || nextValue() }
}

extension View {
    func sheetPinned() -> some View { preference(key: SheetPinnedKey.self, value: true) }
}

/// The container of a `kitSheet`. It scrolls its content, so the content must have a height of its own: a
/// `NavigationStack` or a `List` in here has none, and the sheet comes up blank. One that needs either is
/// shown with the system's `sheet`.
struct SheetBody<Content: View>: View {
    let size: SheetSize
    let content: Content
    @State private var height: CGFloat = 0
    @State private var pinned = false

    private var detents: Set<PresentationDetent> {
        if pinned { return [.large] }
        switch size {
        // Before the first layout the height is not known; a height that fits nothing would flash.
        case .fit: return height > 0 ? [.height(height)] : [.medium]
        case .mediumOrLarge: return [.medium, .large]
        case .large: return [.large]
        }
    }

    // The grabber sits in the first 26 pt.
    private let insets = EdgeInsets(top: 26, leading: 16, bottom: 24, trailing: 16)

    var body: some View {
        // One structure whether pinned or not, so what the content keeps in @State survives the change.
        GeometryReader { screen in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) { content }
                    .frame(maxWidth: .infinity, maxHeight: pinned ? screen.size.height - insets.top - insets.bottom : nil, alignment: .topLeading)
                    .padding(insets)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { if !pinned { height = $0 } }
            }
            .scrollBounceBehavior(.basedOnSize)
            .scrollDisabled(pinned)
            .modifier(SheetTopFade())
        }
        .onPreferenceChange(SheetPinnedKey.self) { pinned = $0 }
        .presentationDetents(detents)
        .sheetSurface()
        .tint(DS.link)
    }
}

/// What scrolls up in a sheet fades out under the grabber instead of running through it. Before iOS 18 it does not fade.
private struct SheetTopFade: ViewModifier {
    private static let depth: CGFloat = 32
    @State private var scrolled: CGFloat = 0

    func body(content: Content) -> some View {
        if #available(iOS 18, *) {
            content
                .onScrollGeometryChange(for: CGFloat.self) { min(max($0.contentOffset.y + $0.contentInsets.top, 0), Self.depth) } action: { _, y in scrolled = y }
                .mask {
                    VStack(spacing: 0) {
                        ScrollEdgeFadeCurve.gradient(from: .bottom, to: .top, progress: scrolled / Self.depth).frame(height: Self.depth)
                        Rectangle()
                    }
                    .ignoresSafeArea()
                }
        } else {
            content
        }
    }
}

extension View {
    /// A bottom sheet over this view. Start its content with a `SheetHead`.
    func kitSheet<Content: View>(isPresented: Binding<Bool>, size: SheetSize = .fit, onDismiss: (() -> Void)? = nil, @ViewBuilder content: @escaping () -> Content) -> some View {
        sheet(isPresented: isPresented, onDismiss: onDismiss) { SheetBody(size: size, content: content()) }
    }

    /// A bottom sheet shown while `item` is set, built from it.
    func kitSheet<Item: Identifiable, Content: View>(item: Binding<Item?>, size: SheetSize = .fit, onDismiss: (() -> Void)? = nil, @ViewBuilder content: @escaping (Item) -> Content) -> some View {
        sheet(item: item, onDismiss: onDismiss) { SheetBody(size: size, content: content($0)) }
    }
}

/// The title row of a bottom sheet: 17, with 完成 or 取消 at the right only
/// when the sheet has something to confirm, and a way back when it is a
/// second step. The title starts where the sheet's labels and notes do, 8 in from its cards.
struct SheetHead: View {
    private let title: String
    private let action: String?
    private let actionEnabled: Bool
    private let onAction: (() -> Void)?
    private let onBack: (() -> Void)?

    init(_ title: String, action: String? = nil, actionEnabled: Bool = true, onAction: (() -> Void)? = nil, onBack: (() -> Void)? = nil) {
        self.title = title
        self.action = action
        self.actionEnabled = actionEnabled
        self.onAction = onAction
        self.onBack = onBack
    }

    var body: some View {
        HStack(spacing: 10) {
            if let onBack {
                Button(action: onBack) {
                    SymbolImage("chevron.left", size: 22, color: DS.link).hitTarget(minWidth: 28, alignment: .leading)
                }
                .buttonStyle(PressStyle())
                .accessibilityLabel(L10n.commonBack())
            }
            Text(title).font(.headline).ink(DS.ink).frame(maxWidth: .infinity, alignment: .leading).accessibilityAddTraits(.isHeader)
            // As wide as its words: 完成 and 取消 fit in 44 pt, 以后再说 does not.
            if let action, let onAction { TextAction(action, style: .body, enabled: actionEnabled, alignment: .center, action: onAction) }
        }
        .frame(minHeight: action != nil || onBack != nil ? DS.minHit : nil)
        .padding(.leading, onBack == nil ? DS.Space.sheetText : 0)
        .padding(.bottom, 10)
    }
}


extension EnvironmentValues {
    /// A row is inside a `SheetGroup`: it keeps 16 from the card's edge and draws no line of its own.
    @Entry var inSheetGroup = false
}

/// A list of choices in a bottom sheet (design-system §6 「弹层与对话框」): a white (`raised`) card of radius 18 on the sheet's grey, a hairline between rows.
struct SheetGroup<Content: View>: View {
    private let content: Content
    private let inset: CGFloat

    /// `inset`: what the card keeps from its edge for the rows. A `ListItem` has 2 of its own, which makes 16; a
    /// `GRow` has all 16, so its group takes 0.
    init(inset: CGFloat = 14, @ViewBuilder content: () -> Content) {
        self.inset = inset
        self.content = content()
    }

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)
        VStack(spacing: 0) { content }
            .environment(\.inSheetGroup, true)
            .padding(.horizontal, inset)
            .background(DS.group, in: shape)
            .specularRim(shape)
            .padding(.bottom, 12)
    }
}

/// A row of a `SheetGroup(inset: 0)` that holds a control of the system's (a date, a menu, a number): as tall and as
/// far from the card's edges as a `GRow`.
struct SheetField<Control: View>: View {
    @ViewBuilder let control: Control

    var body: some View {
        control
            .font(.body).foregroundStyle(DS.ink)
            .padding(.horizontal, 16).padding(.vertical, 8)
            .frame(minHeight: 54)
    }
}
