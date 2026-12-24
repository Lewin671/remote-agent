// Choosing one of a few (docs/design-system.md §6): a segmented pill picks
// one value of a setting (自动 / 亮色 / 暗色). The view switch 聊天 / 终端 is
// `GlassSegmented`.
import RAProto
import SwiftUI

/// A segmented control for the values of one setting: a `fill2` capsule, the chosen one a light slider (`paper`, mid grey in the dark), never ink.
struct SegPick: View {
    private let items: [String]
    @Binding private var selected: Int
    @Environment(\.colorScheme) private var scheme

    init(_ items: [String], selected: Binding<Int>) {
        self.items = items
        _selected = selected
    }

    var body: some View {
        // Side by side when the words fit the width; otherwise, as at accessibility text sizes, one under another.
        ViewThatFits(in: .horizontal) {
            pill(stacked: false)
            pill(stacked: true)
        }
        .accessibilityElement(children: .contain)
    }

    @ViewBuilder private func segments(stacked: Bool) -> some View {
        ForEach(items.indices, id: \.self) { i in
            let on = i == selected
            Button {
                if !on {
                    selected = i
                    Haptics.selection()
                }
            } label: {
                Group {
                    if stacked {
                        Text(items[i]).multilineTextAlignment(.leading).fixedSize(horizontal: false, vertical: true)
                    } else {
                        Text(items[i]).lineLimit(1)
                    }
                }
                .font(.subheadline.weight(.semibold)).ink(on ? DS.ink : DS.ink2)
                    .padding(.horizontal, 12)
                    .frame(minWidth: 52, maxWidth: stacked ? .infinity : nil, minHeight: 30, alignment: stacked ? .leading : .center)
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
                        }
                    }
                    // The pill is 36 pt tall; each segment is 44 to the finger.
                    .frame(minHeight: DS.minHit)
                    .contentShape(Rectangle())
            }
            .buttonStyle(PressScale())
            .accessibilityAddTraits(on ? .isSelected : [])
        }
    }

    @ViewBuilder private func pill(stacked: Bool) -> some View {
        if stacked {
            VStack(spacing: 2) { segments(stacked: true) }
                .padding(.horizontal, 3)
                .background { RoundedRectangle(cornerRadius: 22, style: .continuous).fill(DS.soft).padding(.vertical, 4) }
        } else {
            // As wide as its words: beside a label it is never squeezed into dots.
            HStack(spacing: 2) { segments(stacked: false) }
                .padding(.horizontal, 3)
                .background { Capsule().fill(DS.soft).padding(.vertical, 4) }
                .fixedSize()
        }
    }
}

/// A name and the few values it takes; the values go below the name when the row is too narrow for both.
struct SegRow: View {
    private let title: String
    private let items: [String]
    private let enabled: Bool
    @Binding private var selected: Int
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.onSheetSurface) private var onSheet

    init(_ title: String, _ items: [String], selected: Binding<Int>, enabled: Bool = true) {
        self.title = title
        self.items = items
        self.enabled = enabled
        _selected = selected
    }

    var body: some View {
        let name = Text(title).font(.body).ink(DS.ink)
        let pick = SegPick(items, selected: $selected).accessibilityLabel(title)
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) {
                name.lineLimit(1).fixedSize()
                Spacer(minLength: 10)
                pick
            }
            VStack(alignment: .leading, spacing: 2) {
                name.padding(.top, 11)
                ScrollView(.horizontal, showsIndicators: false) { pick }
            }
            .padding(.bottom, 5)
        }
        .padding(.horizontal, 16)
        .frame(maxWidth: .infinity, minHeight: width == .regular ? 46 : onSheet ? 52 : 54, alignment: .leading)
        .disabled(!enabled)
        .opacity(enabled ? 1 : 0.6)
    }
}

/// The context box of 会话设置: the percent, what it is of, and one action (压缩).
struct ContextBox: View {
    private let percent: Int
    private let warn: Bool
    private let detail: String
    private let action: String?
    private let enabled: Bool
    private let onAction: () -> Void

    init(percent: Int, warn: Bool = false, detail: String, action: String? = nil, enabled: Bool = true, onAction: @escaping () -> Void = {}) {
        self.percent = percent
        self.warn = warn
        self.detail = detail
        self.action = action
        self.enabled = enabled
        self.onAction = onAction
    }

    var body: some View {
        HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 0) {
                // Nearly full is the one case a count turns orange (design-system §1).
                Text("\(percent)%").font(.title2.bold()).ink(warn ? DS.waitInk : DS.ink)
                Text(detail).font(.footnote).ink(DS.ink2)
            }
            .accessibilityElement(children: .combine)
            Spacer(minLength: 0)
            if let action {
                TextAction(action, color: enabled ? DS.link : DS.ink2, style: .body.weight(.semibold), enabled: enabled, alignment: .center, action: onAction)
            }
        }
        .padding(.horizontal, DS.Space.card).padding(.vertical, 14)
        .background { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)) }
    }
}

/// Shared 22 pt circular checkbox indicator: unchecked `1.5pt DS.ink3` ring, checked `DS.pri` fill + `DS.priInk` check.
struct CheckCircle: View {
    let checked: Bool
    @ScaledMetric(relativeTo: .body) private var side: CGFloat = 22

    var body: some View {
        let d = min(max(side, 22), 30)
        ZStack {
            if checked {
                Circle().fill(DS.pri)
                Image(systemName: "checkmark")
                    .scaledFont(11, weight: .bold, relativeTo: .caption)
                    .foregroundStyle(DS.priInk)
            } else {
                Circle().strokeBorder(DS.ink3, lineWidth: 1.5)
            }
        }
        .frame(width: d, height: d)
        .accessibilityHidden(true)
    }
}

/// Full-row tappable circular checkbox row with hardware-keyboard focus ring and VoiceOver selection trait.
struct CheckRow<Content: View>: View {
    @Binding private var isOn: Bool
    private let content: Content

    init(isOn: Binding<Bool>, @ViewBuilder content: () -> Content) {
        self._isOn = isOn
        self.content = content()
    }

    var body: some View {
        Button {
            isOn.toggle()
            Haptics.selection()
        } label: {
            HStack(alignment: .center, spacing: 12) {
                CheckCircle(checked: isOn)
                content
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxWidth: .infinity, minHeight: DS.minHit, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
        .focusEffectDisabled(false)
        .accessibilityRepresentation {
            Toggle(isOn: $isOn) { content }
        }
    }
}

extension CheckRow where Content == AnyView {
    init(_ text: String, isOn: Binding<Bool>) {
        self.init(isOn: isOn) {
            AnyView(
                Text(text)
                    .font(.body)
                    .foregroundStyle(DS.ink)
                    .multilineTextAlignment(.leading)
            )
        }
    }
}

