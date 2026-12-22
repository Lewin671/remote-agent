import RACore
// Pages (docs/design-system.md §6). Moving between them is the system's:
// a NavigationStack with its bar, its back button and the swipe from the
// edge, safe areas and keyboard avoidance as SwiftUI gives them. What the
// design adds is the surface (card, or soft for grouped settings pages),
// what the bar's middle says, and the large title of a first-level page.
// Every page is `paper`; grouped lists on it are `gbg` (design-system §2).
import SwiftUI

/// A page: `paper`. A grouped page (`gray`: settings and its pages, a computer, quotas, storage, a schedule) is `liftPage` with `lift` cards, and keeps a readable column on a wide screen.
struct Page<Content: View>: View {
    private let gray: Bool
    private let content: Content
    @Environment(\.sidebarCreate) private var sidebar

    init(gray: Bool = false, @ViewBuilder content: () -> Content) {
        self.gray = gray
        self.content = content()
    }

    var body: some View {
        Group {
            if gray { content.readableColumn() } else { content }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .environment(\.groupedSurface, gray)
        .background((gray ? DS.liftPage : sidebar != nil ? DS.sidebar : DS.paper).ignoresSafeArea())
        .tint(DS.blue)
    }
}

private struct GroupedSurfaceKey: EnvironmentKey { static let defaultValue = false }

extension EnvironmentValues {
    /// The page is made of grouped lists on `liftPage`: its cards are `lift` (white in the light theme), not `gbg`. A sheet over it has its own surface and says false again.
    var groupedSurface: Bool {
        get { self[GroupedSurfaceKey.self] }
        set { self[GroupedSurfaceKey.self] = newValue }
    }

    /// Drawn on a bottom sheet's grey: its cards are the raised white (`raised`), not `gbg` on `gbg`.
    @Entry var onSheetSurface = false
}

/// The ground of a card: `lift` on a page of grouped lists, `gbg` anywhere else.
struct CardGround<S: InsettableShape>: View {
    let shape: S
    @Environment(\.groupedSurface) private var grouped
    @Environment(\.onSheetSurface) private var onSheet
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        // On a wide screen a white card on the light page also has a hairline.
        shape.fill(grouped ? DS.lift : onSheet ? DS.raised : DS.gbg)
            .overlay { if grouped && width == .regular { shape.strokeBorder(DS.wideCardRim, lineWidth: 0.5) } }
    }
}

/// The middle of the navigation bar: the title on one line and an optional second line for status.
struct NavTitle: View {
    private let title: String
    private let subtitle: String?
    private let dot: Color?
    private let subtitleColor: Color

    init(_ title: String, subtitle: String? = nil, dot: Color? = nil, subtitleColor: Color? = nil) {
        self.title = title
        self.subtitle = subtitle
        self.dot = dot
        self.subtitleColor = subtitleColor ?? DS.ink2
    }

    var body: some View {
        VStack(spacing: 0) {
            // Always one line; a title that does not fit is cut (design-system §6).
            Text(title).font(.body.weight(.semibold)).ink(DS.ink).lineLimit(1)
            if let subtitle {
                HStack(spacing: 5) {
                    if let dot { Dot(dot) }
                    Text(subtitle).font(.footnote).ink(subtitleColor).lineLimit(1)
                }
            }
        }
        // The bar has one line's room at the largest sizes; the page below says the rest.
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }
}

/// ⋯ at the right of a navigation bar.
struct MoreButton: View {
    private let action: () -> Void

    init(action: @escaping () -> Void) {
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            SymbolImage("ellipsis", size: 22, color: DS.ink)
        }
        .accessibilityLabel(L10n.commonIosMore())
    }
}

extension View {
    /// The navigation bar of a pushed page: the title, an optional status line under it, and ⋯ when it has more actions.
    func navBar(
        _ title: String, subtitle: String? = nil, dot: Color? = nil,
        subtitleColor: Color? = nil, onMore: (() -> Void)? = nil
    ) -> some View {
        navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    NavTitle(title, subtitle: subtitle, dot: dot, subtitleColor: subtitleColor)
                }
                if let onMore {
                    ToolbarItem(placement: .topBarTrailing) { MoreButton(action: onMore) }
                }
            }
    }
}

/// A first-level page's title: 设置, 加入账户.
struct LargeTitle: View {
    private let text: String

    init(_ text: String) {
        self.text = text
    }

    var body: some View {
        Text(text).font(.largeTitle.bold()).ink(DS.ink).padding(.vertical, 3)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityAddTraits(.isHeader)
            .padding(.init(top: 6, leading: DS.Space.page, bottom: 4, trailing: 12))
    }
}
