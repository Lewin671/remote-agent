// Design tokens for the five-palette system (`PalettesGenerated.swift`):
// colours, gradient walls with cached 128x128 grain, spacing, corner radii,
// shadows, and Markdown theme.
import Observation
import QuartzCore
import RAMarkdownUI
import SwiftUI
import UIKit

/// Thread-safe Observable box tracking the active palette so every SwiftUI
/// view reading `DS.*` redraws immediately without animation on palette change,
/// while keeping all `DS.*` properties `nonisolated` for Swift 6 default args.
final class PaletteBox: Observable, @unchecked Sendable {
    static let shared = PaletteBox()

    private let registrar = ObservationRegistrar()
    private let lock = NSLock()
    private var current: PaletteId = .defaultPalette

    var id: PaletteId {
        get {
            registrar.access(self, keyPath: \.id)
            lock.lock()
            defer { lock.unlock() }
            return current
        }
        set {
            lock.lock()
            let changed = current != newValue
            lock.unlock()
            guard changed else { return }
            var tx = Transaction()
            tx.disablesAnimations = true
            withTransaction(tx) {
                registrar.withMutation(of: self, keyPath: \.id) {
                    lock.lock()
                    current = newValue
                    lock.unlock()
                }
            }
        }
    }
}

/// Which page backdrop wall to draw.
enum WallKind: Sendable, Equatable {
    /// Phone home, schedule list, settings root, onboarding / first screens.
    case home
    /// Session chat, all secondary pages and details.
    case read
    /// Wide window (`horizontalSizeClass == .regular`): drawn once across the window.
    case wide
}

enum DS {
    static var palette: PaletteId { PaletteBox.shared.id }

    static func setPalette(_ id: PaletteId) {
        PaletteBox.shared.id = id
    }

    static func tokens(dark: Bool) -> PaletteTokens {
        PalettesGenerated.resolve(palette, dark: dark)
    }

    private static var dynamic: DynamicPaletteTokens {
        PalettesGenerated.dynamic(palette)
    }

    // MARK: Surfaces & tokens

    /// Opaque page colour (~40% down `wallRead`): startup, swipe actions, opaque covers.
    static var base: Color { dynamic.base }
    /// Idle / paused / waiting tile surface.
    static var tile: Color { dynamic.tile }
    /// Running tile surface (white).
    static var tileOn: Color { dynamic.tileOn }
    /// Primary text on `tileOn`.
    static var onInk: Color { dynamic.onInk }
    /// Secondary text on `tileOn`.
    static var onInk2: Color { dynamic.onInk2 }
    /// Cards on the wall, grouped lists, notices.
    static var card: Color { dynamic.card }
    /// Input capsule, round icon buttons, user message bubble, secondary button, grooves.
    static var soft: Color { dynamic.soft }
    /// Selected row/tab, pressed row, hover.
    static var sel: Color { dynamic.sel }
    /// Active thumb of a segmented control.
    static var segOn: Color { dynamic.segOn }
    /// Code blocks and command slots.
    static var code: Color { dynamic.code }
    /// Opaque session dock card and wide home composer card.
    static var dock: Color { dynamic.dock }
    /// Floating glass pills (bottom bar tabs, new task, floating capsules).
    static var glass: Color { dynamic.glass }
    /// Wide window floating sidebar surface.
    static var side: Color { dynamic.side }
    /// Bottom sheet surface.
    static var sheet: Color { dynamic.sheet }
    /// Grouped list surface inside a bottom sheet.
    static var group: Color { dynamic.group }
    /// Menus, dialogs, popovers, and Reduce-Transparency fallback for `glass`.
    static var pop: Color { dynamic.pop }
    /// Terminal panel surface (dark in both light and dark modes, matching palette hue).
    static var term: Color { dynamic.term }

    // MARK: Text & graphics

    /// Primary text and titles.
    static var ink: Color { dynamic.ink }
    /// Secondary text, metadata, status words, timestamps.
    static var ink2: Color { dynamic.ink2 }
    /// Chevrons, placeholders, graphic-only muted icons.
    static var ink3: Color { dynamic.ink3 }
    /// Faintest graphic marks, offline dots, quote bars.
    static var faint: Color { dynamic.faint }
    /// 0.5 pt hairlines and subtle rims.
    static var hair: Color { dynamic.hair }

    // MARK: Actions & semantic accents

    /// The screen's one primary solid button surface.
    static var pri: Color { dynamic.pri }
    /// Text/icon colour on `pri`.
    static var priInk: Color { dynamic.priInk }
    /// Tappable text links and unread result dot.
    static var link: Color { dynamic.link }
    /// Running icon gradient top/bottom stops.
    static var goA: Color { dynamic.goA }
    static var goB: Color { dynamic.goB }
    /// Waiting icon gradient top/bottom stops and short waiting/stopped text ink.
    static var waitA: Color { dynamic.waitA }
    static var waitB: Color { dynamic.waitB }
    static var waitInk: Color { dynamic.waitInk }
    /// Destructive text / failure text.
    static var red: Color { dynamic.red }
    /// Solid destructive button fill inside confirmation dialogs (white text).
    static var redFill: Color { dynamic.redFill }
    /// Online dot and active toggle tint.
    static var green: Color { dynamic.green }
    /// Added diff lines.
    static var greenInk: Color { dynamic.greenInk }
    /// Middle of memory pressure scale.
    static var warn: Color { dynamic.warn }
    /// Charts and normal quota bars.
    static var data: Color { dynamic.data }
    /// Active palette swatch stops.
    static var swatchA: Color { dynamic.swatchA }
    static var swatchB: Color { dynamic.swatchB }

    // MARK: Gradients

    static var goGradient: LinearGradient {
        LinearGradient(colors: [goA, goB], startPoint: .top, endPoint: .bottom)
    }

    static var waitGradient: LinearGradient {
        LinearGradient(colors: [waitA, waitB], startPoint: .top, endPoint: .bottom)
    }

    static func swatchGradient(_ id: PaletteId) -> LinearGradient {
        let (a, b) = PalettesGenerated.swatch(id)
        return LinearGradient(
            colors: [a, b],
            startPoint: UnitPoint(x: 0.29, y: 0.05),
            endPoint: UnitPoint(x: 0.71, y: 0.95)
        )
    }

    /// Same-hue dark scrim behind sheets, menus and dialogs (never pure black; light 0.22, dark 0.48).
    static var scrim: Color {
        let darkTerm = UIColor(PalettesGenerated.resolve(palette, dark: true).term)
        return Color(uiColor: UIColor { trait in
            darkTerm.withAlphaComponent(trait.userInterfaceStyle == .dark ? 0.48 : 0.22)
        })
    }

    // MARK: Shadows

    private static func opaqueUIColor(_ color: Color, darken: CGFloat = 1) -> UIColor {
        var r: CGFloat = 0
        var g: CGFloat = 0
        var b: CGFloat = 0
        var a: CGFloat = 0
        UIColor(color).getRed(&r, green: &g, blue: &b, alpha: &a)
        return UIColor(red: r * darken, green: g * darken, blue: b * darken, alpha: 1)
    }

    /// Shadow colour for lifted white running tiles (`0.70` dark, `0.50` light mid-hue).
    static func liftShadowColor(dark: Bool) -> Color {
        let darkTok = PalettesGenerated.resolve(palette, dark: true)
        if dark {
            return Color(uiColor: opaqueUIColor(darkTok.term, darken: 0.45).withAlphaComponent(0.70))
        }
        return Color(uiColor: opaqueUIColor(darkTok.glass).withAlphaComponent(0.50))
    }

    /// Shadow colour for floating docks, pills, popovers, dialogs, and the wide sidebar (`0.55` dark, `0.42` light mid-hue).
    static func floatShadowColor(dark: Bool) -> Color {
        let darkTok = PalettesGenerated.resolve(palette, dark: true)
        if dark {
            return Color(uiColor: opaqueUIColor(darkTok.term, darken: 0.45).withAlphaComponent(0.55))
        }
        return Color(uiColor: opaqueUIColor(darkTok.glass).withAlphaComponent(0.42))
    }

    /// Subtle active-thumb shadow inside light-mode segmented controls.
    static func thumbShadow(dark: Bool) -> Color {
        if dark { return .clear }
        let lightInk = opaqueUIColor(PalettesGenerated.resolve(palette, dark: false).ink)
        return Color(uiColor: lightInk.withAlphaComponent(0.16))
    }

    /// Dark-scoped floating pill shadow inside the terminal pane.
    static var pillShadowColor: Color {
        let darkTerm = opaqueUIColor(PalettesGenerated.resolve(palette, dark: true).term, darken: 0.45)
        return Color(uiColor: darkTerm.withAlphaComponent(0.55))
    }

    // MARK: Layout & geometry

    enum Space {
        static let grid: CGFloat = 10
        static let m: CGFloat = 12
        static let l: CGFloat = 16
        static let xl: CGFloat = 20
        /// Phone text left edge (24 pt).
        static let page: CGFloat = 24
        /// Phone tile/card left edge (16 pt; card-inner text is 16 + 16 = 32 pt).
        static let card: CGFloat = 16
        /// Titles, labels and notes of a bottom sheet, in from its cards' edge, as a page's are (24 - 16).
        static let sheetText: CGFloat = 8
    }

    enum Radius {
        static let inline: CGFloat = 6
        static let small: CGFloat = 14
        static let code: CGFloat = 14
        static let command: CGFloat = 14
        static let wide: CGFloat = 16
        static let notice: CGFloat = 22
        static let group: CGFloat = 22
        static let card: CGFloat = 26
        static let dock: CGFloat = 28
        static let sheet: CGFloat = 34

        /// A card standing on a page: tighter where the window is wide.
        static func page(_ width: UserInterfaceSizeClass?) -> CGFloat { width == .regular ? wide : card }
    }

    static let minHit: CGFloat = 44
    static let column: CGFloat = 720
    static let settingsColumn: CGFloat = 640

    // MARK: Markdown theme (same-hue code highlighting: ink / ink2 / link)

    static var markdown: MarkdownTheme {
        markdown(wide: false)
    }

    static func markdown(wide: Bool) -> MarkdownTheme {
        var t = MarkdownTheme(
            text: DS.ink,
            secondary: DS.ink2,
            muted: DS.ink2,
            line: DS.hair,
            soft: DS.code,
            chip: DS.soft,
            track: DS.faint,
            link: DS.link,
            added: DS.greenInk,
            removed: DS.red
        )
        t.bodySize = wide ? 15 : 17
        t.bodyLineHeight = wide ? 1.62 : 1.55
        t.headingSizes = wide ? [17, 15, 13] : [20, 17, 15]
        t.inlineCodeSize = wide ? 13.5 : 15
        t.largeCodeSize = wide ? 15 : 17
        t.codeRadius = DS.Radius.code
        t.tableHeadSize = 13
        t.tableCellSize = 13
        return t
    }
}

// MARK: - Scaled Typography, Shadows & Hairline Rim

private struct ScaledSystemFont: ViewModifier {
    let size: CGFloat
    let baseSize: CGFloat
    let weight: Font.Weight
    let design: Font.Design
    @ScaledMetric private var scaledBase: CGFloat

    init(size: CGFloat, weight: Font.Weight, design: Font.Design, relativeTo style: Font.TextStyle) {
        self.size = size
        self.baseSize = max(1, size)
        self.weight = weight
        self.design = design
        _scaledBase = ScaledMetric(wrappedValue: max(1, size), relativeTo: style)
    }

    func body(content: Content) -> some View {
        let resolved = size == baseSize ? scaledBase : scaledBase * (size / baseSize)
        content.font(.system(size: resolved, weight: weight, design: design))
    }
}

extension View {
    /// System font that scales dynamically with Dynamic Type relative to `style`.
    func scaledFont(
        _ size: CGFloat,
        weight: Font.Weight = .regular,
        design: Font.Design = .default,
        relativeTo style: Font.TextStyle = .body
    ) -> some View {
        modifier(ScaledSystemFont(size: size, weight: weight, design: design, relativeTo: style))
    }

    /// Inset drop shadow (`18 / 20 / 18`) for floating cards, docks, glass pills, popovers, dialogs, and the wide sidebar.
    /// In light it has a hairline round it too: a white menu over a white card has no other edge.
    /// Pass `outsideOnly: true` for translucent surfaces so the shadow never tints the interior.
    func floatShadow<S: InsettableShape>(in shape: S, outsideOnly: Bool = false) -> some View {
        modifier(InsetDropShadow(shape: shape, inset: 18, blur: 20, offsetY: 18, isLift: false, outsideOnly: outsideOnly))
    }

    /// Inset lift shadow (`16 / 14 / 14`) for running white tiles.
    func liftShadow<S: InsettableShape>(in shape: S, outsideOnly: Bool = false) -> some View {
        modifier(InsetDropShadow(shape: shape, inset: 16, blur: 14, offsetY: 14, isLift: true, outsideOnly: outsideOnly))
    }

    /// Directional 0.5 pt specular rim for translucent tiles, cards, and glass surfaces.
    func specularRim<S: InsettableShape>(_ shape: S) -> some View {
        modifier(SpecularRim(shape: shape))
    }
}

private struct OutsideShapeMask<S: InsettableShape>: Shape {
    let shape: S

    func path(in rect: CGRect) -> Path {
        var path = Path()
        path.addRect(rect.insetBy(dx: -96, dy: -96))
        path.addPath(shape.path(in: rect))
        return path
    }
}

private struct InsetDropShadow<S: InsettableShape>: ViewModifier {
    let shape: S
    let inset: CGFloat
    let blur: CGFloat
    let offsetY: CGFloat
    let isLift: Bool
    let outsideOnly: Bool
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let dark = scheme == .dark
        let color = isLift ? DS.liftShadowColor(dark: dark) : DS.floatShadowColor(dark: dark)
        content.background {
            GeometryReader { geo in
                let minDim = min(geo.size.width, geo.size.height)
                let clamped = max(0, min(inset, minDim * 0.35))
                let rawShadow = ZStack {
                    shape
                        .inset(by: clamped)
                        .fill(color)
                        .blur(radius: blur)
                        .offset(y: offsetY)
                    if !isLift, !dark { shape.stroke(DS.hair, lineWidth: 1) }
                }
                if outsideOnly {
                    rawShadow
                        .clipShape(OutsideShapeMask(shape: shape), style: FillStyle(eoFill: true))
                } else {
                    rawShadow
                }
            }
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }
}

private struct SpecularRim<S: InsettableShape>: ViewModifier {
    let shape: S
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        let stops: [Gradient.Stop] = scheme == .dark
            ? [
                .init(color: .white.opacity(0.50), location: 0),
                .init(color: .white.opacity(0.13), location: 0.32),
                .init(color: .white.opacity(0.06), location: 0.68),
                .init(color: .white.opacity(0.20), location: 1),
            ]
            : [
                .init(color: .white, location: 0),
                .init(color: .white.opacity(0.75), location: 0.32),
                .init(color: .white.opacity(0.50), location: 0.68),
                .init(color: .white.opacity(0.95), location: 1),
            ]
        content.overlay {
            shape.strokeBorder(
                LinearGradient(
                    stops: stops,
                    startPoint: UnitPoint(x: 0.37, y: 0.02),
                    endPoint: UnitPoint(x: 0.63, y: 0.98)
                ),
                lineWidth: 0.5
            )
            .allowsHitTesting(false)
        }
    }
}

// MARK: - Gradient Wall + Cached 128x128 Grain

/// Cached 128x128 Park-Miller grain pattern (`PaletteNoise`), generated once per process.
enum WallNoiseCache {
    static let patternColor: CGColor? = {
        guard let cg = PaletteNoise.cgImage else { return nil }
        let img = UIImage(cgImage: cg, scale: 1, orientation: .up)
        return UIColor(patternImage: img).cgColor
    }()
}

/// Hardware-composited page wall (`CAGradientLayer` axial fall + radial elliptical light + static tiled noise).
/// Never regenerates bitmaps per frame and disables implicit CoreAnimation transitions on palette/theme switch.
struct Wall: View {
    let kind: WallKind
    var windowAligned = false

    init(_ kind: WallKind, windowAligned: Bool = false) {
        self.kind = kind
        self.windowAligned = windowAligned
    }

    var body: some View {
        WallRepresentable(kind: kind, palette: DS.palette, windowAligned: windowAligned)
            .ignoresSafeArea()
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }
}

private struct WallRepresentable: UIViewRepresentable {
    let kind: WallKind
    let palette: PaletteId
    let windowAligned: Bool

    func makeUIView(context: Context) -> WallUIView {
        WallUIView(kind: kind, palette: palette, windowAligned: windowAligned)
    }

    func updateUIView(_ uiView: WallUIView, context: Context) {
        uiView.update(kind: kind, palette: palette, windowAligned: windowAligned)
    }
}

final class WallUIView: UIView {
    private var kind: WallKind
    private var palette: PaletteId
    private var windowAligned: Bool

    private let fallLayer = CAGradientLayer()
    private let lightLayer = CAGradientLayer()
    private let noiseLayer = CALayer()
    private var renderedKey: RenderKey?

    private struct RenderKey: Equatable {
        let kind: WallKind
        let palette: PaletteId
        let dark: Bool
        let canvas: CGRect
    }

    init(kind: WallKind, palette: PaletteId, windowAligned: Bool) {
        self.kind = kind
        self.palette = palette
        self.windowAligned = windowAligned
        super.init(frame: .zero)
        isOpaque = true
        isUserInteractionEnabled = false
        clipsToBounds = true

        fallLayer.type = .axial
        lightLayer.type = .radial
        noiseLayer.backgroundColor = WallNoiseCache.patternColor

        layer.addSublayer(fallLayer)
        layer.addSublayer(lightLayer)
        layer.addSublayer(noiseLayer)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (view: Self, _) in
            view.syncLayers(force: true)
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError()
    }

    func update(kind: WallKind, palette: PaletteId, windowAligned: Bool) {
        guard self.kind != kind || self.palette != palette || self.windowAligned != windowAligned else { return }
        self.kind = kind
        self.palette = palette
        self.windowAligned = windowAligned
        syncLayers(force: true)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            syncLayers(force: windowAligned)
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        syncLayers(force: false)
    }

    /// Computes axial gradient `startPoint` and `endPoint` in `[0,1]x[0,1]` layer coordinates
    /// matching CSS `linear-gradient(<angleDeg>deg, ...)` for any aspect ratio `size`.
    static func axialPoints(angleDeg: CGFloat, size: CGSize) -> (start: CGPoint, end: CGPoint) {
        let w = max(1, size.width)
        let h = max(1, size.height)
        let rad = angleDeg * .pi / 180
        let s = sin(rad)
        let c = cos(rad)
        let span = abs(w * s) + abs(h * c)
        guard span > 0 else { return (CGPoint(x: 0.5, y: 0), CGPoint(x: 0.5, y: 1)) }
        let p = (w * s) / span
        let q = (-h * c) / span
        let norm2 = p * p + q * q
        guard norm2 > 0 else { return (CGPoint(x: 0.5, y: 0), CGPoint(x: 0.5, y: 1)) }
        let du = p / norm2
        let dv = q / norm2
        return (
            CGPoint(x: 0.5 - du * 0.5, y: 0.5 - dv * 0.5),
            CGPoint(x: 0.5 + du * 0.5, y: 0.5 + dv * 0.5)
        )
    }

    private func syncLayers(force: Bool) {
        guard bounds.width > 0, bounds.height > 0 else { return }
        let canvas: CGRect = if windowAligned, let window, window.bounds.width > 0, window.bounds.height > 0 {
            convert(window.bounds, from: window)
        } else {
            bounds
        }
        let dark = traitCollection.userInterfaceStyle == .dark
        let key = RenderKey(kind: kind, palette: palette, dark: dark, canvas: canvas)
        if !force, key == renderedKey { return }
        renderedKey = key

        let tokens = PalettesGenerated.resolve(palette, dark: dark)
        let spec: WallSpec = switch kind {
        case .home: tokens.wallHome
        case .read: tokens.wallRead
        case .wide: tokens.wallWide
        }

        CATransaction.begin()
        CATransaction.setDisableActions(true)

        fallLayer.frame = canvas
        fallLayer.colors = spec.stops.map {
            CGColor(srgbRed: $0.red, green: $0.green, blue: $0.blue, alpha: $0.alpha)
        }
        fallLayer.locations = spec.stops.map { NSNumber(value: Double($0.position)) }
        let axial = Self.axialPoints(angleDeg: spec.angleDeg, size: canvas.size)
        fallLayer.startPoint = axial.start
        fallLayer.endPoint = axial.end

        if let light = spec.light {
            let w = max(1, canvas.width)
            let h = max(1, canvas.height)
            let cx = light.centerX.resolve(span: w) / w
            let cy = light.centerY.resolve(span: h) / h
            let rx = max(0.001, light.radiusX.resolve(span: w) / w)
            let ry = max(0.001, light.radiusY.resolve(span: h) / h)
            lightLayer.isHidden = false
            lightLayer.frame = canvas
            lightLayer.colors = light.stops.map {
                CGColor(srgbRed: $0.red, green: $0.green, blue: $0.blue, alpha: $0.alpha)
            }
            lightLayer.locations = light.stops.map { NSNumber(value: Double($0.position)) }
            lightLayer.startPoint = CGPoint(x: cx, y: cy)
            lightLayer.endPoint = CGPoint(x: cx + rx, y: cy + ry)
        } else {
            lightLayer.isHidden = true
        }

        noiseLayer.frame = canvas

        CATransaction.commit()
    }
}
