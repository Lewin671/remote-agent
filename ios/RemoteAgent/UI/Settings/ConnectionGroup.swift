import RACore
import RAProto
import SwiftUI

/// The way straight to one computer: whether it may be used, what is in use now and, while it does not come about, what was tried.
struct DirectSettingsSheet: View {
    let machineID: String
    let view: PBConnectionGroupView
    let diag: PBDirectDiagnosticsViewModel
    let onToggle: (Bool) -> Void
    let onRetry: () -> Void
    let onOpenDiag: () -> Void
    let onCloseDiag: () -> Void
    let onClose: () -> Void

    @State private var copied = false

    var body: some View {
        // Until its own checks are in, the sheet does not show another computer's.
        let diag = diag.machineID.isEmpty || diag.machineID == machineID ? diag : PBDirectDiagnosticsViewModel()
        let failed = diag.prefError.rendered()
        let footer = (diag.hasEffectiveFooterText ? diag.effectiveFooterText : view.footerText).rendered()
        VStack(alignment: .leading, spacing: 0) {
            SheetHead(L10n.transportDirect(), action: L10n.commonDone(), onAction: onClose)
            if !failed.isEmpty { Banner(failed, tone: .error).padding(.bottom, 12) }
            SheetGroup {
                ToggleRow(L10n.transportRowAllowDirect(), isOn: Binding(get: { view.toggleChecked }, set: { onToggle($0) })).disabled(!view.toggleEnabled)
                if view.showStatus {
                    RowSeparator().padding(.horizontal, DS.Space.card)
                    DirectRow(mark: mark, title: view.statusText.rendered(), color: DS.ink2, detail: view.detailText.rendered(), value: view.metricText.rendered())
                }
            }
            if diag.showDiagnostics { checks(diag) }
            if !footer.isEmpty { Hint(footer) }
        }
        .task(id: machineID) { onOpenDiag() }
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(1.5))
            if !Task.isCancelled { copied = false }
        }
        .onDisappear(perform: onCloseDiag)
    }

    private var mark: PBDiagCheckMark {
        switch view.stage {
        case .direct: .online
        case .connecting, .measuring: .run
        default: .off
        }
    }

    @ViewBuilder private func checks(_ diag: PBDirectDiagnosticsViewModel) -> some View {
        FieldLabel(L10n.transportDiagSectionAuto())
        let why = diag.bodyText.rendered()
        if !why.isEmpty {
            Text(why).font(.footnote).ink(DS.ink2).padding(.horizontal, DS.Space.sheetText).padding(.bottom, 10)
        }
        SheetGroup {
            ForEach(Array(diag.checks.enumerated()), id: \.offset) { i, check in
                // The line starts where the words do.
                if i > 0 { RowSeparator().padding(.leading, 34).padding(.trailing, DS.Space.card) }
                DirectRow(mark: check.mark, title: check.labelText.rendered(), detail: check.detailText.rendered(), value: check.statusText.rendered())
            }
        }
        Btn(diag.retryLabel.rendered(), kind: .primary, enabled: diag.canRetry, busy: diag.trying, action: onRetry).padding(.top, 16)
        Button {
            UIPasteboard.general.string = diag.reportText.rendered()
            copied = true
        } label: {
            HStack(spacing: 6) {
                SymbolImage(copied ? "checkmark" : "doc.on.doc", size: 15, color: copied ? DS.ink2 : DS.link, relativeTo: .subheadline)
                Text(copied ? L10n.transportRowDiagCopied() : L10n.transportRowDiagCopySupport()).font(.subheadline.weight(.semibold)).ink(copied ? DS.ink2 : DS.link)
            }
            .hitTarget()
        }
        .buttonStyle(PressStyle())
        .frame(maxWidth: .infinity)
    }
}

/// A state of the way there: its mark, what it is with a line under it, and how it stands at the end.
struct DirectRow: View {
    let mark: PBDiagCheckMark
    let title: String
    var color: Color = DS.ink
    let detail: String
    let value: String

    var body: some View {
        HStack(spacing: 10) {
            Group {
                if mark == .run { Mark(Mark.progress, color: DS.ink, size: 13, relativeTo: .body) } else { Dot(mark == .online ? DS.green : DS.faint) }
            }
            // The ring of a try is wider than the dot it replaces; the words stay where they are.
            .frame(width: 8)
            VStack(alignment: .leading, spacing: 1) {
                Text(title).font(.body).ink(color)
                if !detail.isEmpty { Text(detail).font(.footnote).ink(DS.ink2) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if !value.isEmpty { Text(value).font(.callout).monospacedDigit().ink(DS.ink2) }
        }
        .padding(.horizontal, DS.Space.card).padding(.vertical, 8)
        .frame(minHeight: 52)
        .accessibilityElement(children: .combine)
    }
}
