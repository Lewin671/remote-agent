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
                        Avatar(row.key, size: 34)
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
                .padding(.leading, 46)
                .padding(.top, -10)
            }
        }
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
    /// Each run of rows is a card of its own under its title: a `SheetGroup` in a bottom sheet, rows of the `List`
    /// this is put in on a page, which swipe.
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
        let titled = listing.titled && !pinned.isEmpty && !others.isEmpty
        if listing.canSearch {
            FilterBox(text: $search, placeholder: L10n.projectsSearch(), inset: sheet ? 0 : DS.Space.card)
                .padding(.bottom, sheet ? 0 : 12)
                .modifier(ProjectListPlainRow())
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
        // In a sheet a card is 12 under what is over it, and 6 under a title of its own.
        let leads = sheet && query.isEmpty && First.self != EmptyView.self
        if leads {
            SheetGroup(inset: DS.Space.card) { first }.padding(.top, listing.canSearch ? 12 : 0)
        } else if query.isEmpty {
            first
        }
        let above = leads || listing.canSearch
        rows(pinned, title: titled ? L10n.projectsPinned() : nil, above: above)
        rows(others, title: titled ? L10n.projectsOthers() : nil, above: above || !pinned.isEmpty, underCard: !pinned.isEmpty)
        if !emptyMatch.isEmpty {
            Hint(emptyMatch).padding(.horizontal, sheet ? 0 : DS.Space.page).padding(.bottom, 8).modifier(ProjectListPlainRow())
        }
        if sheet {
            SheetGroup(inset: DS.Space.card) { newButton }.padding(.top, above || !pinned.isEmpty || !others.isEmpty ? 12 : 0)
        } else {
            newButton.modifier(ProjectListCardRow(gap: 12))
        }
    }

    @ViewBuilder private func rows(_ list: [PBCoreProjectRowView], title: String?, above: Bool, underCard: Bool = false) -> some View {
        if list.isEmpty {
            EmptyView()
        } else if sheet {
            if let title { FieldLabel(title) }
            SheetGroup(inset: DS.Space.card) {
                ForEach(Array(list.enumerated()), id: \.element.key) { i, pr in
                    if i > 0 { RowSeparator().padding(.leading, 46) }
                    row(pr)
                }
            }
            .padding(.top, title == nil && above ? 12 : 0)
        } else {
            // The rows of a page's card leave nothing under it; every other card leaves 12.
            if let title { GroupLabel(title).padding(.top, underCard ? 12 : 0).modifier(ProjectListPlainRow()) }
            ForEach(Array(list.enumerated()), id: \.element.key) { i, pr in
                row(pr)
                    .overlay(alignment: .top) { if i > 0 { RowSeparator().padding(.leading, 46) } }
                    .modifier(ProjectListCardRow(first: i == 0, last: i == list.count - 1))
            }
        }
    }

    private var newButton: some View {
        Button(action: onNew) {
            HStack(spacing: 12) {
                // As wide as the avatars, so that the words start where the names do.
                SymbolImage("plus", size: 18, color: DS.link, relativeTo: .subheadline).frame(width: 34)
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

/// A row of a page's `List` with its part of a card behind it, `gap` below what is above. A card the list drew
/// itself would have a radius and margins of its own on the iPad, and no rim.
private struct ProjectListCardRow: ViewModifier {
    var first = true
    var last = true
    var gap: CGFloat = 0

    func body(content: Content) -> some View {
        content
            .padding(.top, gap)
            .listRowInsets(EdgeInsets(top: 0, leading: DS.Space.card * 2, bottom: 0, trailing: DS.Space.card * 2))
            .listRowSeparator(.hidden)
            .listRowBackground(
                // The whole outline, cut where the next row goes on with it.
                PageCardGround()
                    .padding(.top, first ? 0 : -60).padding(.bottom, last ? 0 : -60)
                    .clipped()
                    .padding(.init(top: gap, leading: DS.Space.card, bottom: 0, trailing: DS.Space.card))
            )
    }
}

/// A row of a page's `List` that stands on the wall between the cards; in a sheet it changes nothing.
private struct ProjectListPlainRow: ViewModifier {
    func body(content: Content) -> some View {
        content
            .listRowInsets(EdgeInsets())
            .listRowSeparator(.hidden)
            .listRowBackground(Color.clear)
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
