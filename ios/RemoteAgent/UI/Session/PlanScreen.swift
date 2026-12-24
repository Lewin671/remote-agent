import RACore
import RAMarkdown
import RAMarkdownUI
import RAProto
import SwiftUI

/// 计划: a proposed plan on a page of its own, whole, with the choices under
/// it while Core reports `dock.kind == .plan` (Android's PlanPage).
struct PlanScreen: View {
    let session: String

    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page

    var body: some View {
        let vm = context.core.sessions[session]
        let header = vm?.header
        let dock = vm?.dock
        let openPlan = dock.flatMap { $0.hasItem_p && $0.kind == .plan ? $0 : nil }
        let timelinePlan: PBMarkdownDocument? = vm?.timeline.items.reversed().compactMap {
            if case .plan(let p)? = $0.kind, !p.markdown.isEmpty {
                return Markdown.resolved(p.document, hasDocument: p.hasDocument, fallback: p.markdown)
            }
            return nil
        }.first
        let planDoc: PBMarkdownDocument? = {
            if let p = openPlan?.plan, !p.markdown.isEmpty {
                return Markdown.resolved(p.document, hasDocument: p.hasDocument, fallback: p.markdown)
            }
            return timelinePlan
        }()
        Page {
            if let doc = planDoc {
                let text = ScrollView {
                    MarkdownView(doc, bleed: 16)
                        .padding(.horizontal, 16).padding(.top, 8).padding(.bottom, 16)
                        .readableColumn()
                }
                .pageScroll { ConnectionBar() }
                if let dock = openPlan {
                    text.floatingBar(.bottom, depth: ScrollEdgeFadeCurve.minDepth) {
                        VStack(alignment: .leading, spacing: 0) {
                            PlanButtons(
                                sessionID: session,
                                dock: dock,
                                full: true
                            ) {
                                nav.back(from: page)
                            }
                        }
                        .padding(.horizontal, 14).padding(.top, 8).padding(.bottom, 8)
                        .readableColumn()
                    }
                } else {
                    text
                }
            } else {
                VStack(spacing: 0) {
                    ConnectionBar()
                    if header?.absentStage == .missing {
                        PageNote(header?.absentTitle.rendered() ?? L10n.commonCannotFindThisSession())
                    } else {
                        PageNote(L10n.projectsReadingDirectory())
                    }
                }
            }
        }
        .navBar(L10n.modesPlan(), subtitle: header?.found == true ? header?.title.rendered() : nil)
        .followCoreSession(session)
        .sessionSamples(session)
    }
}
