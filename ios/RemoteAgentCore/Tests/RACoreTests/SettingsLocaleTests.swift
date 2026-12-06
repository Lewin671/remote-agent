import Foundation
import RAProto
import Testing
@testable import RACore

@Suite(.timeLimit(.minutes(2))) struct SettingsLocaleTests {
    @Test func localErrorsRetainMessagesUntilDisplayAndRawDetailsStayRaw() {
        let raw = "CLI 原因 % & \"quoted\""
        let failure = UserError(L10nMessage.settingsSaveError(reason: raw))
        MessageLocale.$overrideForTesting.withValue("zh-CN") {
            #expect(failure.message == L10n.settingsSaveError(reason: raw))
        }
        MessageLocale.$overrideForTesting.withValue("en") {
            #expect(failure.message == L10n.settingsSaveError(reason: raw))
            #expect(failure.message.contains(raw))
            #expect(UserError(raw).message == raw)
        }
    }
}
