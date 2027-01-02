import Testing
@testable import GodwitKit

@Suite struct ListSelectionTests {
    let rows = Array(1...6)

    @Test func movesAlone() {
        var s = ListSelection<Int>()
        #expect(s.move(by: 1, extending: false, in: rows, chosen: []) == [1])
        #expect(s.move(by: 1, extending: false, in: rows, chosen: [1]) == [2])
        #expect(s.move(by: -1, extending: false, in: rows, chosen: [2]) == [1])
        #expect(s.move(by: -1, extending: false, in: rows, chosen: [1]) == [1])
        // A tap elsewhere: the arrows go on from there.
        #expect(s.move(by: 1, extending: false, in: rows, chosen: [5]) == [6])
        #expect(s.move(by: 1, extending: false, in: rows, chosen: [6]) == [6])
    }

    @Test func extendsAndComesBack() {
        var s = ListSelection<Int>()
        #expect(s.move(by: 1, extending: true, in: rows, chosen: [3]) == [3, 4])
        #expect(s.move(by: 1, extending: true, in: rows, chosen: [3, 4]) == [3, 4, 5])
        #expect(s.move(by: -1, extending: true, in: rows, chosen: [3, 4, 5]) == [3, 4])
        #expect(s.move(by: -1, extending: true, in: rows, chosen: [3, 4]) == [3])
        // Past the row it started at, the other way.
        #expect(s.move(by: -1, extending: true, in: rows, chosen: [3]) == [2, 3])
        #expect(s.move(by: 1, extending: false, in: rows, chosen: [2, 3]) == [3])
    }

    @Test func survivesAListThatChanged() {
        var s = ListSelection<Int>()
        _ = s.move(by: 1, extending: true, in: rows, chosen: [3])
        // The row the keyboard was on is gone: it goes on from what is left.
        #expect(s.move(by: 1, extending: false, in: [1, 2, 3, 5, 6], chosen: [3]) == [5])
        #expect(s.move(by: 1, extending: true, in: [], chosen: [3]) == [])
    }
}
