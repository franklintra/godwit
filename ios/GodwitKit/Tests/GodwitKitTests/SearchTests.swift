import Foundation
import Testing
@testable import GodwitKit

private let paris: Calendar = {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "Europe/Paris")!
    return c
}()
private let french = Locale(identifier: "fr_FR")
private func at(_ text: String) -> Date { try! Date(text, strategy: .iso8601) }
/// Half past midnight in Paris: still the day before in UTC.
private let now = at("2026-07-14T22:30:00Z")

private func hit(_ id: Int, _ name: String = "", local: Int = 0, thread: Int = 0) -> Core.ArchiveHit {
    var h = Core.ArchiveHit()
    (h.id, h.messageID, h.local, h.localThread) = (id, name, local, thread)
    return h
}
private func page(_ hits: [Core.ArchiveHit], next: Int = 0) -> Core.ArchivePage {
    var p = Core.ArchivePage()
    (p.hits, p.next, p.meaning) = (hits, next, true)
    return p
}
private func words(_ text: String) -> Core.ArchiveQuery { SearchFilters().archiveQuery(text, account: "")! }

@Test func periodsAreTheUsersDays() {
    func since(_ p: SearchPeriod) -> String { GoTime(day: p.range(now: now, calendar: paris).since, paris).text }
    #expect(since(.today) == "2026-07-15T00:00:00+02:00")
    #expect(since(.week) == "2026-07-09T00:00:00+02:00")
    #expect(since(.month) == "2026-06-16T00:00:00+02:00")
    #expect(since(.year) == "2026-01-01T00:00:00+01:00")
    #expect(GoTime(day: now, paris).date == at("2026-07-14T22:00:00Z"))
    // The last day is in, whichever was chosen first, also across a change of hour.
    let days = SearchPeriod.days(at("2026-03-29T10:00:00Z"), at("2026-03-28T10:00:00Z")).range(now: now, calendar: paris)
    #expect(days.since == at("2026-03-27T23:00:00Z"))
    #expect(days.until == at("2026-03-29T22:00:00Z"))
}

@Test func periodsSayTheirDays() {
    func title(_ a: String, _ b: String) -> String { SearchPeriod.days(at(a), at(b)).title(calendar: paris, locale: french) }
    #expect(title("2026-03-12T10:00:00Z", "2026-02-01T10:00:00Z") == "1 févr. – 12 mars 2026")
    #expect(title("2025-12-30T10:00:00Z", "2026-01-02T10:00:00Z") == "30 déc. 2025 – 2 janv. 2026")
    #expect(title("2026-01-02T08:00:00Z", "2026-01-02T10:00:00Z") == "2 janv. 2026")
    #expect(SearchPeriod.week.title() == "7 jours")
}

@Test func filtersBecomeTheEnginesQuery() {
    var f = SearchFilters()
    #expect(!f.isOn)
    let plain = f.query("  facture ", now: now, calendar: paris)
    #expect(plain.text == "facture" && plain.unread == nil && plain.starred == nil && plain.since.isZero && plain.until.isZero)
    (f.unread, f.starred, f.attachments, f.account, f.label, f.period) = (true, true, true, 3, 7, .today)
    f.sender = SearchPerson(name: "Marie", address: "Marie@x.fr")
    let q = f.query("", now: now, calendar: paris)
    #expect(f.isOn && q.unread == true && q.starred == true && q.hasAttachments && q.accountID == 3 && q.labelID == 7)
    #expect(q.fromAddr == "Marie@x.fr" && q.from.isEmpty)
    #expect(q.since.text == "2026-07-15T00:00:00+02:00" && q.until.isZero)
    f.sender = SearchPerson(name: "marie", address: "")
    #expect(f.query("").from == "marie" && f.query("").fromAddr.isEmpty)
    let files = Core.FindQuery(attachments: f.query("a", now: now, calendar: paris), limit: 20)
    #expect(files.kind == "attachment" && files.limit == 20 && files.text == "a" && files.from == "marie" && files.accountID == 3)
    #expect(files.unread == true && files.starred == true && files.labelID == 7 && files.hasAttachments && !files.since.isZero)
}

@Test func anAccountAloneIsASearch() {
    var f = SearchFilters()
    f.account = 2
    #expect(f.query(" ").since.text.hasPrefix("1900-01-01T00:00:00"))
    #expect(f.query("a").since.isZero)
}

@Test func theArchiveGetsWhatItKnows() {
    var f = SearchFilters()
    #expect(f.archiveQuery("  ", account: "") == nil)
    f.unread = true
    f.period = .days(at("2024-05-01T10:00:00Z"), at("2024-05-31T10:00:00Z"))
    #expect(f.archiveQuery("", account: "me@x.fr") == nil)
    f.label = 4
    f.attachments = true
    let q = f.archiveQuery("bail", account: "me@x.fr", now: now, calendar: paris)
    #expect(q?.text == "bail" && q?.account == "me@x.fr" && q?.hasAttachments == true && q?.offset == 0)
    #expect(q?.since.text == "2024-05-01T00:00:00+02:00" && q?.until.text == "2024-06-01T00:00:00+02:00")
    #expect(f.unknownToArchive == ["Non lus", "Étiquette"])
    // It takes an address, not a part of a name.
    f.sender = SearchPerson(name: "marie", address: "")
    #expect(f.archiveQuery("", account: "") == nil)
    #expect(f.unknownToArchive == ["Non lus", "De : marie", "Étiquette"])
    f.sender = SearchPerson(name: "Marie", address: "m@x.fr")
    #expect(f.archiveQuery("", account: "")?.from == "m@x.fr")
}

@Test func archivePagesFollowEachOther() {
    var r = ArchiveResults()
    var more = r.askNext()
    #expect(more == nil)
    let first = r.ask(words("bail"))
    more = r.askNext()
    #expect(r.phase == .searching && more == nil)
    let taken = r.take(page([hit(1, "<a@x>"), hit(2, "b@x")], next: 25), for: first)
    #expect(taken && r.phase == .done && r.hasMore)
    more = r.askNext()
    #expect(more?.query.offset == 25 && more?.query.text == "bail")
    // Again the first, and the same mail from another account's archive.
    r.take(page([hit(1, "a@x"), hit(3, "<b@x>"), hit(4), hit(5)], next: 25), for: more!.ticket)
    #expect(r.hits.map(\.id) == [1, 2, 4, 5])
    more = r.askNext()
    #expect(!r.hasMore && more == nil)
}

@Test func staleArchiveAnswersAreDropped() {
    var r = ArchiveResults()
    let old = r.ask(words("bail"))
    r.clear()
    var taken = r.take(page([hit(1)]), for: old)
    #expect(!taken && r.phase == .idle && r.hits.isEmpty)
    let new = r.ask(words("bail 2024"))
    taken = r.take(page([hit(1)]), for: old)
    let failed = r.fail(.offline, for: old)
    #expect(!taken && !failed && r.phase == .searching)
    r.take(page([hit(2)]), for: new)
    taken = r.take(page([hit(3)]), for: new)
    #expect(!taken && r.hits.map(\.id) == [2])
}

@Test func aPageThatFailedIsAskedAgain() {
    var r = ArchiveResults()
    let first = r.ask(words("bail"))
    r.fail(.offline, for: first)
    #expect(r.phase == .failed(.offline))
    var again = r.askNext()
    #expect(again?.query.offset == 0 && r.phase == .searching)
    r.take(page([hit(1)], next: 25), for: again!.ticket)
    again = r.askNext()
    r.fail(.unavailable, for: again!.ticket)
    again = r.askNext()
    #expect(r.hits.map(\.id) == [1] && again?.query.offset == 25)
}

@Test func archiveHitsShownAlreadyAreLeftOut() {
    var r = ArchiveResults()
    let ticket = r.ask(words("bail"))
    r.take(page([hit(1, local: 10, thread: 5), hit(2, local: 11, thread: 5), hit(3, local: 12, thread: 6), hit(4)]), for: ticket)
    // Another mail of a conversation whose one message shows is still news.
    #expect(r.hits(besideMessages: [10]).map(\.id) == [2, 3, 4])
    #expect(r.hits(besideMessages: [0, 10], threads: [0, 6]).map(\.id) == [2, 4])
}

@Test func anEmptyPageIsNotTheLast() {
    var r = ArchiveResults()
    let first = r.ask(words("magasin"))
    #expect(!r.hasMore)
    // Its best matches are all in the trash.
    r.take(page([], next: 100), for: first)
    #expect(r.hits.isEmpty && r.hasMore)
    let more = r.askNext()
    #expect(more?.query.offset == 100)
    r.take(page([]), for: more!.ticket)
    #expect(r.phase == .done && !r.hasMore)
}

@Test func onlyWordsHaveAMeaning() {
    var byWords = page([hit(1)])
    byWords.meaning = false
    var r = ArchiveResults()
    r.take(byWords, for: r.ask(words("bail")))
    #expect(!r.byMeaning)
    var f = SearchFilters()
    f.sender = SearchPerson(name: "Marie", address: "m@x.fr")
    r.take(byWords, for: r.ask(f.archiveQuery("", account: "")!))
    #expect(r.byMeaning)
}

@Test func archiveTroublesAreToldApart() {
    func trouble(_ code: String, _ message: String = "") -> ArchiveTrouble { ArchiveTrouble(EngineError(code: code, message: message)) }
    // As core and rpcbind send them.
    #expect(trouble("archive_server", "the archive needs an https address and a key") == .address)
    #expect(trouble("archive_off", "no archive is set") == .off)
    #expect(trouble("archive_key", "the archive refused the key") == .refused)
    #expect(trouble("archive_unavailable", "the archive is not available for now") == .unavailable)
    #expect(trouble("archive_answer", "the archive did not answer as an archive does: HTTP 400") == .stranger)
    #expect(trouble("archive_gone", "the archive no longer has this") == .gone)
    #expect(trouble("archive_query", "a search of the archive needs words or a sender") == .query)
    #expect(trouble("archive_unreachable", "the archive cannot be reached: dial tcp 100.64.1.2:18451: i/o timeout") == .offline)
    #expect(trouble("archive_timeout", "the archive took too long: context deadline exceeded") == .slow)
    // Another server's trouble is not the archive's.
    #expect(trouble("deadline", "context deadline exceeded") == .other)
    #expect(trouble("", "not implemented") == .other)
    #expect(ArchiveTrouble(CancellationError()) == .other)
}

@Test func archiveAddressesAreHTTPS() {
    #expect(ArchiveAddress.clean(" vps.example.ts.net:18451/ ") == "https://vps.example.ts.net:18451")
    #expect(ArchiveAddress.clean("https://vps.example") == "https://vps.example")
    #expect(ArchiveAddress.clean("http://vps.example") == nil)
    #expect(ArchiveAddress.clean("https://me@vps.example") == nil)
    #expect(ArchiveAddress.clean(" ") == nil)
}

@Test func recentSearchesKeepTheNewest() {
    var r = RecentSearches()
    r.add(words: " ", person: nil)
    #expect(r.items.isEmpty && r.rawValue.isEmpty)
    for i in 1...10 { r.add(words: "mot \(i)", person: nil) }
    r.add(words: "MOT 9 ", person: nil)
    #expect(r.items.count == 8 && r.items.first?.words == "MOT 9" && r.items.filter { $0.words.lowercased() == "mot 9" }.count == 1)
    r.add(words: "", person: SearchPerson(name: "Marie", address: "m@x.fr"))
    #expect(RecentSearches(rawValue: r.rawValue) == r)
    r.remove(r.items[0])
    #expect(r.items.first?.words == "MOT 9")
    #expect(RecentSearches(rawValue: "x")?.items.isEmpty == true)
}
