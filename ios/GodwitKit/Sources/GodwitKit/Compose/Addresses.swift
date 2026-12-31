import Foundation

/// The addresses of a draft, as the engine takes them: "a@b.c" or "Name <a@b.c>".
public enum Addresses {
    /// The entries of what was typed or pasted: apart by commas, semicolons and
    /// line breaks outside quotes, or by spaces when each word is an address.
    public static func split(_ text: String) -> [String] {
        var out: [String] = [], entry = "", quoted = false, escaped = false
        func end() {
            let s = entry.trimmingCharacters(in: .whitespacesAndNewlines)
            entry = ""
            guard !s.isEmpty else { return }
            let words = s.split(whereSeparator: \.isWhitespace).map(String.init)
            if words.count > 1, words.allSatisfy({ isValid($0) }) { out += words } else { out.append(s) }
        }
        for c in text {
            if escaped { escaped = false } else if quoted, c == "\\" { escaped = true } else if c == "\"" { quoted.toggle() }
            if !quoted, c == "," || c == ";" || c.isNewline { end() } else { entry.append(c) }
        }
        end()
        return out
    }

    /// Whether text holds a separator: what is before it is typed in full.
    public static func isComplete(_ text: String) -> Bool {
        var quoted = false
        for c in text {
            if c == "\"" { quoted.toggle() }
            if !quoted, c == "," || c == ";" || c.isNewline { return true }
        }
        return false
    }

    /// list with the entries of text it does not have yet.
    public static func adding(_ text: String, to list: [String]) -> [String] {
        split(text).reduce(into: list) { l, a in if !l.contains(where: { key($0) == key(a) }) { l.append(a) } }
    }

    /// Whether the engine can send to entry: an address, alone or after a name.
    public static func isValid(_ entry: String) -> Bool {
        let s = entry.trimmingCharacters(in: .whitespaces)
        guard s.last == ">" else { return isAddress(s[...]) }
        guard let open = s.lastIndex(of: "<") else { return false }
        let name = s[..<open].trimmingCharacters(in: .whitespaces)
        let nameFits = unquoted(name) != nil || !name.contains { "\"(),:;<>@[\\]".contains($0) }
        return nameFits && isAddress(s[s.index(after: open)..<s.index(before: s.endIndex)])
    }

    /// The bare address, in lower case: two entries with the same one are the same person.
    public static func key(_ entry: String) -> String {
        let s = entry.trimmingCharacters(in: .whitespaces)
        guard s.last == ">", let open = s.lastIndex(of: "<") else { return s.lowercased() }
        return s[s.index(after: open)...].dropLast().trimmingCharacters(in: .whitespaces).lowercased()
    }

    /// The name, or the entry as typed without one.
    public static func display(_ entry: String) -> String {
        let s = entry.trimmingCharacters(in: .whitespaces)
        guard s.last == ">", let open = s.lastIndex(of: "<") else { return s }
        let name = s[..<open].trimmingCharacters(in: .whitespaces)
        return name.isEmpty ? key(s) : unquoted(name) ?? name
    }

    /// name and address as one entry, the name quoted when a header needs it (mail.FormatAddress).
    public static func entry(name: String, address: String) -> String {
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.isEmpty { return address }
        let bare = !name.contains("  ") && name.unicodeScalars.allSatisfy { $0 == " " || isAtom($0) }
        return "\(bare ? name : "\"" + name.replacing("\\", with: "\\\\").replacing("\"", with: "\\\"") + "\"") <\(address)>"
    }

    private static func unquoted(_ s: String) -> String? {
        guard s.count >= 2, s.first == "\"", s.last == "\"" else { return nil }
        var out = "", escaped = false
        for c in s.dropFirst().dropLast() {
            if escaped { out.append(c); escaped = false } else if c == "\\" { escaped = true } else if c == "\"" { return nil } else { out.append(c) }
        }
        return escaped ? nil : out
    }

    private static func isAddress(_ s: Substring) -> Bool {
        guard let at = s.lastIndex(of: "@") else { return false }
        let local = s[..<at]
        return (isDotAtom(local) || unquoted(String(local)) != nil) && isDotAtom(s[s.index(after: at)...])
    }

    private static func isDotAtom(_ s: Substring) -> Bool {
        s.split(separator: ".", omittingEmptySubsequences: false).allSatisfy { !$0.isEmpty && $0.unicodeScalars.allSatisfy(isAtom) }
    }

    private static func isAtom(_ c: Unicode.Scalar) -> Bool {
        c.properties.isAlphabetic || c.properties.numericType != nil || "!#$%&'*+-/=?^_`{|}~".unicodeScalars.contains(c)
            || c.properties.generalCategory == .nonspacingMark || c.properties.generalCategory == .spacingMark
    }
}

/// The text field of a recipients row. SwiftUI does not tell of a Backspace in an
/// empty field, so the field always starts with an invisible character: when
/// that one goes, Backspace was pressed at the start.
public enum RecipientTyping {
    public static let anchor = "\u{200B}"

    public enum Change: Hashable, Sendable { case text(String), backspace }

    /// What the user did: value is the field's new content, typed what was after the anchor.
    public static func change(to value: String, typed: String) -> Change {
        if value.hasPrefix(anchor) { return .text(value.replacing(anchor, with: "")) }
        let text = value.replacing(anchor, with: "")
        return text == typed ? .backspace : .text(text)
    }
}
