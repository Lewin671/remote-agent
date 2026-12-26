// This device's preferences, the counterpart of Android's data/Prefs.kt
// (DataStore). None of them is secret or content, so they are in
// UserDefaults. Android's `skippedUpdate` has no place here: that app
// updates itself because it is side-loaded, this one does not.
import Foundation
import Observation
import QuartzCore
import RACore
import RAProto
import SwiftUI
import UIKit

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

    var interfaceStyle: UIUserInterfaceStyle {
        switch self {
        case .light: .light
        case .dark: .dark
        default: .unspecified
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

extension PaletteId {
    var pbPreference: PBPalettePreference {
        switch self {
        case .mono: .mono
        case .navy: .navy
        case .teal: .teal
        case .green: .green
        case .wine: .wine
        }
    }

    init(_ pref: PBPalettePreference) {
        switch pref {
        case .navy: self = .navy
        case .teal: self = .teal
        case .green: self = .green
        case .wine: self = .wine
        default: self = .defaultPalette
        }
    }
}

extension PBRunningSendPreference {
    /// Normalizes `.unspecified` / unknown values to `.steer` (into the turn that runs).
    var normalized: PBRunningSendPreference { self == .queue ? .queue : .steer }

    var storageValue: String { self == .queue ? "queue" : "steer" }

    init(storageValue: String?) { self = storageValue == "queue" ? .queue : .steer }
}

struct LocalSettings: Equatable, Sendable {
    var theme: PBThemePreference = .auto
    var palette: PaletteId = .defaultPalette
    /// When ↑ sends a message while a turn runs.
    var runningSend: PBRunningSendPreference = .steer
    var wideSidebarCollapsed = false
}

/// Reads and writes `LocalSettings`; views that read `settings` are redrawn when it changes.
@MainActor
@Observable
final class SettingsStore {
    private(set) var settings: LocalSettings
    @ObservationIgnored private let defaults: UserDefaults

    private enum Key {
        static let theme = "settings.theme"
        static let palette = "settings.palette"
        static let runningSend = "settings.runningSend"
        static let wideSidebarCollapsed = "settings.wideSidebarCollapsed"
    }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        var loaded = Self.read(defaults)
        #if DEBUG
        if !LaunchDriver.isTesting, defaults === UserDefaults.standard {
            let args = ProcessInfo.processInfo.arguments
            if let i = args.firstIndex(of: "-palette"), i + 1 < args.count {
                loaded.palette = PaletteId.resolve(args[i + 1])
            }
            if let i = args.firstIndex(of: "-theme"), i + 1 < args.count {
                loaded.theme = PBThemePreference(storageValue: args[i + 1])
            }
        }
        #endif
        settings = loaded
        DS.setPalette(loaded.palette)
        Self.applyWindowAppearance(loaded.theme)
    }

    /// Changes the settings and stores them immediately without transition animation.
    func update(_ change: (inout LocalSettings) -> Void) {
        var next = settings
        change(&next)
        next.theme = next.theme.normalized
        next.runningSend = next.runningSend.normalized
        guard next != settings else { return }
        let themeChanged = next.theme != settings.theme
        let paletteChanged = next.palette != settings.palette
        let runningSendChanged = next.runningSend != settings.runningSend
        let wideSidebarCollapsedChanged = next.wideSidebarCollapsed != settings.wideSidebarCollapsed
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            settings = next
            if paletteChanged {
                DS.setPalette(next.palette)
            }
        }
        if themeChanged {
            defaults.set(next.theme.storageValue, forKey: Key.theme)
            Self.applyWindowAppearance(next.theme)
        }
        if paletteChanged {
            defaults.set(next.palette.rawValue, forKey: Key.palette)
        }
        if runningSendChanged {
            defaults.set(next.runningSend.storageValue, forKey: Key.runningSend)
        }
        if wideSidebarCollapsedChanged {
            defaults.set(next.wideSidebarCollapsed, forKey: Key.wideSidebarCollapsed)
        }
    }

    /// Stores what the core asks to keep; a field it leaves unspecified stays as it is.
    func keep(_ prefs: PBPersistClientPrefsEffect) {
        update {
            if prefs.theme != .unspecified { $0.theme = prefs.theme.normalized }
            if prefs.palette != .unspecified { $0.palette = PaletteId(prefs.palette) }
            if prefs.runningSendMode != .unspecified { $0.runningSend = prefs.runningSendMode }
        }
    }

    /// Updates and persists the wide sidebar collapsed preference without disabling caller animations.
    func setWideSidebarCollapsed(_ collapsed: Bool) {
        guard settings.wideSidebarCollapsed != collapsed else { return }
        settings.wideSidebarCollapsed = collapsed
        defaults.set(collapsed, forKey: Key.wideSidebarCollapsed)
    }

    /// Back to the defaults, as on logging out.
    func clear() {
        defaults.removeObject(forKey: Key.theme)
        defaults.removeObject(forKey: Key.palette)
        defaults.removeObject(forKey: Key.runningSend)
        defaults.removeObject(forKey: Key.wideSidebarCollapsed)
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            settings = LocalSettings()
            DS.setPalette(.defaultPalette)
        }
        Self.applyWindowAppearance(.auto)
    }

    static func applyWindowAppearance(_ theme: PBThemePreference) {
        #if DEBUG
        if ProcessInfo.processInfo.arguments.contains("-noAnimations") {
            UIView.setAnimationsEnabled(false)
        }
        #endif
        let style = theme.interfaceStyle
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            for scene in UIApplication.shared.connectedScenes {
                guard let windowScene = scene as? UIWindowScene else { continue }
                for window in windowScene.windows where window.overrideUserInterfaceStyle != style {
                    window.overrideUserInterfaceStyle = style
                }
                #if DEBUG
                if ProcessInfo.processInfo.arguments.contains("-landscape") {
                    windowScene.requestGeometryUpdate(.iOS(interfaceOrientations: .landscapeRight))
                }
                #endif
            }
            CATransaction.commit()
        }
    }

    private static func read(_ d: UserDefaults) -> LocalSettings {
        LocalSettings(
            theme: d.string(forKey: Key.theme).map(PBThemePreference.init(storageValue:)) ?? .auto,
            palette: PaletteId.resolve(d.string(forKey: Key.palette)),
            runningSend: PBRunningSendPreference(storageValue: d.string(forKey: Key.runningSend)),
            wideSidebarCollapsed: d.bool(forKey: Key.wideSidebarCollapsed)
        )
    }
}
