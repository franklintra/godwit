import Foundation

/// The drafts that the user's programs prepared (Core.Draft.Program), and which
/// of them he was told of. The engine gives a draft's number once and counts
/// up, so the highest says it for all.
public struct PreparedDrafts: Codable, Equatable, Sendable {
    /// The last draft he was told of, and the last he saw in the list.
    private var told = 0, seen = 0
    /// When this device joined the account: what was there before is no news.
    public var since: Date

    public init(since: Date) { self.since = since }

    public struct Alert: Equatable, Sendable {
        public var title: String
        public var body: String
        /// The draft to open, 0 when there are several.
        public var draft: Int
    }

    /// Those of drafts that a program with a name wrote, the newest first. The
    /// order is the one they came in: a program that goes on writing moves nothing.
    public static func of(_ drafts: [Core.Draft]) -> [Core.Draft] {
        drafts.filter { $0.fromProgram && !$0.program.isEmpty }.sorted { $0.id > $1.id }
    }

    /// The list showed them.
    public mutating func looked(at drafts: [Core.Draft]) {
        seen = max(seen, Self.of(drafts).first?.id ?? 0)
        told = max(told, seen)
    }

    /// What to tell of drafts, nil for nothing new: one alert for all that he has not seen yet. other holds
    /// drafts that came for another reason. shows: names and subjects may show.
    public mutating func news(_ drafts: [Core.Draft], except other: Set<Int> = [], shows: Bool) -> Alert? {
        // One that another device is sending needs nobody any more.
        let fresh = Self.of(drafts).filter { $0.id > seen && $0.updatedAt.date >= since && $0.sendingFrom.isEmpty && !other.contains($0.id) }
        let isNew = (fresh.first?.id ?? 0) > told
        told = max(told, Self.of(drafts).first?.id ?? 0)
        guard isNew, let first = fresh.first else { return nil }
        let programs = Set(fresh.map(\.program)), n = fresh.count
        let title = n == 1 ? "\(first.program) a préparé un brouillon"
            : programs.count == 1 ? "\(first.program) a préparé \(n) brouillons" : "\(n) brouillons préparés pour vous"
        return Alert(title: title, body: shows ? Self.words(fresh) : "À relire dans Godwit.", draft: n == 1 ? first.id : 0)
    }

    /// Whether one of them still waits to be seen.
    public func waits(_ drafts: [Core.Draft]) -> Bool { Self.of(drafts).contains { $0.id > seen && $0.sendingFrom.isEmpty } }

    /// To whom, and about what when there is one.
    private static func words(_ drafts: [Core.Draft]) -> String {
        var names: [String] = []
        for to in drafts.flatMap({ $0.to + $0.cc + $0.bcc }).map(ListText.sender) where !names.contains(to) { names.append(to) }
        let who = names.isEmpty ? "" : "À " + names.prefix(3).joined(separator: ", ") + (names.count > 3 ? "…" : "")
        guard drafts.count == 1, !drafts[0].subject.isEmpty else { return who.isEmpty ? "À relire dans Godwit." : who }
        return who.isEmpty ? drafts[0].subject : "\(who) : \(drafts[0].subject)"
    }
}

/// A draft that changed on two devices: both versions, as two drafts.
public struct DraftVersions: Codable, Hashable, Sendable {
    /// Written on this device.
    public var own: Int
    public var other: Int
    public init(own: Int, other: Int) { (self.own, self.other) = (own, other) }
}
