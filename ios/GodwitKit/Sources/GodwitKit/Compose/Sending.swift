import Foundation

/// The times Send later offers, as the desktop does.
public enum SendTime: Hashable, Sendable {
    case tonight(Date), tomorrow(Date)

    public static func presets(now: Date, calendar: Calendar = .current) -> [SendTime] {
        let day = calendar.startOfDay(for: now)
        let tonight = calendar.date(bySettingHour: 21, minute: 0, second: 0, of: day)
        let tomorrow = calendar.date(byAdding: .day, value: 1, to: day).flatMap { calendar.date(bySettingHour: 8, minute: 0, second: 0, of: $0) }
        return [tonight.flatMap { now < $0 ? .tonight($0) : nil }, tomorrow.map { .tomorrow($0) }].compactMap { $0 }
    }

    /// Where the dialog for another time starts: the next full hour.
    public static func next(after now: Date, calendar: Calendar = .current) -> Date {
        calendar.nextDate(after: now, matching: DateComponents(minute: 0), matchingPolicy: .nextTime) ?? now.addingTimeInterval(3600)
    }
}

public enum SendHints {
    private static let words = ["ci-joint", "ci joint", "piece jointe", "pieces jointes", "en pj", "vous trouverez joint", "attached", "attachment", "enclosed"]

    /// Whether the text speaks of a file: sending it without one is worth a question.
    public static func mentionsAttachment(_ text: String) -> Bool {
        let folded = " " + text.lowercased().decomposedStringWithCanonicalMapping.unicodeScalars
            .filter { $0.properties.generalCategory != .nonspacingMark }
            .map { $0.properties.isAlphabetic || $0 == "-" ? String(Character($0)) : " " }.joined()
            .split(separator: " ").joined(separator: " ") + " "
        return words.contains { folded.contains(" \($0) ") || folded.contains(" \($0)s ") || folded.contains(" \($0)es ") || folded.contains(" \($0)e ") }
    }
}
