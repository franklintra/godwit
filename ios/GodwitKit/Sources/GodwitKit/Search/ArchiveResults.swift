import Foundation

/// Why the archive gave no answer, as far as the user can do something about it.
public enum ArchiveTrouble: Hashable, Sendable {
    /// It cannot be reached: Tailscale is off, or the device is offline.
    case offline
    /// It refuses the key.
    case refused
    /// It answers, but cannot search now.
    case unavailable
    /// The mail or the file is not there any more.
    case gone
    case other

    public init(_ error: any Error) {
        guard let error = error as? EngineError else { self = .other; return }
        let words = [error.code, error.cause, error.message].joined(separator: " ").lowercased()
        func says(_ list: String...) -> Bool { list.contains(where: words.contains) }
        if says("no such host", "connection refused", "connection reset", "timeout", "timed out", "deadline", "no route to host", "unreachable", "offline", "network is down") {
            self = .offline
        } else if says("unauthorized") { self = .refused }
        else if says("unavailable") { self = .unavailable }
        else if says("not_found", "not found") { self = .gone }
        else { self = .other }
    }
}

/// The archive's answers to one search. A search that changed has no more use
/// for them: what still comes in for it is dropped, by its ticket.
public struct ArchiveResults: Sendable {
    public enum Phase: Hashable, Sendable { case idle, searching, done, failed(ArchiveTrouble) }
    public struct Ticket: Hashable, Sendable { fileprivate var number: Int }

    public private(set) var phase = Phase.idle
    /// Best first, each mail once.
    public private(set) var hits: [Core.ArchiveHit] = []
    /// False when the archive could only search by words.
    public private(set) var byMeaning = true
    /// The query of the next page; nil when there is none.
    private var next: Core.ArchiveQuery?
    private var number = 0

    public init() {}

    public var hasMore: Bool { next != nil && !hits.isEmpty }

    /// Forgets the search.
    public mutating func clear() {
        let number = number + 1
        self = ArchiveResults()
        self.number = number
    }

    /// Starts a search.
    public mutating func ask(_ query: Core.ArchiveQuery) -> Ticket {
        clear()
        (next, phase) = (query, .searching)
        return Ticket(number: number)
    }

    /// The next page, or again the one that failed; nil when there is nothing to ask.
    public mutating func askNext() -> (query: Core.ArchiveQuery, ticket: Ticket)? {
        guard phase != .searching, let next else { return nil }
        number += 1
        phase = .searching
        return (next, Ticket(number: number))
    }

    /// Whether the page was still waited for.
    @discardableResult
    public mutating func take(_ page: Core.ArchivePage, for ticket: Ticket) -> Bool {
        guard ticket.number == number, phase == .searching, var query = next else { return false }
        var ids = Set(hits.map(\.id)), names = Set(hits.compactMap(Self.name))
        for hit in page.hits where ids.insert(hit.id).inserted {
            // One mail can be in the archive of several accounts.
            if let name = Self.name(hit), !names.insert(name).inserted { continue }
            hits.append(hit)
        }
        byMeaning = page.meaning
        // An offset that does not advance would ask for the same page for ever.
        if page.next > query.offset { query.offset = page.next; next = query } else { next = nil }
        phase = .done
        return true
    }

    @discardableResult
    public mutating func fail(_ trouble: ArchiveTrouble, for ticket: Ticket) -> Bool {
        guard ticket.number == number, phase == .searching else { return false }
        phase = .failed(trouble)
        return true
    }

    /// The hits that the results of this device do not show: those are single
    /// messages, or whole conversations.
    public func hits(besideMessages messages: Set<Int>, threads: Set<Int> = []) -> [Core.ArchiveHit] {
        hits.filter { !($0.local != 0 && messages.contains($0.local)) && !($0.localThread != 0 && threads.contains($0.localThread)) }
    }

    private static func name(_ hit: Core.ArchiveHit) -> String? {
        let name = hit.messageID.trimmingCharacters(in: CharacterSet(charactersIn: "<> \t\r\n"))
        return name.isEmpty ? nil : name
    }
}

/// The archive's address as the user types it.
public enum ArchiveAddress {
    /// With https:// and without a slash at the end; nil for one that is no
    /// address, or that would send the key in the clear.
    public static func clean(_ typed: String) -> String? {
        var s = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        if !s.contains("://") { s = "https://" + s }
        while s.hasSuffix("/") { s.removeLast() }
        guard let url = URL(string: s), url.scheme?.lowercased() == "https", let host = url.host(), !host.isEmpty, url.user() == nil else { return nil }
        return s
    }
}
