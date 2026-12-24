import RACore
// Buttons and notices of design-system §6, built on the system's controls: a blue text action, the grey notice.
import SwiftUI

/// A blue text action: 重试, 详情, 「还有 3 件」. At least 44 tall to the finger; `danger` makes it red.
struct LinkButton: View {
    private let title: String
    private let chevron: Bool
    private let danger: Bool
    private let action: () -> Void

    init(_ title: String, chevron: Bool = false, danger: Bool = false, action: @escaping () -> Void) {
        self.title = title
        self.chevron = chevron
        self.danger = danger
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 2) {
                Text(title)
                if chevron { Image(systemName: "chevron.right").imageScale(.small).accessibilityHidden(true) }
            }
            .foregroundStyle(danger ? DS.red : DS.link)
            .frame(minHeight: DS.minHit)
            .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
    }
}

/// How a notice reads (design-system §6 「提示条」).
enum NoticeTone: Sendable {
    /// `ink2` on grey.
    case plain
    /// A failure: red text on grey.
    case error
    /// Wants you to act: `orangeInk` on `orangeSoft`.
    case attention
}

/// A notice in a page: 13, on grey with a radius of 18, at most one text action at its right.
struct Notice: View {
    private let text: String
    private let tone: NoticeTone
    private let symbol: String?
    private let action: String?
    private let onAction: (() -> Void)?

    init(_ text: String, tone: NoticeTone = .plain, symbol: String? = nil, action: String? = nil, onAction: (() -> Void)? = nil) {
        self.text = text
        self.tone = tone
        self.symbol = symbol
        self.action = action
        self.onAction = onAction
    }

    var body: some View {
        let ink: Color = tone == .error ? DS.red : DS.ink
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) { message(ink); act }
            VStack(alignment: .trailing, spacing: 0) { message(ink); act }
        }
        .font(.subheadline)
        .padding(.leading, 14).padding(.trailing, action == nil ? 14 : 6)
        .padding(.vertical, action == nil ? 10 : 0)
        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
        .background {
            CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.notice, style: .continuous))
        }
    }

    private func message(_ ink: Color) -> some View {
        HStack(spacing: 10) {
            if tone == .attention {
                WaitAlertBadge(symbol: symbol)
            } else if let symbol {
                Image(systemName: symbol)
                    .foregroundStyle(tone == .error ? DS.red : DS.ink2)
                    .accessibilityHidden(true)
            }
            Text(text).fixedSize(horizontal: false, vertical: true)
        }
        .foregroundStyle(ink)
        .padding(.vertical, action == nil ? 0 : 10)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    @ViewBuilder private var act: some View {
        if let action, let onAction {
            LinkButton(action, action: onAction).fontWeight(.semibold).padding(.horizontal, 8).fixedSize()
        }
    }
}

/// The title filter: `soft` capsule 40 pt tall, `ink2` icon and placeholder ("按标题筛选").
struct FilterField: View {
    @Binding var text: String
    var prompt: String? = nil
    var autoFocus = false
    var onDismissEmpty: (() -> Void)? = nil
    var resolvedPrompt: String { prompt ?? L10n.homeFilterTitle() }
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass").foregroundStyle(DS.ink2).accessibilityHidden(true)
            TextField("", text: $text, prompt: Text(resolvedPrompt).foregroundStyle(DS.ink2))
                .focused($focused)
                .submitLabel(.search)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .foregroundStyle(DS.ink)
                .tint(DS.link)
                .accessibilityLabel(resolvedPrompt)
                .onKeyPress(.escape) {
                    text = ""
                    onDismissEmpty?()
                    return .handled
                }
            if !text.isEmpty || onDismissEmpty != nil {
                Button {
                    if !text.isEmpty {
                        text = ""
                    } else {
                        focused = false
                        onDismissEmpty?()
                    }
                } label: {
                    Image(systemName: !text.isEmpty ? "xmark.circle.fill" : "xmark")
                        .foregroundStyle(DS.ink2)
                        .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                        .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
                .padding(.trailing, -8)
                .accessibilityLabel(L10n.homeClearFilter())
            }
        }
        .font(.subheadline)
        .padding(.horizontal, 14)
        .frame(minHeight: 40)
        .background(DS.soft, in: Capsule())
        .frame(minHeight: DS.minHit)
        .contentShape(Capsule())
        .onTapGesture { focused = true }
        .onAppear {
            if autoFocus { focused = true }
        }
        .onChange(of: focused) { _, isFocused in
            if !isFocused && text.isEmpty {
                onDismissEmpty?()
            }
        }
    }
}
