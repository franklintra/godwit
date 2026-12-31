/// A draft's HTML as the engine renders it (golang.org/x/net/html): balanced
/// tags, quoted attributes. Each node knows where it was in the source, so a
/// part can be kept exactly as it was written.
struct HTMLNode {
    /// "" for a text.
    var name = ""
    var attributes: [String: String] = [:]
    var text = ""
    var children: [HTMLNode] = []
    /// UTF-8 offsets in the source.
    var range = 0..<0

    private static let void: Set<String> = ["br", "img", "hr", "col", "wbr", "area", "base", "embed", "input", "link", "meta", "source", "track"]

    /// The top-level nodes, or nil when the tags are not balanced: then nothing
    /// here can tell what belongs where.
    static func parse(_ html: String) -> [HTMLNode]? {
        let b = Array(html.utf8)
        var open: [HTMLNode] = [HTMLNode()]
        var i = 0
        func string(_ r: Range<Int>) -> String { String(decoding: b[r], as: UTF8.self) }
        while i < b.count {
            guard b[i] == UInt8(ascii: "<") else {
                let start = i
                while i < b.count, b[i] != UInt8(ascii: "<") { i += 1 }
                open[open.count - 1].children.append(HTMLNode(text: unescape(string(start..<i)), range: start..<i))
                continue
            }
            let start = i
            if b[i...].starts(with: "<!--".utf8) {
                i += 4
                while i < b.count, !b[i...].starts(with: "-->".utf8) { i += 1 }
                guard i < b.count else { return nil }
                i += 3
                open[open.count - 1].children.append(HTMLNode(name: "#comment", range: start..<i))
                continue
            }
            i += 1
            let closing = i < b.count && b[i] == UInt8(ascii: "/")
            if closing { i += 1 }
            let nameStart = i
            while i < b.count, isName(b[i]) { i += 1 }
            let name = string(nameStart..<i).lowercased()
            guard !name.isEmpty else { return nil }
            var attributes: [String: String] = [:]
            while true {
                while i < b.count, isSpace(b[i]) || b[i] == UInt8(ascii: "/") { i += 1 }
                guard i < b.count else { return nil }
                if b[i] == UInt8(ascii: ">") { i += 1; break }
                let keyStart = i
                while i < b.count, !isSpace(b[i]), b[i] != UInt8(ascii: "="), b[i] != UInt8(ascii: ">"), b[i] != UInt8(ascii: "/") { i += 1 }
                guard i > keyStart, i < b.count else { return nil }
                let key = string(keyStart..<i).lowercased()
                var value = ""
                if b[i] == UInt8(ascii: "=") {
                    i += 1
                    guard i < b.count else { return nil }
                    if b[i] == UInt8(ascii: "\"") || b[i] == UInt8(ascii: "'") {
                        let quote = b[i]
                        i += 1
                        let valueStart = i
                        while i < b.count, b[i] != quote { i += 1 }
                        guard i < b.count else { return nil }
                        value = unescape(string(valueStart..<i))
                        i += 1
                    } else {
                        let valueStart = i
                        while i < b.count, !isSpace(b[i]), b[i] != UInt8(ascii: ">") { i += 1 }
                        value = unescape(string(valueStart..<i))
                    }
                }
                attributes[key] = value
            }
            if closing {
                guard open.count > 1, var node = open.popLast(), node.name == name else { return nil }
                node.range = node.range.lowerBound..<i
                open[open.count - 1].children.append(node)
            } else if void.contains(name) {
                open[open.count - 1].children.append(HTMLNode(name: name, attributes: attributes, range: start..<i))
            } else {
                open.append(HTMLNode(name: name, attributes: attributes, range: start..<i))
            }
        }
        return open.count == 1 ? open[0].children : nil
    }

    private static func isSpace(_ c: UInt8) -> Bool { c == 32 || (9...13).contains(c) }
    private static func isName(_ c: UInt8) -> Bool {
        (97...122).contains(c) || (65...90).contains(c) || (48...57).contains(c) || c == UInt8(ascii: "-") || c == UInt8(ascii: ":")
    }

    static func escape(_ s: String) -> String {
        var out = ""
        for c in s.unicodeScalars {
            switch c {
            case "&": out += "&amp;"
            case "<": out += "&lt;"
            case ">": out += "&gt;"
            case "\"": out += "&#34;"
            case "'": out += "&#39;"
            default: out.unicodeScalars.append(c)
            }
        }
        return out
    }

    private static let entities = ["amp": "&", "lt": "<", "gt": ">", "quot": "\"", "apos": "'", "nbsp": "\u{A0}"]

    /// An entity it does not know stays as written: nothing is lost.
    static func unescape(_ s: String) -> String {
        guard s.utf8.contains(UInt8(ascii: "&")) else { return s }
        var out = "", rest = s[...]
        while let amp = rest.firstIndex(of: "&") {
            out += rest[..<amp]
            rest = rest[amp...]
            guard let end = rest.prefix(12).firstIndex(of: ";") else { out += "&"; rest = rest.dropFirst(); continue }
            let name = rest[rest.index(after: amp)..<end]
            var value = entities[String(name)]
            if name.hasPrefix("#x") || name.hasPrefix("#X") {
                value = UInt32(name.dropFirst(2), radix: 16).flatMap(Unicode.Scalar.init).map { String(Character($0)) }
            } else if name.hasPrefix("#") {
                value = UInt32(name.dropFirst()).flatMap(Unicode.Scalar.init).map { String(Character($0)) }
            }
            guard let value else { out += "&"; rest = rest.dropFirst(); continue }
            out += value
            rest = rest[rest.index(after: end)...]
        }
        return out + rest
    }
}
