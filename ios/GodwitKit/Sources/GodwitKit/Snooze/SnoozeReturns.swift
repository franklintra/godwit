import Foundation

/// Which conversations came back from « En attente » : the engine tells what
/// waits, and one that is gone from there past its time has returned. Kept
/// between launches, because most return while the app is closed.
public struct SnoozeReturns: Codable, Equatable, Sendable {
    /// Until when each conversation waited, at the last look.
    public private(set) var waiting: [Int: Date] = [:]
    /// The conversations that came back and were not opened since, with their time.
    public private(set) var back: [Int: Date] = [:]

    /// How long a mail that nobody opens keeps its mark.
    static let life: TimeInterval = 3 * 24 * 3600

    public init() {}

    /// Takes what waits now. One that left before its time was brought back by
    /// the user, here or elsewhere: it has no mark.
    public mutating func take(_ now: [Int: Date], at date: Date = .now) {
        for (id, until) in waiting where now[id] == nil && until <= date { back[id] = until }
        back = back.filter { now[$0.key] == nil && $0.value > date - Self.life }
        waiting = now
    }

    public mutating func seen(_ id: Int) { back[id] = nil }
}

/// The local notifications of the mail that waits.
public enum SnoozeAlerts {
    /// iOS keeps the 64 next notifications of an app and drops the others
    /// without a word: these are the next to come, with room for the app's others.
    public static let limit = 48

    /// What to do so that the notifications planned (by thread, with their
    /// text and time in one string) become those wanted.
    public static func plan(
        wanted: [(thread: Int, until: Date, text: String)], planned: [Int: (until: Date, text: String)], now: Date = .now
    ) -> (add: [Int], remove: [Int]) {
        let next = wanted.filter { $0.until > now }.sorted { $0.until < $1.until }.prefix(limit)
        let keep = Set(next.map(\.thread))
        let add = next.filter { w in planned[w.thread].map { abs($0.until.timeIntervalSince(w.until)) >= 1 || $0.text != w.text } ?? true }.map(\.thread)
        // One that is due shows now: the mail is back, and that is what it says.
        let remove = planned.filter { !keep.contains($0.key) && $0.value.until > now + 2 }.map(\.key).sorted()
        return (add, remove)
    }
}
