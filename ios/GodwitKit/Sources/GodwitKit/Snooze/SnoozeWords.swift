import Foundation

/// The time a mail comes back, in words. The times to offer are the engine's
/// (Engine.snoozeTimes), the same on every device.
public enum SnoozeWords {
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
