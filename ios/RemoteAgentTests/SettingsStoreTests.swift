import Foundation
import RAProto
import Testing

@testable import RemoteAgent

@MainActor
@Suite struct SettingsStoreTests {
    let suite = "io.github.lewin671.remoteagent.tests.\(UUID().uuidString)"

    private func defaults() -> UserDefaults { UserDefaults(suiteName: suite)! }

    @Test func startsFromTheDefaults() {
        defer {
            defaults().removePersistentDomain(forName: suite)
            DS.setPalette(.defaultPalette)
        }
        let s = SettingsStore(defaults: defaults()).settings
        #expect(s == LocalSettings())
        #expect(s.theme == .auto)
        #expect(s.palette == .mono)
    }

    @Test func themeAndPalettePersistIndependently() {
        defer {
            defaults().removePersistentDomain(forName: suite)
            DS.setPalette(.defaultPalette)
        }
        let store = SettingsStore(defaults: defaults())
        store.update { $0.theme = .dark }
        #expect(store.settings == LocalSettings(theme: .dark, palette: .mono))

        store.update { $0.palette = .wine }
        #expect(store.settings == LocalSettings(theme: .dark, palette: .wine))
        #expect(DS.palette == .wine)

        store.update { $0.theme = .light }
        #expect(store.settings == LocalSettings(theme: .light, palette: .wine))

        let reloaded = SettingsStore(defaults: defaults()).settings
        #expect(reloaded == LocalSettings(theme: .light, palette: .wine))
    }

    @Test func clearGoesBackToTheDefaults() {
        defer {
            defaults().removePersistentDomain(forName: suite)
            DS.setPalette(.defaultPalette)
        }
        let store = SettingsStore(defaults: defaults())
        store.update {
            $0.theme = .light
            $0.palette = .teal
        }
        store.clear()
        #expect(store.settings == LocalSettings())
        #expect(DS.palette == .mono)
        #expect(SettingsStore(defaults: defaults()).settings == LocalSettings())
    }

    @Test func unknownStoredValuesFallBackToDefaults() {
        defer {
            defaults().removePersistentDomain(forName: suite)
            DS.setPalette(.defaultPalette)
        }
        defaults().set("sepia", forKey: "settings.theme")
        defaults().set("ultraviolet", forKey: "settings.palette")
        let loaded = SettingsStore(defaults: defaults()).settings
        #expect(loaded.theme == .auto)
        #expect(loaded.palette == .mono)
    }

    @Test func themeModesMapToColorSchemes() {
        #expect(PBThemePreference.auto.colorScheme == nil)
        #expect(PBThemePreference.light.colorScheme == .light)
        #expect(PBThemePreference.dark.colorScheme == .dark)
    }

    @Test func updatePersistsWideSidebarCollapsedAcrossReloads() {
        defer {
            defaults().removePersistentDomain(forName: suite)
            DS.setPalette(.defaultPalette)
        }
        let store = SettingsStore(defaults: defaults())
        #expect(!store.settings.wideSidebarCollapsed)

        store.update { $0.wideSidebarCollapsed = true }
        #expect(store.settings.wideSidebarCollapsed)
        #expect(SettingsStore(defaults: defaults()).settings.wideSidebarCollapsed)

        store.update { $0.wideSidebarCollapsed = false }
        #expect(!store.settings.wideSidebarCollapsed)
        #expect(!SettingsStore(defaults: defaults()).settings.wideSidebarCollapsed)
    }
}
