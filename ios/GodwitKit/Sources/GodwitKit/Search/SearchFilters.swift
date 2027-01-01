import Foundation

/// Whose mail a search shows: an address, or words of a sender's name.
public struct SearchPerson: Identifiable, Hashable, Codable, Sendable {
    public var name: String
    /// "" for words the user typed, which name then holds.
    public var address: String
    public init(name: String, address: String) { (self.name, self.address) = (name, address) }

    public var id: String { address.isEmpty ? "\"\(name.lowercased())\"" : address.lowercased() }
    public var shown: String { name.isEmpty ? address : name }
}

/// When the mail came, in the user's days (the desktop's spanStart).
public enum SearchPeriod: Hashable, Sendable {
    case today, week, month, year
    /// Both days included, in either order.
    case days(Date, Date)

    public static let presets: [SearchPeriod] = [.today, .week, .month, .year]

    /// until is excluded; nil for no end.
    public func range(now: Date, calendar: Calendar) -> (since: Date, until: Date?) {
        let today = calendar.startOfDay(for: now)
        func day(_ n: Int, after d: Date) -> Date { calendar.date(byAdding: .day, value: n, to: d) ?? d }
        switch self {
        case .today: return (today, nil)
        case .week: return (day(-6, after: today), nil)
        case .month: return (day(-29, after: today), nil)
        case .year: return (calendar.dateInterval(of: .year, for: now)?.start ?? today, nil)
        case .days(let a, let b): return (calendar.startOfDay(for: min(a, b)), day(1, after: calendar.startOfDay(for: max(a, b))))
        }
    }

    public func title(calendar: Calendar = .current, locale: Locale = ListText.french) -> String {
        switch self {
        case .today: return "Aujourd'hui"
        case .week: return "7 jours"
        case .month: return "30 jours"
        case .year: return "Cette année"
        case .days(let a, let b):
            let style = Date.FormatStyle(locale: locale, calendar: calendar, timeZone: calendar.timeZone).day().month(.abbreviated)
            let (from, to) = (min(a, b), max(a, b)), end = to.formatted(style.year())
            if calendar.isDate(from, inSameDayAs: to) { return end }
            let sameYear = calendar.isDate(from, equalTo: to, toGranularity: .year)
            return "\(from.formatted(sameYear ? style : style.year())) – \(end)"
        }
    }
}

/// What narrows a search beside its words. The parts combine.
public struct SearchFilters: Hashable, Sendable {
    public var unread = false
    public var starred = false
    public var attachments = false
    public var sender: SearchPerson?
    /// 0 for every account.
    public var account = 0
    public var period: SearchPeriod?
    /// 0 for any.
    public var label = 0
    public init() {}

    public var isOn: Bool { self != SearchFilters() }

    /// The engine's query for the words and the filters.
    public func query(_ words: String, now: Date = .now, calendar: Calendar = .current) -> Core.SearchQuery {
        var q = Core.SearchQuery()
        q.text = words.trimmingCharacters(in: .whitespacesAndNewlines)
        (q.accountID, q.labelID, q.hasAttachments) = (account, label, attachments)
        if unread { q.unread = true }
        if starred { q.starred = true }
        if let sender { if sender.address.isEmpty { q.from = sender.name } else { q.fromAddr = sender.address } }
        if let period {
            let (since, until) = period.range(now: now, calendar: calendar)
            q.since = GoTime(day: since, calendar)
            if let until { q.until = GoTime(day: until, calendar) }
        } else if q.text.isEmpty, account != 0 {
            // To the engine an account alone is no search (SearchQuery.Filtered): a day before all mail asks for all of it.
            q.since = GoTime(Date(timeIntervalSince1970: -2_208_988_800)) // 1900
        }
        return q
    }

    /// The archive's query, nil when it could not answer: it needs words or an
    /// address. account is the address of the account chosen.
    public func archiveQuery(_ words: String, account: String, now: Date = .now, calendar: Calendar = .current) -> Core.ArchiveQuery? {
        var q = Core.ArchiveQuery()
        q.text = words.trimmingCharacters(in: .whitespacesAndNewlines)
        q.from = sender?.address ?? ""
        guard !q.text.isEmpty || !q.from.isEmpty else { return nil }
        (q.account, q.hasAttachments) = (account, attachments)
        if let period {
            let (since, until) = period.range(now: now, calendar: calendar)
            q.since = GoTime(day: since, calendar)
            if let until { q.until = GoTime(day: until, calendar) }
        }
        return q
    }

    /// The filters that are on and that the archive does not know, by name.
    public var unknownToArchive: [String] {
        var out: [String] = []
        if unread { out.append("Non lus") }
        if starred { out.append("Suivis") }
        if let sender, sender.address.isEmpty { out.append("De : \(sender.name)") }
        if label != 0 { out.append("Étiquette") }
        return out
    }
}

extension Core.FindQuery {
    /// The attachments of the mail that a search shows.
    public init(attachments q: Core.SearchQuery, limit: Int) {
        self.init()
        (kind, self.limit) = ("attachment", limit)
        (accountID, text, from, fromAddr, since, until) = (q.accountID, q.text, q.from, q.fromAddr, q.since, q.until)
        (hasAttachments, labelID, unread, starred) = (q.hasAttachments, q.labelID, q.unread, q.starred)
    }
}
