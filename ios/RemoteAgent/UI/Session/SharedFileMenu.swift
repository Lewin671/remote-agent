// The long press of a file card (ui-spec §6, mockup §① 长按): renders Core's
// `PBSessionSharedFileItem` (`display_path`, `source_caption`, `menu_items`)
// floating above a blurred snapshot of the window.
import CoreImage
import CoreImage.CIFilterBuiltins
import RACore
import RAProto
import SwiftUI
import UIKit

struct SharedFileMenuRequest {
    let item: PBSessionSharedFileItem
    let env: ChatEnv
    /// The card in the window.
    let frame: CGRect
    /// The window's safe area, which the screen of the menu draws under.
    let insets: UIEdgeInsets
    let context: AccountContext
}

@MainActor
enum SharedFileMenu {
    private final class Host: UIHostingController<AnyView> {
        override var prefersStatusBarHidden: Bool { false }
    }

    static func present(_ request: SharedFileMenuRequest) {
        guard let top = SystemSheets.top(), !(top is Host), let window = top.view.window else { return }
        let backdrop = snapshot(window)
        let host = Host(rootView: AnyView(EmptyView()))
        host.rootView = AnyView(
            SharedFileMenuView(request: request, backdrop: backdrop, close: { [weak host] after in
                host?.dismiss(animated: false) { after() }
            })
            .environment(request.context)
        )
        host.view.backgroundColor = .clear
        host.modalPresentationStyle = .overFullScreen
        top.present(host, animated: false)
    }

    /// The window as it is, blurred 14 points at 1x scale to avoid 3x full-screen blur cost on main.
    private static func snapshot(_ window: UIWindow) -> UIImage? {
        let bounds = window.bounds
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1.0
        let image = UIGraphicsImageRenderer(bounds: bounds, format: format).image { _ in
            window.drawHierarchy(in: bounds, afterScreenUpdates: false)
        }
        guard let input = CIImage(image: image) else { return image }
        let blur = CIFilter.gaussianBlur()
        blur.inputImage = input.clampedToExtent()
        blur.radius = 14
        guard let output = blur.outputImage?.cropped(to: input.extent),
              let cg = SharedCoreImage.context.createCGImage(output, from: input.extent)
        else { return image }
        return UIImage(cgImage: cg, scale: 1.0, orientation: .up)
    }
}

private struct SharedFileMenuView: View {
    let request: SharedFileMenuRequest
    let backdrop: UIImage?
    let close: (@escaping () -> Void) -> Void

    @Environment(AccountContext.self) private var context
    @Environment(\.colorScheme) private var scheme
    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var shown = false
    @State private var dismissing = false
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var menuHeight: CGFloat = 0

    private var key: SharedFileKey { SharedFileKey(sessionId: request.env.session, fileId: request.item.fileID) }

    /// Finds the latest Core item for this file in the session timeline so live progress/completion updates while the menu is open.
    private var liveItem: PBSessionSharedFileItem {
        if let tl = context.core.sessions[request.env.session]?.timeline,
           let match = tl.allSharedFiles.first(where: { $0.fileID == request.item.fileID })
        {
            return resolvedSharedFileItem(match)
        }
        return resolvedSharedFileItem(request.item)
    }

    var body: some View {
        let center = SharedFileCenter.of(context)
        let item = liveItem
        GeometryReader { proxy in
            let screen = proxy.size
            let safe = request.insets
            let frame = request.frame
            // Room for the card and its menu: if the menu would run off the bottom they move up together.
            let bottom = screen.height - max(safe.bottom, 8) - 16
            let menuWidth: CGFloat = typeSize.isAccessibilitySize ? min(screen.width - 2 * 14, 400) : 250
            let cardWidth = typeSize.isAccessibilitySize ? screen.width - 2 * 14 : frame.width
            // The card's height is what it was in the list (the same words in the same width).
            let needed = frame.height + 10 + menuHeight
            let top = frame.minY + needed > bottom ? max(safe.top + 8, bottom - needed) : frame.minY
            // Where the menu cannot be all shown it scrolls.
            let room = max(160, bottom - (top + frame.height + 10))
            let x = typeSize.isAccessibilitySize ? 14 : min(frame.minX, max(8, screen.width - menuWidth - 8))
            ZStack(alignment: .topLeading) {
                backdropView.ignoresSafeArea().opacity(shown ? 1 : 0)
                    .contentShape(Rectangle())
                    .onTapGesture { dismiss() }
                    .accessibilityHidden(true)
                let cardRadius: CGFloat = sizeClass == .regular ? DS.Radius.wide : DS.Radius.notice
                let cardShape = RoundedRectangle(cornerRadius: cardRadius, style: .continuous)
                VStack(alignment: .leading, spacing: 10) {
                    SharedFileCardBody(item: item, thumbnail: resolvedSharedFileThumbnail(center: center, key: key, item: item), lifted: true, width: cardWidth)
                        .frame(width: cardWidth)
                        .floatShadow(in: cardShape)
                        .specularRim(cardShape)
                        .scaleEffect(shown && !Motion.reduced && !typeSize.isAccessibilitySize ? 1.03 : 1, anchor: .topLeading)
                        .allowsHitTesting(false)
                    menu(item: item, width: menuWidth, height: menuHeight == 0 ? nil : min(menuHeight, room))
                        .opacity(shown ? 1 : 0)
                        .scaleEffect(shown || Motion.reduced ? 1 : 0.96, anchor: .topLeading)
                }
                .offset(x: x, y: top)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .ignoresSafeArea()
        .accessibilityAddTraits(.isModal)
        .onAppear { withAnimation(Motion.enter()) { shown = true } }
        // What the card does meanwhile (a download that finishes) is shown by the card.
        .accessibilityAction(.escape) { dismiss() }
    }

    @ViewBuilder private var backdropView: some View {
        ZStack {
            if let backdrop { Image(uiImage: backdrop).resizable().scaledToFill() }
            DS.scrim
        }
    }

    private func dismiss(then action: @escaping () -> Void = {}) {
        guard !dismissing else { return }
        dismissing = true
        withAnimation(Motion.exit()) { shown = false }
        DispatchQueue.main.asyncAfter(deadline: .now() + Motion.base * 0.8) { close(action) }
    }

    private func choose(_ menuItem: PBSharedFileMenuItemView, for item: PBSessionSharedFileItem) {
        guard menuItem.enabled else { return }
        let center = SharedFileCenter.of(context)
        let sessionId = request.env.session
        dismiss {
            center.runMenuAction(menuItem.action, item: item, sessionId: sessionId)
        }
    }

    // MARK: The menu

    /// Drawn like the long press of a tile, which is the system's menu: one radius, lines only between groups.
    private func menu(item: PBSessionSharedFileItem, width: CGFloat, height: CGFloat?) -> some View {
        let caption = item.hasSourceCaption ? item.sourceCaption.rendered() : ""
        let shape = RoundedRectangle(cornerRadius: sizeClass == .regular ? DS.Radius.small : DS.Radius.card, style: .continuous)
        return ScrollView {
            VStack(spacing: 0) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: item.displayPath)
                    if !caption.isEmpty { Text(verbatim: caption) }
                }
                .font(.footnote)
                .foregroundStyle(DS.ink2)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 14).padding(.vertical, 8)
                .accessibilityElement(children: .combine)
                ForEach(Array(item.menuItems.enumerated()), id: \.element.action) { index, menuItem in
                    if index == 0 || menuItem.separated { divider }
                    row(menuItem, for: item)
                }
            }
            .padding(6)
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { menuHeight = $0 }
        }
        .scrollBounceBehavior(.basedOnSize)
        .frame(width: width, height: height)
        .background(DS.pop, in: shape)
        .clipShape(shape)
        .floatShadow(in: shape)
        .specularRim(shape)
    }

    private var divider: some View {
        Rectangle().fill(DS.hair).frame(height: 0.5).padding(.horizontal, 14).padding(.vertical, 4)
    }

    /// The system's menus draw their icons before the words from iOS 26 on.
    private static let iconFirst: Bool = if #available(iOS 26, *) { true } else { false }

    private func row(_ menuItem: PBSharedFileMenuItemView, for item: PBSessionSharedFileItem) -> some View {
        let color: Color = !menuItem.enabled ? DS.ink3 : (menuItem.destructive ? DS.red : DS.ink)
        let symbol = Image(systemName: icon(menuItem.action)).scaledFont(18, relativeTo: .body).accessibilityHidden(true)
        return Button { choose(menuItem, for: item) } label: {
            HStack(spacing: 12) {
                if Self.iconFirst { symbol.frame(width: 24) }
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: menuItem.label.rendered()).font(.callout).multilineTextAlignment(.leading)
                    if !menuItem.enabled, menuItem.hasDisabledReason {
                        let why = menuItem.disabledReason.rendered()
                        if !why.isEmpty {
                            Text(verbatim: why).font(.caption).foregroundStyle(DS.ink2)
                        }
                    }
                }
                Spacer(minLength: 0)
                if !Self.iconFirst { symbol }
            }
            .foregroundStyle(color)
            .padding(.horizontal, 14).padding(.vertical, 6).frame(minHeight: 46)
        }
        .buttonStyle(RowPressStyle())
        .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
        .disabled(!menuItem.enabled)
    }

    private func icon(_ action: PBSharedFileMenuAction) -> String {
        switch action {
        case .download, .resume: "arrow.down"
        case .retry: "arrow.clockwise"
        case .pause: "pause"
        case .cancelDownload: "xmark"
        case .saveToAlbum: "photo"
        case .save: "square.and.arrow.down"
        case .share: "square.and.arrow.up"
        case .openWith: "arrow.up.forward.app"
        case .deleteLocal: "trash"
        case .unspecified, .UNRECOGNIZED: "doc"
        }
    }
}
