/// A row of a list the engine sorts newest first, then by id downwards.
public protocol DatedRow: Sendable {
    /// Whole seconds since 1970, as the engine compares them.
    var listDate: Int { get }
    var listID: Int { get }
}

private func before(_ a: some DatedRow, _ b: some DatedRow) -> Bool {
    a.listDate != b.listDate ? a.listDate > b.listDate : a.listID > b.listID
}

/// What a list has read of one engine list so far.
public struct LoadedRange<Row: DatedRow>: Sendable {
    public private(set) var rows: [Row] = []
    /// Where the next page starts; "" once all is read.
    public private(set) var cursor = ""
    public private(set) var started = false

    public init() {}

    public var isComplete: Bool { started && cursor.isEmpty }

    public mutating func replace(_ rows: [Row], cursor: String) {
        (self.rows, self.cursor, started) = (rows, cursor, true)
    }

    public mutating func append(_ page: [Row], cursor: String) {
        let have = Set(rows.map(\.listID))
        rows += page.filter { !have.contains($0.listID) }
        (self.cursor, started) = (cursor, true)
    }

    /// Takes a re-read of the rows ids (ThreadRows): those of ids leave, and
    /// each one read goes in at its place. One that now sorts past the end of
    /// what was read is left for the next page (the desktop's mergeRows).
    public mutating func merge(_ read: [Row], of ids: Set<Int>) {
        let last = isComplete ? nil : rows.last
        rows.removeAll { ids.contains($0.listID) }
        rows += read.filter { row in last.map { !before($0, row) } ?? true }
        rows.sort(by: before)
    }
}

extension Array {
    /// Several lists as one, newest first. It stops where the first of those
    /// not read to their end stops: past it, a row could still come in between.
    public func merged<Row>() -> [Row] where Element == LoadedRange<Row> {
        if count == 1 { return self[0].rows }
        let end = filter { !$0.isComplete }.compactMap(\.rows.last).min(by: before)
        return flatMap(\.rows).filter { row in end.map { !before($0, row) } ?? true }.sorted(by: before)
    }

    /// The list whose next page lets `merged` go on, nil when all are read.
    public func nextToRead<Row>() -> Int? where Element == LoadedRange<Row> {
        indices.filter { !self[$0].isComplete }.min { a, b in
            guard let x = self[a].rows.last, let y = self[b].rows.last else { return self[a].rows.isEmpty && !self[b].rows.isEmpty }
            return before(x, y)
        }
    }
}
