import RACore
import RAProto
import SwiftUI

/// 账户额度: renders Core's `PBQuotaViewModel` directly.
struct QuotaScreen: View {
    let machine: String
    @Environment(AccountContext.self) private var context

    var body: some View {
        let vm = context.core.quota
        QuotaScreenContent(vm: vm.machineID == machine ? vm : PBQuotaViewModel())
            .task(id: machine) { await context.coreHost.openQuota(machineID: machine) }
    }
}

/// Pure presentation body for `PBQuotaViewModel`, usable directly by golden snapshot tests.
struct QuotaScreenContent: View {
    let vm: PBQuotaViewModel

    var body: some View {
        let subtitle = vm.found ? vm.subtitle.rendered() : ""
        SettingsPage {
            if !vm.found {
                let empty = vm.emptyText.rendered()
                if !empty.isEmpty {
                    PageNote(empty)
                }
            } else {
                content(vm)
            }
        }
        .navBar(
            L10n.settingsAccountQuota(),
            subtitle: subtitle.isEmpty ? nil : subtitle
        )
    }

    @ViewBuilder private func content(_ vm: PBQuotaViewModel) -> some View {
        let offlineNotice = vm.offlineNotice.rendered()
        if !offlineNotice.isEmpty {
            GroupNote(offlineNotice, color: DS.orangeInk)
        }
        if vm.hasBanner {
            let msg = vm.banner.message.rendered()
            if !msg.isEmpty {
                GroupNote(msg, color: vm.banner.severity == .full ? DS.red : DS.orangeInk)
            }
        }
        ForEach(Array(vm.sections.enumerated()), id: \.offset) { _, section in
            ForEach(Array(section.accounts.enumerated()), id: \.offset) { _, acct in
                accountView(acct)
            }
        }
        let emptyText = vm.emptyText.rendered()
        if vm.sections.isEmpty && !emptyText.isEmpty {
            GroupNote(emptyText)
        }
        let footer = vm.footerNote.rendered()
        if !footer.isEmpty {
            GroupNote(footer)
        }
    }

    @ViewBuilder private func accountView(_ acct: PBQuotaAccountGroupView) -> some View {
        if !acct.groups.isEmpty {
            let error = acct.errorText.rendered()
            ForEach(Array(acct.groups.enumerated()), id: \.offset) { idx, group in
                GroupLabel(group.headerText.rendered())
                if idx == 0 && !error.isEmpty {
                    GroupNote(error, color: DS.red)
                }
                GroupCard {
                    for row in group.rows {
                        QuotaWindow(row: row)
                    }
                }
            }
        } else {
            GroupLabel(acct.headerText.rendered())
            GroupCard {
                QuotaState(acct.emptyTitle.rendered(), acct.emptyDetail.rendered(), isError: acct.emptyIsError)
            }
        }

        let freshness = acct.freshnessText.rendered()
        if !freshness.isEmpty {
            GroupNote(freshness)
        }
        let status = acct.statusText.rendered()
        if !status.isEmpty {
            GroupNote(status)
        }
    }
}

/// What a group says instead of windows: not supported, waiting, or failed.
private struct QuotaState: View {
    private let title: String
    private let detail: String
    private let isError: Bool

    init(_ title: String, _ detail: String, isError: Bool) {
        self.title = title
        self.detail = detail
        self.isError = isError
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(.body.weight(.semibold)).ink(isError ? DS.red : DS.ink)
            if !detail.isEmpty {
                Text(detail).font(.footnote).ink(DS.ink2)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 14).padding(.vertical, 10)
        .accessibilityElement(children: .combine)
    }
}

/// One usage window: its name, what is left, a bar of it, and when it resets.
private struct QuotaWindow: View {
    let row: PBQuotaRowView
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let ink: Color = switch row.tone {
        case .full: DS.red
        case .warn: DS.orangeInk
        case .stale: DS.ink3
        default: DS.ink2
        }
        let fill: Color = switch row.tone {
        case .full: DS.red
        case .warn: DS.orange
        case .stale: DS.ink3
        // Plenty left is a quiet bar, as on the computer's page (§6 额度): a full ink bar per window shouts when there are many.
        default: DS.barFg
        }
        let meta = row.metaText.rendered()
        let head = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2))
            : AnyLayout(HStackLayout(spacing: 8))
        VStack(alignment: .leading, spacing: 0) {
            head {
                Text(row.label.rendered()).font(.body).ink(DS.ink).frame(maxWidth: .infinity, alignment: .leading)
                Text(row.remainingText.rendered()).font(.subheadline).ink(ink)
            }
            if row.hasPercent_p {
                let frac = min(1, max(0, Double(row.remainingPercent) / 100.0))
                GeometryReader { geo in
                    Capsule().fill(DS.fill2)
                        .overlay(alignment: .leading) {
                            Capsule().fill(fill).frame(width: geo.size.width * frac)
                        }
                }
                .frame(height: 4)
                .padding(.top, 8)
                .accessibilityHidden(true)
            }
            if !meta.isEmpty { Text(meta).font(.footnote).ink(DS.ink2).padding(.top, 8) }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 14).padding(.vertical, 10)
        .accessibilityElement(children: .combine)
    }
}
