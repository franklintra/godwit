import Foundation

/// A time offered for « Mettre en attente ».
public struct SnoozeProposal: Identifiable, Hashable, Sendable {
    public enum Kind: String, Sendable { case thisMorning, laterToday, thisEvening, tomorrow, weekend, nextWeek }
    public var id: Kind
    public var date: Date

    public var title: String {
        switch id {
        case .thisMorning: "Ce matin"
        case .laterToday: "Plus tard aujourd'hui"
        case .thisEvening: "Ce soir"
        case .tomorrow: "Demain matin"
        case .weekend: "Ce week-end"
        case .nextWeek: "La semaine prochaine"
        }
    }

    public var symbol: String {
        switch id {
        case .thisMorning: "sunrise"
        case .laterToday: "clock"
        case .thisEvening: "moon"
        case .tomorrow: "sun.max"
        case .weekend: "sofa"
        case .nextWeek: "calendar"
        }
    }
}

/// The times to put a mail off to, from what time it is. Nothing here asks the
/// engine: a list made there can take its place.
public enum SnoozeProposals {
    public static func at(_ now: Date, calendar: Calendar = .current) -> [SnoozeProposal] {
        let today = calendar.startOfDay(for: now), hour = calendar.component(.hour, from: now), weekday = calendar.component(.weekday, from: now)
        func day(_ after: Int, _ hour: Int) -> Date? {
            calendar.date(byAdding: .day, value: after, to: today).flatMap { calendar.date(bySettingHour: hour, minute: 0, second: 0, of: $0) }
        }
        var out: [SnoozeProposal] = []
        func offer(_ kind: SnoozeProposal.Kind, _ date: Date?) {
            guard let date, date > now, !out.contains(where: { calendar.isDate($0.date, equalTo: date, toGranularity: .hour) }) else { return }
            out.append(.init(id: kind, date: date))
        }
        // In the small hours, the next morning is today's.
        if hour < 6 { offer(.thisMorning, day(0, 8)) }
        if (6..<14).contains(hour) { offer(.laterToday, day(0, hour + 3)) }
        if hour < 17 { offer(.thisEvening, day(0, 18)) }
        offer(.tomorrow, day(1, 8))
        // Sunday is 1. On a Friday, tomorrow is the weekend already.
        if (2...5).contains(weekday) { offer(.weekend, day(7 - weekday, 9)) }
        let monday = (9 - weekday) % 7
        offer(.nextWeek, day(monday == 0 ? 7 : monday, 8))
        return out
    }

    /// The exact time, short: « 18:00 » today, « ven. 08:00 », « lun. 11 janv. 08:00 ».
    public static func when(_ date: Date, now: Date = .now, calendar: Calendar = .current, locale: Locale = ListText.french) -> String {
        words(date, now, calendar, locale, joint: " ")
    }

    /// The same in a sentence: « Revient demain à 08:00 ».
    public static func returns(_ date: Date, now: Date = .now, calendar: Calendar = .current, locale: Locale = ListText.french) -> String {
        if days(from: now, to: date, calendar) == 1 { return "Revient demain à \(date.formatted(style(calendar, locale).hour().minute()))" }
        return "Revient \(words(date, now, calendar, locale, joint: " à "))"
    }

    private static func words(_ date: Date, _ now: Date, _ calendar: Calendar, _ locale: Locale, joint: String) -> String {
        let style = style(calendar, locale), time = date.formatted(style.hour().minute())
        let day: String
        switch days(from: now, to: date, calendar) {
        case 0: return (joint == " " ? "" : "à ") + time
        case 1...6: day = date.formatted(style.weekday(.abbreviated))
        case 7...300: day = "\(date.formatted(style.weekday(.abbreviated))) \(date.formatted(style.day().month(.abbreviated)))"
        default: day = date.formatted(style.day().month(.abbreviated).year())
        }
        return day + joint + time
    }

    private static func days(from now: Date, to date: Date, _ calendar: Calendar) -> Int {
        calendar.dateComponents([.day], from: calendar.startOfDay(for: now), to: calendar.startOfDay(for: date)).day ?? 0
    }

    private static func style(_ calendar: Calendar, _ locale: Locale) -> Date.FormatStyle {
        Date.FormatStyle(locale: locale, calendar: calendar, timeZone: calendar.timeZone)
    }
}
