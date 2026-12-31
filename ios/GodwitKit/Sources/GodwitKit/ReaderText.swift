import Foundation

/// What the reader says about a mail's people and files, as the desktop's does.
public enum ReaderText {
    /// A header address in its parts; name is "" when it has none.
    public struct Address: Hashable, Sendable {
        public var name = ""
        public var address = ""
        public init(name: String = "", address: String = "") { (self.name, self.address) = (name, address) }

        /// `Name <a@b>`, `"Quoted, name" <a@b>` or `a@b`, as core stores them.
        public init(_ header: String) {
            let s = header.trimmingCharacters(in: .whitespacesAndNewlines)
            guard s.hasSuffix(">"), let open = s.lastIndex(of: "<") else { address = s; return }
            address = String(s[s.index(after: open)...].dropLast())
            var n = s[..<open].trimmingCharacters(in: .whitespaces)
            if n.count >= 2, n.hasPrefix("\""), n.hasSuffix("\"") {
                var plain = "", escaped = false
                for c in n.dropFirst().dropLast() {
                    if c == "\\", !escaped { escaped = true; continue }
                    plain.append(c)
                    escaped = false
                }
                n = plain
            }
            name = n
        }

        /// The name, or the address of one without.
        public var shown: String { name.isEmpty ? address : name }
        /// How two addresses compare (core's AddrKey).
        public var key: String { address.lowercased() }
    }

    /// A header's list of addresses: its commas outside quotes and <> split it.
    public static func addresses(_ header: String) -> [String] {
        var out: [String] = [], one = "", quoted = false, escaped = false, angle = false
        for c in header {
            if escaped { escaped = false } else if c == "\\" { escaped = quoted }
            else if c == "\"" { quoted.toggle() }
            else if !quoted, c == "<" { angle = true }
            else if !quoted, c == ">" { angle = false }
            else if c == ",", !quoted, !angle {
                out.append(one)
                one = ""
                continue
            }
            one.append(c)
        }
        return (out + [one]).map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
    }

    /// Whom a mail went to, for the line under its sender: the user's address
    /// first, then how many others. own holds the keys of the user's addresses,
    /// me names one of them.
    public static func recipients(to: [String], cc: [String], own: Set<String>, me: (Address) -> String) -> String {
        let (to, cc) = (to.map { Address($0) }, cc.map { Address($0) })
        func more(_ first: String, _ others: Int) -> String {
            others <= 0 ? first : "\(first) et \(others) \(others == 1 ? "autre" : "autres")"
        }
        if let i = to.firstIndex(where: { own.contains($0.key) }) { return "à " + more(me(to[i]), to.count + cc.count - 1) }
        if let i = cc.firstIndex(where: { own.contains($0.key) }) {
            let line = "Cc " + more(me(cc[i]), cc.count - 1)
            return to.isEmpty ? line : "à " + more(to[0].shown, to.count - 1) + " · " + line
        }
        if let first = to.first { return "à " + more(first.shown, to.count + cc.count - 1) }
        if let first = cc.first { return "Cc " + more(first.shown, cc.count - 1) }
        return "à moi"
    }

    /// Whether a reply to all reaches someone a reply does not (core's
    /// ReplyRecipients, whose Cc is empty otherwise).
    public static func replyAllDiffers(from: String, replyTo: String, to: [String], cc: [String], own: Set<String>) -> Bool {
        var seen = own
        func new(_ list: [String]) -> Bool {
            var found = false
            for a in list where !Address(a).key.isEmpty && seen.insert(Address(a).key).inserted { found = true }
            return found
        }
        if own.contains(Address(from).key), replyTo.isEmpty || own.contains(Address(replyTo).key) {
            _ = new(to)
            return new(cc)
        }
        _ = new([replyTo.isEmpty ? from : replyTo])
        return new(to + cc)
    }

    /// s as a file name (core's FileName): no separator, control or invisible
    /// character, one of which turns "fdp.exe" into "exe.pdf" on screen.
    public static func fileName(_ s: String, fallback: String) -> String {
        let forbidden = Set<Unicode.Scalar>("/\\:*?\"<>|".unicodeScalars)
        var out = String.UnicodeScalarView()
        for c in s.unicodeScalars {
            let bad = forbidden.contains(c) || c.properties.generalCategory == .control || c.properties.generalCategory == .format
            out.append(bad ? "_" : c)
        }
        let name = String(out).trimmingCharacters(in: CharacterSet(charactersIn: ". "))
        guard !name.isEmpty else { return fallback }
        // File systems cap a name at 255 bytes.
        guard name.utf8.count > 200 else { return name }
        let ext = (name as NSString).pathExtension
        var stem = String(name.prefix(100))
        while stem.utf8.count > 180 { stem.removeLast() }
        return ext.isEmpty || ext.utf8.count > 16 || stem.hasSuffix("." + ext) ? stem : stem + "." + ext
    }
}
