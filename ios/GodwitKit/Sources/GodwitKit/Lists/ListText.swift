import Foundation

/// The words of a mail list, worked out once per row and off the main thread.
public struct ListText: Sendable {
    private let calendar: Calendar
    private let locale: Locale
    private let today: Date

    /// The interface is in French, whatever the device speaks.
    public static let french = Locale.current.language.languageCode == "fr" ? Locale.current : Locale(identifier: "fr_FR")

    public init(now: Date = .now, calendar: Calendar = .current, locale: Locale = french) {
        (self.calendar, self.locale, today) = (calendar, locale, calendar.startOfDay(for: now))
    }

    /// A time as Mail writes it: 10:42, hier, lundi, 12/11/26.
    public func time(_ date: Date) -> String {
        let days = calendar.dateComponents([.day], from: calendar.startOfDay(for: date), to: today).day ?? 0
        switch days {
        case 0: return date.formatted(style.hour().minute())
        case 1: return "hier"
        case 2...6: return date.formatted(style.weekday(.wide))
        default: return date.formatted(style.day(.twoDigits).month(.twoDigits).year(.twoDigits))
        }
    }

    /// With the day also today: for a send planned at a time.
    public func moment(_ date: Date) -> String {
        date.formatted(style.day().month(.abbreviated).hour().minute())
    }

    /// For a sentence: à l'instant, à 10:42, hier, lundi, le 12/11/26.
    public static func ago(_ date: Date, now: Date = .now, calendar: Calendar = .current, locale: Locale = french) -> String {
        // Another device's clock can be a little ahead.
        if abs(now.timeIntervalSince(date)) < 60 { return "à l'instant" }
        let time = ListText(now: now, calendar: calendar, locale: locale).time(date)
        if calendar.isDate(date, inSameDayAs: now) { return "à \(time)" }
        return time.contains("/") ? "le \(time)" : time
    }

    private var style: Date.FormatStyle { Date.FormatStyle(locale: locale, calendar: calendar, timeZone: calendar.timeZone) }

    /// The name of a From header, else its address.
    public static func sender(_ from: String) -> String {
        let from = from.trimmingCharacters(in: .whitespaces)
        guard let open = from.lastIndex(of: "<"), from.hasSuffix(">") else { return from }
        let name = from[..<open].trimmingCharacters(in: .whitespaces).trimmingCharacters(in: CharacterSet(charactersIn: "\"")).replacing("\\\"", with: "\"")
        return name.isEmpty ? String(from[from.index(after: open)...].dropLast()) : name
    }

    /// The first words of a draft's HTML.
    public static func preview(html: String, limit: Int = 200) -> String {
        var out = "", hidden: String?
        // A draft can hold whole images: its first words are near its start.
        var rest = html.prefix(20_000)
        while let c = rest.first, out.count < limit {
            if c == "<" {
                guard let end = rest.firstIndex(of: ">") else { break }
                let tag = rest[rest.index(after: rest.startIndex)..<end].lowercased()
                rest = rest[rest.index(after: end)...]
                let name = tag.drop { $0 == "/" }.prefix { $0.isLetter || $0.isNumber }
                if let h = hidden { if tag.hasPrefix("/"), name == h { hidden = nil } }
                else if ["style", "script", "head", "title"].contains(name), !tag.hasPrefix("/"), !tag.hasSuffix("/") { hidden = String(name) }
                else if !["b", "i", "u", "s", "a", "em", "strong", "span", "font"].contains(name) { space(&out) }
                continue
            }
            let text = rest.prefix { $0 != "<" }
            rest = rest[text.endIndex...]
            if hidden != nil { continue }
            for c in decoded(text) { if c.isWhitespace { space(&out) } else { out.append(c) } }
        }
        return String(out.prefix(limit)).trimmingCharacters(in: .whitespaces)
    }

    private static func space(_ s: inout String) { if let last = s.last, last != " " { s.append(" ") } }

    private static func decoded(_ s: Substring) -> String {
        guard s.contains("&") else { return String(s) }
        let known = ["nbsp": " ", "lt": "<", "gt": ">", "quot": "\"", "apos": "'", "amp": "&"]
        return String(s).replacing(/&(#x?[0-9a-fA-F]+|[a-z]+);/) { m in
            let e = String(m.1)
            guard e.hasPrefix("#") else { return known[e] ?? String(m.0) }
            let hex = e.hasPrefix("#x")
            return UInt32(e.dropFirst(hex ? 2 : 1), radix: hex ? 16 : 10).flatMap(Unicode.Scalar.init).map { String(Character($0)) } ?? ""
        }
    }

    // MARK: Sign-in codes

    /// Six digits in two groups, as people read them out.
    public static func grouped(code: String) -> String {
        guard code.count == 6, code.allSatisfy({ $0.isASCII && $0.isNumber }) else { return code }
        return "\(code.prefix(3)) \(code.suffix(3))"
    }

    /// The link a code's mail holds and its host as shown before it opens: https
    /// only, no user name in it, and a host in ASCII, so that a Cyrillic
    /// "аpple.com" shows as xn--… nil for a link that must not open.
    public static func safeLink(_ link: String) -> (url: URL, host: String)? {
        guard let url = URL(string: link), url.scheme?.lowercased() == "https", url.user(percentEncoded: true) == nil,
              let host = url.host(percentEncoded: true)?.lowercased(), !host.isEmpty,
              host.allSatisfy({ $0.isASCII && $0 != "%" }) else { return nil }
        return (url, host.hasPrefix("www.") ? String(host.dropFirst(4)) : host)
    }
}
