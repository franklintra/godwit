/// What the phone's editor writes: lines of styled text.
///
/// "\n" ends a line and U+2028 breaks one inside a list item. A line that
/// starts with "•" or "1." and a tab is a list item: the editor has no lists of
/// its own, so the marker is text there and becomes <ul> or <ol> in the mail.
public struct RichText: Hashable, Sendable {
    public struct Run: Hashable, Sendable {
        public var text: String
        public var bold = false, italic = false, underline = false, strikethrough = false
        /// An http, https or mailto address; "" for none.
        public var link = ""

        public init(_ text: String, bold: Bool = false, italic: Bool = false, underline: Bool = false, strikethrough: Bool = false, link: String = "") {
            (self.text, self.bold, self.italic, self.underline, self.strikethrough, self.link) = (text, bold, italic, underline, strikethrough, link)
        }

        func with(_ text: String) -> Run { var r = self; r.text = text; return r }
    }

    public var runs: [Run]

    /// Runs alike and side by side become one, so that equal texts are equal.
    public init(_ runs: [Run] = []) {
        self.runs = []
        for r in runs where !r.text.isEmpty {
            if let last = self.runs.last, last.with("") == r.with("") { self.runs[self.runs.count - 1].text += r.text } else { self.runs.append(r) }
        }
    }

    public init(_ text: String) { self.init([Run(text)]) }

    public var string: String { runs.map(\.text).joined() }

    // MARK: To HTML

    /// The editable part of a draft, as the desktop's editor writes it: lines a
    /// blank line apart are paragraphs and a single break is a <br>, so the
    /// recipient sees the blank lines the writer sees. Blank lines at the end go.
    /// plain is mail.PlainHTML's form: text only, every space as typed.
    public func html(plain: Bool = false) -> String {
        var out: [Block] = []
        var blank = 0
        for line in lines {
            if line.allSatisfy(\.text.isEmpty) { blank += 1; continue }
            let (marker, content) = plain ? (nil, line) : Self.item(line)
            let text = Self.inline(content, plain: plain)
            if let marker {
                if blank == 0, out.last?.marker == marker { out[out.count - 1].parts.append(text); continue }
                Self.space(&out, blank, list: true)
                out.append(Block(marker: marker, parts: [text]))
            } else if blank == 0, let last = out.last, last.marker == nil {
                out[out.count - 1].parts.append(text)
            } else {
                let lead = plain && out.isEmpty ? 0 : Self.space(&out, blank, list: false)
                out.append(Block(parts: [String(repeating: "<br>", count: lead) + text]))
            }
            blank = 0
        }
        return out.map(\.html).joined()
    }

    private struct Block {
        var marker: ListEditing.Style?
        var parts: [String]
        var html: String {
            switch marker {
            case nil: "<p>" + parts.joined(separator: "<br>") + "</p>"
            case .bullet: "<ul>" + parts.map { "<li>\($0)</li>" }.joined() + "</ul>"
            case .number: "<ol>" + parts.map { "<li>\($0)</li>" }.joined() + "</ol>"
            }
        }
    }

    /// Writes the blank lines between two blocks; one is what paragraphs have
    /// anyway. It returns the breaks the next paragraph must start with.
    @discardableResult private static func space(_ out: inout [Block], _ blank: Int, list: Bool) -> Int {
        guard let last = out.last else {
            if list, blank > 1 { out.append(Block(parts: [String(repeating: "<br>", count: blank - 1)])) }
            return blank
        }
        if last.marker == nil {
            // Breaks at a paragraph's end: the last one only closes its line.
            if blank > 1 { out[out.count - 1].parts[last.parts.count - 1] += String(repeating: "<br>", count: blank) }
            return 0
        }
        if list, blank > 2 { out.append(Block(parts: [String(repeating: "<br>", count: blank - 2)])) }
        return max(0, blank - 1)
    }

    private var lines: [[Run]] {
        var out: [[Run]] = [[]]
        for run in runs {
            let text = run.text.replacing("\r\n", with: "\n")
            for (i, part) in text.split(omittingEmptySubsequences: false, whereSeparator: { $0 == "\n" || $0 == "\r" || $0 == "\u{2029}" }).enumerated() {
                if i > 0 { out.append([]) }
                out[out.count - 1].append(run.with(String(part)))
            }
        }
        return out
    }

    /// A list item's style and what follows its marker.
    private static func item(_ line: [Run]) -> (ListEditing.Style?, [Run]) {
        guard let (style, length) = ListEditing.marker(line.map(\.text).joined()) else { return (nil, line) }
        var left = length
        return (style, line.map { run in
            let cut = min(left, run.text.count)
            left -= cut
            return run.with(String(run.text.dropFirst(cut)))
        })
    }

    private static func inline(_ line: [Run], plain: Bool) -> String {
        var out = "", spaced = true // a space at a line's start or after another shows only as a no-break one
        for run in line where !run.text.isEmpty {
            var s = ""
            for c in run.text.unicodeScalars {
                switch c {
                case "\u{2028}", "\u{0B}", "\u{0C}": s += "<br>"; spaced = true
                case " " where !plain: s += spaced ? "\u{A0}" : " "; spaced.toggle()
                case "\t" where !plain: s += "\u{A0}\u{A0}\u{A0} "; spaced = false
                case "\u{FFFC}": continue // the place of an image, which goes as a file
                case _ where c.value < 32 && c != "\t": continue
                default: s += HTMLNode.escape(String(Character(c))); spaced = false
                }
            }
            if !plain {
                if run.strikethrough { s = "<s>\(s)</s>" }
                if run.underline { s = "<u>\(s)</u>" }
                if run.italic { s = "<em>\(s)</em>" }
                if run.bold { s = "<strong>\(s)</strong>" }
                if Self.opens(run.link) { s = "<a href=\"\(HTMLNode.escape(run.link))\">\(s)</a>" }
            }
            out += s
        }
        return out
    }

    /// The links a draft may keep; the engine drops any other.
    static func opens(_ link: String) -> Bool {
        let l = link.lowercased()
        return l.hasPrefix("http://") || l.hasPrefix("https://") || l.hasPrefix("mailto:")
    }

    // MARK: From HTML

    /// The text of the nodes this editor can write back, from the first one on,
    /// and how many they are. The rest holds something it does not know: a
    /// table, an image, a colour.
    static func read(_ nodes: [HTMLNode]) -> (text: RichText, known: Int) {
        var out: [Run] = []
        var margin: Bool? // of the last block; nil before the first
        var i = 0
        func add(_ runs: [Run], margin m: Bool) {
            if let last = margin { out.append(Run(last || m ? "\n\n" : "\n")) }
            out += runs
            margin = m
        }
        while i < nodes.count {
            let n = nodes[i]
            switch n.name {
            case "p", "div":
                guard n.attributes.isEmpty, let runs = inline(n.children) else { return (RichText(out), i) }
                // An empty <p> has no height.
                if !n.children.isEmpty { add(trimmed(runs), margin: n.name == "p") }
                i += 1
            case "ul", "ol":
                guard n.attributes.isEmpty, let runs = list(n) else { return (RichText(out), i) }
                if !runs.isEmpty { add(runs, margin: true) }
                i += 1
            default: // text outside any block, up to the next one
                let end = nodes[i...].firstIndex { ["p", "div", "ul", "ol"].contains($0.name) } ?? nodes.count
                guard let runs = inline(Array(nodes[i..<end])) else {
                    // What is known before the first unknown node is still read-only: it is one line with it.
                    return (RichText(out), i)
                }
                let line = trimmed(runs)
                if !line.isEmpty { add(line, margin: false) }
                i = end
            }
        }
        return (RichText(out), i)
    }

    private static func list(_ n: HTMLNode) -> [Run]? {
        var out: [Run] = [], number = 0
        for li in n.children {
            if li.name.isEmpty, li.text.allSatisfy(\.isWhitespace) { continue }
            guard li.name == "li", li.attributes.isEmpty else { return nil }
            var content = li.children.filter { !($0.name.isEmpty && $0.text.allSatisfy(\.isWhitespace) && $0.text.contains(where: \.isNewline)) }
            if content.count == 1, content[0].name == "p", content[0].attributes.isEmpty { content = content[0].children }
            guard let runs = inline(content) else { return nil }
            number += 1
            if number > 1 { out.append(Run("\n")) }
            out.append(Run(n.name == "ul" ? ListEditing.bullet : ListEditing.number(number)))
            out += trimmed(runs).map { $0.with($0.text.replacing("\n", with: "\u{2028}")) }
        }
        return out
    }

    /// White space holding a line break in the source is layout: one space
    /// inside a line, nothing at its ends. This private character stands for it.
    private static let layout: Character = "\u{E000}"

    private static func inline(_ nodes: [HTMLNode], _ style: Run = Run("")) -> [Run]? {
        var out: [Run] = []
        for n in nodes {
            var s = style
            switch n.name {
            case "":
                out.append(style.with(collapse(n.text)))
                continue
            case "br": out.append(style.with("\n")); continue
            case "strong", "b": s.bold = true
            case "em", "i": s.italic = true
            case "u": s.underline = true
            case "s", "strike", "del": s.strikethrough = true
            case "span": break
            case "a":
                guard Set(n.attributes.keys).isSubset(of: ["href", "rel"]) else { return nil }
                let href = n.attributes["href"] ?? ""
                guard href.isEmpty || opens(href) else { return nil }
                s.link = href
                guard let runs = inline(n.children, s) else { return nil }
                out += runs
                continue
            default: return nil
            }
            guard n.attributes.isEmpty, let runs = inline(n.children, s) else { return nil }
            out += runs
        }
        return out
    }

    private static func collapse(_ s: String) -> String {
        guard s.contains(where: \.isNewline) else { return s }
        var out = "", white = ""
        for c in s {
            if c == " " || c == "\t" || c.isNewline { white.append(c); continue }
            out += white.contains(where: \.isNewline) ? String(layout) : white
            white = ""
            out.append(c)
        }
        return out + (white.contains(where: \.isNewline) ? String(layout) : white)
    }

    /// A block's runs without the layout at its ends, nor its last break, which
    /// only closes its last line.
    private static func trimmed(_ runs: [Run]) -> [Run] {
        var r = runs.filter { !$0.text.isEmpty }
        while let first = r.first, first.text.first == layout { r[0].text.removeFirst(); if r[0].text.isEmpty { r.removeFirst() } }
        while let last = r.last, last.text.last == layout { r[r.count - 1].text.removeLast(); if r[r.count - 1].text.isEmpty { r.removeLast() } }
        if let last = r.last, last.text.last == "\n" { r[r.count - 1].text.removeLast(); if r[r.count - 1].text.isEmpty { r.removeLast() } }
        return r.map { $0.with($0.text.replacing(String(layout), with: " ")) }
    }
}

public enum RichTextLink {
    /// What was typed as the address of a link, or nil when it cannot be one.
    public static func normalised(_ typed: String) -> String? {
        if typed.isEmpty || typed.contains(where: \.isWhitespace) { return nil }
        if RichText.opens(typed) { return typed.last == ":" || typed.hasSuffix("//") ? nil : typed }
        if Addresses.isValid(typed) { return "mailto:" + typed }
        return typed.contains(".") && !typed.contains("://") ? "https://" + typed : nil
    }
}
