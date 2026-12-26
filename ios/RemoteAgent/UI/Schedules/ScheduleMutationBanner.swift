import RACore
import RAProto
import SwiftUI

struct ScheduleMutationBanner: View {
    let mutation: PBScheduleMutationView
    var onRetry: () -> Void = {}
    var onAbandon: () -> Void = {}

    var body: some View {
        let error = mutation.hasError ? mutation.error.rendered() : ""
        let notice = mutation.hasNotice ? mutation.notice.rendered() : ""
        let frozenHint = mutation.frozen && mutation.hasFrozenHint ? mutation.frozenHint.rendered() : ""
        if !error.isEmpty || !notice.isEmpty || !frozenHint.isEmpty || mutation.canRetry || mutation.canAbandon {
            VStack(alignment: .leading, spacing: 6) {
                if !error.isEmpty { Banner(error, tone: .error) }
                if !notice.isEmpty { Banner(notice) }
                if !frozenHint.isEmpty { Banner(frozenHint, tone: .warn) }
                if mutation.canRetry || mutation.canAbandon {
                    HStack(spacing: 12) {
                        if mutation.canRetry { TextAction(mutation.retryLabel.rendered(), action: onRetry) }
                        if mutation.canAbandon { TextAction(mutation.abandonLabel.rendered(), action: onAbandon) }
                    }.padding(.horizontal, 4)
                }
            }
        }
    }
}
