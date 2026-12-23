// The card of a file the agent handed over, rendered directly from Core's
// `PBSessionSharedFileItem`: a 44 point tile that becomes the file's own
// thumbnail once it is on the phone, two lines of words, and the one control
// that changes with the state: a download arrow, a progress ring, 打开 or 重试.
// The whole card is the control's button; a long press floats it with its menu
// (`SharedFileMenu`).
import RACore
import RAProto
import SwiftUI
import UIKit

// MARK: The row of the chat

/// The files of one `send_file` call: a card each, 8 apart, at the left with the agent's words.
struct SharedFilesRow: View {
    let item: PBSessionSharedFilesItem
    let env: ChatEnv

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(item.files, id: \.fileID) { file in
                SharedFileCardView(file: file, env: env)
            }
        }
        // 8 from the next card, as the cards of one row are (the rows themselves are 4 + 4).
        .padding(.horizontal, chatMargin).padding(.vertical, 4)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// Where a view is in the window, kept as it moves and asked when it is needed (a long press): a plain box, so that
/// a list scrolling does not draw anything again for it.
@MainActor
final class FrameBox {
    var frame = CGRect.zero
}

@MainActor
func resolvedSharedFileItem(_ item: PBSessionSharedFileItem) -> PBSessionSharedFileItem {
    #if DEBUG
    return SharedFileDebug.overrideItem(item)
    #else
    return item
    #endif
}

@MainActor
func resolvedSharedFileThumbnail(center: SharedFileCenter, key: SharedFileKey, item: PBSessionSharedFileItem) -> UIImage? {
    if let held = center.thumbnail(key) { return held }
    #if DEBUG
    if item.status == .downloaded { return SharedFileDebug.thumbnail(for: item.kind, name: item.displayName) }
    #endif
    return nil
}

// MARK: The card in the chat

struct SharedFileCardView: View {
    let file: PBSessionSharedFileItem
    let env: ChatEnv

    @Environment(AccountContext.self) private var context
    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var box = FrameBox()
    @State private var pressed = false

    private var key: SharedFileKey { SharedFileKey(sessionId: env.session, fileId: file.fileID) }

    var body: some View {
        let center = SharedFileCenter.of(context)
        let item = resolvedSharedFileItem(file)
        let cardRadius: CGFloat = sizeClass == .regular ? DS.Radius.wide : DS.Radius.notice
        SharedFileCardBody(item: item, thumbnail: resolvedSharedFileThumbnail(center: center, key: key, item: item))
            .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { box.frame = $0 }
            .opacity(pressed ? 0.7 : 1)
            .contentShape(RoundedRectangle(cornerRadius: cardRadius, style: .continuous))
            .onTapGesture { center.tap(item, sessionId: env.session) }
            .onLongPressGesture(minimumDuration: 0.4, maximumDistance: 12) {
                openMenu(item: item)
            } onPressingChanged: { pressed = $0 }
            // The card is a button; its control reads as the action it does (ui-spec §9).
            .accessibilityElement(children: .contain)
            .accessibilityChildren {
                SharedFileAccessibility(
                    item: item,
                    act: { center.runMenuAction($0, item: item, sessionId: env.session) },
                    tap: { center.tap(item, sessionId: env.session) }
                )
            }
            .task(id: MediaProbeKey(session: env.session, fileID: item.fileID, downloaded: item.status == .downloaded)) {
                if item.status == .downloaded {
                    await center.loadMedia(
                        key,
                        name: item.displayName,
                        kind: item.kind,
                        hasMediaDuration: item.hasMediaDuration_p,
                        hasDurationText: !item.durationText.isEmpty
                    )
                }
            }
            #if DEBUG
            .task { await SharedFileDebug.autoMenu(for: item, open: { openMenu(item: item) }) }
            .debugSignal("sharedfile.tap." + item.fileID) { center.tap(item, sessionId: env.session) }
            .debugSignal("sharedfile.menu." + item.fileID) { openMenu(item: item) }
            .debugSignal("sharedfile.quiet." + item.fileID) { center.startDownload(key, autoOpenIfStaying: false) }
            .debugSignal("sharedfile.photos." + item.fileID) { center.saveToPhotos(key, item: item) }
            #endif
    }

    private struct MediaProbeKey: Equatable {
        let session: String
        let fileID: String
        let downloaded: Bool
    }

    private func openMenu(item: PBSessionSharedFileItem) {
        let frame = box.frame
        guard frame.width > 0 else { return }
        SharedFileMenu.present(SharedFileMenuRequest(item: item, env: env, frame: frame, insets: SystemSheets.top()?.view.window?.safeAreaInsets ?? .zero, context: context))
    }
}

/// VoiceOver's view of a card: the card as a button reading Core's `a11y_label` and doing its primary action,
/// the control as its own button, and the long press's menu as actions.
private struct SharedFileAccessibility: View {
    let item: PBSessionSharedFileItem
    let act: (PBSharedFileMenuAction) -> Void
    let tap: () -> Void

    var body: some View {
        Color.clear
            .accessibilityLabel(item.a11YLabel.rendered())
            .accessibilityAddTraits(.isButton)
            .accessibilityAction(.default, tap)
            .accessibilityActions {
                ForEach(item.menuItems.filter(\.enabled), id: \.action) { menuItem in
                    Button(menuItem.label.rendered()) { act(menuItem.action) }
                }
            }
        if item.primaryAction != .unspecified, item.hasPrimaryLabel {
            Color.clear
                .accessibilityLabel(item.primaryLabel.rendered())
                .accessibilityAddTraits(.isButton)
                .accessibilityAction(.default, tap)
        }
    }
}

// MARK: The card itself

/// The card as drawn: a Core ViewModel in, a picture out. `lifted` is how the long press shows it floating.
struct SharedFileCardBody: View {
    let item: PBSessionSharedFileItem
    var thumbnail: UIImage?
    var lifted = false
    var width: CGFloat = 296

    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        let wide = sizeClass == .regular
        let cardRadius: CGFloat = wide ? DS.Radius.wide : DS.Radius.notice
        let away = item.status == .offline || item.status == .cleaned
        let gone = item.status == .cleaned
        // At the accessibility sizes the words need the width of the column: the card spreads over it and the control
        // goes under the words, at the right, instead of taking a third of the 296 away from them.
        let stacked = typeSize.isAccessibilitySize
        let words = VStack(alignment: .leading, spacing: 2) {
            MiddleEllipsisName(name: item.displayName, head: item.nameHead, tail: item.nameTail, large: typeSize >= .xxxLarge)
                .foregroundStyle(gone ? DS.ink3 : away ? DS.ink2 : DS.ink)
            Text(verbatim: item.subtitle.rendered())
                .font(.footnote).monospacedDigit()
                .foregroundStyle(subtitleInk)
                .fixedSize(horizontal: false, vertical: true)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        Group {
            if stacked {
                VStack(alignment: .leading, spacing: 10) {
                    HStack(alignment: .top, spacing: 12) {
                        SharedFileTile(kind: item.kind, thumbnail: away ? nil : thumbnail, dimmed: away)
                        words
                    }
                    if item.primaryAction != .unspecified {
                        SharedFileControlView(item: item).frame(maxWidth: .infinity, alignment: .trailing)
                    }
                }
            } else {
                HStack(spacing: 12) {
                    SharedFileTile(kind: item.kind, thumbnail: away ? nil : thumbnail, dimmed: away)
                    words
                    SharedFileControlView(item: item)
                }
            }
        }
        .padding(.leading, 10).padding(.trailing, 12).padding(.vertical, 10)
        .frame(maxWidth: stacked ? .infinity : width, alignment: .leading)
        .background(lifted ? DS.pop : DS.card, in: RoundedRectangle(cornerRadius: cardRadius, style: .continuous))
    }

    private var subtitleInk: Color {
        if item.subtitleIsError { return DS.red }
        if item.status == .cleaned { return DS.ink3 }
        return DS.ink2
    }
}

/// 15 points, 600: one line with the middle left out using Core's `name_head`/`name_tail`, or two lines at the largest sizes.
struct MiddleEllipsisName: View {
    let name: String
    let head: String
    let tail: String
    let large: Bool
    var font: Font = .subheadline.weight(.semibold)
    var tracking: CGFloat = -0.1

    var body: some View {
        if large {
            Text(verbatim: name).font(font).tracking(tracking)
                .lineLimit(2).truncationMode(.middle)
        } else {
            let h = head.isEmpty ? name : head
            HStack(spacing: 0) {
                Text(verbatim: h).lineLimit(1).truncationMode(.tail)
                if !tail.isEmpty { Text(verbatim: tail).lineLimit(1).fixedSize().layoutPriority(1) }
            }
            .font(font).tracking(tracking)
        }
    }
}

// MARK: The tile

private enum SharedFileKindSymbol {
    static func symbol(_ kind: PBSharedFileKind) -> String {
        switch kind {
        case .video: "video"
        case .image: "photo"
        case .audio: "music.note"
        case .archive: "doc.zipper"
        case .pdf, .doc, .other, .unspecified, .UNRECOGNIZED: "doc"
        }
    }
}

struct SharedFileTile: View {
    let kind: PBSharedFileKind
    var thumbnail: UIImage?
    var dimmed = false
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        let tileRadius: CGFloat = sizeClass == .regular ? 6 : 12
        ZStack {
            DS.sel
            Image(systemName: SharedFileKindSymbol.symbol(kind))
                .scaledFont(22, weight: .regular, relativeTo: .title3)
                .foregroundStyle(DS.ink)
            if let thumbnail {
                Image(uiImage: thumbnail).resizable().scaledToFill().frame(width: 44, height: 44).clipped()
                if kind == .video {
                    RadialGradient(colors: [.black.opacity(0.28), .clear], center: .center, startRadius: 0, endRadius: 26)
                    Image(systemName: "play.fill").scaledFont(16, relativeTo: .callout).foregroundStyle(.white)
                }
            }
        }
        .frame(width: 44, height: 44)
        .clipShape(RoundedRectangle(cornerRadius: tileRadius, style: .continuous))
        .animation(Motion.enter(), value: thumbnail != nil)
        .opacity(dimmed ? 0.55 : 1)
        .accessibilityHidden(true)
    }
}

// MARK: The control

/// The one control at the card's right. Its pieces cross-fade, 0.9 to 1, 200 ms (ui-spec §4).
struct SharedFileControlView: View {
    let item: PBSessionSharedFileItem

    private enum Piece: Hashable { case arrow, grey, ring, open, retry, none }

    private var piece: Piece {
        switch item.status {
        case .available: .arrow
        case .offline: .grey
        case .downloading, .paused: .ring
        case .downloaded: .open
        case .failed: .retry
        case .cleaned, .unspecified, .UNRECOGNIZED: .none
        }
    }

    var body: some View {
        ZStack {
            switch item.status {
            case .available: ArrowCircle(color: DS.link)
            case .offline: ArrowCircle(color: DS.ink3)
            case .downloading: ProgressRing(progress: item.progress, paused: false, enabled: item.primaryEnabled)
            case .paused: ProgressRing(progress: item.progress, paused: true, enabled: item.primaryEnabled)
            case .downloaded: Pill(text: item.primaryLabel.rendered())
            case .failed: Pill(text: item.primaryLabel.rendered())
            case .cleaned, .unspecified, .UNRECOGNIZED: EmptyView()
            }
        }
        .id(piece)
        .transition(Motion.reduced ? .opacity : .opacity.combined(with: .scale(scale: 0.9)))
        .animation(Motion.enter(), value: piece)
        .accessibilityHidden(true)
    }
}

/// The arrow of the mockup: a stem and a head, 2.4 of a 24 unit box.
private struct ArrowShape: Shape {
    func path(in rect: CGRect) -> Path {
        let s = rect.width / 24
        var p = Path()
        p.move(to: CGPoint(x: rect.minX + 12 * s, y: rect.minY + 5 * s))
        p.addLine(to: CGPoint(x: rect.minX + 12 * s, y: rect.minY + 18 * s))
        p.move(to: CGPoint(x: rect.minX + 7 * s, y: rect.minY + 13 * s))
        p.addLine(to: CGPoint(x: rect.minX + 12 * s, y: rect.minY + 18 * s))
        p.addLine(to: CGPoint(x: rect.minX + 17 * s, y: rect.minY + 13 * s))
        return p
    }
}

private struct ArrowCircle: View {
    let color: Color
    var body: some View {
        ZStack {
            Circle().fill(DS.soft)
            // 15 points, drawn at 24 units: a line 1.5 points wide is 2.4 units.
            ArrowShape().stroke(color, style: StrokeStyle(lineWidth: 1.5, lineCap: .round, lineJoin: .round)).frame(width: 15, height: 15)
        }
        .frame(width: 30, height: 30)
    }
}

private struct ProgressRing: View {
    let progress: Double
    let paused: Bool
    let enabled: Bool

    var body: some View {
        let fraction = min(1, max(0, progress))
        let ink = enabled ? DS.link : DS.ink3
        ZStack {
            Circle().stroke(DS.soft, lineWidth: 2.6)
            Circle().trim(from: 0, to: fraction)
                .stroke(ink, style: StrokeStyle(lineWidth: 2.6, lineCap: .round))
                .rotationEffect(.degrees(-90))
                // Grows with the bytes, not in steps.
                .animation(Motion.reduced ? nil : .linear(duration: 0.4), value: fraction)
            if paused {
                ArrowShape().stroke(ink, style: StrokeStyle(lineWidth: 1.4, lineCap: .round, lineJoin: .round)).frame(width: 13, height: 13)
            } else {
                RoundedRectangle(cornerRadius: 2.5, style: .continuous).fill(ink).frame(width: 9, height: 9)
            }
        }
        // The mockup's ring is 30 across with its stroke on a radius of 13.
        .padding(2)
        .frame(width: 30, height: 30)
    }
}

private struct Pill: View {
    let text: String
    var body: some View {
        Text(verbatim: text).font(.subheadline.weight(.semibold)).foregroundStyle(DS.link)
            .lineLimit(1).fixedSize()
            .padding(.horizontal, 14).frame(minHeight: 30)
            .background(DS.soft, in: Capsule())
    }
}
