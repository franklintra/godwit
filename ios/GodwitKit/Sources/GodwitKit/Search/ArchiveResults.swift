import Foundation

/// Why the archive gave no answer, as far as the user can do something about it.
public enum ArchiveTrouble: Hashable, Sendable, CaseIterable {
    /// None is set on this device.
    case off
    /// The address or the key cannot be one of an archive.
    case address
    /// It cannot be reached: Tailscale is off, or the device is offline.
    case offline
    /// It was reached, and took too long.
    case slow
    /// It refuses the key.
    case refused
    /// It answers, but cannot search now.
    case unavailable
    /// Something else than an archive answers there.
    case stranger
    /// The mail or the file is not there any more.
    case gone
    /// It needs words, not too many, or a sender.
    case query
    /// No trouble of the archive's own.
    case other

    public init(_ error: any Error) {
        guard let error = error as? EngineError else { self = .other; return }
        switch error.code {
        case ErrorCode.archiveOff: self = .off
        case ErrorCode.archiveServer: self = .address
        case ErrorCode.archiveUnreachable: self = .offline
        case "archive_timeout": self = .slow // core.ErrArchiveTimeout: ErrorCode.archiveTimeout once it is generated
        case ErrorCode.archiveKey: self = .refused
        case ErrorCode.archiveUnavailable: self = .unavailable
        case ErrorCode.archiveAnswer: self = .stranger
        case ErrorCode.archiveGone: self = .gone
        case ErrorCode.archiveQuery: self = .query
        default: self = .other
        }
    }

    /// What to change is in the archive's settings: asking again is no use.
    public var isInSettings: Bool { [.off, .address, .refused, .stranger].contains(self) }
}

/// The archive's answers to one search. A search that changed has no more use
/// for them: what still comes in for it is dropped, by its ticket.
public struct ArchiveResults: Sendable {
    public enum Phase: Hashable, Sendable { case idle, searching, done, failed(ArchiveTrouble) }
    public struct Ticket: Hashable, Sendable { fileprivate var number: Int }

    public private(set) var phase = Phase.idle
    /// Best first, each mail once.
    public private(set) var hits: [Core.ArchiveHit] = []
    /// False when the archive could only search the words as they are. Without words there is no meaning to search.
    public private(set) var byMeaning = true
    /// The query of the next page; nil when there is none.
    private var next: Core.ArchiveQuery?
    private var number = 0

    public init() {}

    /// A page can be empty and not be the last: the archive leaves out what it may not show.
    public var hasMore: Bool { phase == .done && next != nil }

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
        byMeaning = page.meaning || query.text.isEmpty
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
