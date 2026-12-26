import Foundation
import RACore
import RAProto

/// Owns CoreHost's single-shot core timers, machine poll timers, and minute wall-clock ticker.
struct CoreHostTimerScheduler {
    struct TimerKey: Hashable {
        let kind: PBCoreTimerKind
        let key: String
    }

    struct ScheduledTimer {
        let id: UInt64
        let task: Task<Void, Never>
    }

    private(set) var timers: [TimerKey: ScheduledTimer] = [:]
    private(set) var machinePollTimers: [String: ScheduledTimer] = [:]
    private(set) var clockTask: Task<Void, Never>?

    mutating func startClockTicker(
        sleep: @escaping Sleeper,
        onTick: @escaping @Sendable () async -> Bool
    ) {
        clockTask?.cancel()
        clockTask = Task {
            while !Task.isCancelled {
                try? await sleep(60_000)
                guard !Task.isCancelled else { return }
                let keepGoing = await onTick()
                if !keepGoing { return }
            }
        }
    }

    mutating func stopClockTicker() {
        clockTask?.cancel()
        clockTask = nil
    }

    mutating func scheduleTimer(
        timerId: UInt64,
        kind: PBCoreTimerKind,
        key: String,
        delayMs: Int64,
        sleep: @escaping Sleeper,
        onFire: @escaping @Sendable () async -> Void
    ) {
        let mapKey = TimerKey(kind: kind, key: key)
        if let existing = timers[mapKey] {
            existing.task.cancel()
        }
        let task = Task {
            if delayMs > 0 {
                try? await sleep(delayMs)
            }
            guard !Task.isCancelled else { return }
            await onFire()
        }
        timers[mapKey] = ScheduledTimer(id: timerId, task: task)
    }

    mutating func cancelTimer(timerId: UInt64, kind: PBCoreTimerKind, key: String) {
        let mapKey = TimerKey(kind: kind, key: key)
        guard let existing = timers[mapKey] else { return }
        if timerId == 0 || existing.id == timerId {
            existing.task.cancel()
            timers.removeValue(forKey: mapKey)
        }
    }

    mutating func consumeTimerFire(timerId: UInt64, kind: PBCoreTimerKind, key: String) -> Bool {
        let mapKey = TimerKey(kind: kind, key: key)
        guard let existing = timers[mapKey], existing.id == timerId else { return false }
        timers.removeValue(forKey: mapKey)
        return true
    }

    mutating func cancelAllTimers() {
        for entry in timers.values {
            entry.task.cancel()
        }
        timers.removeAll()
    }

    mutating func scheduleMachinePoll(
        _ eff: PBScheduleMachinePollEffect,
        sleep: @escaping Sleeper,
        onFire: @escaping @Sendable () async -> Void
    ) {
        let id = eff.machineID
        if eff.cancel || id.isEmpty {
            machinePollTimers.removeValue(forKey: id)?.task.cancel()
            return
        }
        machinePollTimers.removeValue(forKey: id)?.task.cancel()
        let gen = eff.generation
        let delayMs = max(0, eff.delayMs)
        let task = Task {
            if delayMs > 0 {
                try? await sleep(delayMs)
            }
            guard !Task.isCancelled else { return }
            await onFire()
        }
        machinePollTimers[id] = ScheduledTimer(id: gen, task: task)
    }

    mutating func consumeMachinePollFire(machineID: String, generation: UInt64) -> Bool {
        guard let existing = machinePollTimers[machineID], existing.id == generation else { return false }
        machinePollTimers.removeValue(forKey: machineID)
        return true
    }

    mutating func cancelAllMachinePollTimers() {
        for entry in machinePollTimers.values {
            entry.task.cancel()
        }
        machinePollTimers.removeAll()
    }

    mutating func cancelAll() {
        stopClockTicker()
        cancelAllTimers()
        cancelAllMachinePollTimers()
    }
}
