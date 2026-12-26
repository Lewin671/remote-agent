import RACore
import SwiftUI

struct UsageCustomRangeSheet: View {
    let bounds: (min: Date, max: Date)
    @Binding var startDate: Date
    @Binding var endDate: Date
    let onDone: (_ startMs: Int64, _ endMs: Int64) -> Void

    static func dateBounds(minDayMs: Int64, maxDayMs: Int64) -> (min: Date, max: Date)? {
        guard minDayMs > 0, maxDayMs >= minDayMs else { return nil }
        return (
            Date(timeIntervalSince1970: Double(minDayMs) / 1000.0),
            Date(timeIntervalSince1970: Double(maxDayMs) / 1000.0)
        )
    }

    var body: some View {
        SheetHead(L10n.usageRangeCustom(), action: L10n.commonDone()) {
            let sMs = Int64(Calendar.current.startOfDay(for: startDate).timeIntervalSince1970 * 1000)
            let eMs = Int64(Calendar.current.startOfDay(for: endDate).timeIntervalSince1970 * 1000)
            onDone(sMs, eMs)
        }
        SheetGroup {
            SheetField {
                DatePicker(
                    L10n.usageCustomStartLabel(),
                    selection: $startDate,
                    in: bounds.min...bounds.max,
                    displayedComponents: .date
                )
                .onChange(of: startDate) { _, newStart in
                    if endDate < newStart { endDate = newStart }
                }
            }
            RowSeparator().padding(.horizontal, 16)
            SheetField {
                DatePicker(
                    L10n.usageCustomEndLabel(),
                    selection: $endDate,
                    in: min(startDate, bounds.max)...bounds.max,
                    displayedComponents: .date
                )
            }
        }
        Hint(L10n.usageCustomRangeLimitHint())
    }
}
