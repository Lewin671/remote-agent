// Minimal CLI display-name fallback when a standalone view only holds `PBAgent`.
import Foundation
import RAProto

public let defaultAgent: PBAgent = .codex

public func agentName(_ a: PBAgent? = nil) -> String {
    switch a ?? .unspecified {
    case .unspecified, .codex: "Codex"
    case .claude: "Claude Code"
    case .antigravity: "Antigravity"
    case .UNRECOGNIZED: L10n.modelsUnknownCli()
    }
}
