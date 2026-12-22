// Glass (design-system §4 「材质」): small pieces that float over the
// content, never a whole bar or screen. From iOS 26 they are the system's
// Liquid Glass, which takes care of Reduce Transparency, Increase Contrast
// and its own motion. Before it they are a system material with the
// design's thin line and shadow, opaque (`gbg`) when the system asks for
// less transparency.
//
// The edges of a page fade as content slides under what floats there: from
// iOS 26 that is the system's scroll edge effect under a `safeAreaBar`,
// before it a gradient of the page's colour.
//
// `-legacyGlass` (debug builds) draws the pre-26 look on a newer system, so
// that it can be looked at on the simulators there are.
import SwiftUI

enum Glass {
    /// Whether the system's Liquid Glass is used.
    static var system: Bool {
        #if DEBUG
        if ProcessInfo.processInfo.arguments.contains("-legacyGlass") { return false }
        #endif
        if #available(iOS 26, *) { return true }
        return false
    }
}

private struct GlassSurface<S: InsettableShape>: ViewModifier {
    let shape: S
    let interactive: Bool
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        if #available(iOS 26, *), Glass.system {
            content.glassEffect(interactive ? .regular.interactive() : .regular, in: shape)
        } else {
            content
                .background {
                    if opaque { shape.fill(DS.gbg) } else { shape.fill(.regularMaterial) }
                }
                .overlay { shape.strokeBorder(scheme == .dark ? Color.white.opacity(0.13) : Color.black.opacity(0.07), lineWidth: 0.5) }
                .compositingGroup()
                .shadow(color: .black.opacity(scheme == .dark ? 0.5 : 0.12), radius: 12, y: 6)
        }
    }
}

extension View {
    /// Puts the view on a small piece of glass of `shape`. `interactive`: it answers a touch, as a button.
    func glass<S: InsettableShape>(_ shape: S, interactive: Bool = true) -> some View {
        modifier(GlassSurface(shape: shape, interactive: interactive))
    }

    /// Floats `bar` over the top or bottom edge of the page, with the content sliding under it and fading out there.
    /// `ground`: the colour the page fades into at that edge: the page's, or the wide sidebar's own.
    func floatingBar<Bar: View>(_ edge: VerticalEdge, ground: Color = DS.paper, @ViewBuilder bar: () -> Bar) -> some View {
        modifier(FloatingBar(edge: edge, ground: ground, bar: bar()))
    }
}

private struct FloatingBar<Bar: View>: ViewModifier {
    let edge: VerticalEdge
    let ground: Color
    let bar: Bar

    func body(content: Content) -> some View {
        if #available(iOS 26, *), Glass.system {
            if edge == .bottom {
                // The system's blur would show the lines under the bar half read; the bottom of the page is the page's colour (§4 材质), as before iOS 26.
                content.scrollEdgeEffectHidden(true, for: .bottom)
                    .safeAreaBar(edge: edge, spacing: 0) { bar.background { EdgeFade(edge: edge, ground: ground) } }
            } else {
                content.safeAreaBar(edge: edge, spacing: 0) { bar }
            }
        } else {
            content.safeAreaInset(edge: edge, spacing: 0) {
                bar.background { EdgeFade(edge: edge, ground: ground) }
            }
        }
    }
}

/// The page's colour, solid at the screen's edge and gone a little past what floats there.
struct EdgeFade: View {
    let edge: VerticalEdge
    var ground: Color = DS.paper
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        let top = edge == .top
        let dark = scheme == .dark
        let stops: [Gradient.Stop] = if top {
            [
                .init(color: ground.opacity(0.76), location: 0),
                .init(color: ground.opacity(0.36), location: 0.52),
                .init(color: ground.opacity(0), location: 1),
            ]
        } else {
            [
                .init(color: ground, location: 0),
                .init(color: ground, location: 0.32),
                .init(color: ground.opacity(0.99), location: 0.42),
                .init(color: ground.opacity(dark ? 0.95 : 0.94), location: 0.54),
                .init(color: ground.opacity(dark ? 0.72 : 0.68), location: 0.70),
                .init(color: ground.opacity(0), location: 1),
            ]
        }
        LinearGradient(stops: stops, startPoint: top ? .top : .bottom, endPoint: top ? .bottom : .top)
            .padding(top ? .bottom : .top, -20)
            .ignoresSafeArea(edges: top ? .top : .bottom)
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }
}

/// Glass pieces drawn side by side, which from iOS 26 the system lets merge and morph as one.
struct GlassGroup<Content: View>: View {
    private let spacing: CGFloat
    private let content: Content

    init(spacing: CGFloat = 8, @ViewBuilder content: () -> Content) {
        self.spacing = spacing
        self.content = content()
    }

    var body: some View {
        if #available(iOS 26, *), Glass.system {
            GlassEffectContainer(spacing: spacing) { content }
        } else {
            content
        }
    }
}

/// A round glass button of 44 with an SF Symbol: back, ⋯, the gear (design-system §4). Its label is what VoiceOver says.
struct GlassIconButton: View {
    private let symbol: String
    private let label: String
    private let action: () -> Void
    @ScaledMetric(relativeTo: .title3) private var side: CGFloat = DS.minHit

    init(_ symbol: String, label: String, action: @escaping () -> Void) {
        self.symbol = symbol
        self.label = label
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.title3)
                .foregroundStyle(DS.ink)
                .frame(width: side, height: side)
                .contentShape(Circle())
        }
        .buttonStyle(GlassPressStyle())
        .glass(Circle())
        .accessibilityLabel(label)
    }
}

/// How a piece of glass answers a touch before iOS 26 (Liquid Glass answers by itself): it dims a little.
struct GlassPressStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.opacity(configuration.isPressed && !Glass.system ? 0.6 : 1)
    }
}
