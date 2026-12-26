import RACore
import RAProto
import SwiftUI

/// 什么时候: the timing of a schedule being made or edited. Closing it without 完成 leaves the timing as it was: whoever
/// shows it resets the draft, or closes the form, once it has gone.
struct ScheduleTimingSheet: View {
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context

    var body: some View {
        let form = context.core.scheduleForm, formKey = form.formKey
        ScheduleTimingContent(
            draft: form.timing, mutation: form.mutation, enabled: form.editable,
            onUpdate: { fill in context.dispatch { $0.schedules.scheduleFormUpdateTiming = .with { $0.formKey = formKey; fill(&$0) } } },
            onApply: { fill in
                context.dispatch { $0.schedules.scheduleFormUpdateTiming = .with { $0.formKey = formKey; fill(&$0); $0.apply = true } }
            },
            onApplied: onClose,
            onRetryMutation: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.formKey = formKey } } },
            onAbandonMutation: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.formKey = formKey } } }
        )
    }
}

struct ScheduleTimingContent: View {
    let draft: PBScheduleTimingDraftView
    var mutation: PBScheduleMutationView = PBScheduleMutationView()
    var enabled: Bool = true
    let onUpdate: ((inout PBScheduleFormUpdateTimingAction) -> Void) -> Void
    let onApply: ((inout PBScheduleFormUpdateTimingAction) -> Void) -> Void
    var onApplied: () -> Void = {}
    var onRetryMutation: () -> Void = {}
    var onAbandonMutation: () -> Void = {}

    @State private var interval = DraftTextSync()
    @State private var count = DraftTextSync()
    @State private var zoneSearch = ""
    @State private var pickingZone = false
    @State private var atDirty = false
    @State private var untilDirty = false
    @State private var initialAppliedSeq: UInt64?

    private static let kinds: [PBScheduleTimingKind] = [.once, .daily, .weekly, .interval]
    private static let units: [PBScheduleIntervalUnit] = [.minutes, .hours, .days, .seconds]
    private static let ends: [PBScheduleTimingEnd] = [.never, .count, .date]
    private static let commonZoneIDs = ["Asia/Shanghai", "Asia/Tokyo"]
    private static let posix = Locale(identifier: "en_US_POSIX")

    var body: some View {
        let sheetEnabled = enabled && !mutation.busy
        VStack(alignment: .leading, spacing: 0) {
            SheetHead(L10n.scheduleWhen(), action: draft.doneLabel.rendered(), actionEnabled: draft.timingDoneEnabled, onAction: apply)
            if draft.showMutation {
                ScheduleMutationBanner(mutation: mutation, onRetry: onRetryMutation, onAbandon: onAbandonMutation).padding(.bottom, 12)
            }
            if draft.hasTimingError { Banner(draft.timingError.rendered(), tone: .error).padding(.bottom, 12) }
            GlassSegmented(
                items: [L10n.scheduleOnceSchedules(), L10n.scheduleDaily(), L10n.scheduleWeeklyOn(), L10n.scheduleEvery()],
                selected: Binding(
                    get: { Self.kinds.firstIndex(of: draft.kind) ?? 0 },
                    set: { index in onUpdate { $0.kind = Self.kinds[index] } }
                ),
                enabled: { _ in sheetEnabled },
                fullWidth: true
            )
            .padding(.bottom, 8)
            .accessibilityElement(children: .contain)
            .accessibilityLabel(L10n.scheduleFrequency())
            timeSection(enabled: sheetEnabled).disabled(!sheetEnabled)
            endSection(enabled: sheetEnabled).disabled(!sheetEnabled).padding(.top, timeNote.isEmpty ? 12 : 20)
            Hint(L10n.scheduleTasksDoNotRunWhileTheComputerSleepsOr())
        }
        .sheet(isPresented: $pickingZone) { zonePickerSheet }
        .onChange(of: draft.appliedSeq, initial: true) { _, seq in
            if let start = initialAppliedSeq {
                if seq > start {
                    initialAppliedSeq = seq
                    onApplied()
                }
            } else {
                initialAppliedSeq = seq
            }
        }
        .onChange(of: draft.atMs) { _, val in if val > 0 { atDirty = false } }
        .onChange(of: draft.interval, initial: true) { _, val in interval.reconcile(coreText: val, coreRevision: 0) }
        .onChange(of: draft.count, initial: true) { _, val in count.reconcile(coreText: val, coreRevision: 0) }
    }

    private func apply() {
        let interval = interval.text, count = count.text, onceDirty = atDirty, once = displayedOnce
        let dirty = untilDirty, shownUntil = displayedUntilDate, snap = draft
        onApply {
            ScheduleZones.fillApply(
                draft: snap,
                atDirty: onceDirty,
                displayedOnceDate: once.date,
                displayedOnceTime: once.time,
                untilDirty: dirty,
                displayedUntilDate: shownUntil,
                action: &$0
            )
            if snap.kind == .interval { $0.interval = interval }
            if snap.kind != .once && snap.end == .count { $0.count = count }
        }
    }

    /// What the chosen kind asks for: a date and a time, the days and a time of day, or how many of which unit.
    @ViewBuilder private func timeSection(enabled: Bool) -> some View {
        if draft.kind == .weekly { weekdayPicker.padding(.bottom, 12) }
        SheetGroup {
            switch draft.kind {
            case .once:
                let once = displayedOnce
                SheetField {
                    DatePicker(L10n.scheduleDateAndTime(), selection: Binding(
                        get: { parse("\(once.date) \(once.time)", format: "yyyy-MM-dd HH:mm") },
                        set: {
                            let (d, t) = (format($0, "yyyy-MM-dd"), format($0, "HH:mm"))
                            atDirty = true
                            onUpdate { $0.date = d; $0.time = t }
                        }
                    ), displayedComponents: [.date, .hourAndMinute])
                    .environment(\.timeZone, activeTimeZone)
                }
            case .interval:
                SheetField {
                    HStack(spacing: 10) {
                        Text(L10n.scheduleEvery())
                        Spacer(minLength: 10)
                        numberField(L10n.scheduleEvery(), placeholder: "30", text: $interval) { val in onUpdate { $0.interval = val } }
                        unitMenu
                    }
                }
            default:
                SheetField {
                    DatePicker(L10n.scheduleTime(), selection: Binding(
                        get: { parse(draft.time, format: "HH:mm") },
                        set: { let t = format($0, "HH:mm"); onUpdate { $0.time = t } }
                    ), displayedComponents: .hourAndMinute)
                    .environment(\.timeZone, activeTimeZone)
                }
                if draft.showJitter && !draft.jitterOptions.isEmpty {
                    RowSeparator().padding(.horizontal, 16)
                    MenuRow(text: draft.jitterLabel.rendered(), options: draft.jitterOptions.map { $0.label.rendered() }, selection: Binding(
                        get: { draft.jitterOptions.firstIndex { $0.selected } ?? 0 },
                        set: { index in let minutes = draft.jitterOptions[index].minutes; onUpdate { $0.jitterMinutes = minutes } }
                    ), enabled: enabled)
                }
                if draft.kind == .daily {
                    RowSeparator().padding(.horizontal, 16)
                    ToggleRow(L10n.scheduleWeekdaysOnly(), isOn: Binding(get: { draft.workdays }, set: { v in onUpdate { $0.workdays = v } }))
                }
            }
        }
        if !timeNote.isEmpty { Hint(timeNote) }
    }

    /// What the time asked for means: how much later a run may start, how short an interval may be.
    private var timeNote: String {
        draft.showJitter && draft.hasJitterHint ? draft.jitterHint.rendered()
            : draft.showIntervalHint && draft.hasIntervalHint ? draft.intervalHint.rendered() : ""
    }

    @ViewBuilder private func endSection(enabled: Bool) -> some View {
        if draft.kind != .once || draft.showTimezone {
            SheetGroup {
                if draft.kind != .once {
                    MenuRow(text: L10n.sessionEnd(), options: [L10n.scheduleNever(), L10n.scheduleAfterARunCount(), L10n.scheduleEndDate()], selection: Binding(
                        get: { Self.ends.firstIndex(of: draft.end) ?? 0 },
                        set: { index in onUpdate { $0.end = Self.ends[index] } }
                    ), enabled: enabled)
                    if draft.end == .count {
                        RowSeparator().padding(.horizontal, 16)
                        SheetField {
                            HStack(spacing: 10) {
                                Text(L10n.scheduleCount())
                                Spacer(minLength: 10)
                                numberField(L10n.scheduleCount(), placeholder: "5", text: $count) { val in onUpdate { $0.count = val } }
                            }
                        }
                    } else if draft.end == .date {
                        RowSeparator().padding(.horizontal, 16)
                        SheetField { untilPicker }
                    }
                    if draft.showTimezone { RowSeparator().padding(.horizontal, 16) }
                }
                if draft.showTimezone {
                    GRow(L10n.scheduleTimeZone(), value: zoneLabel(draft.zone), chevron: true, enabled: enabled) { pickingZone = true }
                }
            }
        }
    }

    private var untilPicker: some View {
        DatePicker(L10n.scheduleEndDate(), selection: Binding(
            get: { parse(displayedUntilDate, format: "yyyy-MM-dd") },
            set: {
                let d = format($0, "yyyy-MM-dd")
                untilDirty = true
                let res = ScheduleZones.resolveWall(
                    date: d,
                    time: draft.untilDefaultTime,
                    second: Int(draft.untilDefaultSecond),
                    zone: draft.zone
                )
                onUpdate {
                    $0.untilDate = d
                    $0.untilMs = res.ms ?? 0
                }
            }
        ), displayedComponents: .date)
        .environment(\.timeZone, activeTimeZone)
    }

    private var unitMenu: some View {
        let names = [L10n.scheduleMinutes(), L10n.scheduleHours(), L10n.scheduleDays(), L10n.scheduleSeconds()]
        let chosen = Self.units.firstIndex(of: draft.unit) ?? 0
        return Menu {
            Picker(L10n.scheduleUnit(), selection: Binding(get: { chosen }, set: { index in onUpdate { $0.unit = Self.units[index] } })) {
                ForEach(names.indices, id: \.self) { Text(names[$0]).tag($0) }
            }
        } label: {
            HStack(spacing: 4) {
                Text(names[chosen]).font(.callout).ink(DS.ink2)
                MenuMark()
            }
            .frame(minWidth: DS.minHit, minHeight: DS.minHit, alignment: .trailing)
            .contentShape(Rectangle())
        }
    }

    private func numberField(_ label: String, placeholder: String, text: Binding<DraftTextSync>, onEdit: @escaping (String) -> Void) -> some View {
        TextField(
            "", text: Binding(get: { text.wrappedValue.text }, set: { if text.wrappedValue.applyLocalEdit($0) { onEdit($0) } }),
            prompt: Text(placeholder).foregroundStyle(DS.ink2)
        )
            .keyboardType(.numberPad).multilineTextAlignment(.center)
            .padding(.horizontal, 10)
            .frame(width: 72, height: 34)
            .background(DS.soft, in: Capsule())
            .accessibilityLabel(label)
    }

    private var weekdayPicker: some View {
        let names = [L10n.scheduleMon(), L10n.scheduleTue(), L10n.scheduleWed(), L10n.scheduleThu(), L10n.scheduleFri(), L10n.scheduleSat(), L10n.scheduleSun()]
        let selected = Set(draft.weekdays)
        return HStack(spacing: 2) {
            ForEach(1...7, id: \.self) { day in
                let on = selected.contains(Int32(day))
                Button {
                    Haptics.selection()
                    let next = (on ? selected.subtracting([Int32(day)]) : selected.union([Int32(day)])).sorted()
                    onUpdate { $0.replaceWeekdays = true; $0.weekdays = next }
                } label: {
                    Text(names[day - 1]).font(.subheadline.weight(.semibold)).lineLimit(1).minimumScaleFactor(0.7)
                        .ink(on ? DS.ink : DS.ink2).frame(maxWidth: .infinity, minHeight: DS.minHit)
                        .background(on ? DS.segOn : Color.clear, in: Capsule())
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(on ? .isSelected : [])
            }
        }
        .padding(3).background(DS.soft, in: Capsule())
    }

    private var zonePickerSheet: some View {
        let query = zoneSearch.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let defaults = (Self.commonZoneIDs + [TimeZone.current.identifier]).reduce(into: [String]()) { if !$0.contains($1) { $0.append($1) } }
        let all = defaults + TimeZone.knownTimeZoneIdentifiers.filter { !defaults.contains($0) }
        let filtered = query.isEmpty ? all : all.filter { $0.lowercased().contains(query) || zoneLabel($0).lowercased().contains(query) }
        return NavigationStack {
            List(filtered, id: \.self) { id in
                let label = zoneLabel(id)
                ListItem(label, desc: label == id ? "" : id, checked: id == draft.zone, last: id == filtered.last) {
                    var patch = PBScheduleFormUpdateTimingAction()
                    let converted = ScheduleZones.fillZoneChange(draft: draft, nextZone: id, action: &patch)
                    let finalPatch = patch
                    onUpdate {
                        $0.zone = finalPatch.zone
                        if finalPatch.hasUntilMs { $0.untilMs = finalPatch.untilMs }
                        if finalPatch.hasUntilDate { $0.untilDate = finalPatch.untilDate }
                    }
                    if converted { untilDirty = false }
                    pickingZone = false
                }
                .listRowBackground(DS.group).listRowSeparator(.hidden)
                .listRowInsets(EdgeInsets())
            }
            .listStyle(.insetGrouped).scrollContentBackground(.hidden)
            .contentMargins(.top, 8, for: .scrollContent)
            .searchable(text: $zoneSearch)
            .sheetSurface()
            .navigationTitle(L10n.scheduleTimeZone()).navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .topBarLeading) { Button(L10n.commonClose()) { pickingZone = false } } }
        }
        .presentationDetents([.large])
    }

    private struct FormatterKey: Hashable {
        let format: String
        let timeZoneID: String
    }

    private static var formatterCache: [FormatterKey: DateFormatter] = [:]

    private var displayedOnce: (date: String, time: String) { ScheduleZones.displayedOnceDateTime(draft: draft, atDirty: atDirty) }
    private var displayedUntilDate: String { ScheduleZones.displayedUntilDate(draft: draft, untilDirty: untilDirty) }
    private var activeTimeZone: TimeZone { ScheduleZones.resolveTimeZone(draft.zone) ?? .current }
    private func zoneLabel(_ id: String) -> String { id == Self.commonZoneIDs[0] ? L10n.scheduleBeijingTime() : id == Self.commonZoneIDs[1] ? L10n.scheduleTokyoTime() : id }
    private func formatter(_ fmt: String) -> DateFormatter {
        let tz = activeTimeZone
        let key = FormatterKey(format: fmt, timeZoneID: tz.identifier)
        if let cached = Self.formatterCache[key] { return cached }
        if Self.formatterCache.count >= 32 { Self.formatterCache.removeAll(keepingCapacity: true) }
        let f = DateFormatter()
        f.locale = Self.posix
        f.timeZone = tz
        f.dateFormat = fmt
        Self.formatterCache[key] = f
        return f
    }
    private func parse(_ text: String, format: String) -> Date { formatter(format).date(from: text) ?? Date() }
    private func format(_ date: Date, _ fmt: String) -> String { formatter(fmt).string(from: date) }
}
