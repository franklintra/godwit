import Foundation
import Testing
@testable import GodwitKit

private let paris: Calendar = {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "Europe/Paris")!
    return c
}()

private func at(_ text: String) -> Date { try! Date(text, strategy: .iso8601) }

@Test func timesReadAsMailWritesThem() {
    let t = ListText(now: at("2026-12-31T15:00:00Z"), calendar: paris, locale: Locale(identifier: "fr_FR"))
    #expect(t.time(at("2026-12-31T09:42:00Z")) == "10:42")
    #expect(t.time(at("2026-12-30T22:59:00Z")) == "hier")
    #expect(t.time(at("2026-12-30T23:00:00Z")) == "00:00")
    #expect(t.time(at("2026-12-28T12:00:00Z")) == "lundi")
    #expect(t.time(at("2026-12-24T12:00:00Z")) == "24/12/26")
    #expect(t.time(at("2026-11-12T12:00:00Z")) == "12/11/26")
    #expect(t.time(at("2027-01-02T12:00:00Z")) == "02/01/27")
}

@Test func sendersShowTheirNameElseTheirAddress() {
    #expect(ListText.sender(#""Dupont, Marie" <m@x.fr>"#) == "Dupont, Marie")
    #expect(ListText.sender("Marie <m@x.fr>") == "Marie")
    #expect(ListText.sender("<m@x.fr>") == "m@x.fr")
    #expect(ListText.sender("m@x.fr") == "m@x.fr")
}

@Test func draftsPreviewTheirText() {
    let html = "<style>p{color:red}</style><p>Bonjour&nbsp;<b>Ma</b>rie,</p><p>à &lt;demain&gt; &#233;t&#xE9; &eacute;</p><img src='x'>"
    #expect(ListText.preview(html: html) == "Bonjour Marie, à <demain> été &eacute;")
    #expect(ListText.preview(html: "<p>" + String(repeating: "a", count: 500)).count == 200)
    #expect(ListText.preview(html: "") == "")
    #expect(ListText.preview(html: "un <reste") == "un")
}

@Test func codesAndLinks() {
    #expect(ListText.grouped(code: "482913") == "482 913")
    #expect(ListText.grouped(code: "AB-12") == "AB-12")
    #expect(ListText.safeLink("https://www.Example.com/a?b=c")?.host == "example.com")
    #expect(ListText.safeLink("http://example.com/") == nil)
    #expect(ListText.safeLink("https://apple.com@evil.example/") == nil)
    #expect(ListText.safeLink("javascript:alert(1)") == nil)
    // Cyrillic а: refused, or shown in punycode, never as apple.com.
    for link in ["https://аpple.com/", "https://%D0%B0pple.com/"] {
        let host = ListText.safeLink(link)?.host
        #expect(host == nil || host!.hasPrefix("xn--"))
    }
}

private func folder(_ id: Int, _ name: String, _ role: String = "", unread: Int = 0, delim: String = "/") -> Core.Folder {
    var f = Core.Folder()
    (f.id, f.accountID, f.name, f.role, f.unread, f.delim) = (id, 7, name, role, unread, delim)
    return f
}

@Test func foldersFormATree() {
    let t = FolderTree([
        folder(1, "Trash", "trash"), folder(2, "INBOX", "inbox"), folder(3, "Projets/Été", unread: 2), folder(4, "Projets/alpha/x", unread: 1),
        folder(5, "Achats"), folder(6, "INBOX/Clients", unread: 3), folder(7, "INBOX/Clients/Vieux"),
    ])
    #expect(t.roles.map(\.id) == [2, 1])
    #expect(t.own.map(\.name) == ["Achats", "Clients", "Projets"])
    #expect(t.own[1].folder?.id == 6)
    #expect(t.own[1].children.map(\.name) == ["Vieux"])
    #expect(t.own[2].folder == nil)
    #expect(t.own[2].unread == 3)
    #expect(t.own[2].children.map(\.name) == ["alpha", "Été"])
    #expect(t.flat.map(\.depth) == [0, 0, 1, 0, 1, 2, 1])
    #expect(t.unread == 6)
    #expect(FolderTree([folder(1, "INBOX", "inbox", unread: 4), folder(2, "Junk", "junk", unread: 9), folder(3, "Sent", "sent", unread: 1), folder(4, "A", unread: 2)]).unread == 6)
    #expect(FolderTree([folder(1, "a.b", delim: "")]).own.map(\.name) == ["a.b"])
}

@Test func attachedAccountsShowOnce() {
    func account(_ id: Int, _ parent: Int = 0) -> Core.Account { var a = Core.Account(); (a.id, a.parentID) = (id, parent); return a }
    let all = [account(1), account(2, 1), account(3, 2), account(4, 99)]
    #expect(all.topLevel.map(\.id) == [1, 3, 4])
    #expect(all.children(of: 1).map(\.id) == [2])
    #expect(all.children(of: 2).isEmpty)
}

private struct R: DatedRow, Equatable { var listDate: Int; var listID: Int; init(_ d: Int, _ i: Int) { (listDate, listID) = (d, i) } }

@Test func changedRowsGoToTheirPlace() {
    var l = LoadedRange<R>()
    l.replace([R(50, 1), R(40, 2), R(30, 3)], cursor: "more")
    l.merge([R(60, 3)], of: [3, 2])
    #expect(l.rows == [R(60, 3), R(50, 1)])
    // Past what was read: the next page brings it.
    l.merge([R(10, 9)], of: [9])
    #expect(l.rows.map(\.listID) == [3, 1])
    l.append([R(50, 1), R(10, 9)], cursor: "")
    #expect(l.rows.map(\.listID) == [3, 1, 9])
    l.merge([R(5, 10)], of: [10])
    #expect(l.rows.map(\.listID) == [3, 1, 9, 10])
}

@Test func severalListsReadAsOne() {
    var a = LoadedRange<R>(), b = LoadedRange<R>()
    a.replace([R(90, 1), R(50, 2)], cursor: "a")
    b.replace([R(80, 3), R(20, 4)], cursor: "b")
    #expect([a, b].merged() == [R(90, 1), R(80, 3), R(50, 2)])
    #expect([a, b].nextToRead() == 0)
    a.append([R(10, 5)], cursor: "")
    #expect([a, b].merged() == [R(90, 1), R(80, 3), R(50, 2), R(20, 4)])
    #expect([a, b].nextToRead() == 1)
    b.append([], cursor: "")
    #expect([a, b].merged().map(\.listID) == [1, 3, 2, 4, 5])
    #expect([a, b].nextToRead() == nil)
}
