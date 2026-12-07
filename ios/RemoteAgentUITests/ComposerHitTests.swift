import XCTest
import notify

/// Simulator touches on demo data: verifies delivery to the composer action,
/// not delivery to a daemon or CLI. Draft setup uses the existing DEBUG signal.
@MainActor
final class ComposerHitTests: XCTestCase {
    private enum Scenario: String {
        case short, multiline, dismissed
        var draft: String {
            self == .short ? "Hit check" : (1...8).map { "Line \($0) with a wrapped draft" }.joined(separator: "\n")
        }
    }

    private enum HitPoint: String, CaseIterable {
        case center, bottomRight = "bottom-right"
        var offset: (CGFloat, CGFloat) {
            self == .center ? (0.5, 0.5) : (0.99, 0.99)
        }
    }

    private struct Observation: Encodable {
        let scenario: String
        let point: String
        let frame: [Double]
        let longPress: Bool?
        let tap: Bool
    }

    // AX frames at 3x scale can report exact 132px (1604/3 - 1472/3) as 43.99999999999994.
    private let minHit: CGFloat = 44 - 1e-6

    private func present(_ element: XCUIElement, timeout: TimeInterval) -> Bool {
        element.present(timeout: timeout)
    }

    private func absent(_ element: XCUIElement, timeout: TimeInterval) -> Bool {
        element.absent(timeout: timeout)
    }

    private func sameFrame(_ a: CGRect, _ b: CGRect) -> Bool {
        abs(a.minX - b.minX) < 0.1 && abs(a.minY - b.minY) < 0.1 &&
        abs(a.width - b.width) < 0.1 && abs(a.height - b.height) < 0.1
    }

    private func waitUntil(timeout: TimeInterval = 15, _ condition: @escaping () -> Bool) -> Bool {
        if condition() { return true }
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in condition() }, object: nil)
        return XCTWaiter.wait(for: [ready], timeout: timeout) == .completed
    }

    private func validFrame(_ frame: CGRect) -> CGRect? {
        guard !frame.isEmpty, frame.minX.isFinite, frame.minY.isFinite else { return nil }
        return frame
    }

    private func settledFrame(of element: XCUIElement, timeout: TimeInterval = 15) throws -> CGRect {
        func sample() -> CGRect? {
            guard let snap = try? element.snapshot() else { return nil }
            return validFrame(snap.frame)
        }
        var previous: CGRect?
        var settled: CGRect?
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            guard let cur = sample() else { previous = nil; return false }
            defer { previous = cur }
            guard let previous, self.sameFrame(previous, cur) else { return false }
            settled = cur
            return true
        }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [ready], timeout: timeout), .completed)
        return try XCTUnwrap(settled)
    }

    private func sendFrame(_ app: XCUIApplication, keyboardShown: Bool) throws -> CGRect {
        let screen = app.frame
        let keyboard = app.keyboards.firstMatch
        let send = app.buttons["session-send"].firstMatch
        func sample() -> (send: CGRect, key: CGRect?)? {
            let keyFrame: CGRect?
            if keyboardShown {
                guard let keySnap = try? keyboard.snapshot(),
                      let key = validFrame(keySnap.frame),
                      key.minY < screen.maxY
                else { return nil }
                keyFrame = key
            } else {
                guard !keyboard.exists else { return nil }
                keyFrame = nil
            }
            // Fetch enabled state and frame in one snapshot IPC so DraftTextRelay ->
            // CoreHost -> draft.canSend has completed without 7x per-poll XPC overhead.
            guard let sendSnap = try? send.snapshot(),
                  sendSnap.isEnabled,
                  let frame = validFrame(sendSnap.frame),
                  frame.midX > screen.width * 0.75
            else { return nil }
            if let key = keyFrame, frame.maxY > key.minY { return nil }
            return (frame, keyFrame)
        }
        // Start with previous = nil so two distinct predicate ticks must observe the
        // same settled send button and keyboard geometry before any coordinate tap.
        var previous: (send: CGRect, key: CGRect?)?
        var settled: CGRect?
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            guard let cur = sample() else { previous = nil; return false }
            defer { previous = cur }
            guard let prev = previous, self.sameFrame(prev.send, cur.send) else { return false }
            if let prevKey = prev.key, let curKey = cur.key, !self.sameFrame(prevKey, curKey) {
                return false
            }
            settled = cur.send
            return true
        }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [ready], timeout: 15), .completed)
        let frame = try XCTUnwrap(settled)
        XCTAssertTrue(waitUntil(timeout: 15) { send.isHittable })
        return frame
    }

    private func draftIsCleared(_ field: XCUIElement) -> Bool {
        guard let snap = try? field.snapshot() else { return false }
        let value = snap.value as? String ?? ""
        return value.isEmpty || value == snap.placeholderValue
    }

    private func waitForDraftCleared(_ field: XCUIElement, timeout: TimeInterval = 15) -> Bool {
        waitUntil(timeout: timeout) { self.draftIsCleared(field) }
    }

    private func point(_ app: XCUIApplication, _ frame: CGRect, _ hit: HitPoint) -> XCUICoordinate {
        let (x, y) = hit.offset
        return app.coordinate(withNormalizedOffset: .zero)
            .withOffset(CGVector(dx: frame.minX + frame.width * x, dy: frame.minY + frame.height * y))
    }

    private func record(_ observations: [Observation], name: String) throws {
        let data = try JSONEncoder().encode(observations)
        let attachment = XCTAttachment(data: data, uniformTypeIdentifier: "public.json")
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }

    private func fill(_ app: XCUIApplication, _ field: XCUIElement, _ draft: String) {
        // Focus before injecting the draft so notify_post's async two-row
        // height animation cannot race with field.tap() and miss focus.
        if !app.keyboards.firstMatch.exists {
            XCTAssertTrue(waitUntil(timeout: 15) { field.isHittable })
            field.tap()
            XCTAssertTrue(present(app.keyboards.firstMatch, timeout: 15))
        }
        // Prepare the fixture through the existing DEBUG signal. Native taps,
        // long presses and keyboard drags below still exercise the real UI.
        XCTAssertEqual(notify_post("io.github.lewin671.remoteagent.debug.session.draft"), 0)
        XCTAssertTrue(waitUntil(timeout: 15) { ((try? field.snapshot())?.value as? String) == draft })
    }

    func testShortDraftImageTouchesMenusAndSendHitArea() throws { try running([.short]) }
    func testRunningSendHitAreaWithMultilineDraftAndDismissedKeyboard() throws {
        try running([.multiline, .dismissed])
    }

    private func running(_ scenarios: [Scenario], points: [HitPoint] = HitPoint.allCases) throws {
        continueAfterFailure = false
        let draft = try XCTUnwrap(scenarios.first).draft
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-demoRoute", "session/sample-queue", "-fileUploads", "-messageLocale", "zh-CN", "-debug.sessionText", draft.debugDescription]
        if scenarios.contains(.short) { app.launchArguments += ["-imageDraft", "ready", "-stubSystemPickers"] }
        app.launch()
        defer { app.terminate() }
        if scenarios.contains(.short) {
            try XCTContext.runActivity(named: "Draft image geometry and touches") { _ in try checkDraftImageGeometryAndTouches(app) }
        }
        let field = app.textFields["消息"]
        XCTAssertTrue(field.present(timeout: 15))
        if scenarios.contains(.short) {
            try checkAttachmentMenu(app, draft: draft)
            clearDraftImages(app)
        }
        let sendAfter = app.buttons["session-send-after"].firstMatch
        let list = app.descendants(matching: .any).matching(identifier: "chat-list").firstMatch
        // Both states use the same multiline fixture. Sending clears each
        // draft before the next state; keyboard dismissal remains a real drag.
        for scenario in scenarios {
            var observations: [Observation] = []
            defer { try? record(observations, name: "running-send-hit-\(scenario.rawValue)") }
            for hit in points {
                fill(app, field, draft)
                XCTAssertTrue(present(app.keyboards.firstMatch, timeout: 15))
                if scenario == .dismissed {
                    let start = list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
                    start.press(forDuration: 0.1, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.97)))
                    XCTAssertTrue(absent(app.keyboards.firstMatch, timeout: 15))
                }
                let frame = try sendFrame(app, keyboardShown: scenario != .dismissed)
                XCTAssertGreaterThanOrEqual(frame.width, minHit)
                XCTAssertGreaterThanOrEqual(frame.height, minHit)
                XCTAssertTrue(waitUntil(timeout: 15) { sendAfter.exists && sendAfter.isEnabled && sendAfter.isHittable })
                XCTAssertGreaterThanOrEqual(sendAfter.frame.height, minHit)
                if hit == .center { capture(app, name: "ios-send-open") }
                let targetButton = hit == .center ? sendAfter : app.buttons["session-send"].firstMatch
                if hit == .center {
                    targetButton.tap()
                } else {
                    point(app, frame, hit).tap()
                }
                // SessionComposer.send() flushes through DraftTextRelay -> CoreHost
                // asynchronously before draft.text clears.
                let sent = waitForDraftCleared(field)
                observations.append(Observation(scenario: scenario.rawValue, point: hit.rawValue,
                    frame: [frame.minX, frame.minY, frame.width, frame.height], longPress: true, tap: sent))
                XCTAssertTrue(sent, "\(scenario.rawValue) \(hit.rawValue) tap clears draft")
            }
            let shot = XCTAttachment(screenshot: app.screenshot())
            shot.name = "composer-\(scenario.rawValue)"
            shot.lifetime = .keepAlways
            add(shot)
        }
    }

    private func capture(_ app: XCUIApplication, name: String) {
        let shot = XCTAttachment(screenshot: app.screenshot())
        shot.name = name
        shot.lifetime = .keepAlways
        add(shot)
    }

    private func checkComposerRestored(_ app: XCUIApplication, draft: String, top: CGFloat, name: String) {
        let field = app.textFields["消息"]
        _ = waitUntil(timeout: 15) {
            guard app.keyboards.firstMatch.exists,
                  let snap = try? field.snapshot()
            else { return false }
            return abs(snap.frame.minY - top) <= 0.5 && (snap.value as? String) == draft
        }
        capture(app, name: name)
        XCTAssertEqual(field.frame.minY, top, accuracy: 0.5, "\(name): composer must return after dismissal")
        XCTAssertTrue(app.keyboards.firstMatch.exists, name)
        XCTAssertEqual(field.value as? String, draft, "\(name): draft text must survive dismissal")
    }

    private func checkAttachmentMenu(_ app: XCUIApplication, draft: String) throws {
        let field = app.textFields["消息"]
        XCTAssertTrue(field.present(timeout: 15))
        fill(app, field, draft)
        XCTAssertTrue(app.keyboards.firstMatch.present(timeout: 15))
        let images = [app.otherElements["第 1 张，共 2 张"], app.otherElements["第 2 张，共 2 张"]]
        for image in images { XCTAssertTrue(image.exists) }
        let states = images.map { $0.value as? String }
        let top = try settledFrame(of: field).minY
        func checkRestored(_ name: String) {
            checkComposerRestored(app, draft: draft, top: top, name: name)
            for (image, state) in zip(images, states) {
                XCTAssertTrue(image.exists, "\(name): draft attachment must survive dismissal")
                XCTAssertEqual(image.value as? String, state, name)
            }
        }
        func openMenu() {
            app.buttons["添加附件"].tap()
            XCTAssertTrue(app.buttons["照片和视频"].present(timeout: 15))
            XCTAssertTrue(app.buttons["照片和视频"].isHittable)
            XCTAssertTrue(app.buttons["文件"].isHittable)
            // A system Menu covers the composer and can collapse the keyboard's
            // prediction strip (27 pt on iOS 27). Its open-state composer frame
            // is not a layout guarantee; check restoration only after dismissal.
        }
        capture(app, name: "ios-baseline")
        openMenu()
        capture(app, name: "ios-attach-open")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2)).tap()
        XCTAssertTrue(app.buttons["照片和视频"].absent(timeout: 15))
        checkRestored("ios-attach-closed")

        // Hit each native menu item and verify its sheet presentation and parameters,
        // then cancel without selecting anything: the existing draft must remain intact.
        // Uses -stubSystemPickers so UI tests do not depend on out-of-process Photos/Files
        // XPC extensions whose cold start exceeds 30s on loaded or fresh simulators.
        openMenu()
        app.buttons["照片和视频"].tap()
        let photosCancel = app.buttons["debug-picker-photos-cancel"]
        XCTAssertTrue(photosCancel.present(timeout: 15))
        // Core LibraryRoom (clientcore/domain/attachments/limits.go):
        // (maxImages - currentImages) + (maxFiles - currentFiles) = (6 - 2) + (6 - 0) = 10.
        let expectedLibraryRoom = (6 - 2) + (6 - 0)
        XCTAssertEqual(photosCancel.value as? String, "limit=\(expectedLibraryRoom),videos=true")
        capture(app, name: "ios-attach-photos-picker")
        photosCancel.tap()
        XCTAssertTrue(photosCancel.absent(timeout: 15))
        checkRestored("ios-attach-photos-cancelled")

        openMenu()
        app.buttons["文件"].tap()
        let filesCancel = app.buttons["debug-picker-documents-cancel"]
        XCTAssertTrue(filesCancel.present(timeout: 15))
        capture(app, name: "ios-attach-files-picker")
        filesCancel.tap()
        XCTAssertTrue(filesCancel.absent(timeout: 15))
        checkRestored("ios-attach-files-cancelled")
    }

    private func draftImageFrames(_ app: XCUIApplication, firstLabel: String, removeLabel: String, secondLabel: String) throws -> (body: CGRect, hit: CGRect, next: CGRect) {
        let first = app.otherElements[firstLabel]
        let remove = app.buttons[removeLabel]
        let second = app.otherElements[secondLabel]
        func sample() -> (CGRect, CGRect, CGRect)? {
            guard let firstSnap = try? first.snapshot(),
                  let removeSnap = try? remove.snapshot(),
                  let secondSnap = try? second.snapshot(),
                  let body = validFrame(firstSnap.frame),
                  let hit = validFrame(removeSnap.frame),
                  let next = validFrame(secondSnap.frame)
            else { return nil }
            return (body, hit, next)
        }
        var previous: (CGRect, CGRect, CGRect)?
        var settled: (CGRect, CGRect, CGRect)?
        let ready = XCTNSPredicateExpectation(predicate: NSPredicate { _, _ in
            guard let cur = sample() else { previous = nil; return false }
            defer { previous = cur }
            guard let prev = previous,
                  self.sameFrame(prev.0, cur.0),
                  self.sameFrame(prev.1, cur.1),
                  self.sameFrame(prev.2, cur.2)
            else { return false }
            settled = cur
            return true
        }, object: nil)
        XCTAssertEqual(XCTWaiter.wait(for: [ready], timeout: 15), .completed)
        return try XCTUnwrap(settled)
    }

    private func checkDraftImageGeometryAndTouches(_ app: XCUIApplication) throws {
        let firstLabel = "第 1 张，共 3 张", removeLabel = "移除图片 1", secondLabel = "第 2 张，共 3 张"
        let first = app.otherElements[firstLabel]
        XCTAssertTrue(first.present(timeout: 15))
        let remove = app.buttons[removeLabel]
        let (body, hit, next) = try draftImageFrames(app, firstLabel: firstLabel, removeLabel: removeLabel, secondLabel: secondLabel)
        XCTAssertEqual(body.width, 56, accuracy: 0.5)
        XCTAssertEqual(hit.width, 44, accuracy: 0.5)
        XCTAssertEqual(hit.height, 44, accuracy: 0.5)
        XCTAssertEqual(hit.midX, body.maxX, accuracy: 0.5)
        XCTAssertEqual(hit.midY, body.minY, accuracy: 0.5)
        let overlap = body.intersection(hit)
        XCTAssertLessThanOrEqual(overlap.width * overlap.height, 22 * 22 + 1)
        XCTAssertFalse(hit.contains(CGPoint(x: body.midX, y: body.midY)))
        XCTAssertLessThanOrEqual(hit.maxX, next.minX)
        print("DRAFT_HIT body=\(body) remove=\(hit) next=\(next)")
        let shot = XCTAttachment(screenshot: app.screenshot())
        shot.name = "ios-draft-images"
        shot.lifetime = .keepAlways
        add(shot)
        first.tap()
        let close = app.buttons["关闭"]
        XCTAssertTrue(close.present(timeout: 15))
        close.tap()
        XCTAssertTrue(first.present(timeout: 15))
        app.buttons["原图"].tap()
        // Wait for the original-size hint height transition to settle before tapping.
        _ = try settledFrame(of: first)
        first.tap()
        XCTAssertTrue(close.present(timeout: 15))
        close.tap()
        XCTAssertTrue(first.present(timeout: 15))
        // The upper-right part is outside the thumbnail and still removes it.
        remove.coordinate(withNormalizedOffset: CGVector(dx: 0.75, dy: 0.25)).tap()
        XCTAssertTrue(app.otherElements["第 1 张，共 2 张"].present(timeout: 15))
        // Keep both remaining images through the attachment menu checks.
    }

    private func clearDraftImages(_ app: XCUIApplication) {
        // Menu cancellation has verified these attachments survive. Clear the
        // fixture through DEBUG events before the text-only send hit matrix.
        XCTAssertEqual(notify_post("io.github.lewin671.remoteagent.debug.images.remove"), 0)
        let last = app.otherElements["第 1 张，共 1 张"]
        XCTAssertTrue(last.present(timeout: 15))
        XCTAssertEqual(notify_post("io.github.lewin671.remoteagent.debug.images.remove"), 0)
        XCTAssertTrue(last.absent(timeout: 15))
    }

    func testIdleSendHitAreaWithShortDraft() throws { try idle() }

    private func idle(points: [HitPoint] = HitPoint.allCases) throws {
        continueAfterFailure = false
        let draft = "Idle hit check"
        let app = XCUIApplication()
        app.launchArguments = ["-demo", "-demoRoute", "session/sample-claude", "-messageLocale", "zh-CN", "-debug.sessionText", draft.debugDescription]
        app.launch()
        defer { app.terminate() }
        let field = app.textFields["消息"]
        XCTAssertTrue(field.present(timeout: 15))
        var observations: [Observation] = []
        defer { try? record(observations, name: "idle-send-hit-results") }
        for hit in points {
            fill(app, field, draft)
            let frame = try sendFrame(app, keyboardShown: true)
            XCTAssertGreaterThanOrEqual(frame.width, minHit)
            XCTAssertGreaterThanOrEqual(frame.height, minHit)
            point(app, frame, hit).tap()
            let sent = waitForDraftCleared(field)
            observations.append(Observation(scenario: "short", point: hit.rawValue,
                frame: [frame.minX, frame.minY, frame.width, frame.height], longPress: nil, tap: sent))
            XCTAssertTrue(sent, "idle \(hit.rawValue) tap")
        }
    }
}

/// Check the current accessibility state first. Native actions already wait
/// for the app to settle; only a missing transition needs XCTest's polling.
@MainActor
extension XCUIElement {
    func present(timeout: TimeInterval) -> Bool {
        exists || waitForExistence(timeout: timeout)
    }

    func absent(timeout: TimeInterval) -> Bool {
        !exists || waitForNonExistence(timeout: timeout)
    }
}
