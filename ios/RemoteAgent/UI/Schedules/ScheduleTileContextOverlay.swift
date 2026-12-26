import RACore
import RAProto
import SwiftUI
import UIKit

struct ScheduleTileInteractionOverlay: UIViewRepresentable {
    let tile: PBScheduleTileView
    let tone: TileCircleTone
    let isRunningSurface: Bool
    let colorScheme: ColorScheme
    let dynamicTypeSize: DynamicTypeSize
    let onPressChanged: (Bool) -> Void
    let onMenuOpenChanged: (Bool) -> Void
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void

    func makeUIView(context: Context) -> ScheduleTileOverlayView {
        let view = ScheduleTileOverlayView()
        view.configure(with: self)
        return view
    }

    func updateUIView(_ uiView: ScheduleTileOverlayView, context: Context) {
        uiView.configure(with: self)
    }
}

@MainActor
final class ScheduleTileOverlayView: UIView, UIContextMenuInteractionDelegate, UIGestureRecognizerDelegate {
    private var tile = PBScheduleTileView()
    private var tone: TileCircleTone = .idle
    private var isRunningSurface = false
    private var colorScheme: ColorScheme = .dark
    private var dynamicTypeSize: DynamicTypeSize = .large
    private var onPressChanged: (Bool) -> Void = { _ in }
    private var onMenuOpenChanged: (Bool) -> Void = { _ in }
    private var onOpen: () -> Void = {}
    private var onMenuAction: (PBScheduleMenuItemKind) -> Void = { _ in }
    private var touchDownUptime: TimeInterval = 0
    private var menuTriggeredForTouch = false
    private var isMenuOpen = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        let tap = UITapGestureRecognizer(target: self, action: #selector(handleTap))
        tap.cancelsTouchesInView = false
        tap.delegate = self
        addGestureRecognizer(tap)
        addInteraction(UIContextMenuInteraction(delegate: self))
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError()
    }

    func configure(with spec: ScheduleTileInteractionOverlay) {
        tile = spec.tile
        tone = spec.tone
        isRunningSurface = spec.isRunningSurface
        colorScheme = spec.colorScheme
        dynamicTypeSize = spec.dynamicTypeSize
        onPressChanged = spec.onPressChanged
        onMenuOpenChanged = spec.onMenuOpenChanged
        onOpen = spec.onOpen
        onMenuAction = spec.onMenuAction
    }

    @objc private func handleTap() {
        let held = ProcessInfo.processInfo.systemUptime - touchDownUptime
        onPressChanged(false)
        guard !menuTriggeredForTouch, !isMenuOpen, held < 0.65 else { return }
        onOpen()
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard !isMenuOpen else { return false }
        touchDownUptime = ProcessInfo.processInfo.systemUptime
        menuTriggeredForTouch = false
        return true
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRequireFailureOf otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        otherGestureRecognizer is UILongPressGestureRecognizer
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        super.touchesBegan(touches, with: event)
        touchDownUptime = ProcessInfo.processInfo.systemUptime
        if !isMenuOpen {
            menuTriggeredForTouch = false
        }
        onPressChanged(true)
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        super.touchesEnded(touches, with: event)
        onPressChanged(false)
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        super.touchesCancelled(touches, with: event)
        onPressChanged(false)
    }

    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        configurationForMenuAtLocation location: CGPoint
    ) -> UIContextMenuConfiguration? {
        let actions = buildActions()
        guard !actions.isEmpty else { return nil }
        menuTriggeredForTouch = true
        isMenuOpen = true
        onPressChanged(false)
        return UIContextMenuConfiguration(identifier: nil, previewProvider: nil) { _ in
            UIMenu(children: actions)
        }
    }

    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        configuration: UIContextMenuConfiguration,
        highlightPreviewForItemWithIdentifier identifier: any NSCopying
    ) -> UITargetedPreview? {
        makeTargetedPreview()
    }

    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        configuration: UIContextMenuConfiguration,
        dismissalPreviewForItemWithIdentifier identifier: any NSCopying
    ) -> UITargetedPreview? {
        makeTargetedPreview()
    }

    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        willDisplayMenuFor configuration: UIContextMenuConfiguration,
        animator: (any UIContextMenuInteractionAnimating)?
    ) {
        menuTriggeredForTouch = true
        isMenuOpen = true
        onPressChanged(false)
        onMenuOpenChanged(true)
    }

    func contextMenuInteraction(
        _ interaction: UIContextMenuInteraction,
        willEndFor configuration: UIContextMenuConfiguration,
        animator: (any UIContextMenuInteractionAnimating)?
    ) {
        if let animator {
            animator.addCompletion { [weak self] in
                self?.isMenuOpen = false
                self?.onMenuOpenChanged(false)
            }
        } else {
            isMenuOpen = false
            onMenuOpenChanged(false)
        }
    }

    private func buildActions() -> [UIMenuElement] {
        var groups: [(id: Int32, actions: [UIAction])] = []
        for item in tile.actions.menuItems {
            guard let symbol = item.kind.symbol else { continue }
            let kind = item.kind, note = item.noteText.rendered()
            let action = UIAction(
                title: item.label.rendered(), subtitle: note.isEmpty ? nil : note, image: UIImage(systemName: symbol),
                attributes: !item.enabled ? .disabled : kind == .delete ? .destructive : []
            ) { [onMenuAction] _ in onMenuAction(kind) }
            if groups.last?.id != item.group { groups.append((item.group, [])) }
            groups[groups.count - 1].actions.append(action)
        }
        return groups.map { UIMenu(options: .displayInline, children: $0.actions) }
    }

    private func makeTargetedPreview() -> UITargetedPreview? {
        guard window != nil, bounds.width > 1, bounds.height > 1 else { return nil }
        let cardShape = RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous)
        let cardView = ScheduleTileSurface(tile: tile, tone: tone, isRunningSurface: isRunningSurface)
        .background {
            if !isRunningSurface {
                cardShape.fill(DS.base)
            }
        }
        .frame(width: bounds.width, height: bounds.height)
        .environment(\.colorScheme, colorScheme)
        .environment(\.dynamicTypeSize, dynamicTypeSize)

        let renderer = ImageRenderer(content: cardView)
        renderer.scale = window?.screen.scale ?? 3.0
        renderer.isOpaque = false
        var snapshot: UIImage?
        let style: UIUserInterfaceStyle = (colorScheme == .dark) ? .dark : .light
        UITraitCollection(userInterfaceStyle: style).performAsCurrent {
            snapshot = renderer.uiImage
        }
        let imageView = UIImageView(frame: bounds)
        imageView.image = snapshot
        imageView.contentMode = .scaleToFill
        imageView.backgroundColor = .clear

        let params = UIPreviewParameters()
        params.backgroundColor = .clear
        params.visiblePath = UIBezierPath(roundedRect: bounds, cornerRadius: DS.Radius.card)
        let target = UIPreviewTarget(container: self, center: CGPoint(x: bounds.midX, y: bounds.midY))
        return UITargetedPreview(view: imageView, parameters: params, target: target)
    }
}
