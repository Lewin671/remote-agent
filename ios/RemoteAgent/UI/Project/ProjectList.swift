// Core-driven project lists (`CoreProjectRow`, `CoreProjectList`) shared across
// Home scope menu, PickProject, and ManageProjects.
import RACore
import RAProto
import SwiftUI

/// One project row rendered directly from `PBCoreProjectRowView`.
struct CoreProjectRow<Trailing: View, Accessory: View>: View {
    private let row: PBCoreProjectRowView
    private let hint: String?
    private let action: () -> Void
    private let onRetry: (() -> Void)?
    private let trailing: Trailing
    private let accessory: Accessory
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.inSheetGroup) private var inGroup

    init(
        row: PBCoreProjectRowView,
        hint: String? = nil,
        onRetry: (() -> Void)? = nil,
        action: @escaping () -> Void,
        @ViewBuilder trailing: () -> Trailing,
        @ViewBuilder accessory: () -> Accessory
    ) {
        self.row = row
        self.hint = hint
        self.onRetry = onRetry
        self.action = action
        self.trailing = trailing()
        self.accessory = accessory()
    }

    var body: some View {
        let saveError = row.saveError.rendered()
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 0) {
                Button(action: action) {
                    HStack(spacing: 12) {
                        Avatar(row.key, size: 22)
                        VStack(alignment: .leading, spacing: 0) {
                            Text(row.name.rendered())
                                .font(.body.weight(.semibold))
                                .ink(DS.ink)
                                .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                            Text(row.subtitle.rendered())
                                .font(.footnote)
                                .ink(DS.ink2)
                                .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                                .truncationMode(.middle)
                            if row.syncing {
                                IconText(Mark.progress, L10n.projectsIosSyncing(), style: .footnote)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        trailing
                    }
                    .padding(.vertical, 6)
                    .frame(minHeight: 52)
                }
                .buttonStyle(RowPressStyle())
                .accessibilityHint(hint ?? "")
                accessory
            }
            if !saveError.isEmpty {
                HStack(alignment: .firstTextBaseline, spacing: 0) {
                    Text(saveError)
                        .font(.footnote)
                        .ink(DS.red)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if let onRetry, row.canRetrySave {
                        TextAction(L10n.commonRetry(), style: .footnote.weight(.semibold), enabled: true, alignment: .trailing, action: onRetry)
                    }
                }
                .padding(.leading, 34)
                .padding(.top, -10)
            }
        }
        .bottomLine(inGroup ? .clear : DS.hair, startInset: 34)
    }
}

extension CoreProjectRow where Accessory == EmptyView {
    init(
        row: PBCoreProjectRowView,
        hint: String? = nil,
        onRetry: (() -> Void)? = nil,
        action: @escaping () -> Void,
        @ViewBuilder trailing: () -> Trailing
    ) {
        self.init(row: row, hint: hint, onRetry: onRetry, action: action, trailing: trailing, accessory: { EmptyView() })
    }
}

/// Core-rendered project listing (`pinned`, `others`, `titled`, `canSearch`, `emptyMatch`).
struct CoreProjectList<First: View, Row: View>: View {
    private let listing: PBCoreProjectListingView
    private let onSearch: ((String) -> Void)?
    private let onNew: () -> Void
    private let first: First
    private let row: (PBCoreProjectRowView) -> Row
    /// In a bottom sheet: each run of rows is a white card of radius 18 with a hairline between rows.
    private let sheet: Bool
    @State private var search = ""

    init(
        listing: PBCoreProjectListingView,
        onSearch: ((String) -> Void)? = nil,
        onNew: @escaping () -> Void,
        sheet: Bool = false,
        @ViewBuilder first: () -> First,
        @ViewBuilder row: @escaping (PBCoreProjectRowView) -> Row
    ) {
        self.sheet = sheet
        self.listing = listing
        self.onSearch = onSearch
        self.onNew = onNew
        self.first = first()
        self.row = row
    }

    var body: some View {
        let query = listing.searchQuery
        let pinned = listing.pinned
        let others = listing.others
        let emptyMatch = listing.emptyMatch.rendered()
        if listing.canSearch {
            FilterBox(text: $search, placeholder: L10n.projectsSearch(), inset: 0)
                .padding(.bottom, 4)
                .onChange(of: search) { _, q in
                    onSearch?(q)
                }
                .onChange(of: listing.searchQuery) { _, q in
                    if q.isEmpty && !search.isEmpty { search = "" }
                }
                // A fresh list must not inherit another list's query. Clearing on
                // disappear would fire when a List scrolls the field off screen.
                .onAppear {
                    if search.isEmpty && !listing.searchQuery.isEmpty {
                        onSearch?("")
                    }
                }
        }
        if query.isEmpty {
            if sheet && First.self != EmptyView.self { SheetGroup { first } } else { first }
        }
        if listing.titled && !pinned.isEmpty && !others.isEmpty {
            FieldLabel(L10n.projectsPinned())
        }
        rows(pinned)
        if listing.titled && !pinned.isEmpty && !others.isEmpty {
            FieldLabel(L10n.projectsOthers())
        }
        rows(others)
        if !emptyMatch.isEmpty {
            Hint(emptyMatch).padding(.bottom, 8)
        }
        if sheet { SheetGroup { newButton } } else { newButton }
    }

    @ViewBuilder private func rows(_ list: [PBCoreProjectRowView]) -> some View {
        if sheet {
            if !list.isEmpty {
                SheetGroup {
                    ForEach(Array(list.enumerated()), id: \.element.key) { i, pr in
                        if i > 0 { RowSeparator().padding(.leading, 34) }
                        row(pr)
                    }
                }
            }
        } else {
            ForEach(list, id: \.key) { row($0) }
        }
    }

    private var newButton: some View {
        Button(action: onNew) {
            HStack(spacing: 12) {
                SymbolImage("plus", size: 18, color: DS.link, relativeTo: .subheadline).frame(width: 22)
                Text(L10n.projectsNew()).font(.body.weight(.semibold)).ink(DS.link)
            }
            .frame(maxWidth: .infinity, minHeight: 52, alignment: .leading)
        }
        .buttonStyle(RowPressStyle())
    }
}

extension CoreProjectList where First == EmptyView {
    init(
        listing: PBCoreProjectListingView,
        onSearch: ((String) -> Void)? = nil,
        onNew: @escaping () -> Void,
        sheet: Bool = false,
        @ViewBuilder row: @escaping (PBCoreProjectRowView) -> Row
    ) {
        self.init(listing: listing, onSearch: onSearch, onNew: onNew, sheet: sheet, first: { EmptyView() }, row: row)
    }
}

private struct RemoveProjectConfirm: ViewModifier {
    @Binding var key: String?
    let name: String
    let onConfirm: @MainActor (String) -> Void
    @State private var shownKey = ""
    @State private var shownName = ""

    func body(content: Content) -> some View {
        content
            .onChange(of: key, initial: true) { _, new in
                if let new {
                    shownKey = new
                    shownName = name.isEmpty ? new : name
                }
            }
            .confirm(
                isPresented: Binding(get: { key != nil }, set: { if !$0 { key = nil } }),
                title: L10n.projectsRemoveTitle(name: shownName),
                text: L10n.projectsRemoveExplanation(),
                confirm: L10n.commonRemove(),
                danger: true
            ) {
                onConfirm(shownKey)
            }
    }
}

extension View {
    func removeProjectConfirm(_ key: Binding<String?>, name: String = "", onConfirm: @escaping @MainActor (String) -> Void) -> some View {
        modifier(RemoveProjectConfirm(key: key, name: name, onConfirm: onConfirm))
    }
}
