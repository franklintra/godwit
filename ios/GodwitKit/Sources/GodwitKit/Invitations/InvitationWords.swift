import Foundation

/// A calendar invitation in words (core's Invitation, docs/adr/0079), for the
/// reader's card. The times are the device's.
public struct InvitationWords: Sendable {
    private let invite: Core.Invitation
    private let calendar: Calendar
    private let locale: Locale
    private let now: Date

    public init(_ invite: Core.Invitation, now: Date = .now, calendar: Calendar = .current, locale: Locale = ListText.french) {
        (self.invite, self.now, self.calendar, self.locale) = (invite, now, calendar, locale)
    }

    // MARK: When

    /// « jeudi 14 janvier 2027 de 14:00 à 15:00 »
    public var when: String { when(invite.start, invite.end, allDay: invite.allDay) }

    /// The same for another event of the file.
    public func when(_ event: Core.InvitationEvent) -> String { when(event.start, event.end, allDay: event.allDay) }

    private func when(_ start: GoTime, _ end: GoTime, allDay: Bool) -> String {
        if allDay {
            // Days at midnight UTC, whatever the device's zone; the end is the day after.
            let days = style(Self.utc), last = max(start.date, end.date.addingTimeInterval(-86_400))
            let first = day(start.date, days)
            return last == start.date ? "\(first), toute la journée" : "du \(first) au \(day(last, days))"
        }
        let here = style(calendar.timeZone)
        if start.date == end.date { return "\(day(start.date, here)) à \(hour(start.date, here))" }
        if calendar.isDate(start.date, inSameDayAs: end.date) {
            return "\(day(start.date, here)) de \(hour(start.date, here)) à \(hour(end.date, here))"
        }
        return "du \(day(start.date, here)) à \(hour(start.date, here)) au \(day(end.date, here)) à \(hour(end.date, here))"
    }

    /// The time where the sender is, when their clock reads otherwise: « 08:00 à 09:00, heure de New York ».
    public var there: String? {
        guard !invite.allDay, invite.zoneOffset != calendar.timeZone.secondsFromGMT(for: invite.start.date),
              !(invite.zone.isEmpty && invite.zoneOffset == 0), // UTC is no place: how a program writes a time
              let zone = TimeZone(secondsFromGMT: invite.zoneOffset) else { return nil }
        let style = style(zone), start = invite.start.date, end = invite.end.date
        var local = calendar
        local.timeZone = zone
        let sameDay = calendar.dateComponents([.year, .month, .day], from: start) == local.dateComponents([.year, .month, .day], from: start)
        let weekday = sameDay ? "" : "\(start.formatted(style.weekday(.wide))) "
        let hours = start == end ? hour(start, style) : "\(hour(start, style)) à \(hour(end, style))"
        return "\(weekday)\(hours), \(Self.place(invite.zone, zone))"
    }

    static func place(_ id: String, _ zone: TimeZone) -> String {
        guard let city = id.split(separator: "/").last.map({ $0.replacing("_", with: " ") }) else {
            let minutes = abs(zone.secondsFromGMT()) / 60
            return "heure UTC\(zone.secondsFromGMT() < 0 ? "−" : "+")\(minutes / 60)\(minutes % 60 == 0 ? "" : ":\(minutes % 60)")"
        }
        let vowel = city.folding(options: .diacriticInsensitive, locale: nil).first.map { "AEIOUY".contains($0) } ?? false
        return vowel ? "heure d'\(city)" : "heure de \(city)"
    }

    /// The leaf of the calendar: « janv. », 14.
    public var leaf: (month: String, day: String) {
        let style = style(invite.allDay ? Self.utc : calendar.timeZone)
        return (invite.start.date.formatted(style.month(.abbreviated)), invite.start.date.formatted(style.day()))
    }

    /// It is behind us, and does not come again.
    public var isOver: Bool {
        guard invite.recurrence.isEmpty else { return false }
        return (invite.allDay ? localDay(invite.end.date) : invite.end.date) <= now
    }

    /// Midnight here of a day given at midnight UTC.
    private func localDay(_ date: Date) -> Date {
        var utc = Calendar(identifier: .gregorian)
        utc.timeZone = Self.utc
        return calendar.date(from: utc.dateComponents([.year, .month, .day], from: date)) ?? date
    }

    /// What a calendar takes: an all-day event ends on its last day, in the device's zone.
    public var span: (start: Date, end: Date) {
        guard invite.allDay else { return (invite.start.date, invite.end.date) }
        let start = localDay(invite.start.date)
        return (start, max(start, localDay(invite.end.date.addingTimeInterval(-86_400))))
    }

    /// How it repeats, for a calendar; nil as for CalendarRule. The last day of
    /// an all-day event is a day here, whatever the device's zone.
    public var rule: CalendarRule? {
        guard var rule = CalendarRule(invite.rule) else { return nil }
        if invite.allDay, let until = rule.until { rule.until = localDay(until.addingTimeInterval(86_400)).addingTimeInterval(-1) }
        return rule
    }

    // MARK: Who

    public var title: String { invite.summary.isEmpty ? "Événement sans titre" : invite.summary }

    public var organizer: String? {
        if invite.organizing { return "Vous êtes l'organisateur" }
        let who = [invite.organizer.name, invite.organizer.contact, invite.organizer.email].first { !$0.isEmpty }
        return who.map { "Organisé par \($0)" }
    }

    /// What an attendee answered: for the user, what he did here.
    public func status(of guest: Core.Invitee) -> String { !invite.mine.isEmpty && guest.email == invite.mine ? invite.status : guest.status }

    /// « 4 invités · 2 oui · 1 peut-être · 1 sans réponse », rooms aside.
    public var guests: String? {
        let people = invite.attendees.filter { !$0.resource }, count = people.count + invite.more
        guard count > 0 else { return nil }
        func n(_ status: String) -> Int { people.count { self.status(of: $0) == status } }
        var parts = [count == 1 ? "1 invité" : "\(count) invités"]
        for (status, word) in [("accepted", "oui"), ("tentative", "peut-être"), ("declined", "non")] where n(status) > 0 { parts.append("\(n(status)) \(word)") }
        let silent = n("needs-action")
        if silent > 0, silent < count { parts.append("\(silent) sans réponse") }
        return parts.joined(separator: " · ")
    }

    // MARK: What to know first

    public enum Tone: Sendable { case good, warning, bad, info }

    /// What the card says above the event: it is off, this mail is old, someone answered.
    public var news: (text: String, tone: Tone)? {
        if invite.method == "REPLY" || invite.method == "COUNTER" {
            guard let guest = invite.attendees.first else { return nil }
            let who = guest.name.isEmpty ? guest.email : guest.name
            if invite.method == "COUNTER" { return ("\(who) propose un autre horaire", .info) }
            switch invite.status {
            case "accepted": return ("\(who) a accepté", .good)
            case "tentative": return ("\(who) a répondu « peut-être »", .warning)
            case "declined": return ("\(who) a refusé", .bad)
            default: return nil
            }
        }
        if invite.cancelled { return ("Annulé par l'organisateur", .bad) }
        if invite.outdated { return ("Une version plus récente de cette invitation est arrivée", .info) }
        if invite.changed { return ("L'événement a changé : répondez à nouveau", .warning) }
        switch invite.answer?.state {
        case "failed": return ("Votre réponse n'est pas partie : voyez la boîte d'envoi", .bad)
        case "uncertain": return ("Votre réponse est peut-être partie : voyez la boîte d'envoi", .warning)
        default: return nil
        }
    }

    public var warning: String? {
        switch invite.warning {
        case "junk": "Ce message est dans les indésirables : impossible d'y répondre ici."
        case "auth": "Ce message ne vient peut-être pas de l'expéditeur affiché."
        case "organizer": "L'organisateur, \(invite.organizer.email), n'est pas l'expéditeur de ce message."
        default: nil
        }
    }

    /// What the user answered, « Vous avez accepté ».
    public var answered: String? {
        guard !invite.mine.isEmpty else { return nil }
        switch invite.status {
        case "accepted": return "Vous avez accepté"
        case "tentative": return "Vous avez répondu « peut-être »"
        case "declined": return "Vous avez refusé"
        default: return nil
        }
    }

    public var canAnswer: Bool { invite.canAnswer && !isOver }
    /// It is an event to keep, not someone's answer or the end of it.
    public var isEvent: Bool { !invite.cancelled && ["REQUEST", "PUBLISH", ""].contains(invite.method) }

    private static let utc = TimeZone(secondsFromGMT: 0)!
    private func style(_ zone: TimeZone) -> Date.FormatStyle { Date.FormatStyle(locale: locale, calendar: calendar, timeZone: zone) }
    private func day(_ date: Date, _ style: Date.FormatStyle) -> String { date.formatted(style.weekday(.wide).day().month(.wide).year()) }
    private func hour(_ date: Date, _ style: Date.FormatStyle) -> String { date.formatted(style.hour().minute()) }
}

/// A recurrence that EventKit takes as it is. Anything else would raise an
/// exception there, or repeat on other days than the organizer's.
public struct CalendarRule: Equatable, Sendable {
    public enum Frequency: Sendable { case daily, weekly, monthly, yearly }
    public struct Day: Equatable, Sendable {
        /// 1 is Sunday, as in EventKit.
        public var weekday: Int
        /// The nth of the month, from its end when negative; 0 for each.
        public var week: Int
    }

    public var frequency: Frequency
    public var interval: Int
    public var days: [Day] = []
    public var monthDays: [Int] = []
    public var months: [Int] = []
    public var positions: [Int] = []
    public var until: Date?
    public var count: Int?

    /// nil when there is no rule, or one that EventKit cannot hold.
    public init?(_ rule: Core.InviteRule?) {
        guard let rule, !rule.partial, rule.interval > 0 else { return nil }
        let days = rule.days.map { Day(weekday: $0.day + 1, week: $0.week) }
        guard days.allSatisfy({ (1...7).contains($0.weekday) && (-5...5).contains($0.week) }) else { return nil }
        let plain = days.allSatisfy { $0.week == 0 }
        switch rule.freq {
        case "daily" where days.isEmpty && rule.monthDays.isEmpty && rule.months.isEmpty && rule.setPos.isEmpty: frequency = .daily
        case "weekly" where plain && rule.monthDays.isEmpty && rule.months.isEmpty && rule.setPos.isEmpty: frequency = .weekly
        case "monthly" where rule.months.isEmpty && (days.isEmpty || rule.monthDays.isEmpty) && (rule.setPos.isEmpty || !days.isEmpty && plain): frequency = .monthly
        // One day of one month is the event's own: EventKit takes no day of the month in a yearly rule.
        case "yearly" where rule.setPos.isEmpty && (days.isEmpty && (rule.monthDays.isEmpty || rule.monthDays.count == 1 && rule.months.count == 1)
            || rule.monthDays.isEmpty && rule.months.count == 1 && !plain): frequency = .yearly
        default: return nil
        }
        guard rule.monthDays.allSatisfy({ $0 != 0 && abs($0) <= 31 }), rule.months.allSatisfy({ (1...12).contains($0) }) else { return nil }
        (interval, self.days, monthDays, months, positions) = (rule.interval, days, frequency == .monthly ? rule.monthDays : [], rule.months, rule.setPos)
        if !rule.until.isZero { until = rule.until.date } else if rule.count > 0 { count = rule.count }
    }
}
