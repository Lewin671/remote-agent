import Foundation
import Testing
import UIKit

@testable import RemoteAgent

@Suite struct AppInfoTests {
    @Test func theBuildCarriesTheSharedVersionAndItsCommit() throws {
        // The simulator reads the Mac's files: version.properties is two folders above this one.
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let properties = try String(contentsOf: root.appending(path: "version.properties"), encoding: .utf8)
        let version = try #require(properties.split(separator: "\n").first { $0.hasPrefix("version=") }?.dropFirst("version=".count))
        #expect(AppInfo.version == String(version))
        #expect(AppInfo.commit != "unknown" && !AppInfo.commit.isEmpty)
        #expect(AppInfo.versionLine.contains(AppInfo.version) && AppInfo.versionLine.contains(AppInfo.commit))
    }

    @Test func launchScreenPointsToGeneratedDeepBlueLaunchBackgroundColorset() throws {
        let launchDict = try #require(Bundle.main.infoDictionary?["UILaunchScreen"] as? [String: Any])
        #expect(launchDict["UIColorName"] as? String == "LaunchBackground")

        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
        for plistName in ["RemoteAgent/Info.plist", "RemoteAgent/Info-Debug.plist"] {
            let data = try Data(contentsOf: root.appending(path: plistName))
            let plist = try #require(PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any])
            let screen = try #require(plist["UILaunchScreen"] as? [String: Any])
            #expect(screen["UIColorName"] as? String == "LaunchBackground")
        }

        let assetColor = try #require(UIColor(named: "LaunchBackground"))
        let light = assetColor.resolvedColor(with: UITraitCollection(userInterfaceStyle: .light))
        let dark = assetColor.resolvedColor(with: UITraitCollection(userInterfaceStyle: .dark))
        var lr: CGFloat = 0, lg: CGFloat = 0, lb: CGFloat = 0, la: CGFloat = 0
        var dr: CGFloat = 0, dg: CGFloat = 0, db: CGFloat = 0, da: CGFloat = 0
        #expect(light.getRed(&lr, green: &lg, blue: &lb, alpha: &la))
        #expect(dark.getRed(&dr, green: &dg, blue: &db, alpha: &da))
        // Deep-blue `base`: light #e0f0fe (224, 240, 254), dark #0a2758 (10, 39, 88).
        #expect(abs(lr - 0xE0 / 255.0) < 0.015 && abs(lg - 0xF0 / 255.0) < 0.015 && abs(lb - 0xFE / 255.0) < 0.015)
        #expect(abs(dr - 0x0A / 255.0) < 0.015 && abs(dg - 0x27 / 255.0) < 0.015 && abs(db - 0x58 / 255.0) < 0.015)
    }
}
