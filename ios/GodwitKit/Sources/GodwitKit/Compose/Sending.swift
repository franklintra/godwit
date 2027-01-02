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

/// What a draft carries beyond its fields (ADR 0060). A program puts it there and the mail takes it along, so
/// the user sees it before he sends.
public struct DraftExtras: Hashable, Sendable {
    public var headers: [Core.Header]
    public var readReceipt: Bool

    /// nil when there is nothing.
    public init?(_ draft: Core.Draft) {
        guard !draft.headers.isEmpty || draft.readReceipt else { return nil }
        (headers, readReceipt) = (draft.headers, draft.readReceipt)
    }

    /// "2 en-têtes ajoutés (140 caractères)": the size tells a mark from a letter in the letter.
    public var title: String {
        let size = headers.reduce(0) { $0 + $1.value.count }
        return (headers.count == 1 ? "1 en-tête ajouté" : "\(headers.count) en-têtes ajoutés") + " (\(size) caractères)"
    }
}
