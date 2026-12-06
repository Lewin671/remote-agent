// This device's preferences, the counterpart of Android's data/Prefs.kt
// (DataStore). None of them is secret or content, so they are in
// UserDefaults. Android's `skippedUpdate` has no place here: that app
// updates itself because it is side-loaded, this one does not.
import Foundation
import Observation
import RAProto
import SwiftUI

extension PBThemePreference {
    /// Normalizes `.unspecified` / unknown values to `.auto` (follow system).
    var normalized: PBThemePreference {
        switch self {
        case .light, .dark: self
        default: .auto
        }
    }

    /// For `preferredColorScheme`: nil leaves it to the system.
    var colorScheme: ColorScheme? {
        switch self {
        case .light: .light
        case .dark: .dark
        default: nil
        }
    }

    var storageValue: String {
        switch self {
        case .light: "light"
        case .dark: "dark"
        default: "system"
        }
    }

    init(storageValue: String) {
        switch storageValue {
        case "light": self = .light
        case "dark": self = .dark
        default: self = .auto
        }
    }
}

struct LocalSettings: Equatable, Sendable {
    var theme: PBThemePreference = .auto
}

/// Reads and writes `LocalSettings`; views that read `settings` are redrawn when it changes.
@MainActor
@Observable
final class SettingsStore {
    private(set) var settings: LocalSettings
    @ObservationIgnored private let defaults: UserDefaults

    private enum Key {
        static let theme = "settings.theme"
    }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        settings = Self.read(defaults)
    }

    /// Changes the settings and stores them.
    func update(_ change: (inout LocalSettings) -> Void) {
        var next = settings
        change(&next)
        next.theme = next.theme.normalized
        guard next != settings else { return }
        settings = next
        defaults.set(next.theme.storageValue, forKey: Key.theme)
    }

    /// Back to the defaults, as on logging out.
    func clear() {
        defaults.removeObject(forKey: Key.theme)
        settings = LocalSettings()
    }

    private static func read(_ d: UserDefaults) -> LocalSettings {
        LocalSettings(theme: d.string(forKey: Key.theme).map(PBThemePreference.init(storageValue:)) ?? .auto)
    }
}
