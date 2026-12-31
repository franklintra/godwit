/// Lists in the phone's editor: markers at the start of lines, kept right as the
/// user types. Offsets count characters.
public enum ListEditing {
    public enum Style: Hashable, Sendable { case bullet, number }

    public struct Edit: Hashable, Sendable {
        public var range: Range<Int>
        public var text: String
    }

    static let bullet = "•\t"
    static func number(_ n: Int) -> String { "\(n).\t" }

    /// The style and length of a line's marker. The tab tells it from "1. " typed by hand.
    static func marker(_ line: some StringProtocol) -> (style: Style, length: Int)? {
        if line.hasPrefix(bullet) { return (.bullet, 2) }
        let digits = line.prefix { $0.isASCII && $0.isNumber }
        guard (1...3).contains(digits.count), line.dropFirst(digits.count).hasPrefix(".\t") else { return nil }
        return (.number, digits.count + 2)
    }

    /// The style of the line at offset.
    public static func style(in text: String, at offset: Int) -> Style? {
        lines(text).last { $0.start <= offset }.flatMap { marker($0.text)?.style }
    }

    /// Makes the lines of the selection a list, or plain lines again when they all are one.
    public static func toggle(_ style: Style, in text: String, selection: Range<Int>) -> [Edit] {
        let chosen = lines(text).filter { $0.start <= selection.upperBound && $0.start + $0.text.count >= selection.lowerBound }
        let marked = chosen.count > 1 ? chosen.filter { !$0.text.isEmpty } : chosen
        let off = marked.allSatisfy { marker($0.text)?.style == style }
        var n = 0
        let edits = marked.map { line in
            n += 1
            let length = marker(line.text)?.length ?? 0
            return Edit(range: line.start..<line.start + length, text: off ? "" : style == .bullet ? bullet : number(n))
        }
        return settled(edits, text)
    }

    /// What follows a change the user typed: Return goes on with the list, or ends
    /// it on an empty item, and Backspace after a marker takes all of it out.
    /// caret is where the cursor is now, nil when it is not known.
    public static func follow(from old: String, to new: String, caret: Int?) -> [Edit] {
        let (a, b) = (Array(old), Array(new))
        if b.count == a.count + 1 {
            func added(_ at: Int) -> Bool { at >= 1 && at <= b.count && b[at - 1] == "\n" && b[..<(at - 1)] == a[..<(at - 1)] && b[at...] == a[(at - 1)...] }
            let guess = zip(a, b).prefix { $0 == $1 }.count + 1
            guard let at = [caret, guess].compactMap({ $0 }).first(where: added) else { return [] }
            let line = lines(String(b[..<(at - 1)])).last!
            guard let (style, length) = marker(line.text) else { return [] }
            if line.text.count == length { return settled([Edit(range: line.start..<at, text: "")], new) }
            let next = style == .bullet ? bullet : number(Int(line.text.prefix(length - 2))! + 1)
            return settled([Edit(range: at..<at, text: next)], new)
        }
        if b.count == a.count - 1 {
            let at = zip(a, b).prefix { $0 == $1 }.count
            guard a[at] == "\t", b[at...] == a[(at + 1)...] else { return [] }
            let line = lines(old).last { $0.start <= at }!
            guard let (_, length) = marker(line.text), line.start + length == at + 1 else { return [] }
            return settled([Edit(range: line.start..<at, text: "")], new)
        }
        return []
    }

    /// Applies edits to text, in any order.
    public static func apply(_ edits: [Edit], to text: String) -> String {
        var out = Array(text)
        for e in edits.sorted(by: { $0.range.lowerBound > $1.range.lowerBound }) { out.replaceSubrange(e.range, with: e.text) }
        return String(out)
    }

    /// Where the cursor at offset is once edits are made: after what is written there.
    public static func moved(_ offset: Int, by edits: [Edit]) -> Int {
        edits.reduce(offset) { at, e in
            if e.range.upperBound <= offset { return at + e.text.count - e.range.count }
            return e.range.lowerBound < offset ? at - (offset - e.range.lowerBound) + e.text.count : at
        }
    }

    /// edits, with the numbers of every list counting from 1 once they are made.
    /// The last edit comes first, so that each range is right when its turn comes.
    private static func settled(_ edits: [Edit], _ text: String) -> [Edit] {
        var starts: [Int: Edit] = [:]
        for e in edits { starts[e.range.lowerBound] = e }
        var out = edits.filter { $0.range.lowerBound != $0.range.upperBound || !$0.text.isEmpty }
        var n = 0
        // Lines as they are after the edits, each with where its marker is now.
        for line in lines(text) {
            if edits.contains(where: { $0.range.lowerBound < line.start && $0.range.upperBound >= line.start && $0.range.upperBound > $0.range.lowerBound }) {
                n = 0 // joined to the line an edit emptied
                continue
            }
            let edit = starts[line.start]
            let written = edit.map { $0.text + line.text.dropFirst($0.range.count) } ?? line.text
            guard let (style, _) = marker(written), style == .number else { n = 0; continue }
            n += 1
            let length = marker(line.text)?.style == .number ? marker(line.text)!.length : 0
            let want = number(n)
            if let edit {
                if edit.text != want, let i = out.firstIndex(of: edit) { out[i].text = want }
            } else if !line.text.hasPrefix(want) {
                out.append(Edit(range: line.start..<line.start + length, text: want))
            }
        }
        return out.sorted { $0.range.lowerBound > $1.range.lowerBound }
    }

    private static func lines(_ text: String) -> [(start: Int, text: String)] {
        var start = 0
        return text.split(separator: "\n", omittingEmptySubsequences: false).map { line in
            defer { start += line.count + 1 }
            return (start, String(line))
        }
    }
}
