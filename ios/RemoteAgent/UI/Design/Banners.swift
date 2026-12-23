// Notices (`design.md` §4, §6): `card` ground with radius 22 on pages (`soft` in sheets/strips),
// leading icon (orange circle only when attention is needed — never an orange background),
// `ink` text, and at most one trailing `link` text action.
import SwiftUI

enum BannerTone: Sendable { case plain, warn, error }

struct Banner: View {
    private let text: String
    private let tone: BannerTone
    private let action: String?
    private let actionEnabled: Bool
    private let onAction: (() -> Void)?
    private let icon: String?

    init(_ text: String, tone: BannerTone = .plain, action: String? = nil, actionEnabled: Bool = true, onAction: (() -> Void)? = nil, icon: String? = nil) {
        self.text = text
        self.tone = tone
        self.action = action
        self.actionEnabled = actionEnabled
        self.onAction = onAction
        self.icon = icon
    }

    var body: some View {
        let ink: Color = tone == .error ? DS.red : DS.ink
        HStack(spacing: 10) {
            if tone == .warn {
                ZStack {
                    Circle().fill(DS.waitGradient)
                    Mark(icon ?? "exclamationmark", color: .white, size: 12, relativeTo: .footnote)
                }
                .frame(width: 24, height: 24)
            } else if let icon {
                Mark(icon, color: tone == .error ? DS.red : DS.ink2, size: 13, relativeTo: .footnote)
            }
            Text(text).font(.subheadline).ink(ink).padding(.vertical, 10).frame(maxWidth: .infinity, alignment: .leading)
            if let action, let onAction {
                Button(action: onAction) {
                    Text(action).font(.subheadline.weight(.semibold)).ink(actionEnabled ? DS.link : DS.ink3).lineLimit(1).fixedSize().padding(.horizontal, 8).hitTarget()
                }
                .buttonStyle(PressStyle())
                .disabled(!actionEnabled)
            }
        }
        .padding(.leading, 14).padding(.trailing, action != nil && onAction != nil ? 6 : 14)
        .frame(minHeight: 44)
        .background {
            CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.notice, style: .continuous))
        }
    }
}
