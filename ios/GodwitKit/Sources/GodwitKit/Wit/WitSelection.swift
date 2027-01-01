/// Where a selection of the editor's text is in the draft's HTML: Wit rewrites
/// a range of bytes of it (core.Selection).
public enum WitSelection {
    /// range is in characters of text, as the editor has it. nil when it holds
    /// no letter, or when text is not what the HTML says: nothing may be
    /// rewritten on a guess.
    public static func bytes(of range: Range<Int>, in text: String, editable: String) -> Range<Int>? {
        // White space and the lists' markers are not the same on both sides; all else is.
        let typed = letters(of: text), stored = letters(in: editable)
        guard typed.count <= stored.count, zip(typed, stored).allSatisfy({ $0.scalar == $1.scalar }) else { return nil }
        guard let first = typed.firstIndex(where: { range.contains($0.at) }), let last = typed.lastIndex(where: { range.contains($0.at) }) else { return nil }
        let html = Array(editable.utf8)
        let (from, to) = (stored[first].range.lowerBound, stored[last].range.upperBound)
        let before = first == 0 ? 0 : stored[first - 1].range.upperBound, after = last + 1 < stored.count ? stored[last + 1].range.lowerBound : html.count
        // With the tags around it, when these then open and close inside it: a
        // bold word goes with its bold.
        var best = from..<to, width = Int.max
        for start in edges(html, before..<from) + [from] {
            for end in [to] + edges(html, to..<after) where end - start < width && isBalanced(html[start..<end]) { (best, width) = (start..<end, end - start) }
        }
        return best
    }

    private static func letters(of text: String) -> [(scalar: Unicode.Scalar, at: Int)] {
        var out: [(Unicode.Scalar, Int)] = [], at = 0
        for line in text.split(omittingEmptySubsequences: false, whereSeparator: { $0 == "\n" || $0 == "\r\n" || $0 == "\r" || $0 == "\u{2029}" }) {
            let marker = ListEditing.marker(String(line))?.1 ?? 0
            for (i, c) in line.enumerated() where i >= marker { for s in c.unicodeScalars where isLetter(s) { out.append((s, at + i)) } }
            at += line.count + 1
        }
        return out
    }

    private static func letters(in html: String) -> [(scalar: Unicode.Scalar, range: Range<Int>)] {
        var out: [(Unicode.Scalar, Range<Int>)] = [], at = 0, rest = html.unicodeScalars[...]
        while let c = rest.first {
            if c == "<" {
                let tag = rest.prefix { $0 != ">" }
                at += Substring(tag).utf8.count + 1
                rest = rest[tag.endIndex...].dropFirst()
            } else if c == "&", let end = rest.prefix(12).firstIndex(of: ";") {
                let source = String(Substring(rest[...end])), text = HTMLNode.unescape(source), size = text == source ? 1 : source.utf8.count
                for s in size == 1 ? "&".unicodeScalars : text.unicodeScalars where isLetter(s) { out.append((s, at..<at + size)) }
                at += size
                rest = size == 1 ? rest.dropFirst() : rest[end...].dropFirst()
            } else {
                let size = String(c).utf8.count
                if isLetter(c) { out.append((c, at..<at + size)) }
                at += size
                rest = rest.dropFirst()
            }
        }
        return out
    }

    /// U+FFFC stands for an image, which goes as a file.
    private static func isLetter(_ s: Unicode.Scalar) -> Bool { !s.properties.isWhitespace && s != "\u{FFFC}" && s.value >= 32 }

    /// Where the tags of a gap start and end.
    private static func edges(_ html: [UInt8], _ gap: Range<Int>) -> [Int] {
        gap.flatMap { i in html[i] == UInt8(ascii: "<") ? [i] : html[i] == UInt8(ascii: ">") ? [i + 1] : [] }
    }

    /// Whether every tag in it opens and closes in it.
    private static func isBalanced(_ html: ArraySlice<UInt8>) -> Bool { HTMLNode.parse(String(decoding: html, as: UTF8.self)) != nil }
}

/// What changed in a text, word by word.
public struct WitDiff: Hashable, Sendable {
    public enum Kind: Hashable, Sendable { case same, removed, added }
    public struct Run: Hashable, Sendable { public var kind: Kind; public var text: String }
    public private(set) var runs: [Run] = []
    /// So much changed that word by word would not read: the new text shows alone.
    public private(set) var isRewrite = false

    public init(old: String, new: String) {
        let a = Self.words(old), b = Self.words(new)
        guard a.count + b.count < 6000 else { isRewrite = true; return }
        var gone = Set<Int>(), come = Set<Int>()
        for change in b.difference(from: a) {
            switch change {
            case .remove(let i, _, _): gone.insert(i)
            case .insert(let i, _, _): come.insert(i)
            }
        }
        var i = 0, j = 0, removed = "", added = ""
        func flush(_ runs: inout [Run]) {
            if !removed.isEmpty { runs.append(Run(kind: .removed, text: removed)) }
            if !added.isEmpty { runs.append(Run(kind: .added, text: added)) }
            (removed, added) = ("", "")
        }
        while i < a.count || j < b.count {
            if i < a.count, gone.contains(i) { removed += a[i]; i += 1 } else if j < b.count, come.contains(j) { added += b[j]; j += 1 } else {
                // A space between two changes is a part of both.
                let next = gone.contains(i + 1) || come.contains(j + 1)
                if a[i].allSatisfy(\.isWhitespace), !a[i].contains("\n"), next, !removed.isEmpty || !added.isEmpty {
                    if !removed.isEmpty { removed += a[i] }
                    if !added.isEmpty { added += b[j] }
                } else {
                    flush(&runs)
                    if runs.last?.kind == .same { runs[runs.count - 1].text += a[i] } else { runs.append(Run(kind: .same, text: String(a[i]))) }
                }
                i += 1
                j += 1
            }
        }
        flush(&runs)
        func count(_ words: [Substring], _ at: Set<Int>) -> Int { at.count { !words[$0].allSatisfy(\.isWhitespace) } }
        let all = a.count { !$0.allSatisfy(\.isWhitespace) } + b.count { !$0.allSatisfy(\.isWhitespace) }
        isRewrite = all > 0 && Double(count(a, gone) + count(b, come)) / Double(all) > 0.5
    }

    public var hasChanges: Bool { isRewrite || runs.contains { $0.kind != .same } }

    /// Words, and the white space between them.
    private static func words(_ s: String) -> [Substring] {
        var out: [Substring] = [], rest = s[...]
        while let c = rest.first {
            let word = c == "\n" ? rest.prefix(1) : rest.prefix { $0.isWhitespace == c.isWhitespace && $0 != "\n" }
            out.append(word)
            rest = rest[word.endIndex...]
        }
        return out
    }
}

/// A draft edit that waits for the user (core's updateArgs).
public struct WitProposal: Hashable, Sendable {
    public var approval: Core.Approval
    public var old: String, new: String
    /// The subject it would have; nil when it stays.
    public var subject: String?
    public var oldSubject: String
    public var diff: WitDiff

    public init?(_ a: Core.Approval) {
        guard a.draftEdit, a.args["html"] != .null else { return nil }
        approval = a
        (old, new) = (HTMLText.plain(a.args["old"].text), HTMLText.plain(a.args["html"].text))
        (subject, oldSubject) = (a.args["subject"].text.isEmpty ? nil : a.args["subject"].text, a.args["old_subject"].text)
        diff = WitDiff(old: old, new: new)
    }
}

extension DraftBody {
    /// The part of a stored body that the user writes, as the engine reads it.
    public static func editable(of html: String) -> String { split(html).editable }
}

extension ReaderHTML {
    /// A body with its texts in another language: texts has each one as the
    /// engine read it, with what to show (RunSkill's translations). Code stays.
    public static func translated(_ html: String, _ texts: [String: String]) -> String {
        guard !texts.isEmpty else { return html }
        let b = Array(html.utf8)
        var out: [UInt8] = [], i = 0, kept = 0
        out.reserveCapacity(b.count * 5 / 4)
        while i < b.count {
            let open = b[i...].firstIndex(of: 60) ?? b.count
            if open > i {
                let source = b[i..<open]
                if kept == 0, let text = texts[unescape(String(decoding: source, as: UTF8.self))] { out += Array(escape(text).utf8) } else { out += source }
            }
            guard open < b.count else { break }
            let close = b[open...].firstIndex(of: 62) ?? b.count - 1, tag = String(decoding: b[open...close], as: UTF8.self)
            out += b[open...close]
            i = close + 1
            for name in ["style", "script", "code", "pre"] {
                if tag.hasPrefix("</\(name)>") { kept = max(0, kept - 1) } else if tag.hasPrefix("<\(name)>") || tag.hasPrefix("<\(name) ") { kept += 1 }
            }
        }
        return String(decoding: out, as: UTF8.self)
    }
}
