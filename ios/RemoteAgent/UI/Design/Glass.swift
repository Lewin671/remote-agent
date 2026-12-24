// Glass surfaces: blur belongs only to small floating pieces
// (bottom bar capsule, new task pill, round icon buttons, floating terminal keybar).
// - When Reduce Transparency is enabled, `glass` switches to opaque `DS.pop`
//   with no blur on all OS versions.
// - On iOS 26+, system Liquid Glass tinted to match the active palette's `glass` surface.
// - Before iOS 26 (or with `-legacyGlass`), `DS.glass` over `.ultraThinMaterial`
//   with the 0.5 pt directional specular rim and drop shadow.
//
// Scrolling content passing behind a floating bar fades out to transparent via
// an alpha mask (`FloatingEdgeMask`), exposing the gradient `Wall` behind it
// with zero solid-colour seam.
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

    /// Resolves the solid fallback colour when Reduce Transparency is active (`DS.pop`),
    /// or the palette's translucent `DS.glass` otherwise.
    static func surfaceColor(reduceTransparency: Bool) -> Color {
        reduceTransparency ? DS.pop : DS.glass
    }

    /// Opaque-hue tint fed to iOS 26 Liquid Glass so the system material carries the
    /// active palette's hue and lightness rather than neutral system grey.
    static func systemTint(dark: Bool) -> Color {
        let tok = DS.tokens(dark: dark)
        return dark ? tok.dock.opacity(0.76) : Color.white.opacity(0.72)
    }
}

private struct GlassSurface<S: InsettableShape>: ViewModifier {
    let shape: S
    let interactive: Bool
    let shadowed: Bool
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let _ = DS.palette
        if opaque {
            content
                .background { shape.fill(DS.pop) }
                .overlay { shape.strokeBorder(DS.hair, lineWidth: 0.5) }
                .modifier(OptionalFloatShadow(shape: shape, on: shadowed, outsideOnly: false))
        } else if #available(iOS 26, *), Glass.system {
            let tint = Glass.systemTint(dark: scheme == .dark)
            let base: SwiftUI.Glass = interactive ? .regular.tint(tint).interactive() : .regular.tint(tint)
            content.glassEffect(base, in: shape)
        } else {
            content
                .background {
                    shape.fill(.ultraThinMaterial)
                        .overlay { shape.fill(DS.glass) }
                }
                .specularRim(shape)
                .modifier(OptionalFloatShadow(shape: shape, on: shadowed, outsideOnly: true))
        }
    }
}

private struct OptionalFloatShadow<S: InsettableShape>: ViewModifier {
    let shape: S
    let on: Bool
    let outsideOnly: Bool
    func body(content: Content) -> some View {
        if on { content.floatShadow(in: shape, outsideOnly: outsideOnly) } else { content }
    }
}

extension View {
    /// Puts the view on a small piece of glass of `shape`. `interactive`: it answers a touch, as a button.
    func glass<S: InsettableShape>(_ shape: S, interactive: Bool = true, shadowed: Bool = true) -> some View {
        modifier(GlassSurface(shape: shape, interactive: interactive, shadowed: shadowed))
    }

    /// Floats `bar` over the top or bottom edge of the scrolling content, masking `self` to fade to transparent
    /// where content passes behind `bar` so the gradient wall underneath shows with no seam.
    func floatingBar<Bar: View>(_ edge: VerticalEdge, depth: CGFloat = 28, @ViewBuilder bar: () -> Bar) -> some View {
        modifier(FloatingBar(edge: edge, depth: depth, bar: bar()))
    }

    /// Alpha-masks the top or bottom edge of a scrolling view where it passes under a safe-area inset bar or dock.
    func edgeFadeMask(_ edge: VerticalEdge, depth: CGFloat = 28) -> some View {
        mask { FloatingEdgeMask(edge: edge, depth: depth) }
    }

    /// The scroll view a page is made of. What passes behind the navigation bar's buttons and the status bar fades
    /// out into the wall, as under the home page's header; `pinned` stays under the bar while the rest scrolls.
    func pageScroll<Pinned: View>(@ViewBuilder pinned: () -> Pinned) -> some View {
        modifier(PageScroll(pinned: pinned()))
    }

    func pageScroll() -> some View { pageScroll { EmptyView() } }
}

private struct PageScroll<Pinned: View>: ViewModifier {
    let pinned: Pinned

    func body(content: Content) -> some View {
        Group {
            // From iOS 26 the system draws an effect of its own there, which shows as a band with a line under it.
            if #available(iOS 26, *) { content.scrollEdgeEffectHidden(true, for: .top) } else { content }
        }
        .edgeFadeMask(.top, depth: ScrollEdgeFadeCurve.minDepth)
        // The stack keeps an inset with nothing in it at no height; on its own it would take the whole page.
        .safeAreaInset(edge: .top, spacing: 0) { VStack(spacing: 0) { pinned } }
    }
}

private struct FloatingBar<Bar: View>: ViewModifier {
    let edge: VerticalEdge
    let depth: CGFloat
    let bar: Bar

    func body(content: Content) -> some View {
        content
            .edgeFadeMask(edge, depth: depth)
            .safeAreaInset(edge: edge, spacing: 0) { VStack(spacing: 0) { bar } }
    }
}

/// Alpha mask aligned to the safe-area boundary created by `.safeAreaInset`:
/// 100% opaque inside the safe scroll viewport so resting first/last rows stay crisp,
/// and smoothly fading to 0% over at least 24 pt (`ScrollEdgeFadeCurve`) so neither start nor end
/// shows a visible crease.
struct FloatingEdgeMask: View {
    let edge: VerticalEdge
    var depth: CGFloat = 28

    var body: some View {
        let clampedDepth = max(ScrollEdgeFadeCurve.minDepth, depth)
        GeometryReader { geo in
            let topInset = geo.safeAreaInsets.top
            let bottomInset = geo.safeAreaInsets.bottom
            let totalH = geo.size.height + topInset + bottomInset
            let inset = edge == .top ? topInset : bottomInset
            if inset <= 0 {
                Color.black
                    .frame(width: geo.size.width, height: totalH)
                    .offset(y: -topInset)
            } else {
                let fade = min(clampedDepth, inset)
                let clearRun = max(0, inset - fade)
                if edge == .top {
                    VStack(spacing: 0) {
                        if clearRun > 0 {
                            Color.clear.frame(height: clearRun)
                        }
                        ScrollEdgeFadeCurve.gradient(from: .bottom, to: .top)
                            .frame(height: fade)
                        Color.black
                            .frame(height: max(0, geo.size.height + bottomInset))
                    }
                    .frame(width: geo.size.width, height: totalH)
                    .offset(y: -topInset)
                } else {
                    let fadeAbove = min(clampedDepth, max(0, geo.size.height))
                    let solidH = max(0, topInset + geo.size.height - fadeAbove)
                    VStack(spacing: 0) {
                        Color.black
                            .frame(height: solidH)
                        if fadeAbove > 0 {
                            ScrollEdgeFadeCurve.gradient(from: .top, to: .bottom)
                                .frame(height: fadeAbove)
                        }
                        Color.clear
                            .frame(height: bottomInset)
                    }
                    .frame(width: geo.size.width, height: totalH)
                    .offset(y: -topInset)
                }
            }
        }
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

/// Glass pieces drawn side by side, which from iOS 26 the system lets merge and morph as one.
struct GlassGroup<Content: View>: View {
    private let spacing: CGFloat
    private let content: Content
    @Environment(\.accessibilityReduceTransparency) private var opaque

    init(spacing: CGFloat = 8, @ViewBuilder content: () -> Content) {
        self.spacing = spacing
        self.content = content()
    }

    var body: some View {
        if !opaque, #available(iOS 26, *), Glass.system {
            GlassEffectContainer(spacing: spacing) { content }
        } else {
            content
        }
    }
}

/// Round 44 pt icon button (back, ⋯, gear; 34 pt visual / ≥44 pt hit target when `small: true` on wide bars).
/// Uses palette-tinted system Liquid Glass on iOS 26, `DS.soft` (dark) / `DS.glass` (light) + 0.5 pt specular rim before iOS 26,
/// and opaque `DS.pop` when Reduce Transparency is enabled.
struct GlassIconButton: View {
    private let symbol: String
    private let label: String
    private let small: Bool
    private let action: () -> Void
    @ScaledMetric(relativeTo: .title3) private var side: CGFloat = DS.minHit
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.colorScheme) private var scheme

    init(symbol: String, label: String, small: Bool = false, action: @escaping () -> Void) {
        self.symbol = symbol
        self.label = label
        self.small = small
        self.action = action
    }

    init(_ symbol: String, label: String, small: Bool = false, action: @escaping () -> Void) {
        self.init(symbol: symbol, label: label, small: small, action: action)
    }

    var body: some View {
        let _ = DS.palette
        let visualSide: CGFloat = small ? 34 : max(DS.minHit, side)
        Button(action: action) {
            Image(systemName: symbol)
                .scaledFont(small ? 17 : 19, weight: .medium, relativeTo: .title3)
                .foregroundStyle(DS.ink)
                .frame(width: visualSide, height: visualSide)
                .modifier(RoundButtonSurface(opaque: opaque, dark: scheme == .dark))
                .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                .contentShape(Rectangle())
        }
        .buttonStyle(GlassPressStyle())
        .accessibilityLabel(label)
    }
}

private struct RoundButtonSurface: ViewModifier {
    let opaque: Bool
    let dark: Bool

    func body(content: Content) -> some View {
        if opaque {
            content
                .background(DS.pop, in: Circle())
                .overlay { Circle().strokeBorder(DS.hair, lineWidth: 0.5) }
        } else if #available(iOS 26, *), Glass.system {
            let tint = dark ? DS.tokens(dark: true).dock.opacity(0.68) : Color.white.opacity(0.68)
            content.glassEffect(.regular.tint(tint).interactive(), in: Circle())
        } else {
            content
                .background(dark ? DS.soft : DS.glass, in: Circle())
                .specularRim(Circle())
        }
    }
}

/// Scales to 0.96 on press and springs back (dimming without scaling when Reduce Motion is enabled).
struct GlassPressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(configuration.isPressed && (reduceMotion || !Glass.system) ? 0.78 : 1)
            .scaleEffect(configuration.isPressed && !reduceMotion ? Motion.pressScale : 1)
            .animation(Motion.enter(Motion.fast), value: configuration.isPressed)
    }
}
