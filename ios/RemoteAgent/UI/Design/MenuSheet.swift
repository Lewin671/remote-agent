// A ⋯ menu as a bottom sheet as tall as its rows (design-system §6
// 「弹层与对话框」): what it is about in bold at the top, then its rows in
// cards, no centred buttons and no separate 取消.
// A setting reads 「名称 …… 值 ›」; danger is red; a row that cannot be
// chosen now is greyed with why under it; one that runs in place shows
// its progress, and its failure in red, and the sheet stays.
import SwiftUI

extension View {
    /// A ⋯ menu over this view: `groups` of rows, `info` at the top.
    func menuSheet<Info: View>(isPresented: Binding<Bool>, groups: [[SheetAction]], @ViewBuilder info: @escaping () -> Info) -> some View {
        modifier(MenuSheetHost(isPresented: isPresented, groups: groups, info: info))
    }
}

/// A row that closes the menu acts once the sheet has gone: a dialog or sheet
/// it brings up would otherwise come up under one still leaving, and a field
/// there would not get the keyboard.
struct AfterDismiss {
    private var pending: (() -> Void)?

    /// What runs now: the action of a row that keeps the menu open, else nothing until `dismissed`.
    mutating func choose(_ action: @escaping () -> Void, keepOpen: Bool) -> (() -> Void)? {
        if keepOpen { return action }
        pending = action
        return nil
    }

    /// The sheet has gone: the action chosen, once.
    mutating func dismissed() -> (() -> Void)? {
        defer { pending = nil }
        return pending
    }
}

private struct MenuSheetHost<Info: View>: ViewModifier {
    @Binding var isPresented: Bool
    let groups: [[SheetAction]]
    let info: () -> Info
    @State private var after = AfterDismiss()

    func body(content: Content) -> some View {
        content.kitSheet(isPresented: $isPresented, onDismiss: { after.dismissed()?() }) {
            MenuSheet(groups: groups.filter { !$0.isEmpty }, info: info()) { a in
                if let now = after.choose(a.action, keepOpen: a.keepOpen) { now() } else { isPresented = false }
            }
        }
    }
}

private struct MenuSheet<Info: View>: View {
    let groups: [[SheetAction]]
    let info: Info
    let choose: (SheetAction) -> Void
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        // Leaving while a choice is running would drop its answer.
        let busy = groups.joined().contains { $0.busy }
        VStack(alignment: .leading, spacing: 12) {
            // 16 to the first card, where the cards are 12 apart.
            if Info.self != EmptyView.self { info.padding(.horizontal, DS.Space.sheetText).padding(.bottom, 4) }
            ForEach(groups.indices, id: \.self) { g in
                SheetGroup {
                    ForEach(groups[g].indices, id: \.self) { i in
                        if i > 0 { RowSeparator().padding(.horizontal, DS.Space.card) }
                        row(groups[g][i])
                    }
                }
            }
        }
        .interactiveDismissDisabled(busy)
    }

    private func row(_ a: SheetAction) -> some View {
        let ink = !a.enabled ? DS.ink3 : a.busy ? DS.ink2 : a.value != nil ? DS.ink : a.danger ? DS.red : a.warn ? DS.waitInk : DS.ink
        return Button {
            if a.danger && a.value == nil { Haptics.destructive() }
            choose(a)
        } label: {
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 8) {
                        if a.busy { Spinner(color: DS.ink2).frame(width: 15, height: 15).accessibilityHidden(true) }
                        Text(a.text).font(.body).ink(ink)
                    }
                    if !a.note.isEmpty { Text(a.note).font(.footnote).ink(a.noteError ? DS.red : DS.ink2) }
                }
                // The name keeps its room; a long value (a model) is what gives way.
                .layoutPriority(1)
                Spacer(minLength: 0)
                if let value = a.value {
                    HStack(spacing: 4) {
                        Text(value).font(.callout).ink(!a.enabled ? DS.ink3 : a.danger ? DS.red : a.warn ? DS.waitInk : DS.ink2).lineLimit(1)
                        Arrow(DS.ink3)
                    }
                }
            }
            .multilineTextAlignment(.leading)
            .padding(.horizontal, DS.Space.card).padding(.vertical, 8)
            .frame(maxWidth: .infinity, minHeight: width == .regular ? 46 : 52, alignment: .leading)
        }
        .buttonStyle(RowPressStyle())
        .disabled(!a.enabled || a.busy)
    }
}

extension View {
    /// A bottom sheet's own ground (`DS.sheet`, top corners 34, grouped rows on `DS.group`, transparent nav bar).
    func sheetSurface() -> some View {
        scrollContentBackground(.hidden)
            .toolbarBackground(.hidden, for: .navigationBar)
            .environment(\.groupedSurface, false)
            .environment(\.onSheetSurface, true)
            .background(DS.sheet.ignoresSafeArea())
            .presentationBackground(DS.sheet)
            .presentationCornerRadius(DS.Radius.sheet)
            .presentationDragIndicator(.visible)
            .tint(DS.link)
    }
}
