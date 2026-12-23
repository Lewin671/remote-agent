// Glass (`design.md` §1, §2, §10): blur belongs only to small floating pieces
// (bottom bar capsule, new task pill, round icon buttons).
// - When Reduce Transparency is enabled, `glass` switches to opaque `DS.pop`
//   with no blur on all OS versions.
// - On iOS 26+, system Liquid Glass tinted with `DS.glass`.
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
}

private struct GlassSurface<S: InsettableShape>: ViewModifier {
    let shape: S
    let interactive: Bool
    @Environment(\.accessibilityReduceTransparency) private var opaque

    func body(content: Content) -> some View {
        let _ = DS.palette
        if opaque {
            content
                .background { shape.fill(DS.pop) }
                .overlay { shape.strokeBorder(DS.hair, lineWidth: 0.5) }
                .compositingGroup()
                .floatShadow()
        } else if #available(iOS 26, *), Glass.system {
            let base: SwiftUI.Glass = interactive ? .regular.interactive() : .regular
            content.glassEffect(base.tint(DS.glass), in: shape)
        } else {
            content
                .background {
                    shape.fill(.ultraThinMaterial)
                        .overlay { shape.fill(DS.glass) }
                }
                .specularRim(shape)
                .compositingGroup()
                .floatShadow()
        }
    }
}

extension View {
    /// Puts the view on a small piece of glass of `shape`. `interactive`: it answers a touch, as a button.
    func glass<S: InsettableShape>(_ shape: S, interactive: Bool = true) -> some View {
        modifier(GlassSurface(shape: shape, interactive: interactive))
    }

    /// Floats `bar` over the top or bottom edge of the scrolling content, masking `self` to fade to transparent
    /// where content passes behind `bar` so the gradient wall underneath shows with no seam.
    func floatingBar<Bar: View>(_ edge: VerticalEdge, @ViewBuilder bar: () -> Bar) -> some View {
        modifier(FloatingBar(edge: edge, bar: bar()))
    }

    /// Alpha-masks the top or bottom edge of a scrolling view where it passes under a safe-area inset bar or dock.
    func edgeFadeMask(_ edge: VerticalEdge, depth: CGFloat = 28) -> some View {
        mask { FloatingEdgeMask(edge: edge, depth: depth) }
    }
}

private struct FloatingBar<Bar: View>: ViewModifier {
    let edge: VerticalEdge
    let bar: Bar

    func body(content: Content) -> some View {
        content
            .edgeFadeMask(edge)
            .safeAreaInset(edge: edge, spacing: 0) { bar }
    }
}

/// Alpha mask aligned to the safe-area boundary created by `.safeAreaInset`:
/// 100% opaque inside the safe scroll viewport so resting first/last rows stay crisp,
/// and smoothly fading to 0% over `depth` pt into the bar's inset region.
struct FloatingEdgeMask: View {
    let edge: VerticalEdge
    var depth: CGFloat = 28

    var body: some View {
        GeometryReader { geo in
            let inset = edge == .top ? geo.safeAreaInsets.top : geo.safeAreaInsets.bottom
            if inset <= 0 {
                Color.black.ignoresSafeArea()
            } else {
                let fade = min(depth, inset)
                let clearRun = max(0, inset - fade)
                if edge == .top {
                    VStack(spacing: 0) {
                        if clearRun > 0 {
                            Color.clear.frame(height: clearRun)
                        }
                        LinearGradient(
                            colors: [.black.opacity(0), .black],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                        .frame(height: fade)
                        Color.black
                    }
                    .padding(.top, -inset)
                    .ignoresSafeArea(edges: .bottom)
                } else {
                    VStack(spacing: 0) {
                        Color.black
                        LinearGradient(
                            colors: [.black, .black.opacity(0)],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                        .frame(height: fade)
                        if clearRun > 0 {
                            Color.clear.frame(height: clearRun)
                        }
                    }
                    .padding(.bottom, -inset)
                    .ignoresSafeArea(edges: .top)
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

/// A round 44 pt button (`soft` surface with 0.5 pt specular rim, or system glass on iOS 26): back, ⋯, gear.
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
                .font(.system(size: 19, weight: .medium))
                .foregroundStyle(DS.ink)
                .frame(width: max(DS.minHit, side), height: max(DS.minHit, side))
                .contentShape(Circle())
        }
        .buttonStyle(GlassPressStyle())
        .glass(Circle())
        .accessibilityLabel(label)
    }
}

/// Scales to 0.96 on press and springs back (dimming only when Reduce Motion is enabled).
struct GlassPressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(configuration.isPressed && (reduceMotion || !Glass.system) ? 0.82 : 1)
            .scaleEffect(configuration.isPressed && !reduceMotion ? Motion.pressScale : 1)
            .animation(Motion.enter(Motion.fast), value: configuration.isPressed)
    }
}
