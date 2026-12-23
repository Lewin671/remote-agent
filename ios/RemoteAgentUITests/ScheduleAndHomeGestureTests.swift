import XCTest

/// Real simulator touch and swipe coverage for the Schedules tile list and Home session tiles
/// against isolated demo fixtures.
@MainActor
final class ScheduleAndHomeGestureTests: XCTestCase {
    private func attachScreenshot(_ name: String) {
        let attachment = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }

    /// Verifies that paired left and right half-width schedule tiles open their own context menus
    /// and detail screens, trailing swipe actions appear centered on unread/read full tiles and ended rows,
    /// and offline session tiles with empty menus do not lift a context menu.
    func testScheduleHalfTileMenusSwipeActionsAndOfflineSessionTileNoMenu() throws {
        continueAfterFailure = false

        let app = XCUIApplication()
        app.launchArguments = ["-noAnimations", "-messageLocale", "zh-CN", "-palette", "blue", "-theme", "dark", "-demo", "-scheduleFixture", "-demoRoute", "schedules"]
        app.launch()
        defer { app.terminate() }

        let unreadTile = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "每天早上看 CI")).firstMatch
        XCTAssertTrue(unreadTile.present(timeout: 15))

        let leftHalf = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "接口健康检查")).firstMatch
        let rightHalf = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "整理博客草稿")).firstMatch
        app.swipeUp()
        XCTAssertTrue(leftHalf.isHittable)
        XCTAssertTrue(rightHalf.isHittable)

        // Left half-width tile ("接口健康检查", active -> menu offers "暂停", not "恢复").
        leftHalf.press(forDuration: 0.9)
        let leftHasPause = app.buttons["暂停"].present(timeout: 4)
        let leftHasResume = app.buttons["恢复"].exists
        attachScreenshot("schedules-halftile-left-menu")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.12, dy: 0.08)).tap()
        XCTAssertTrue(app.buttons["删除任务"].absent(timeout: 4))

        // Right half-width tile ("整理博客草稿", paused -> menu offers "恢复", not "暂停").
        rightHalf.press(forDuration: 0.9)
        let rightHasResume = app.buttons["恢复"].present(timeout: 4)
        let rightHasPause = app.buttons["暂停"].exists
        attachScreenshot("schedules-halftile-right-menu")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.12, dy: 0.08)).tap()
        XCTAssertTrue(app.buttons["删除任务"].absent(timeout: 4))
        XCTAssertTrue(leftHasPause && !leftHasResume, "Left half-tile must open 接口健康检查 menu offering 暂停")
        XCTAssertTrue(rightHasResume && !rightHasPause, "Right half-tile must open 整理博客草稿 menu offering 恢复")

        // Trailing swipe 1: unread full-width tile ("每天早上看 CI" -> "已读").
        app.swipeDown()
        XCTAssertTrue(unreadTile.present(timeout: 5))
        unreadTile.coordinate(withNormalizedOffset: CGVector(dx: 0.82, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: unreadTile.coordinate(withNormalizedOffset: CGVector(dx: 0.44, dy: 0.5)))
        XCTAssertTrue(app.buttons["已读"].present(timeout: 3), "Unread full-width schedule tile must reveal 已读 swipe action")
        attachScreenshot("schedules-swipe-unread-tile")
        unreadTile.coordinate(withNormalizedOffset: CGVector(dx: 0.25, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: unreadTile.coordinate(withNormalizedOffset: CGVector(dx: 0.78, dy: 0.5)))
        XCTAssertTrue(app.buttons["已读"].absent(timeout: 3))

        // Trailing swipe 2: read full-width tile ("备份数据库" -> "未读").
        let readFullTile = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "备份数据库")).firstMatch
        for _ in 0..<3 where !readFullTile.isHittable { app.swipeUp() }
        XCTAssertTrue(readFullTile.present(timeout: 5))
        readFullTile.coordinate(withNormalizedOffset: CGVector(dx: 0.82, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: readFullTile.coordinate(withNormalizedOffset: CGVector(dx: 0.44, dy: 0.5)))
        XCTAssertTrue(app.buttons["未读"].present(timeout: 3), "Read full-width schedule tile must reveal 未读 swipe action")
        attachScreenshot("schedules-swipe-read-tile")
        readFullTile.coordinate(withNormalizedOffset: CGVector(dx: 0.25, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: readFullTile.coordinate(withNormalizedOffset: CGVector(dx: 0.78, dy: 0.5)))
        XCTAssertTrue(app.buttons["未读"].absent(timeout: 3))

        // Trailing swipe 3: ended row ("发布前检查" -> "未读").
        app.swipeUp()
        let endedRow = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "发布前检查")).firstMatch
        XCTAssertTrue(endedRow.present(timeout: 5))
        endedRow.coordinate(withNormalizedOffset: CGVector(dx: 0.82, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: endedRow.coordinate(withNormalizedOffset: CGVector(dx: 0.44, dy: 0.5)))
        XCTAssertTrue(app.buttons["未读"].present(timeout: 3), "Ended schedule row must reveal 未读 swipe action")
        attachScreenshot("schedules-swipe-ended-row")
        endedRow.coordinate(withNormalizedOffset: CGVector(dx: 0.25, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: endedRow.coordinate(withNormalizedOffset: CGVector(dx: 0.78, dy: 0.5)))
        XCTAssertTrue(app.buttons["未读"].absent(timeout: 3))

        // Single tap on right half-width tile opens its detail screen.
        XCTAssertTrue(rightHalf.isHittable)
        rightHalf.tap()
        XCTAssertTrue(app.navigationBars["整理博客草稿"].present(timeout: 5))
        app.terminate()

        // Offline session tile ("billing · 11:25" on offline iMac) has empty menu -> long-press does not pop a menu.
        let homeApp = XCUIApplication()
        homeApp.launchArguments = ["-noAnimations", "-messageLocale", "zh-CN", "-palette", "blue", "-theme", "dark", "-demo"]
        homeApp.launch()
        defer { homeApp.terminate() }
        let offlineTile = homeApp.buttons["home-tile-bill"]
        XCTAssertTrue(offlineTile.present(timeout: 15))
        for _ in 0..<3 where !offlineTile.isHittable { homeApp.swipeUp() }
        offlineTile.press(forDuration: 0.9)
        XCTAssertFalse(homeApp.buttons["去终端"].exists, "Offline session tile must not show 去终端")
        XCTAssertFalse(homeApp.buttons["结束会话"].exists, "Offline session tile must not open an empty or stale menu")
    }
}
