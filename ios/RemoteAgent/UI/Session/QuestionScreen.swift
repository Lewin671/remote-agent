import RACore
import RAProto
import SwiftUI

/// 回答提问: a long question on a page of its own, whole, on the card it has in the session.
struct QuestionScreen: View {
    let session: String
    let question: String

    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page

    var body: some View {
        let vm = context.core.sessions[session]
        let header = vm?.header
        let dock = vm?.dock
        let activeQuestion = dock.flatMap {
            $0.hasItem_p && $0.kind == .question && $0.question.questionID == question ? $0 : nil
        }
        Page {
            VStack(spacing: 0) {
                ConnectionBar()
                if let dock = activeQuestion {
                    WaitingPageCard(head: WaitingCardHead(kind: dock.title.rendered(), right: dock.meta.rendered())) {
                        QuestionBody(sessionID: session, dock: dock, part: .content)
                    } actions: { _ in
                        QuestionBody(
                            sessionID: session,
                            dock: dock,
                            part: .actions,
                            onTerminal: {
                                nav.back()
                                nav.open(.session(id: session, terminal: true))
                            },
                            onAnswered: { nav.back(from: page) }
                        )
                    }
                    // The next question starts at its top.
                    .id(dock.question.activeIndex)
                } else if header?.absentStage == .missing {
                    PageNote(header?.absentTitle.rendered() ?? L10n.commonCannotFindThisSession())
                } else if vm?.timeline.loaded == true {
                    PageNote(L10n.dockIosQuestionAnswered())
                } else {
                    PageNote(L10n.projectsReadingDirectory())
                }
            }
        }
        .environment(\.sessionAgent, header.flatMap { $0.agent != .unspecified ? $0.agent : nil } ?? defaultAgent)
        .navBar(L10n.dockAnswerTitle(), subtitle: header.flatMap { $0.found ? $0.title.rendered() : nil })
        .followCoreSession(session)
        .sessionSamples(session)
    }
}
