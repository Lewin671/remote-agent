import Observation

/// Single-key observable cell used by `KeyedObservableMap` to isolate SwiftUI
/// observation invalidations to a single dictionary key.
@MainActor
@Observable
final class ObservableSlot<Value> {
    var value: Value?

    init(_ value: Value? = nil) {
        self.value = value
    }
}

/// Per-key `@Observable` map: reading `map[keyA]` subscribes only to `keyA`'s slot,
/// so mutating `map[keyB]` never invalidates observers of `keyA`.
@MainActor
final class KeyedObservableMap<Key: Hashable, Value> {
    private var slots: [Key: ObservableSlot<Value>] = [:]

    private func slot(for key: Key) -> ObservableSlot<Value> {
        if let existing = slots[key] {
            return existing
        }
        let created = ObservableSlot<Value>()
        slots[key] = created
        return created
    }

    subscript(key: Key) -> Value? {
        get { slot(for: key).value }
        set {
            if let newValue {
                slot(for: key).value = newValue
            } else if let existing = slots[key] {
                existing.value = nil
                slots.removeValue(forKey: key)
            }
        }
    }

    @discardableResult
    func removeValue(forKey key: Key) -> Value? {
        guard let existing = slots[key] else { return nil }
        let old = existing.value
        existing.value = nil
        slots.removeValue(forKey: key)
        return old
    }

    func removeAll() {
        for slot in slots.values {
            slot.value = nil
        }
        slots.removeAll()
    }

    var isEmpty: Bool {
        !slots.values.contains { $0.value != nil }
    }

    var count: Int {
        slots.values.reduce(0) { $0 + ($1.value == nil ? 0 : 1) }
    }

    var keys: [Key] {
        slots.compactMap { $0.value.value != nil ? $0.key : nil }
    }
}
