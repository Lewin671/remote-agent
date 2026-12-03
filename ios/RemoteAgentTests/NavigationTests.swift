import Foundation
import Testing

@testable import RemoteAgent

@MainActor
@Suite(.timeLimit(.minutes(1))) struct NavigationTests {
    nonisolated static let routes: [Route] = [
        .home, .settings, .session(id: "abc"), .session(id: "abc", terminal: true),
        .project(key: "/Users/me/Code/foo"), .project(key: "/Users/me/a b/项目?x=1&y", focusNew: true), .newProject,
        .newProjectAt(machine: "m1", path: "/srv/www/site"), .pickProject, .manageProjects, .machineProjects(id: "m1"),
        .approval(session: "s", approval: "A1"), .plan(session: "s"), .question(session: "s", question: "toolu_01/x"),
        .image(session: "s", seq: 18_446_744_073_709_551_615, index: 2), .devices,
        .machine(id: "m1"), .machine(id: "m1", initialDirect: true), .machine(id: "m1", initialCliAgent: "claude"),
        .client(id: "c1"),
        .addDevice(), .addDevice(replacing: "archived"), .accountSecurity, .recoveryCode, .handoff, .rePair,
        .quota(machine: "m1"), .machineStatus(id: "m1"), .machineStorage(id: "m1"),
        .usage(machine: "m1"), .usage(machine: "m1", agent: .codex, model: "gpt-6-astra"),
        .notifications, .connectionCheck, .imageStorage, .licenses,
    ]

    @Test(arguments: routes)
    func aRouteReadsBackFromItsText(route: Route) {
        #expect(Route(path: route.path) == route)
    }

    @Test func textThatIsNoRouteIsRefused() {
        for text in ["", "nowhere", "session", "session/", "approval/s", "image/s/x/1", "image/s/1", "home/x", "new-project/m"] {
            #expect(Route(path: text) == nil, "\(text)")
        }
    }

    @Test func firstLevelPagesReplaceTheStackAndOthersArePushed() {
        let nav = Navigator()
        nav.open(.devices)
        nav.open(.machine(id: "m"))
        #expect(nav.path == [.devices, .machine(id: "m")])
        nav.back()
        #expect(nav.path == [.devices])
        // 设置 is pushed from the home page's gear; the first-level pages are 会话 and 定时.
        nav.open(.settings)
        #expect(nav.path == [.devices, .settings] && nav.tab == .home)
        nav.open(.schedules)
        #expect(nav.path.isEmpty && nav.tab == .schedules)
        nav.open(.session(id: "s"))
        nav.open(.home)
        #expect(nav.path.isEmpty && nav.tab == .home)
        nav.back()
        #expect(nav.path.isEmpty)
    }

    @Test func aSessionOnTopIsNotPushedOverItself() {
        let nav = Navigator()
        nav.open(.session(id: "s"))
        nav.open(.session(id: "s", terminal: true))
        #expect(nav.path == [.session(id: "s", terminal: true)])
        nav.open(.session(id: "t"))
        #expect(nav.path.count == 2)
        nav.backToRoot()
        #expect(nav.path.isEmpty)
    }

    @Test func aCommandThatEndsNavigatesOnlyFromThePageThatSentIt() {
        let nav = Navigator()
        nav.open(.devices)
        nav.open(.client(id: "c"))
        // Still on its page: one step back.
        nav.back(from: .client(id: "c"))
        #expect(nav.path == [.devices])
        // Left meanwhile, and another page opened: that one stays.
        nav.open(.machine(id: "m"))
        nav.back(from: .client(id: "c"))
        #expect(nav.path == [.devices, .machine(id: "m")])
        // Covered by a page opened from it: the page over it stays too.
        nav.open(.quota(machine: "m"))
        nav.back(from: .machine(id: "m"))
        #expect(nav.path == [.devices, .machine(id: "m"), .quota(machine: "m")])
        // Going on is held to the same: a session started from a page left is not opened over another.
        nav.open(.session(id: "new"), from: .machine(id: "m"))
        #expect(nav.path.count == 3)
        nav.open(.session(id: "new"), from: .quota(machine: "m"))
        #expect(nav.path.last == .session(id: "new"))
        // A first-level page is the one showing when nothing is pushed.
        nav.open(.schedules)
        nav.open(.home, from: .project(key: "/p"))
        #expect(nav.tab == .schedules)
        nav.open(.session(id: "s"), from: nil)
        #expect(nav.path == [.session(id: "s")])
        nav.back(from: nil)
        #expect(nav.path == [.session(id: "s")])
    }

    @Test func aRemovalThatEndsAfterItsPageWasLeftDoesNotTakeAnotherPageAway() async throws {
        let nav = Navigator()
        nav.open(.devices)
        nav.open(.client(id: "c"))
        let remove = ActionRunner()
        let (answers, answer) = AsyncStream.makeStream(of: Void.self)
        remove.run({ for await _ in answers { return } }, onDone: { nav.back(from: .client(id: "c")) })
        // The answer is slow; the user goes back and opens the computer's page.
        nav.back()
        nav.open(.machine(id: "m"))
        answer.yield()
        try await awaitObservable("ended") { !remove.running }
        #expect(nav.path == [.devices, .machine(id: "m")])
    }
}
