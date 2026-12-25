import RACore
// Lists (docs/design-system.md §6): section labels, grouped cards on a grey
// page and their rows, the choices of a sheet, and the notes that stand in
// for a list that is empty, loading or failed.
import SwiftUI

/// The title over a group (14, `ink2`): 20 under the card before it, 12 of which that card leaves itself, and 6 over its
/// own. At its end how many there are, or what can be done with them.
struct GroupLabel: View {
    private let text: String
    private let trailing: String
    private let action: String?
    private let actionEnabled: Bool
    private let onAction: () -> Void

    init(_ text: String, trailing: String = "", action: String? = nil, actionEnabled: Bool = true, onAction: @escaping () -> Void = {}) {
        self.text = text
        self.trailing = trailing
        self.action = action
        self.actionEnabled = actionEnabled
        self.onAction = onAction
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(text).scaledFont(14, weight: .semibold, relativeTo: .subheadline).ink(DS.ink2).accessibilityAddTraits(.isHeader)
            Spacer(minLength: 0)
            if let action {
                LabelAction(action, enabled: actionEnabled, action: onAction).padding(.vertical, -13)
            } else if !trailing.isEmpty {
                Text(trailing).scaledFont(14, relativeTo: .subheadline).ink(DS.ink2)
            }
        }
        .padding(.init(top: 8, leading: DS.Space.page, bottom: 6, trailing: DS.Space.page))
    }
}

/// What can be done with a group, at the end of its title (编辑, 有新结果, 全部标为已读): as large as the title, and 44 × 44 to the finger.
struct LabelAction: View {
    private let title: String
    private let size: CGFloat
    private let weight: Font.Weight
    private let style: Font.TextStyle
    private let enabled: Bool
    private let action: () -> Void

    init(_ title: String, size: CGFloat = 14, weight: Font.Weight = .semibold, relativeTo style: Font.TextStyle = .subheadline, enabled: Bool = true, action: @escaping () -> Void) {
        self.title = title
        self.size = size
        self.weight = weight
        self.style = style
        self.enabled = enabled
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            Text(title)
                .scaledFont(size, weight: weight, relativeTo: style)
                .foregroundStyle(enabled ? DS.link : DS.ink3)
                .lineLimit(1)
                .fixedSize()
                .padding(.leading, 8)
                .frame(minWidth: DS.minHit, minHeight: DS.minHit, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
        .disabled(!enabled)
    }
}

/// Collects the rows of a `GroupCard` one by one, so that a line can be
/// drawn between each two. Rows may be written out, come from an `if` or a
/// `for`, or be handed over together: an array of views, or a `ForEach`,
/// whose every element is then a row of its own.
@resultBuilder
enum RowsBuilder {
    static func buildExpression<V: View>(_ row: V) -> [AnyView] { [AnyView(row)] }
    static func buildExpression<V: View>(_ rows: [V]) -> [AnyView] { rows.map { AnyView($0) } }
    static func buildExpression(_ rows: [AnyView]) -> [AnyView] { rows }
    static func buildExpression<Data: RandomAccessCollection, ID: Hashable, Row: View>(_ each: ForEach<Data, ID, Row>) -> [AnyView] {
        each.data.map { AnyView(each.content($0)) }
    }
    static func buildBlock(_ rows: [AnyView]...) -> [AnyView] { rows.flatMap { $0 } }
    static func buildOptional(_ rows: [AnyView]?) -> [AnyView] { rows ?? [] }
    static func buildEither(first rows: [AnyView]) -> [AnyView] { rows }
    static func buildEither(second rows: [AnyView]) -> [AnyView] { rows }
    static func buildArray(_ rows: [[AnyView]]) -> [AnyView] { rows.flatMap { $0 } }
}

/// A grouped list: 16 in from the sides of the page, a hairline between its rows. `icons` where its rows begin with one
/// (`GRow.lead`): the hairline then begins under their words. `margins: false` in a column that keeps its own.
struct GroupCard: View {
    private let rows: [AnyView]
    private let icons: Bool
    private let margins: Bool
    @ScaledMetric(relativeTo: .body) private var iconColumn = GRow.iconColumn
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.onSheetSurface) private var onSheet

    init(icons: Bool = false, margins: Bool = true, @RowsBuilder rows: () -> [AnyView]) {
        self.icons = icons
        self.margins = margins
        self.rows = rows()
    }

    var body: some View {
        let radius = onSheet ? DS.Radius.group : DS.Radius.page(width)
        VStack(spacing: 0) {
            ForEach(rows.indices, id: \.self) { i in
                if i > 0 {
                    Rectangle().fill(DS.hair).frame(height: 0.5)
                        .padding(.leading, icons ? 16 + iconColumn + 10 : 16)
                        .padding(.trailing, 16)
                        .accessibilityHidden(true)
                }
                rows[i]
            }
        }
        .background { CardGround(shape: RoundedRectangle(cornerRadius: radius, style: .continuous)) }
        .clipShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
        .padding(margins ? .init(top: 0, leading: 16, bottom: 12, trailing: 16) : .init())
    }
}

/// Shares a row's width between its text and its value. Both on one line
/// when they fit. When they do not, the text takes the room: the value keeps
/// what the text leaves, and at least `valueShare` of the row, wrapping or
/// cut inside that. An `HStack` cannot say this: it hands a flexible value
/// its full share before it knows the text needs more, which set a long
/// computer name three lines deep beside a two-character 在线.
private struct RowSplit: Layout {
    var spacing: CGFloat = 10
    var valueShare: CGFloat = 0.4

    /// The widths of the text (the first subview) and the value (the second) in `width`.
    private func widths(_ subviews: Subviews, in width: CGFloat?) -> (text: CGFloat, value: CGFloat) {
        let text = subviews[0].sizeThatFits(.unspecified).width
        let value = subviews[1].sizeThatFits(.unspecified).width
        guard let width, width.isFinite else { return (text, value) }
        let room = max(0, width - spacing)
        if text + value <= room { return (text, value) }
        let kept = min(value, max(room * valueShare, room - text))
        return (room - kept, kept)
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        guard subviews.count == 2 else { return subviews.first?.sizeThatFits(proposal) ?? .zero }
        let w = widths(subviews, in: proposal.width)
        let text = subviews[0].sizeThatFits(ProposedViewSize(width: w.text, height: nil))
        let value = subviews[1].sizeThatFits(ProposedViewSize(width: w.value, height: nil))
        let natural = w.text + spacing + w.value
        let width = proposal.width.flatMap { $0.isFinite ? $0 : nil } ?? natural
        return CGSize(width: width, height: max(text.height, value.height))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        guard subviews.count == 2 else {
            subviews.first?.place(at: bounds.origin, proposal: ProposedViewSize(bounds.size))
            return
        }
        let w = widths(subviews, in: bounds.width)
        subviews[0].place(
            at: CGPoint(x: bounds.minX, y: bounds.midY), anchor: .leading, proposal: ProposedViewSize(width: w.text, height: nil))
        subviews[1].place(
            at: CGPoint(x: bounds.maxX, y: bounds.midY), anchor: .trailing, proposal: ProposedViewSize(width: w.value, height: nil))
    }
}

/// A row in a group: 17, with a value (16) at the right.
///
/// The text has the row's room first: a long one runs to two lines beside
/// a short value before either is cut, and a long value (a version, a
/// path) keeps at least two fifths of the row.
///
/// A row that goes somewhere has a `chevron`, after its value, or at its end
/// without one; one that does something is blue (`action`) or red
/// (`danger`), its chevron right after the text and an `icon` such as a plus
/// before it. At accessibility text sizes the value moves under the text,
/// to the right, instead of squeezing it (design-system §6).
struct GRow: View {
    fileprivate static let iconColumn: CGFloat = 22
    private let text: String
    private let tag: String?
    private let tagA11y: String?
    private let sub: String?
    private let value: String?
    private let valueTail: String?
    private let chevron: Bool
    private let menu: Bool
    private let isAction: Bool
    private let danger: Bool
    private let enabled: Bool
    private let valueColor: Color?
    private let tailColor: Color?
    private let valueStrong: Bool
    private let valueLines: Int?
    private let onTap: (() -> Void)?
    private var lead: AnyView?
    private var subView: AnyView?
    private var valueLead: AnyView?
    private var trailing: AnyView?
    @ScaledMetric(relativeTo: .body) private var iconColumn = GRow.iconColumn
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.horizontalSizeClass) private var width

    /// `sub` is a second line under the text, 13 muted: what a client runs on, a computer's quota in short.
    /// `menu` marks a value that is picked from a menu (`MenuRow`) with ⌃⌄, where `chevron` marks one that opens a page.
    /// `valueTail` follows the value after a dot, or stands on a line of its own under it when both do not fit on one: a value too long for its line is cut, the tail is not.
    init(
        _ text: String, tag: String? = nil, tagA11y: String? = nil, sub: String? = nil, value: String? = nil, valueTail: String? = nil, chevron: Bool = false, menu: Bool = false, action: Bool = false, danger: Bool = false,
        enabled: Bool = true, valueColor: Color? = nil, tailColor: Color? = nil, valueStrong: Bool = false, valueLines: Int? = 2, onTap: (() -> Void)? = nil
    ) {
        self.text = text
        self.tag = tag
        self.tagA11y = tagA11y
        self.sub = sub
        self.value = value
        self.valueTail = valueTail
        self.chevron = chevron
        self.menu = menu
        isAction = action
        self.danger = danger
        self.enabled = enabled
        self.valueColor = valueColor
        self.tailColor = tailColor
        self.valueStrong = valueStrong
        self.valueLines = valueLines
        self.onTap = onTap
    }

    /// An icon before the text, in a column that grows with the words: those of a card's rows begin on one line.
    func lead<V: View>(@ViewBuilder _ view: () -> V) -> GRow {
        var row = self
        row.lead = AnyView(view())
        return row
    }

    /// Custom subtitle content when segments use mixed emphasis or colors.
    func subView<V: View>(@ViewBuilder _ view: () -> V) -> GRow {
        var row = self
        row.subView = AnyView(view())
        return row
    }

    /// What stands right before the value and moves with it: a status dot, the turning circle of a value being read.
    func valueLead<V: View>(@ViewBuilder _ view: () -> V) -> GRow {
        var row = self
        row.valueLead = AnyView(view())
        return row
    }

    /// What stands at the row's end, after its value: a segmented pill, a check.
    func trailing<V: View>(@ViewBuilder _ view: () -> V) -> GRow {
        var row = self
        row.trailing = AnyView(view())
        return row
    }

    private var ink: Color { danger ? DS.red : isAction ? DS.link : enabled ? DS.ink : DS.ink2 }

    private var title: some View {
        // At accessibility sizes nothing is cut: the row grows instead (design-system §6).
        let lines: Int? = typeSize.isAccessibilitySize ? nil : 2
        return VStack(alignment: .leading, spacing: 1) {
            HStack(alignment: .firstTextBaseline, spacing: 0) {
                Text(text).font(.body).ink(ink).lineLimit(lines)
                if let tag, !tag.isEmpty {
                    DisambiguatorTag(code: tag, a11y: tagA11y)
                        .padding(.leading, 6)
                }
                if chevron && isAction { Arrow(ink, style: .body).padding(.leading, 4) }
            }
            if let subView {
                subView.font(.footnote).lineLimit(lines)
            } else if let sub, !sub.isEmpty {
                Text(sub).font(.footnote).ink(DS.ink2).lineLimit(lines)
            }
        }
    }

    private var first: Text { Text(value ?? "").font(.callout).fontWeight(valueStrong ? .semibold : nil).foregroundStyle(valueColor ?? DS.ink2) }
    private var tail: Text? { valueTail.map { Text($0).font(.callout).foregroundStyle(tailColor ?? DS.ink2) } }

    private var valueInOneLine: some View {
        (tail.map { first + Text(" · ").font(.callout).foregroundStyle(DS.ink2) + $0 } ?? first).multilineTextAlignment(.trailing)
    }

    @ViewBuilder private var valueText: some View {
        if let tail {
            ViewThatFits(in: .horizontal) {
                valueInOneLine.lineLimit(1)
                VStack(alignment: .trailing, spacing: 0) {
                    first
                    tail
                }
                .lineLimit(1)
            }
        } else {
            valueInOneLine.lineLimit(valueLines)
        }
    }

    @ViewBuilder private var valueMark: some View {
        if menu { MenuMark() } else if chevron { Arrow(DS.ink3) }
    }

    @ViewBuilder private var row: some View {
        if value != nil, typeSize.isAccessibilitySize {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 10) {
                    lead?.frame(width: iconColumn)
                    title.frame(maxWidth: .infinity, alignment: .leading)
                    trailing
                }
                // A lead and a value that do not fit in one line go one under the other, to the right.
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 4) {
                        Spacer(minLength: 0)
                        valueLead.padding(.trailing, 1)
                        valueInOneLine
                        valueMark
                    }
                    HStack(alignment: .top, spacing: 4) {
                        Spacer(minLength: 0)
                        VStack(alignment: .trailing, spacing: 0) {
                            valueLead
                            valueInOneLine
                        }
                        valueMark
                    }
                }
            }
            .padding(.horizontal, 16).padding(.vertical, 8)
        } else {
            HStack(spacing: 10) {
                lead?.frame(width: iconColumn)
                if value != nil {
                    RowSplit {
                        title.padding(.vertical, 11)
                        HStack(spacing: 4) {
                            valueLead.padding(.trailing, 1)
                            // The value is measured first. Two words of about one width would each be handed half, and one of them cut though both fit.
                            valueText.layoutPriority(1)
                            valueMark
                        }
                        .padding(.vertical, 8)
                    }
                    .frame(maxWidth: .infinity)
                } else {
                    title.padding(.vertical, 11).frame(maxWidth: .infinity, alignment: .leading)
                }
                trailing
                if chevron && value == nil && !isAction { Arrow(DS.ink3) }
            }
            .padding(.horizontal, 16)
        }
    }

    var body: some View {
        let rowHeight: CGFloat = width == .regular ? 46 : 54
        let shown = row.frame(maxWidth: .infinity, minHeight: rowHeight, alignment: .leading).opacity(enabled ? 1 : 0.6)
        if let onTap {
            Button(action: onTap) { shown }.buttonStyle(RowPressStyle()).disabled(!enabled)
        } else {
            shown.accessibilityElement(children: .combine)
        }
    }
}

/// ⌃⌄ after a value that is picked from a menu.
struct MenuMark: View {
    var body: some View { SymbolImage("chevron.up.chevron.down", style: .footnote, color: DS.ink3) }
}

/// A row whose value is picked from the system's menu. A touch anywhere on it opens the menu.
struct MenuRow: View {
    let text: String
    let options: [String]
    @Binding var selection: Int
    var enabled = true

    var body: some View {
        Menu {
            Picker(text, selection: $selection) {
                ForEach(options.indices, id: \.self) { Text(options[$0]).tag($0) }
            }
        } label: {
            GRow(text, value: options.indices.contains(selection) ? options[selection] : "", menu: true, enabled: enabled)
                .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
        .disabled(!enabled)
    }
}

/// What a line of a system menu says: what it does and, under it, why it cannot be done now or how it failed.
struct MenuLabel: View {
    private let text: String
    private let note: String
    private let symbol: String

    init(_ text: String, note: String, symbol: String) {
        self.text = text
        self.note = note
        self.symbol = symbol
    }

    var body: some View {
        Text(text)
        if !note.isEmpty { Text(note) }
        Image(systemName: symbol)
    }
}

extension View {
    /// A system menu on a long press, which lifts the view with `ground` under it: what it stands on, from the bottom
    /// up. By itself the menu lifts the view as it is, and a tile or a row lets through what lies under it: the page
    /// that is dimmed, its neighbours, and the shadow it gets while the finger is still down and no menu is open.
    /// `margin` is the room at either side of a row that its list keeps for it.
    func contextMenu<Items: View>(
        on ground: [Color], in shape: some InsettableShape, margin: CGFloat = 0, @ViewBuilder items: () -> Items
    ) -> some View {
        LiftedMenu(base: self, ground: ground, shape: shape, margin: margin, items: items())
    }
}

private struct LiftedMenu<Base: View, S: InsettableShape, Items: View>: View {
    let base: Base
    let ground: [Color]
    let shape: S
    let margin: CGFloat
    let items: Items
    @State private var size = CGSize.zero

    private func under(_ shape: some Shape) -> some View {
        ZStack { ForEach(ground.indices, id: \.self) { shape.fill(ground[$0]) } }
    }

    var body: some View {
        base
            // The system lifts the view itself until the menu is open. On a flat wall the ground can lie there all the
            // time, unseen; a point in from the edge, where a card has its rim.
            .background { if DS.flatWalls { under(shape.inset(by: 1)) } }
            .onGeometryChange(for: CGSize.self) { $0.size } action: { size = $0 }
            .contentShape(.contextMenuPreview, shape)
            .contextMenu { items } preview: {
                base.frame(width: size.width, height: size.height)
                    .padding(.horizontal, margin)
                    .background { under(shape) }
            }
    }
}

/// A row in a group that turns something on or off: the system's switch, green when on as in the mockup.
struct ToggleRow: View {
    private let title: String
    private let sub: String
    @Binding private var isOn: Bool
    private let busy: Bool
    @Environment(\.horizontalSizeClass) private var width

    /// `busy` while the change is still on its way.
    init(_ title: String, sub: String = "", isOn: Binding<Bool>, busy: Bool = false) {
        self.title = title
        self.sub = sub
        _isOn = isOn
        self.busy = busy
    }

    var body: some View {
        Toggle(isOn: $isOn) {
            HStack(spacing: 8) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(title).font(.body).ink(DS.ink)
                    if !sub.isEmpty { Text(sub).font(.footnote).ink(DS.ink2) }
                }
                if busy {
                    Spacer(minLength: 0)
                    Mark(Mark.progress, color: DS.ink2, size: 15, relativeTo: .body)
                }
            }
        }
        .tint(DS.green)
        .padding(.horizontal, 16).padding(.vertical, 8)
        .frame(minHeight: width == .regular ? 46 : 54)
    }
}

/// A choice in a sheet's list: title, optional description, a check when chosen; `icon` goes before the title.
struct ListItem: View {
    private let title: String
    private let desc: String
    private let checked: Bool
    private let enabled: Bool
    private let danger: Bool
    private let small: String
    private let last: Bool
    private let icon: String?
    private let onTap: (() -> Void)?
    private var trailing: AnyView?
    @Environment(\.horizontalSizeClass) private var width

    /// `small` is a note right after the title; `last` leaves out the line under the row.
    init(
        _ title: String, desc: String = "", checked: Bool = false, enabled: Bool = true, danger: Bool = false,
        small: String = "", last: Bool = false, icon: String? = nil, onTap: (() -> Void)? = nil
    ) {
        self.title = title
        self.desc = desc
        self.checked = checked
        self.enabled = enabled
        self.danger = danger
        self.small = small
        self.last = last
        self.icon = icon
        self.onTap = onTap
    }

    /// What stands at the row's end, before the check.
    func trailing<V: View>(@ViewBuilder _ view: () -> V) -> ListItem {
        var row = self
        row.trailing = AnyView(view())
        return row
    }

    var body: some View {
        let ink = !enabled ? DS.ink2 : danger ? DS.red : DS.ink
        let row = HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 0) {
                let name = Text(title).font(.body).ink(ink)
                if !small.isEmpty {
                    // Beside the title when both fit on a line, else under it: a
                    // long model name does not squeeze its note to a column.
                    ViewThatFits(in: .horizontal) {
                        HStack(alignment: .firstTextBaseline, spacing: 4) {
                            if let icon { SymbolImage(icon, style: .body, color: ink) }
                            name.lineLimit(1)
                            Text(small).font(.footnote).ink(DS.ink2).lineLimit(1)
                        }
                        .fixedSize()
                        VStack(alignment: .leading, spacing: 0) {
                            HStack(alignment: .firstTextBaseline, spacing: 4) {
                                if let icon { SymbolImage(icon, style: .body, color: ink) }
                                name
                            }
                            Text(small).font(.footnote).ink(DS.ink2)
                        }
                    }
                } else {
                    HStack(alignment: .firstTextBaseline, spacing: 4) {
                        if let icon { SymbolImage(icon, style: .body, color: ink) }
                        name
                    }
                }
                if !desc.isEmpty { Text(desc).font(.footnote).ink(DS.ink2) }
            }
            .padding(.vertical, 8)
            Spacer(minLength: 0)
            trailing
            if checked { SymbolImage("checkmark", size: 16, color: DS.link) }
        }
        .padding(.horizontal, DS.Space.card)
        .frame(maxWidth: .infinity, minHeight: width == .regular ? 46 : 52, alignment: .leading)
        .overlay(alignment: .bottom) { if !last { RowSeparator().padding(.horizontal, DS.Space.card) } }
        Group {
            if let onTap {
                Button(action: onTap) { row }.buttonStyle(RowPressStyle()).disabled(!enabled)
            } else {
                row.accessibilityElement(children: .combine)
            }
        }
        .accessibilityAddTraits(checked ? .isSelected : [])
    }
}

/// The last row of a list that shows only the models used most: the others open in place.
struct AllModelsRow: View {
    let action: () -> Void
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                Text(L10n.modelsAll()).font(.body).ink(DS.link).frame(maxWidth: .infinity, alignment: .leading)
                Arrow(DS.ink3, direction: .down)
            }
            .padding(.horizontal, DS.Space.card)
            .frame(minHeight: width == .regular ? 46 : 52)
        }
        .buttonStyle(RowPressStyle())
    }
}

/// A 13 grey note under a card in a sheet; red when it says how something failed.
struct Hint: View {
    private let text: String
    private let color: Color
    @Environment(\.onSheetSurface) private var onSheet

    init(_ text: String, color: Color = DS.ink2) {
        self.text = text
        self.color = color
    }

    var body: some View {
        Text(text).font(.footnote).ink(color).frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, onSheet ? DS.Space.sheetText : 0).padding(.top, 8)
    }
}

/// A field title inside a sheet (模型, 推理强度).
struct FieldLabel: View {
    private let text: String
    @Environment(\.onSheetSurface) private var onSheet

    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.footnote.weight(.semibold)).ink(DS.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, onSheet ? DS.Space.sheetText : 0)
            .padding(.top, 16).padding(.bottom, 6)
            .accessibilityAddTraits(.isHeader)
    }
}

/// A centred note on a page that has nothing to list, or is still reading.
struct PageNote: View {
    private let text: String

    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.footnote).ink(DS.ink2).multilineTextAlignment(.center)
            .frame(maxWidth: .infinity).padding(24)
    }
}

/// A page that has nothing to show yet and says what to do about it: a
/// title, a sentence (left out when there is nothing to say), and at most
/// one main action with a text action under it (the layout of
/// 「这台设备已被移出账户」 in the mockup).
struct EmptyState: View {
    private let title: String
    private let text: String
    private let action: String?
    private let onAction: (() -> Void)?
    private let note: String?
    private let link: String?
    private let onLink: (() -> Void)?

    init(
        _ title: String, text: String, action: String? = nil, onAction: (() -> Void)? = nil, note: String? = nil,
        link: String? = nil, onLink: (() -> Void)? = nil
    ) {
        self.title = title
        self.text = text
        self.action = action
        self.onAction = onAction
        self.note = note
        self.link = link
        self.onLink = onLink
    }

    var body: some View {
        VStack(spacing: 0) {
            Text(title).font(.headline).ink(DS.ink).multilineTextAlignment(.center).accessibilityAddTraits(.isHeader)
            if !text.isEmpty { Text(text).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center).padding(.top, 8) }
            if let action, let onAction { Btn(action, kind: .primary, action: onAction).padding(.top, 20) }
            if let note { Text(note).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center).padding(.top, 10).padding(.bottom, 4) }
            if let link, let onLink { TextAction(link, alignment: .center, action: onLink) }
        }
        .padding(.horizontal, 24)
        .frame(maxWidth: 420)
        .frame(maxWidth: .infinity)
    }
}

/// A row that says something is being read: the turning circle and 读取中….
/// It starts where a page's or a sheet's own words do; inside a card, which has margins, `inset` is 0.
struct LoadingRow: View {
    private let suppliedText: String?
    var resolvedText: String { suppliedText ?? L10n.projectsReadingDirectory() }
    private let inset: CGFloat?
    @Environment(\.onSheetSurface) private var onSheet

    init(_ text: String? = nil, inset: CGFloat? = nil) {
        self.suppliedText = text
        self.inset = inset
    }

    var body: some View {
        IconText(Mark.progress, resolvedText)
            .padding(.horizontal, inset ?? (onSheet ? DS.Space.sheetText : DS.Space.page)).padding(.vertical, 12)
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// Grey bars where a list or a chat will be once it is read, `inset` from the sides.
struct Skeleton: View {
    private let inset: CGFloat

    init(inset: CGFloat = DS.Space.l) { self.inset = inset }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            ForEach([0.7, 0.9, 0.5], id: \.self) { share in
                GeometryReader { box in
                    RoundedRectangle(cornerRadius: DS.Radius.inline, style: .continuous).fill(DS.soft)
                        .frame(width: box.size.width * share)
                }
                .frame(height: 12)
            }
        }
        .padding(.horizontal, inset).padding(.vertical, 14)
        .accessibilityElement()
        .accessibilityLabel(L10n.commonIosLoading())
    }
}
