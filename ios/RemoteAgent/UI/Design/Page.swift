import RACore
import SwiftUI

extension EnvironmentValues {
    /// True inside a wide window that already draws a single `Wall(.wide)` at the window root.
    @Entry var hasWindowWall = false

    /// True when this destination is pushed above the root detail destination on a wide split view,
    /// so it brings its own window-aligned `Wall(.wide)` during push/pop transitions without overlapping text.
    @Entry var isPushedOverDetailRoot = false

    /// True on a grouped settings/detail page so wide layouts keep a centred readable column.
    var groupedSurface: Bool {
        get { self[GroupedSurfaceKey.self] }
        set { self[GroupedSurfaceKey.self] = newValue }
    }

    /// Drawn on a bottom sheet (`DS.sheet`): grouped cards inside it use `DS.group`.
    @Entry var onSheetSurface = false

    /// Drawn on the sidebar or a popover, which in the light are as white as a card: a card inside it uses `DS.code`.
    @Entry var onWhiteSurface = false
}

private struct GroupedSurfaceKey: EnvironmentKey { static let defaultValue = false }

/// Draws the appropriate wall for a screen:
/// - Phone: opaque `Wall(kind)` edge-to-edge so pushed pages never show underlying text during transitions.
/// - Wide (`horizontalSizeClass == .regular`): transparent on the sidebar/detail root where `MainView`
///   already draws `Wall(.wide)` once across the window; window-aligned `Wall(.wide)` when pushed deeper
///   or when outside `MainView` (e.g. onboarding).
struct PageWall: View {
    let kind: WallKind
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.hasWindowWall) private var hasWindowWall
    @Environment(\.isPushedOverDetailRoot) private var isPushedOverDetailRoot
    @Environment(\.sidebarCreate) private var sidebar

    var body: some View {
        if sidebar != nil {
            Color.clear
        } else if width == .regular {
            if !hasWindowWall {
                Wall(.wide)
            } else if isPushedOverDetailRoot {
                Wall(.wide, windowAligned: true)
            } else {
                Color.clear
            }
        } else {
            Wall(kind)
        }
    }
}

/// Clears UIKit's default opaque `systemBackground` on the enclosing `UIHostingController` and
/// `UINavigationController` views so a wide window's single `Wall(.wide)` shows through without
/// black or white system background blocks.
struct ClearNavigationBackground: UIViewRepresentable {
    func makeUIView(context: Context) -> ClearContainerProbeView {
        ClearContainerProbeView()
    }

    func updateUIView(_ uiView: ClearContainerProbeView, context: Context) {
        uiView.clearAncestors()
    }
}

final class ClearContainerProbeView: UIView {
    override init(frame: CGRect) {
        super.init(frame: frame)
        isHidden = true
        isUserInteractionEnabled = false
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError()
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        clearAncestors()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        clearAncestors()
    }

    func clearAncestors() {
        var responder: UIResponder? = self
        while let current = responder {
            if let vc = current as? UIViewController {
                vc.view.isOpaque = false
                vc.view.backgroundColor = .clear
                if let nav = vc.navigationController {
                    nav.view.isOpaque = false
                    nav.view.backgroundColor = .clear
                    break
                }
            }
            responder = current.next
        }
    }
}

/// Standard screen container: hides default system scroll/list/bar backgrounds, lays content over `PageWall`,
/// and applies `DS.link` tint. `gray` marks grouped settings/detail pages that keep a centred column on wide screens.
struct Page<Content: View>: View {
    private let wall: WallKind
    private let gray: Bool
    private let content: Content

    init(wall: WallKind = .read, gray: Bool = false, @ViewBuilder content: () -> Content) {
        self.wall = wall
        self.gray = gray
        self.content = content()
    }

    var body: some View {
        let _ = DS.palette
        Group {
            if gray { content.readableColumn() } else { content }
        }
        .scrollContentBackground(.hidden)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .environment(\.groupedSurface, gray)
        .background { PageWall(kind: wall) }
        .toolbarBackground(.hidden, for: .navigationBar)
        .tint(DS.link)
    }
}

/// The ground of a grouped card: `DS.group` inside a bottom sheet, `DS.code` on the sidebar and popovers,
/// `DS.card` with a 0.5 pt specular rim on a page.
struct CardGround<S: InsettableShape>: View {
    let shape: S
    @Environment(\.onSheetSurface) private var onSheet
    @Environment(\.onWhiteSurface) private var onWhite

    var body: some View {
        if onSheet {
            shape.fill(DS.group)
        } else if onWhite {
            shape.fill(DS.code)
        } else {
            shape.fill(DS.card)
                .specularRim(shape)
        }
    }
}

/// The surface of a card standing on a page, for one that is not a `GroupCard`.
struct PageCardGround: View {
    @Environment(\.horizontalSizeClass) private var width

    var body: some View { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.page(width), style: .continuous)) }
}

/// The middle of the navigation bar: the title on one line and an optional second line for status.
struct NavTitle: View {
    private let title: String
    private let subtitle: String?
    private let dot: Color?

    init(_ title: String, subtitle: String? = nil, dot: Color? = nil) {
        self.title = title
        self.subtitle = subtitle
        self.dot = dot
    }

    var body: some View {
        VStack(spacing: 0) {
            Text(title).font(.body.weight(.semibold)).ink(DS.ink).lineLimit(1)
            if let subtitle {
                HStack(spacing: 5) {
                    if let dot { Dot(dot) }
                    Text(subtitle).font(.footnote).ink(DS.ink2).lineLimit(1)
                }
            }
        }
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
    /// The navigation bar of a pushed page: transparent background over the wall, centred title/subtitle, and optional ⋯.
    func navBar(
        _ title: String, subtitle: String? = nil, dot: Color? = nil,
        onMore: (() -> Void)? = nil
    ) -> some View {
        navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbarBackground(.hidden, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    NavTitle(title, subtitle: subtitle, dot: dot)
                }
                if let onMore {
                    ToolbarItem(placement: .topBarTrailing) { MoreButton(action: onMore) }
                }
            }
    }
}

extension View {
    /// The large heading a page's scrolling content starts with. `gone` is true while it is out of sight under the bar.
    func pageHeading(gone: Binding<Bool>) -> some View {
        onGeometryChange(for: Bool.self) { $0.frame(in: .scrollView(axis: .vertical)).maxY <= 0 } action: { gone.wrappedValue = $0 }
    }
}

/// The name in the bar over a `pageHeading`: there once the heading has gone, so that the page is not named twice.
struct BarTitle: View {
    let title: String
    let shown: Bool

    var body: some View {
        NavTitle(title)
            .opacity(shown ? 1 : 0)
            .animation(Motion.enter(Motion.fast), value: shown)
            .accessibilityHidden(!shown)
    }
}

/// A first-level page's title (33 / 700, 24 pt leading on phone): 设置, 定时, 加入账户.
struct LargeTitle: View {
    private let text: String

    init(_ text: String) {
        self.text = text
    }

    var body: some View {
        Text(text)
            .scaledFont(33, weight: .bold, relativeTo: .largeTitle)
            .ink(DS.ink)
            .padding(.vertical, 3)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityAddTraits(.isHeader)
            .padding(.init(top: 6, leading: DS.Space.page, bottom: 4, trailing: 16))
    }
}

/// Shared phone top-bar header for the two main tabs (会话 and 定时) so switching tabs keeps the title
/// and 44 pt gear button at identical coordinates (`24 pt` leading, `16 pt` trailing aligned with tile right edge).
struct MainTabHeader: View {
    let heading: String
    var titleInteractive = false
    var titleAccessibilityHint: String? = nil
    var titleIdentifier: String? = nil
    var onTapTitle: () -> Void = {}
    var subline: String = ""
    var subtitleIdentifier: String? = nil
    var showOfflineIcon = false
    var showDetailsAction = false
    var onDetails: () -> Void = {}
    var trailingActionTitle: String? = nil
    var onTrailingAction: () -> Void = {}
    var settingsIdentifier: String = "settings-button"
    var onSettings: () -> Void

    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let hasSubtitleRow = !subline.isEmpty || showDetailsAction || trailingActionTitle != nil
        VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .center, spacing: 12) {
                if titleInteractive {
                    Button(action: onTapTitle) {
                        HStack(alignment: .center, spacing: 6) {
                            Text(heading)
                                .scaledFont(33, weight: .bold, relativeTo: .largeTitle)
                                .foregroundStyle(DS.ink)
                                .multilineTextAlignment(.leading)
                            Image(systemName: "chevron.down")
                                .scaledFont(16, weight: .bold, relativeTo: .headline)
                                .foregroundStyle(DS.ink)
                        }
                        .frame(minHeight: DS.minHit, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(PressScale())
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(heading)
                    .accessibilityHint(titleAccessibilityHint ?? "")
                    .accessibilityAddTraits([.isHeader, .isButton])
                    .modifier(OptionalAccessibilityIdentifier(id: titleIdentifier))
                } else {
                    Text(heading)
                        .scaledFont(33, weight: .bold, relativeTo: .largeTitle)
                        .foregroundStyle(DS.ink)
                        .frame(minHeight: DS.minHit, alignment: .leading)
                        .accessibilityAddTraits(.isHeader)
                        .modifier(OptionalAccessibilityIdentifier(id: titleIdentifier))
                }

                Spacer(minLength: 8)

                GlassIconButton(symbol: "gearshape", label: L10n.commonSettings(), action: onSettings)
                    .accessibilityIdentifier(settingsIdentifier)
            }

            if hasSubtitleRow {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if showOfflineIcon {
                        Image(systemName: "icloud.slash")
                            .scaledFont(13.5, weight: .medium, relativeTo: .subheadline)
                            .foregroundStyle(DS.ink2)
                            .accessibilityHidden(true)
                    }
                    if !subline.isEmpty {
                        Text(subline)
                            .scaledFont(16, relativeTo: .body)
                            .foregroundStyle(DS.ink.opacity(0.92))
                            .lineLimit(typeSize.isAccessibilitySize ? 3 : 2)
                            .fixedSize(horizontal: false, vertical: true)
                            .modifier(OptionalAccessibilityIdentifier(id: subtitleIdentifier))
                    }
                    if showDetailsAction {
                        Button(action: onDetails) {
                            Text(L10n.commonDetails())
                                .scaledFont(16, weight: .semibold, relativeTo: .body)
                                .foregroundStyle(DS.link)
                                .lineLimit(1)
                                .fixedSize()
                                .frame(minWidth: DS.minHit, minHeight: DS.minHit, alignment: .leading)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(PressStyle())
                        .padding(.vertical, -11)
                    }
                    if let trailingActionTitle {
                        Spacer(minLength: 8)
                        Button(action: onTrailingAction) {
                            Text(trailingActionTitle)
                                .scaledFont(15, weight: .semibold, relativeTo: .subheadline)
                                .foregroundStyle(DS.link)
                                .lineLimit(1)
                                .fixedSize()
                                .frame(minWidth: DS.minHit, minHeight: DS.minHit, alignment: .trailing)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(PressStyle())
                        .padding(.vertical, -11)
                    }
                }
                .frame(maxWidth: .infinity, minHeight: 22, alignment: .leading)
            }
        }
        .padding(.leading, DS.Space.page)
        .padding(.trailing, DS.Space.card)
        .padding(.top, 6)
        .padding(.bottom, 12)
    }
}

private struct OptionalAccessibilityIdentifier: ViewModifier {
    let id: String?
    func body(content: Content) -> some View {
        if let id, !id.isEmpty {
            content.accessibilityIdentifier(id)
        } else {
            content
        }
    }
}
