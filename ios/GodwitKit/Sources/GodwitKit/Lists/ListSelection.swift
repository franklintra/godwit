import Foundation

/// The arrows through a list: alone they choose the next row, with Shift they
/// lengthen or shorten what is chosen from the row they started at, as in Mail
/// on the Mac.
public struct ListSelection<ID: Hashable & Sendable>: Equatable, Sendable {
    /// Where a selection with Shift starts.
    private var anchor: ID?
    /// Its other end, the row that moves.
    public private(set) var cursor: ID?

    public init() {}

    /// The rows chosen after an arrow. chosen is what is chosen now, by a tap perhaps.
    public mutating func move(by step: Int, extending: Bool, in rows: [ID], chosen: Set<ID>) -> Set<ID> {
        guard !rows.isEmpty else { return [] }
        let here = chosen.isEmpty ? nil : at(cursor, rows, chosen) ?? rows.lastIndex(where: chosen.contains)
        guard let here else {
            // Nothing is chosen: the first row, whichever the arrow.
            (anchor, cursor) = (rows[0], rows[0])
            return [rows[0]]
        }
        let next = min(max(here + step, 0), rows.count - 1)
        cursor = rows[next]
        guard extending else {
            anchor = rows[next]
            return [rows[next]]
        }
        let start = at(anchor, rows, chosen) ?? here
        anchor = rows[start]
        return Set(rows[min(start, next)...max(start, next)])
    }

    private func at(_ id: ID?, _ rows: [ID], _ chosen: Set<ID>) -> Int? {
        guard let id, chosen.contains(id) else { return nil }
        return rows.firstIndex(of: id)
    }
}
