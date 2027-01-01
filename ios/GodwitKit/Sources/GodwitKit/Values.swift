import Foundation

/// Any JSON, for what the engine leaves untyped.
public enum JSONValue: Codable, Hashable, Sendable {
    case null, bool(Bool), int(Int), double(Double), string(String), array([JSONValue]), object([String: JSONValue])

    public init(from decoder: any Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let v = try? c.decode(Bool.self) { self = .bool(v) }
        else if let v = try? c.decode(Int.self) { self = .int(v) }
        else if let v = try? c.decode(Double.self) { self = .double(v) }
        else if let v = try? c.decode(String.self) { self = .string(v) }
        else if let v = try? c.decode([JSONValue].self) { self = .array(v) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    public func encode(to encoder: any Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .null: try c.encodeNil()
        case .bool(let v): try c.encode(v)
        case .int(let v): try c.encode(v)
        case .double(let v): try c.encode(v)
        case .string(let v): try c.encode(v)
        case .array(let v): try c.encode(v)
        case .object(let v): try c.encode(v)
        }
    }

    /// This value as T, for a detail whose type the caller knows.
    public func decode<T: Decodable>(_ type: T.Type) throws -> T {
        try JSONDecoder().decode(T.self, from: JSONEncoder().encode(self))
    }
}

/// A time as the engine writes it (RFC 3339, to the nanosecond), kept as text so
/// that sending it back loses nothing.
public struct GoTime: Codable, Hashable, Sendable, Comparable {
    public private(set) var text: String

    /// The engine's zero time: no time.
    public init() { text = "0001-01-01T00:00:00Z" }
    public init(_ date: Date) { text = date.formatted(.iso8601.year().month().day().timeZone(separator: .omitted).time(includingFractionalSeconds: true)) }
    /// The start of a day as the user has it: with its zone, so that the engine reads the same day in it.
    public init(day: Date, _ calendar: Calendar) {
        let style = Date.ISO8601FormatStyle(timeZone: calendar.timeZone).year().month().day().timeZone(separator: .colon).time(includingFractionalSeconds: false)
        text = calendar.startOfDay(for: day).formatted(style)
    }

    public init(from decoder: any Decoder) throws { text = try decoder.singleValueContainer().decode(String.self) }
    public func encode(to encoder: any Encoder) throws {
        var c = encoder.singleValueContainer()
        try c.encode(text)
    }

    public var isZero: Bool { text.hasPrefix("0001-01-01T00:00:00") }

    /// Seconds since 1970, parsed by hand: a list shows thousands.
    public var seconds: Double {
        let b = Array(text.utf8)
        guard b.count >= 20 else { return 0 }
        func n(_ i: Int, _ len: Int) -> Int { b[i..<i + len].reduce(0) { $0 * 10 + Int($1) - 48 } }
        // Days from the civil date (Howard Hinnant's algorithm).
        let month = n(5, 2), day = n(8, 2), y = n(0, 4) - (month <= 2 ? 1 : 0)
        let era = y / 400, yoe = y - era * 400
        let doy = (153 * (month + (month > 2 ? -3 : 9)) + 2) / 5 + day - 1
        let days = era * 146_097 + yoe * 365 + yoe / 4 - yoe / 100 + doy - 719_468
        var s = Double(days * 86_400 + n(11, 2) * 3600 + n(14, 2) * 60 + n(17, 2))
        var i = 19, unit = 0.1
        if b[i] == 46 {
            i += 1
            while i < b.count, (48...57).contains(b[i]) { s += Double(b[i] - 48) * unit; unit /= 10; i += 1 }
        }
        if i + 5 < b.count, b[i] == 43 || b[i] == 45 {
            let offset = Double(n(i + 1, 2) * 3600 + n(i + 4, 2) * 60)
            s -= b[i] == 43 ? offset : -offset
        }
        return s
    }

    public var date: Date { Date(timeIntervalSince1970: seconds) }
    public static func < (a: GoTime, b: GoTime) -> Bool { a.seconds < b.seconds }
}

/// A value that holds one of its own type.
public final class Indirect<T: Codable & Hashable & Sendable>: Codable, Hashable, Sendable {
    public let value: T
    public init(_ value: T) { self.value = value }
    public init(from decoder: any Decoder) throws { value = try T(from: decoder) }
    public func encode(to encoder: any Encoder) throws { try value.encode(to: encoder) }
    public static func == (a: Indirect, b: Indirect) -> Bool { a.value == b.value }
    public func hash(into h: inout Hasher) { h.combine(value) }
}
