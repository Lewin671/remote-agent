import RACore
// What floats under a session's title (design-system §6 「会话顶部与视图切换」
// 「提示条」): the glass segmented control 聊天 / 终端, and the strips of
// glass under it, for the connection, a schedule, the terminal's size.
import SwiftUI

/// A segmented control on glass: the chosen one is a light slider (`paper`,
/// mid grey in the dark), never ink. A choice that cannot be made now is
/// greyed; `dot` marks one that wants a look (a popup in the terminal).
struct GlassSegmented: View {
    let items: [String]
    @Binding var selected: Int
    var enabled: (Int) -> Bool = { _ in true }
    var dot: Int?
    var fullWidth = false
    /// Smaller words with less beside them, for the levels of a setting (`LevelSegments`).
    var dense = false
    @Namespace private var slider
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var still

    var body: some View {
        HStack(spacing: 0) {
            ForEach(items.indices, id: \.self) { i in
                let on = i == selected
                let can = enabled(i)
                Button {
                    guard can, !on else { return }
                    withAnimation(still ? nil : Motion.enter()) { selected = i }
                } label: {
                    HStack(spacing: 4) {
                        // As wide as its container, a segment cannot grow with its words: they give a little instead of being cut.
                        Text(items[i]).lineLimit(1).minimumScaleFactor(fullWidth ? 0.75 : 1)
                        if dot == i && !on { Dot(DS.waitB, size: 7) }
                    }
                    .scaledFont(dense ? 13 : 14, weight: .semibold, relativeTo: .subheadline)
                    .foregroundStyle(!can ? DS.ink3 : (on ? DS.ink : DS.ink2))
                    .padding(.horizontal, dense ? 2 : fullWidth ? 10 : 16)
                    .padding(.vertical, 6)
                    .frame(minWidth: fullWidth ? 0 : 64, maxWidth: fullWidth ? .infinity : nil, minHeight: 30)
                    .background {
                        if on {
                            Capsule()
                                .fill(DS.segOn)
                                .overlay {
                                    if scheme == .dark {
                                        Capsule().strokeBorder(Color.white.opacity(0.16), lineWidth: 0.5)
                                    }
                                }
                                .shadow(color: DS.thumbShadow(dark: scheme == .dark), radius: 3, y: 1.5)
                                .matchedGeometryEffect(id: "slider", in: slider)
                        }
                    }
                    .contentShape(Capsule())
                    .frame(minHeight: DS.minHit)
                }
                .buttonStyle(PressScale())
                .disabled(!can)
                .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
            }
        }
        .padding(.horizontal, 3)
        .background {
            Capsule().fill(DS.soft).padding(.vertical, 4)
        }
        // A choice that Core answers comes back outside the tap's own animation; the slider still slides.
        .animation(still ? nil : Motion.enter(), value: selected)
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
    }
}

/// The levels of one setting over the whole width (推理强度, 上下文窗口), in a sheet and in the model panel alike: as many
/// as six share the row. `selected` is nil while none of them holds.
struct LevelSegments: View {
    let items: [String]
    let selected: Int?
    var enabled = true
    let onPick: (Int) -> Void

    var body: some View {
        GlassSegmented(
            items: items,
            selected: Binding(get: { selected ?? -1 }, set: { Haptics.selection(); onPick($0) }),
            enabled: { _ in enabled }, fullWidth: true, dense: true
        )
        // Laid out as tall as it looks (36): what is around it counts from the track, not from the area it answers to.
        .padding(.vertical, -4)
        .accessibilityElement(children: .contain)
    }
}

/// The segmented control that chooses a computer (client-v58 新项目 · 选目录): each segment is an online
/// dot or a grey one and the whole name. Names that do not fit the width slide sideways, never wrap or
/// cut; a computer that is not online is greyed and cannot be chosen.
struct MachineSegmented: View {
    struct Item: Identifiable, Equatable {
        let id: String
        let name: String
        let online: Bool
    }

    let items: [Item]
    @Binding var selected: String
    @Namespace private var slider
    @State private var width: CGFloat = 0
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var still

    var body: some View {
        GlassGroup {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 0) {
                    ForEach(items) { item in
                        let on = item.id == selected
                        Button {
                            guard item.online, !on else { return }
                            Haptics.selection()
                            withAnimation(still ? nil : Motion.enter()) { selected = item.id }
                        } label: {
                            HStack(spacing: 6) {
                                StatusMark(item.online ? .online : .off)
                                Text(item.name).lineLimit(1).fixedSize()
                            }
                            .font(.footnote.weight(on ? .semibold : .regular))
                            .foregroundStyle(item.online ? DS.ink : DS.ink3)
                            .padding(.horizontal, 14)
                            .frame(minWidth: max(0, (width - 8) / CGFloat(max(items.count, 1))), minHeight: 32)
                            .background {
                                if on {
                                    Capsule().fill(DS.segOn)
                                        .shadow(color: DS.thumbShadow(dark: scheme == .dark), radius: 2, y: 1)
                                        .matchedGeometryEffect(id: "slider", in: slider)
                                }
                            }
                            .contentShape(Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(!item.online)
                        .accessibilityLabel(item.name)
                        .accessibilityValue(item.online ? L10n.commonIosOnline() : L10n.commonIosOffline())
                        .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
                    }
                }
                .padding(4)
            }
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
            .background(DS.soft, in: Capsule())
        }
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
    }
}

/// A strip of glass under the title: an icon, one sentence (13, `ink2`), at
/// most one text action. `tone` `.attention` is the orange one (a security
/// reminder); `.error` writes the sentence red.
struct GlassStrip: View {
    let text: String
    var symbol: String?
    /// Draws the system's spinner in place of an icon: 正在重连….
    var spinning = false
    var tone: NoticeTone = .plain
    var action: String?
    var onAction: (() -> Void)?

    var body: some View {
        let ink: Color = tone == .error ? DS.red : DS.ink
        HStack(spacing: 8) {
            if spinning {
                ProgressView().controlSize(.mini).tint(DS.ink2)
            } else if tone == .attention {
                WaitAlertBadge(symbol: symbol, size: 22)
            } else if let symbol {
                Image(systemName: symbol)
                    .foregroundStyle(tone == .error ? DS.red : DS.ink2)
                    .accessibilityHidden(true)
            }
            Text(text).foregroundStyle(ink).lineLimit(2).frame(maxWidth: .infinity, alignment: .leading)
            if let action, let onAction {
                // It is touched on 44, a little more than the strip is high.
                LinkButton(action, action: onAction).fontWeight(.semibold).fixedSize().padding(.vertical, -2)
            }
        }
        .font(.footnote)
        .padding(.leading, 12).padding(.trailing, action == nil ? 14 : 10)
        .frame(minHeight: 40)
        .background(DS.soft, in: Capsule())
        .accessibilityElement(children: .combine)
    }
}
