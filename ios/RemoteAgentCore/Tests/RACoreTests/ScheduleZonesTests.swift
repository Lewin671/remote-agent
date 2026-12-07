import Foundation
import RACore
import RAProto
import Testing

struct ScheduleZonesTests {
    private static func isoMs(_ iso: String) -> Int64 {
        let d = ISO8601DateFormatter().date(from: iso)!
        return Int64((d.timeIntervalSince1970 * 1000).rounded())
    }

    @Test func validatesIanaZonesAndRejectsOffsetsOrUnknown() {
        for ok in ["UTC", "Etc/UTC", "Etc/GMT", "GMT", "Asia/Shanghai", "Asia/Chongqing", "America/New_York", "America/Los_Angeles", "Europe/Berlin", "Australia/Lord_Howe", "US/Eastern", "Etc/GMT+8"] {
            #expect(ScheduleZones.isValidZone(ok), "expected valid zone: \(ok)")
        }
        for bad in ["", "   ", "Local", "Asia/NoSuchCity", "asia/shanghai", "+08:00", "GMT+8", "GMT+08:00", "UTC+8", "Z", "PST"] {
            #expect(!ScheduleZones.isValidZone(bad), "expected invalid zone: \(bad)")
        }
    }

    @Test func detectsSpringForwardDstGaps() {
        let cases: [(String, String, String)] = [
            ("2026-03-08", "02:30", "America/New_York"),
            ("2027-03-14", "02:30", "America/Los_Angeles"),
            ("2026-03-29", "02:30", "Europe/Berlin"),
            ("2026-10-04", "02:15", "Australia/Lord_Howe"),
        ]
        for (date, time, zone) in cases {
            let res = ScheduleZones.resolveWall(date: date, time: time, second: 0, zone: zone)
            #expect(res.valid, "\(zone) \(date) \(time) valid zone")
            #expect(res.gap, "\(zone) \(date) \(time) DST gap")
            #expect(res.ms == nil, "\(zone) \(date) \(time) gap has nil ms")
        }
    }

    @Test func picksEarlierOccurrenceOnFallBackDstFold() {
        let ny = ScheduleZones.resolveWall(date: "2026-11-01", time: "01:30", second: 0, zone: "America/New_York")
        #expect(ny == ZonedWallResolution(valid: true, ms: Self.isoMs("2026-11-01T05:30:00Z"), gap: false))

        let berlin = ScheduleZones.resolveWall(date: "2027-10-31", time: "02:30", second: 0, zone: "Europe/Berlin")
        #expect(berlin == ZonedWallResolution(valid: true, ms: Self.isoMs("2027-10-31T00:30:00Z"), gap: false))

        let lordHowe = ScheduleZones.resolveWall(date: "2026-04-05", time: "01:45", second: 0, zone: "Australia/Lord_Howe")
        #expect(lordHowe == ZonedWallResolution(valid: true, ms: Self.isoMs("2026-04-04T14:45:00Z"), gap: false))
    }

    @Test func fillsZoneChangeAndApplyActionsMatchingCoreContract() {
        // Cross-zone conversion preserves absolute cutoff instant.
        let laEndMs = Self.isoMs("2026-10-11T06:59:59Z")
        let draftLA = PBScheduleTimingDraftView.with {
            $0.kind = .daily
            $0.time = "08:00"
            $0.zone = "America/Los_Angeles"
            $0.end = .date
            $0.untilDate = "2026-10-10"
            $0.untilDefaultTime = "23:59"
            $0.untilDefaultSecond = 59
        }
        var zoneAct = PBScheduleFormUpdateTimingAction()
        let converted = ScheduleZones.fillZoneChange(draft: draftLA, nextZone: "Asia/Tokyo", action: &zoneAct)
        #expect(converted)
        #expect(zoneAct.zone == "Asia/Tokyo")
        #expect(zoneAct.untilMs == laEndMs)
        #expect(zoneAct.untilDate == "2026-10-11")

        // Apply on spring-forward gap sets zoneValid=true, atDstGap=true, no atMs.
        let gapDraft = PBScheduleTimingDraftView.with {
            $0.kind = .once
            $0.date = "2026-03-08"
            $0.time = "02:30"
            $0.zone = "America/New_York"
            $0.showTimezone = true
        }
        var gapAct = PBScheduleFormUpdateTimingAction()
        ScheduleZones.fillApply(draft: gapDraft, untilDirty: false, displayedUntilDate: "", action: &gapAct)
        #expect(gapAct.hasZoneValid && gapAct.zoneValid)
        #expect(gapAct.hasAtDstGap && gapAct.atDstGap)
        #expect(!gapAct.hasAtMs)

        // Apply on fall-back fold sets earliest occurrence atMs.
        let foldDraft = PBScheduleTimingDraftView.with {
            $0.kind = .once
            $0.date = "2026-11-01"
            $0.time = "01:30"
            $0.zone = "America/New_York"
            $0.timingRevision = 4
            $0.showTimezone = true
        }
        var foldAct = PBScheduleFormUpdateTimingAction()
        ScheduleZones.fillApply(draft: foldDraft, untilDirty: false, displayedUntilDate: "", action: &foldAct)
        #expect(foldAct.hasExpectedRevision && foldAct.expectedRevision == 4)
        #expect(foldAct.zoneValid && !foldAct.atDstGap)
        #expect(foldAct.atMs == Self.isoMs("2026-11-01T05:30:00Z"))

        // Cross-DST one-shot task (summer PDT 09:00) formats via draft.atMs and preserves instant + revision.
        let summerAtMs = Self.isoMs("2027-07-01T16:00:00Z")
        let crossDstDraft = PBScheduleTimingDraftView.with {
            $0.kind = .once
            $0.date = ""
            $0.time = ""
            $0.atMs = summerAtMs
            $0.zone = "America/Los_Angeles"
            $0.timingRevision = 12
            $0.showTimezone = true
        }
        let shownOnce = ScheduleZones.displayedOnceDateTime(draft: crossDstDraft, atDirty: false)
        #expect(shownOnce.date == "2027-07-01" && shownOnce.time == "09:00")
        var onceAct = PBScheduleFormUpdateTimingAction()
        ScheduleZones.fillApply(
            draft: crossDstDraft,
            atDirty: false,
            displayedOnceDate: shownOnce.date,
            displayedOnceTime: shownOnce.time,
            untilDirty: false,
            displayedUntilDate: "",
            action: &onceAct
        )
        #expect(onceAct.hasExpectedRevision && onceAct.expectedRevision == 12)
        #expect(onceAct.atMs == summerAtMs && !onceAct.atDstGap)

        // Cross-zone untilMs with empty draft.untilDate formats to LA calendar date.
        let laUntilMs = Self.isoMs("2027-10-11T06:59:59Z")
        let crossZoneUntilDraft = PBScheduleTimingDraftView.with {
            $0.kind = .daily
            $0.zone = "America/Los_Angeles"
            $0.end = .date
            $0.untilDate = ""
            $0.untilMs = laUntilMs
        }
        #expect(ScheduleZones.displayedUntilDate(draft: crossZoneUntilDraft, untilDirty: false) == "2027-10-10")
    }

    @Test func resolvesEndOfDayAcrossDstTransitionsAndRejectsGapSeconds() {
        let cases: [(String, String, String)] = [
            ("2027-03-13", "America/Los_Angeles", "2027-03-14T07:59:59Z"),
            ("2027-03-14", "America/Los_Angeles", "2027-03-15T06:59:59Z"),
            ("2027-11-06", "America/Los_Angeles", "2027-11-07T06:59:59Z"),
            ("2027-11-07", "America/Los_Angeles", "2027-11-08T07:59:59Z"),
            ("2026-04-04", "America/Santiago", "2026-04-05T02:59:59Z"),
        ]
        for (date, zone, wantIso) in cases {
            let res = ScheduleZones.resolveWall(date: date, time: "23:59", second: 59, zone: zone)
            #expect(res == ZonedWallResolution(valid: true, ms: Self.isoMs(wantIso), gap: false), "\(zone) \(date)")
        }
        let gap = ScheduleZones.resolveWall(date: "2027-03-14", time: "02:30", second: 59, zone: "America/Los_Angeles")
        #expect(gap == ZonedWallResolution(valid: true, ms: nil, gap: true))
    }
}
