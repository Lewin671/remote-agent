import Foundation
import RAProto
import Testing
@testable import RACore

@Suite(.timeLimit(.minutes(2))) struct DeferredStateIdentityTests {
    @Test func errorEqualityUsesIdentityNotRenderedText() {
        let a = UserError(L10nMessage.commonSave()), b = UserError(L10nMessage.commonSave())
        let raw = UserError("保存")
        for locale in ["zh-CN", "en"] {
            MessageLocale.$overrideForTesting.withValue(locale) {
                #expect(a == b)
                #expect(a != raw)
            }
        }
    }

    @Test func retainedAgentCatalogNamesResolveAtReadTime() {
        for locale in ["zh-CN", "en", "zh-CN"] {
            MessageLocale.$overrideForTesting.withValue(locale) {
                #expect(agentName(.UNRECOGNIZED(999)) == L10n.modelsUnknownCli())
                #expect(agentName(.codex) == "Codex" && agentName(.claude) == "Claude Code")
            }
        }
    }
}
