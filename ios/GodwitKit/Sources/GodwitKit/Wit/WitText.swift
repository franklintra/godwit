/// A run of an answer's text in one style.
public struct WitRun: Hashable, Sendable {
    public var text: String
    public var bold = false, italic = false, code = false, strikethrough = false
    /// An http, https or mailto address; "" for none.
    public var link = ""
    /// The number of the mail this run cites; its text is then "".
    public var cite: Int?
    public init(_ text: String) { self.text = text }

    func with(_ text: String) -> WitRun { var r = self; r.text = text; return r }
}

/// A block of an answer.
public struct WitBlock: Hashable, Sendable, Identifiable {
    public enum Kind: Hashable, Sendable {
        case paragraph
        /// A title, or a short line in bold that heads what follows.
        case heading
        /// marker is "•" or the item's number with its dot.
        case item(marker: String)
        case quote
        case code
        /// The first row is the header.
        case table([[[WitRun]]])
        case rule
        /// The mail of this number, as a card.
        case card(Int)
    }
    /// Its place in the answer: it never changes as the text grows.
    public var id: Int
    public var kind: Kind
    /// How deep in lists it is, from 0.
    public var depth = 0
    public var runs: [WitRun] = []
    /// A code block's text.
    public var code = ""
}

/// An answer's Markdown as blocks, read as it comes: only the last block is
/// read again when text is added, so a long answer costs no more than a short one.
/// The model writes it, so nothing in it is trusted: no image, no HTML, and only
/// links to the web and to addresses.
public struct WitText: Hashable, Sendable {
    public private(set) var raw = ""
    public private(set) var blocks: [WitBlock] = []
    /// More is to come: what the end leaves open shows as it will most likely be.
    public private(set) var isOpen = true
    /// The blocks that no more text can change, and the text after them.
    private var settled = 0
    private var tail = ""

    public init() {}
    public init(_ text: String) { append(text); close() }

    public static func == (a: WitText, b: WitText) -> Bool { a.isOpen == b.isOpen && a.raw == b.raw }
    public func hash(into h: inout Hasher) { h.combine(raw) }

    public mutating func append(_ text: String) {
        guard !text.isEmpty else { return }
        raw += text
        tail += text
        isOpen = true
        read()
    }

    public mutating func close() {
        guard isOpen else { return }
        isOpen = false
        read()
    }

    private mutating func read() {
        var reader = WitBlockReader(first: settled, isOpen: isOpen)
        let end = reader.read(tail)
        blocks.replaceSubrange(settled..., with: reader.blocks)
        // What is before the last block's start will not change.
        if let end { settled += end.blocks; tail = String(tail[end.index...]) }
    }

    /// The numbers of the mail it cites.
    public var cited: Set<Int> { Set(raw.matches(of: WitInline.mail).compactMap { Int($0.1) }) }

    /// What copying it gives: a cite as [n].
    public var plain: String { raw.replacing(WitInline.mail) { "[\($0.1)]" } }
}

/// Lines to blocks. A subset of CommonMark: what models write.
struct WitBlockReader {
    private(set) var blocks: [WitBlock] = []
    private let first: Int
    private let isOpen: Bool
    /// The lists open around the line: where each one's text starts.
    private var indents: [Int] = []
    private var paragraph: (kind: WitBlock.Kind, depth: Int, text: String)?

    init(first: Int, isOpen: Bool) { (self.first, self.isOpen) = (first, isOpen) }

    /// Reads text; it returns where its last top-level block starts and how many
    /// blocks are before it, or nil when there is but one.
    mutating func read(_ text: String) -> (index: String.Index, blocks: Int)? {
        var settled: (index: String.Index, blocks: Int)?
        var at = text.startIndex, wasBlank = false
        var lines: [(text: Substring, start: String.Index)] = []
        while at < text.endIndex {
            let end = text[at...].firstIndex(where: \.isNewline) ?? text.endIndex
            lines.append((text[at..<end], at))
            at = end < text.endIndex ? text.index(after: end) : end
        }
        var i = 0
        while i < lines.count {
            let line = lines[i].text, body = line.drop { $0 == " " || $0 == "\t" }
            let indent = Self.width(line[..<body.startIndex])
            if body.isEmpty { flush(); wasBlank = true; i += 1; continue }
            // A line at the margin after a blank one starts afresh, unless it is one more item.
            if wasBlank, indent == 0, Self.item(body) == nil {
                flush()
                indents = []
                if !blocks.isEmpty { settled = (lines[i].start, blocks.count) }
            }
            if let fence = Self.fence(body) {
                flush()
                var code: [Substring] = []
                i += 1
                while i < lines.count, !Self.closes(lines[i].text, fence) { code.append(Self.drop(indent, of: lines[i].text)); i += 1 }
                // The closing fence on its way is not code.
                if i == lines.count, isOpen, let last = code.last, !last.isEmpty, last.allSatisfy({ $0 == fence.mark }) { code.removeLast() }
                i += 1
                add(.code, depth: depth(indent), code: code.joined(separator: "\n"))
            } else if let rows = table(lines[i...].map(\.text)) {
                flush()
                add(.table(rows.cells), depth: depth(indent))
                i += rows.lines
            } else {
                read(body, indent: indent, isLast: i == lines.count - 1)
                i += 1
            }
            wasBlank = false
        }
        flush(isOpen: isOpen)
        return settled
    }

    private mutating func read(_ body: Substring, indent: Int, isLast: Bool) {
        if let heading = body.prefixMatch(of: #/#{1,6}\s+/#) {
            flush()
            let text = body[heading.range.upperBound...].replacing(#/\s+#*\s*$/#, with: "")
            add(.heading, depth: depth(indent), text: String(text), isOpen: isOpen && isLast)
        } else if Self.isRule(body) {
            flush()
            add(.rule, depth: 0)
        } else if let item = Self.item(body) {
            flush()
            // Under "1. " many write two spaces, where Markdown wants three.
            while let last = indents.last, indent < max(2, last - 1) { indents.removeLast() }
            indents.append(indent + item.length)
            paragraph = (.item(marker: item.marker), indents.count - 1, String(body.dropFirst(item.length)))
        } else if body.first == ">" {
            let text = body.drop { $0 == ">" || $0 == " " }
            if case .quote? = paragraph?.kind, !text.isEmpty { paragraph?.text += "\n" + text } else {
                flush()
                if !text.isEmpty { paragraph = (.quote, 0, String(text)) }
            }
        } else if paragraph != nil {
            paragraph?.text += "\n" + body
        } else {
            paragraph = (.paragraph, depth(indent), String(body))
        }
    }

    /// The depth of what is not an item: it belongs to the one whose text it is as far in as.
    private mutating func depth(_ indent: Int) -> Int {
        while let last = indents.last, indent < last - 1 { indents.removeLast() }
        return indents.count
    }

    /// Ends the paragraph under way; isOpen when its end is the text's so far. A mail card in it stands alone.
    private mutating func flush(isOpen: Bool = false) {
        guard let p = paragraph else { return }
        paragraph = nil
        var rest = p.text[...], kind = p.kind
        while let card = rest.firstMatch(of: WitInline.card) {
            let before = rest[..<card.range.lowerBound]
            if before.contains(where: { !$0.isWhitespace }) { add(kind, depth: p.depth, text: String(before)); kind = .paragraph }
            if let n = Int(card.1) { add(.card(n), depth: p.depth) }
            rest = rest[card.range.upperBound...]
        }
        guard rest.contains(where: { !$0.isWhitespace }) else { return }
        add(kind, depth: p.depth, text: String(rest), isOpen: isOpen)
    }

    private mutating func add(_ kind: WitBlock.Kind, depth: Int, text: String = "", code: String = "", isOpen: Bool = false) {
        var block = WitBlock(id: first + blocks.count, kind: kind, depth: depth)
        block.runs = WitInline.runs(text.trimmingWhitespace, isOpen: isOpen)
        block.code = code
        // Nothing of it to show yet: a tag or a mark on its way.
        if block.runs.isEmpty, kind == .paragraph || kind == .quote { return }
        if kind == .paragraph, !block.runs.isEmpty, block.runs.allSatisfy({ $0.bold && $0.cite == nil }), block.runs.reduce(0, { $0 + $1.text.count }) <= 80 {
            block.kind = .heading
        }
        blocks.append(block)
    }

    // MARK: Lines

    private static func width(_ space: Substring) -> Int { space.reduce(0) { $0 + ($1 == "\t" ? 4 : 1) } }

    private static func drop(_ indent: Int, of line: Substring) -> Substring {
        var left = indent, line = line
        while left > 0, let c = line.first, c == " " || c == "\t" { left -= c == "\t" ? 4 : 1; line = line.dropFirst() }
        return line
    }

    /// A list item's marker, and how far in its text starts.
    private static func item(_ body: Substring) -> (marker: String, length: Int)? {
        if let m = body.prefixMatch(of: #/[-*+•]\s+(?=\S)/#) { return ("•", m.0.count) }
        if let m = body.prefixMatch(of: #/(\d{1,9})[.)]\s+(?=\S)/#) { return ("\(m.1).", m.0.count) }
        return nil
    }

    private static func isRule(_ body: Substring) -> Bool {
        let marks = body.filter { $0 != " " }
        guard marks.count > 2, let c = marks.first, "-*_".contains(c) else { return false }
        return marks.allSatisfy { $0 == c }
    }

    private static func fence(_ body: Substring) -> (mark: Character, count: Int)? {
        guard let c = body.first, c == "`" || c == "~" else { return nil }
        let count = body.prefix { $0 == c }.count
        // `a` at a line's start is code in the line.
        return count > 2 && !(c == "`" && body.dropFirst(count).contains("`")) ? (c, count) : nil
    }

    private static func closes(_ line: Substring, _ fence: (mark: Character, count: Int)) -> Bool {
        let t = line.filter { $0 != " " }
        return t.count >= fence.count && t.allSatisfy { $0 == fence.mark }
    }

    /// The table that starts here: a row, then the line that makes it a header.
    private func table(_ lines: [Substring]) -> (cells: [[[WitRun]]], lines: Int)? {
        guard lines.count > 1, lines[0].contains("|"), lines[1].contains("-"), lines[1].contains("|"),
              lines[1].allSatisfy({ "|-: \t".contains($0) }) else { return nil }
        let rows = [lines[0]] + lines.dropFirst(2).prefix { $0.contains("|") }
        let width = Self.cells(lines[0]).count
        let cells = rows.enumerated().map { i, row -> [[WitRun]] in
            let cells = Self.cells(row).map { WitInline.runs($0, isOpen: isOpen && i == rows.count - 1) }
            return Array((cells + Array(repeating: [], count: max(0, width - cells.count))).prefix(width))
        }
        return (cells, rows.count + 1)
    }

    private static func cells(_ row: Substring) -> [String] {
        var cells = [""], escaped = false
        for c in row {
            if c == "|", !escaped { cells.append("") } else { cells[cells.count - 1].append(c) }
            escaped = c == "\\" && !escaped
        }
        let open = row.first { !$0.isWhitespace } == "|", closed = cells.count > 1 && cells.last!.allSatisfy(\.isWhitespace)
        return cells.dropFirst(open ? 1 : 0).dropLast(closed ? 1 : 0).map { $0.replacing("\\|", with: "|").trimmingWhitespace }
    }
}

/// A line's text to runs.
enum WitInline {
    /// How an answer cites mail n (core's citeTag), and how it shows its card.
    nonisolated(unsafe) static let mail = #/<mail\s+id="?(\d+)"?(?:\s+card)?\s*\/?>(?:\s*<\/mail>)?/#
    nonisolated(unsafe) static let card = #/<mail\s+id="?(\d+)"?\s+card\s*\/?>(?:\s*<\/mail>)?/#
    /// The start of a tag that is still on its way.
    nonisolated(unsafe) private static let half = #/<(?:m(?:a(?:i(?:l\b[^>]*)?)?)?)?$/#
    nonisolated(unsafe) private static let web = #/https?:\/\/[^\s<>]+/#

    private enum Token {
        case run(WitRun)
        /// A mark of emphasis: whether it can open a run and close one.
        case mark(String, opens: Bool, closes: Bool)
    }

    static func runs(_ text: String, isOpen: Bool) -> [WitRun] {
        var text = text[...]
        if isOpen { text = text.replacing(half, with: "").trimmingEnd[...] }
        return styled(tokens(text, isOpen: isOpen), isOpen: isOpen)
    }

    private static func tokens(_ s: Substring, isOpen: Bool) -> [Token] {
        var out: [Token] = [], plain = "", i = s.startIndex
        func flush() { if !plain.isEmpty { out.append(.run(WitRun(plain))); plain = "" } }
        while i < s.endIndex {
            let c = s[i], rest = s[i...]
            switch c {
            case "\\":
                let next = s.index(after: i)
                if next < s.endIndex, s[next].isASCII, s[next].isPunctuation || s[next].isSymbol { plain.append(s[next]); i = s.index(after: next); continue }
            case "\n":
                // A break in the source is a space; two spaces before it, or a backslash, are a break.
                if plain.hasSuffix("  ") { plain = plain.trimmingEnd + "\n" } else if plain.last == "\\" { plain.removeLast(); plain.append("\n") } else { plain.append(" ") }
                i = s.index(after: i)
                continue
            case "`":
                let n = rest.prefix { $0 == "`" }.count, from = s.index(i, offsetBy: n), fence = String(repeating: "`", count: n)
                if let end = s[from...].range(of: fence) ?? (isOpen ? s.endIndex..<s.endIndex : nil) {
                    flush()
                    var run = WitRun(String(s[from..<end.lowerBound]).trimmingWhitespace)
                    run.code = true
                    if !run.text.isEmpty { out.append(.run(run)) }
                    i = end.upperBound
                    continue
                }
                plain += fence
                i = from
                continue
            case "<":
                if let m = rest.prefixMatch(of: mail), let n = Int(m.1) {
                    // A cite stays with the word before it.
                    plain = plain.trimmingEnd
                    flush()
                    var run = WitRun("")
                    run.cite = n
                    out.append(.run(run))
                    i = m.range.upperBound
                    continue
                }
                if let m = rest.prefixMatch(of: #/<((?:https?:\/\/|mailto:)[^\s<>]+)>/#) {
                    flush()
                    out.append(.run(link(String(m.1), String(m.1))))
                    i = m.range.upperBound
                    continue
                }
                if let m = rest.prefixMatch(of: #/<br\s*\/?>/#.ignoresCase()) { plain.append("\n"); i = m.range.upperBound; continue }
            case "!", "[":
                let open = c == "!" ? s.index(after: i) : i
                if open < s.endIndex, s[open] == "[", let l = linked(s[open...], isOpen: isOpen) {
                    flush()
                    // An image is only its words.
                    for var token in tokens(l.text, isOpen: false) {
                        if case .run(var run) = token { run.link = c == "!" ? "" : l.url; token = .run(run) }
                        out.append(token)
                    }
                    i = l.end
                    continue
                }
            case "h" where i == s.startIndex || !s[s.index(before: i)].isLetter:
                if let m = rest.prefixMatch(of: web) {
                    flush()
                    let url = trimmed(m.0)
                    out.append(.run(link(String(url), String(url))))
                    i = url.endIndex
                    continue
                }
            case "*", "_", "~":
                let n = rest.prefix { $0 == c }.count, end = s.index(i, offsetBy: n)
                let before = i == s.startIndex ? nil : s[s.index(before: i)], after = end == s.endIndex ? nil : s[end]
                var opens = after.map { !$0.isWhitespace } ?? false, closes = before.map { !$0.isWhitespace } ?? false
                // snake_case is not in italics.
                if c == "_" { (opens, closes) = (opens && before?.isWordPart != true, closes && after?.isWordPart != true) }
                if c == "~" ? n == 2 : n < 4, opens || closes {
                    flush()
                    let marks = c == "~" ? ["~~"] : n == 3 ? ["**", "*"] : [n == 2 ? "**" : "*"]
                    // **a _b_** : _ and * are one kind each, told apart by the letter.
                    for m in marks { out.append(.mark(c == "_" ? m.replacing("*", with: "_") : m, opens: opens, closes: closes)) }
                } else { plain += rest[..<end] }
                i = end
                continue
            default: break
            }
            plain.append(c)
            i = s.index(after: i)
        }
        flush()
        return out
    }

    /// Gives each run the marks around it. One that nothing closes is text,
    /// unless more is to come.
    private static func styled(_ tokens: [Token], isOpen: Bool) -> [WitRun] {
        var pairs: [Int: Int] = [:], waiting: [(mark: String, at: Int)] = []
        for (i, token) in tokens.enumerated() {
            guard case .mark(let mark, let opens, let closes) = token else { continue }
            if closes, let w = waiting.lastIndex(where: { $0.mark == mark }), waiting[w].at < i - 1 {
                pairs[waiting[w].at] = i
                pairs[i] = waiting[w].at
                waiting.remove(at: w)
            } else if opens { waiting.append((mark, i)) }
        }
        let open = isOpen ? Set(waiting.map(\.at)) : []
        var out: [WitRun] = [], on: [String] = []
        func add(_ run: WitRun) {
            var run = run
            run.bold = on.contains { $0.count == 2 && $0 != "~~" }
            run.italic = on.contains { $0.count == 1 }
            run.strikethrough = on.contains("~~")
            if let last = out.last, last.cite == nil, run.cite == nil, last.with("") == run.with("") { out[out.count - 1].text += run.text } else { out.append(run) }
        }
        for (i, token) in tokens.enumerated() {
            switch token {
            case .run(let run): add(run)
            case .mark(let mark, _, _):
                if let other = pairs[i] {
                    if other > i { on.append(mark) } else if let at = on.lastIndex(of: mark) { on.remove(at: at) }
                } else if open.contains(i) { on.append(mark) } else if !(isOpen && i == tokens.count - 1) {
                    add(WitRun(mark)) // a mark at the very end may be one on its way
                }
            }
        }
        return out.filter { !$0.text.isEmpty || $0.cite != nil }
    }

    /// [text](url), and while more is to come [text](ur.
    private static func linked(_ s: Substring, isOpen: Bool) -> (text: Substring, url: String, end: String.Index)? {
        var depth = 0, i = s.startIndex
        while i < s.endIndex {
            if s[i] == "\\" { i = s.index(i, offsetBy: 2, limitedBy: s.endIndex) ?? s.endIndex; continue }
            if s[i] == "[" { depth += 1 } else if s[i] == "]" { depth -= 1; if depth == 0 { break } }
            i = s.index(after: i)
        }
        guard i < s.endIndex else { return nil }
        let text = s[s.index(after: s.startIndex)..<i], open = s.index(after: i)
        guard open < s.endIndex, s[open] == "(" else { return nil }
        var level = 0, j = open
        while j < s.endIndex {
            if s[j] == "(" { level += 1 } else if s[j] == ")" { level -= 1; if level == 0 { break } }
            j = s.index(after: j)
        }
        guard j < s.endIndex else { return isOpen ? (text, "", s.endIndex) : nil }
        let target = s[s.index(after: open)..<j].split(separator: " ", maxSplits: 1).first.map { String($0).trimmingCharacters(of: "<>") } ?? ""
        return (text, RichText.opens(target) ? target : "", s.index(after: j))
    }

    private static func link(_ text: String, _ url: String) -> WitRun {
        var run = WitRun(text.hasPrefix("mailto:") ? String(text.dropFirst(7)) : text)
        run.link = url
        return run
    }

    /// A bare address without the punctuation of its sentence.
    private static func trimmed(_ url: Substring) -> Substring {
        var url = url
        while let last = url.last, ".,;:!?…»\"'*_".contains(last) || last == ")" && !url.contains("(") || !last.isASCII && last.isPunctuation { url.removeLast() }
        return url
    }
}

extension StringProtocol {
    var trimmingEnd: String { String(reversed().drop(while: \.isWhitespace).reversed()) }
    var trimmingWhitespace: String {
        String(drop(while: \.isWhitespace).reversed().drop(while: \.isWhitespace).reversed())
    }
    func trimmingCharacters(of set: String) -> String {
        String(drop { set.contains($0) }.reversed().drop { set.contains($0) }.reversed())
    }
}

private extension Character {
    var isWordPart: Bool { isLetter || isNumber }
}
