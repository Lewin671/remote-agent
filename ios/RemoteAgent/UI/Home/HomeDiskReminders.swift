// The disk reminder cards at the top of 会话 (ui-spec B1, 界面稿 v2 「主页提醒」): one for each online computer whose disk is
// under 10 GB, the tightest first; orange, and red under 2 GB. A card opens that computer's 电脑状态. It has no close:
// it goes when the space is back. It sits under the sentence and the notices, above what waits for you, on the page's
// own card colour (ui-rulings 3).
import RACore
import RAProto
import SwiftUI

struct HomeDiskReminders: View {
    let reminders: [PBDiskReminderView]
    var horizontalInset: CGFloat = DS.Space.card
    @Environment(Navigator.self) private var nav

    var body: some View {
        if !reminders.isEmpty {
            VStack(spacing: 8) {
                ForEach(reminders, id: \.machineID) { r in
                    let title = r.title.rendered()
                    let detail = r.detail.rendered()
                    Button { nav.open(.machineStorage(id: r.machineID)) } label: {
                        DiskReminderCard(critical: r.critical, title: title, detail: detail)
                    }
                    .buttonStyle(PressScale())
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel([title, detail].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator()))
                    .accessibilityAddTraits(.isButton)
                    .accessibilityIdentifier("disk-reminder-\(r.machineID)")
                }
            }
            .padding(.horizontal, horizontalInset)
        }
    }
}

private struct DiskReminderCard: View {
    let critical: Bool
    let title: String
    let detail: String

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.notice, style: .continuous)
        HStack(spacing: 11) {
            ZStack {
                if critical {
                    Circle().fill(DS.redFill)
                } else {
                    Circle().fill(DS.waitGradient)
                }
                Image(systemName: StatusSymbol.disk.rawValue)
                    .scaledFont(14, weight: .semibold, relativeTo: .subheadline)
                    .foregroundStyle(.white)
            }
            .frame(width: 28, height: 28)
            .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 1) {
                Text(title).scaledFont(14.5, weight: .semibold, relativeTo: .subheadline).foregroundStyle(DS.ink).fixedSize(horizontal: false, vertical: true)
                Text(detail).scaledFont(13.5, relativeTo: .footnote).foregroundStyle(DS.ink2).fixedSize(horizontal: false, vertical: true)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            Arrow(DS.ink3)
        }
        .padding(.init(top: 12, leading: 15, bottom: 12, trailing: 15))
        .frame(maxWidth: .infinity, minHeight: DS.minHit)
        .background { CardGround(shape: shape) }
        .contentShape(shape)
    }
}
