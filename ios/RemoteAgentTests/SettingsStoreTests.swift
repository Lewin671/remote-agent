import Foundation
import RAProto
import Testing

@testable import RemoteAgent

@MainActor
@Suite struct SettingsStoreTests {
    let suite = "io.github.lewin671.remoteagent.tests.\(UUID().uuidString)"

    private func defaults() -> UserDefaults { UserDefaults(suiteName: suite)! }

    @Test func startsFromTheDefaults() {
        defer { defaults().removePersistentDomain(forName: suite) }
        let s = SettingsStore(defaults: defaults()).settings
        #expect(s == LocalSettings())
        #expect(s.theme == .auto)
    }

    @Test func aChangeIsStoredAndReadByTheNextStore() {
        defer { defaults().removePersistentDomain(forName: suite) }
        let store = SettingsStore(defaults: defaults())
        store.update { $0.theme = .dark }
        #expect(store.settings.theme == .dark)
        let next = SettingsStore(defaults: defaults()).settings
        #expect(next == LocalSettings(theme: .dark))
    }

    @Test func clearGoesBackToTheDefaults() {
        defer { defaults().removePersistentDomain(forName: suite) }
        let store = SettingsStore(defaults: defaults())
        store.update { $0.theme = .light }
        store.clear()
        #expect(store.settings == LocalSettings())
        #expect(SettingsStore(defaults: defaults()).settings == LocalSettings())
    }

    @Test func aStoredValueThatIsNotAThemeFallsBackToTheSystems() {
        defer { defaults().removePersistentDomain(forName: suite) }
        defaults().set("sepia", forKey: "settings.theme")
        #expect(SettingsStore(defaults: defaults()).settings.theme == .auto)
    }

    @Test func themeModesMapToColorSchemes() {
        #expect(PBThemePreference.auto.colorScheme == nil)
        #expect(PBThemePreference.light.colorScheme == .light)
        #expect(PBThemePreference.dark.colorScheme == .dark)
    }
}
