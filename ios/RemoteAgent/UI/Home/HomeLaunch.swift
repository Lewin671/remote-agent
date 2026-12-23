// What the home and project screens do with their launch arguments, for
// looking at them with sample data (`-demo`).
import Foundation
import RACore
import RAProto
import SwiftUI

@MainActor
enum HomeLaunch {
    #if DEBUG
    private static let args = ProcessInfo.processInfo.arguments

    static func value(_ name: String) -> String? {
        guard let i = args.firstIndex(of: name), i + 1 < args.count, !args[i + 1].hasPrefix("-") else { return nil }
        return args[i + 1]
    }

    static func flag(_ name: String) -> Bool { args.contains(name) }

    private static var applied = false

    /// Applies `-demoTweak` mutations synchronously before `seedDemo` so demo launches settle on the first frame
    /// without a second `seedDemoWorld` pass or transient loading state.
    static func tweakWorld(_ w: inout DemoWorld) {
        let tweaks = (value("-demoTweak") ?? "").split(separator: ",")
        guard !tweaks.isEmpty else { return }
        for tweak in tweaks {
            switch tweak {
            case "mismatch":
                w.machines["mac"]?.meta.protocolVersion = peerProtocolVersion - 1
            case "machineOffline":
                w.machines["mac"]?.online = false
            case "fullAccess":
                setPrefs(&w) {
                    $0.settings.append(.with {
                        $0.path = Demo.foo
                        $0.machineID = "mac"
                        $0.agent = defaultAgent
                        $0.agents = [.with {
                            $0.agent = defaultAgent
                            $0.mode = .fullAccess
                        }]
                    })
                }
            case "added":
                setPrefs(&w) {
                    $0.settings.append(.with {
                        $0.path = Demo.home + "/Code/ai-bot"
                        $0.machineID = "mac"
                        $0.updatedMs = nowMs()
                    })
                }
            case "loading":
                w.sessions = [:]
                w.machines = [:]
            case "noneOnline":
                w.machines = ["mac": machine(online: false)]
                w.sessions = [:]
            case "firstRun":
                w.machines = ["mac": machine(online: true)]
                w.sessions = [:]
            case "diskLow":
                w.machines["mac"]?.meta.diskStatus = .with { $0.totalBytes = 460_000_000_000; $0.availableBytes = 8_200_000_000; $0.pressure = .warning }
            case "diskCritical":
                w.machines["mac"]?.meta.diskStatus = .with { $0.totalBytes = 460_000_000_000; $0.availableBytes = 1_200_000_000; $0.pressure = .critical }
            case "diskTwo":
                w.machines["mac"]?.meta.diskStatus = .with { $0.totalBytes = 460_000_000_000; $0.availableBytes = 8_200_000_000; $0.pressure = .warning }
                w.machines["vps"]?.meta.diskStatus = .with { $0.totalBytes = 200_000_000_000; $0.availableBytes = 1_200_000_000; $0.pressure = .critical }
            case "sessionsEmpty":
                w.sessions = [:]
                setPrefs(&w) {
                    $0.settings.append(.with {
                        $0.path = Demo.foo
                        $0.machineID = "mac"
                        $0.updatedMs = nowMs()
                    })
                    $0.settings.append(.with {
                        $0.path = Demo.billing
                        $0.machineID = "mac"
                        $0.updatedMs = nowMs()
                    })
                }
            case "homeDay":
                let now = nowMs()
                w.machines["imac"]?.online = true
                w.machines["imac"]?.lastSeenMs = now
                w.sessions["api"]?.meta.agent = .claude
                w.sessions["run"]?.meta.agent = .claude
                w.sessions["doc"]?.meta.status = .running
                w.sessions["doc"]?.meta.agent = .codex
                w.sessions["doc"]?.meta.preview = "README.md"
                w.sessions["doc"]?.meta.previewKind = .toolRunning
                w.sessions["doc"]?.meta.createdAt = .with { $0.seconds = (now - 120_000) / 1000 }
                w.sessions["s-agy"]?.meta.createdAt = .with { $0.seconds = (now - 300_000) / 1000 }
                for (idx, sid) in ["s-agy-full", "dep", "plan", "trust", "bill"].enumerated() {
                    let t = now - Int64((idx + 1) * 3_600_000)
                    w.sessions[sid]?.meta.status = .exited
                    w.sessions[sid]?.meta.pendingApprovals = 0
                    w.sessions[sid]?.meta.pendingQuestions = 0
                    w.sessions[sid]?.meta.planOpen = false
                    w.sessions[sid]?.meta.clearAttentionSince()
                    w.sessions[sid]?.meta.endedAt = .with { $0.seconds = t / 1000 }
                    w.sessions[sid]?.updatedMs = t
                    w.sessions[sid]?.listedEndedMs = t
                }
                w.sessions.removeValue(forKey: "bill")
            case "homeBusy":
                let now = nowMs()
                w.machines["imac"]?.online = true
                w.machines["imac"]?.lastSeenMs = now
                w.sessions["api"]?.meta.agent = .claude
                w.sessions["blog1"]?.meta.status = .idle
                w.sessions["blog1"]?.meta.agent = .claude
                w.sessions["blog1"]?.meta.pendingApprovals = 1
                w.sessions["blog1"]?.meta.attentionSince = .with { $0.seconds = (now - 240_000) / 1000 }
                w.sessions["blog1"]?.meta.clearEndedAt()
                w.sessions["blog1"]?.listedEndedMs = 0
                w.sessions["run"]?.meta.agent = .claude
                w.sessions["doc"]?.meta.status = .running
                w.sessions["doc"]?.meta.agent = .codex
                w.sessions["doc"]?.meta.preview = "README.md"
                w.sessions["doc"]?.meta.previewKind = .toolRunning
                w.sessions["s-agy"]?.meta.status = .running
                w.sessions["s-agy"]?.meta.agent = .claude
                w.sessions["s-agy"]?.meta.preview = "internal/log"
                w.sessions["s-agy"]?.meta.previewKind = .toolRunning
                for sid in ["blog2", "ended"] {
                    w.sessions[sid]?.meta.status = .idle
                    w.sessions[sid]?.meta.clearEndedAt()
                    w.sessions[sid]?.listedEndedMs = 0
                }
            default:
                break
            }
        }
    }

    /// Applies optional `-homeScope` after initial demo hydration.
    static func apply(_ model: AppModel, _ context: AccountContext) async {
        guard model.isDemo, !applied else { return }
        applied = true
        let host = context.coreHost
        for _ in 0..<100 where !(await host.isDemoSeeded()) { try? await Task.sleep(for: .milliseconds(20)) }
        if let scope = value("-homeScope") {
            context.dispatch { $0.navigation.homeSetScope.scopeKey = scope == "all" ? "" : scope }
        }
    }

    private static func setPrefs(_ w: inout DemoWorld, _ change: (inout PBProjectPrefs) -> Void) {
        if w.prefs.prefs.schema == 0 { w.prefs.prefs.schema = 1 }
        change(&w.prefs.prefs)
        w.prefs.revision += 1
    }

    private static func machine(online: Bool) -> DemoMachine {
        .with {
            $0.machineID = "mac"
            $0.online = online
            $0.lastSeenMs = nowMs()
            $0.meta = .with { meta in
                meta.hostname = "MacBook"
                meta.home = Demo.home
                meta.protocolVersion = peerProtocolVersion
                meta.agents = [PBAgent.codex, .claude, .antigravity].map { agent in
                    .with {
                        $0.agent = agent
                        $0.defaultMode = .ask
                        $0.defaultModeSource = .cliConfig
                    }
                }
            }
            $0.metaRev = 1
        }
    }
    #else
    static func value(_ name: String) -> String? { nil }
    static func flag(_ name: String) -> Bool { false }
    static func apply(_ model: AppModel, _ context: AccountContext) async {}
    #endif
}

extension View {
    func homeLaunchTweaks() -> some View {
        modifier(HomeLaunchModifier())
    }
}

private struct HomeLaunchModifier: ViewModifier {
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context

    func body(content: Content) -> some View {
        content.task { await HomeLaunch.apply(model, context) }
    }
}
