import XCTest

/// Real controls on isolated demo data. No server, account, or CLI is started.
@MainActor
final class BatchALocaleTests: XCTestCase {
    private func sameFrame(_ a: CGRect, _ b: CGRect) -> Bool {
        abs(a.minX - b.minX) < 0.5 && abs(a.minY - b.minY) < 0.5 &&
        abs(a.width - b.width) < 0.5 && abs(a.height - b.height) < 0.5
    }

    private func waitUntil(timeout: TimeInterval, _ condition: @escaping () -> Bool) -> Bool {
        if condition() { return true }
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in condition() }, object: nil)
        return XCTWaiter.wait(for: [ready], timeout: timeout) == .completed
    }

    /// Wait across two distinct predicate ticks for `element` to settle (either stably
    /// above the keyboard when shown, or stably laid out if a system Menu dismissed it).
    private func waitForSettledComposerChip(_ element: XCUIElement, in app: XCUIApplication, requireKeyboard: Bool, timeout: TimeInterval) -> Bool {
        let keyboard = app.keyboards.firstMatch
        var previous: (el: CGRect, key: CGRect?)?
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            guard let elSnap = try? element.snapshot(),
                  elSnap.isEnabled,
                  !elSnap.frame.isEmpty
            else {
                previous = nil
                return false
            }
            let keyFrame: CGRect?
            if let keySnap = try? keyboard.snapshot(), !keySnap.frame.isEmpty {
                guard elSnap.frame.maxY <= keySnap.frame.minY else {
                    previous = nil
                    return false
                }
                keyFrame = keySnap.frame
            } else if requireKeyboard {
                previous = nil
                return false
            } else {
                keyFrame = nil
            }
            let cur = (el: elSnap.frame, key: keyFrame)
            defer { previous = cur }
            guard let prev = previous else { return false }
            guard self.sameFrame(prev.el, cur.el) else { return false }
            switch (prev.key, cur.key) {
            case (nil, nil):
                return true
            case let (pk?, ck?):
                return self.sameFrame(pk, ck)
            default:
                return false
            }
        }, object: nil)
        return XCTWaiter.wait(for: [ready], timeout: timeout) == .completed
    }

    func testModelAndCliScreensInBothLanguages() throws {
        for locale in ["zh-CN", "en"] {
            let app = XCUIApplication()
            app.launchArguments = ["-demo", "-newTask", "/Users/me/Code/foo", "-messageLocale", locale]
            app.launch()
            defer { app.terminate() }
            let cli = app.buttons["new-task-cli"]
            XCTAssertTrue(cli.present(timeout: 15))
            // NewSessionContent focuses the prompt 450 ms after appear; wait for the
            // keyboard and composer row to settle before tapping the CLI menu.
            XCTAssertTrue(app.keyboards.firstMatch.present(timeout: 15))
            XCTAssertTrue(waitForSettledComposerChip(cli, in: app, requireKeyboard: true, timeout: 15), "CLI chip must settle above keyboard before tapping")
            // The demo inherits the latest session's CLI, which varies with the
            // clock. Choose the long Codex list instead of assuming that default.
            try pickCli("Codex", in: app)
            let model = app.buttons["new-task-model"]
            XCTAssertTrue(model.present(timeout: 15))
            XCTAssertTrue(waitForSettledComposerChip(model, in: app, requireKeyboard: false, timeout: 15), "model chip must settle after CLI menu dismissal")
            XCTAssertTrue(waitUntil(timeout: 15) { model.isHittable })
            model.tap()
            let all = app.buttons["new-model-show-all"]
            XCTAssertTrue(all.present(timeout: 10))
            XCTAssertTrue(waitUntil(timeout: 15) { (try? all.snapshot())?.isEnabled == true })
            try capture(app, "\(locale)-codex-models")
            all.tap()
            XCTAssertTrue(app.buttons["new-model-back"].present(timeout: 15))
            try capture(app, "\(locale)-all-models")
            app.buttons[locale == "en" ? "Done" : "完成"].tap()
            XCTAssertTrue(app.buttons["new-model-back"].absent(timeout: 15))
            XCTAssertTrue(app.otherElements["new-model-popover"].absent(timeout: 15))
            XCTAssertTrue(waitUntil(timeout: 15) { cli.isHittable })
            try pickCli("Claude Code", in: app, captureAs: "\(locale)-cli-menu")
            XCTAssertTrue(model.present(timeout: 15))
            XCTAssertTrue(waitForSettledComposerChip(model, in: app, requireKeyboard: false, timeout: 15), "model chip must settle after Claude Code menu dismissal")
            XCTAssertTrue(waitUntil(timeout: 15) { model.isHittable })
            model.tap()
            let standard = app.buttons[locale == "en" ? "Standard 200k" : "标准 200k"]
            XCTAssertTrue(standard.present(timeout: 10))
            XCTAssertTrue(waitUntil(timeout: 15) { (try? standard.snapshot())?.isEnabled == true && standard.isHittable })
            standard.tap()
            XCTAssertTrue(
                waitUntil(timeout: 15) { (try? standard.snapshot())?.isSelected == true },
                "the localized label must select the stable standard value"
            )
            try capture(app, "\(locale)-claude-window")
            let extended = app.buttons["1M"]
            XCTAssertTrue(waitUntil(timeout: 15) { (try? extended.snapshot())?.isEnabled == true && extended.isHittable })
            extended.tap()
            XCTAssertTrue(waitUntil(timeout: 15) { (try? extended.snapshot())?.isSelected == true })
            app.terminate()
        }
    }

    private func pickCli(_ name: String, in app: XCUIApplication, captureAs screenshot: String? = nil) throws {
        let cli = app.buttons["new-task-cli"]
        XCTAssertTrue(waitUntil(timeout: 15) { cli.isHittable })
        cli.tap()
        let option = app.buttons[name]
        let ready = try XCTUnwrap(option.present(timeout: 15) ? option : nil, "CLI menu must offer \(name)")
        XCTAssertTrue(waitUntil(timeout: 15) { ready.isHittable })
        if let screenshot { try capture(app, screenshot) }
        ready.tap()
        // Always wait for the system Menu to dismiss even when the chosen CLI was
        // already selected; otherwise the dismissing overlay covers new-task-model.
        XCTAssertTrue(option.absent(timeout: 15), "CLI menu must dismiss after selecting \(name)")
        XCTAssertTrue(
            waitUntil(timeout: 15) { ((try? cli.snapshot())?.label ?? "").hasSuffix(name) },
            "CLI selection must settle before opening its model list"
        )
    }

    private func capture(_ app: XCUIApplication, _ name: String) throws {
        let screenshot = app.screenshot()
        let attachment = XCTAttachment(screenshot: screenshot)
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}

extension BatchALocaleTests {
    func testConnectionDetailsInBothLanguages() throws {
        for locale in ["zh-CN", "en"] {
            let app = XCUIApplication()
            app.launchArguments = ["-demo", "-demoLink", "noServer", "-messageLocale", locale]
            app.launch()
            let details = app.buttons[locale == "en" ? "Details" : "详情"]
            XCTAssertTrue(details.present(timeout: 15))
            details.tap()
            XCTAssertTrue(app.buttons[locale == "en" ? "Retry now" : "重试"].present(timeout: 15))
            try capture(app, "\(locale)-connection-details")
            app.terminate()
        }
    }
}
