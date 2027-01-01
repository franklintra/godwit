import Foundation
import Testing
@testable import GodwitKit

private let paris: Calendar = {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "Europe/Paris")!
    return c
}()
private let french = Locale(identifier: "fr_FR")

private func at(_ text: String) -> Date { try! Date(text + "+01:00", strategy: .iso8601) }

private func offers(_ now: String) -> [String] {
    SnoozeProposals.at(at(now), calendar: paris).map { "\($0.id.rawValue) \(SnoozeProposals.when($0.date, now: at(now), calendar: paris, locale: french))" }
}

@Test func proposalsFollowTheClock() {
    // Thursday 31 December 2026.
    #expect(offers("2026-12-31T10:20:00") == ["laterToday 13:00", "thisEvening 18:00", "tomorrow ven. 08:00", "weekend sam. 09:00", "nextWeek lun. 08:00"])
    #expect(offers("2026-12-31T19:00:00") == ["tomorrow ven. 08:00", "weekend sam. 09:00", "nextWeek lun. 08:00"])
    #expect(offers("2026-12-31T01:30:00") == ["thisMorning 08:00", "thisEvening 18:00", "tomorrow ven. 08:00", "weekend sam. 09:00", "nextWeek lun. 08:00"])
    // Friday, Sunday, Monday.
    #expect(offers("2027-01-01T18:30:00") == ["tomorrow sam. 08:00", "nextWeek lun. 08:00"])
    #expect(offers("2027-01-03T18:30:00") == ["tomorrow lun. 08:00"])
    #expect(offers("2027-01-04T18:30:00") == ["tomorrow mar. 08:00", "weekend sam. 09:00", "nextWeek lun. 11 janv. 08:00"])
    // Every proposal is ahead, at every hour of a week.
    for hour in 0..<168 {
        let now = at("2026-12-28T00:00:00") + Double(hour) * 3600
        let all = SnoozeProposals.at(now, calendar: paris)
        #expect(!all.isEmpty && all.allSatisfy { $0.date > now } && all.map(\.date) == all.map(\.date).sorted())
    }
}

@Test func proposalsKeepTheirHourWhenTheClocksChange() {
    // The night of 27 to 28 March 2027 has 23 hours.
    let now = try! Date("2027-03-27T12:00:00+01:00", strategy: .iso8601)
    let tomorrow = SnoozeProposals.at(now, calendar: paris).first { $0.id == .tomorrow }!.date
    #expect(tomorrow == (try! Date("2027-03-28T08:00:00+02:00", strategy: .iso8601)))
}

@Test func returnsAreSaidInASentence() {
    let now = at("2026-12-31T10:00:00")
    func say(_ t: String) -> String { SnoozeProposals.returns(at(t), now: now, calendar: paris, locale: french) }
    #expect(say("2026-12-31T18:00:00") == "Revient à 18:00")
    #expect(say("2027-01-01T08:00:00") == "Revient demain à 08:00")
    #expect(say("2027-01-02T09:00:00") == "Revient sam. à 09:00")
    #expect(say("2027-01-11T08:00:00") == "Revient lun. 11 janv. à 08:00")
}

@Test func mailThatCameBackHasAMark() throws {
    let now = at("2026-12-31T10:00:00")
    var r = SnoozeReturns()
    r.take([1: now + 60, 2: now + 3600, 3: now + 60], at: now)
    #expect(r.back.isEmpty)
    // Closed meanwhile: 1 returned, 2 was brought back early, 3 waits longer.
    r = try JSONDecoder().decode(SnoozeReturns.self, from: JSONEncoder().encode(r))
    r.take([3: now + 7200], at: now + 120)
    #expect(Set(r.back.keys) == [1])
    r.take([3: now + 7200, 1: now + 7200], at: now + 180)
    #expect(r.back.isEmpty)
    r.take([:], at: now + 7300)
    #expect(Set(r.back.keys) == [1, 3])
    r.seen(3)
    r.take([:], at: now + 7400)
    #expect(Set(r.back.keys) == [1])
    r.take([:], at: now + 7300 + SnoozeReturns.life)
    #expect(r.back.isEmpty)
}

@Test func alertsFollowWhatWaits() {
    let now = at("2026-12-31T10:00:00")
    let plan = SnoozeAlerts.plan(
        wanted: [(1, now + 60, "a"), (2, now + 60, "b"), (3, now + 90, "c"), (4, now - 5, "d")],
        planned: [1: (now + 60, "a"), 2: (now + 50, "b"), 5: (now + 500, "e"), 6: (now + 1, "f")], now: now)
    #expect(plan.add == [2, 3])
    // 6 is due: it shows.
    #expect(plan.remove == [5])
    let many = SnoozeAlerts.plan(wanted: (1...100).map { ($0, now + Double(200 - $0), "") }, planned: [1: (now + 199, "")], now: now)
    #expect(many.add.count == SnoozeAlerts.limit && many.add.first == 100)
    #expect(many.remove == [1])
}

@Test func swipesAreTodaysByDefault() {
    let s = SwipeChoices()
    func left(_ role: String) -> [SwipeButton] { s.buttons(left: true, role: role).buttons }
    #expect(left("inbox") == [.archive, .trash])
    #expect(left("trash") == [.purge, .inbox])
    #expect(left("junk") == [.purge, .inbox])
    #expect(left("archive") == [.inbox, .trash])
    #expect(left("sent") == [.trash])
    for role in ["", "inbox", "sent", "archive", "trash", "junk"] {
        #expect(s.buttons(left: true, role: role).full)
        let right = s.buttons(left: false, role: role)
        #expect(right.buttons == [.read] && right.full)
    }
}

@Test func swipesFollowTheUser() {
    var s = SwipeChoices()
    (s.leftFull, s.leftShort, s.rightFull, s.rightShort) = (.none, .snooze, .star, .star)
    #expect(SwipeChoices(rawValue: s.rawValue) == s)
    #expect(SwipeChoices(rawValue: "archive,trash") == nil)
    #expect(SwipeChoices(rawValue: "archive,trash,later,none") == nil)
    let left = s.buttons(left: true, role: "inbox"), right = s.buttons(left: false, role: "inbox")
    #expect(left.buttons == [.snooze] && !left.full)
    #expect(right.buttons == [.star] && right.full)
    #expect(s.buttons(left: true, role: "sent").buttons.isEmpty)
    (s.leftFull, s.leftShort) = (.junk, .archive)
    #expect(s.buttons(left: true, role: "junk").buttons == [.inbox])
    #expect(s.buttons(left: true, role: "inbox").buttons == [.junk, .archive])
}

/// A square of 20 with a margin of 4, filled by what paint gives: red, green, blue, alpha.
private func tone(margin: Int = 4, _ paint: (Int, Int) -> (UInt8, UInt8, UInt8, UInt8)) -> LogoTone? {
    var px = [UInt8](repeating: 0, count: 20 * 20 * 4)
    for y in margin..<20 - margin {
        for x in margin..<20 - margin {
            let (r, g, b, a) = paint(x, y)
            for (i, c) in [r, g, b].enumerated() { px[(y * 20 + x) * 4 + i] = UInt8(Int(c) * Int(a) / 255) }
            px[(y * 20 + x) * 4 + 3] = a
        }
    }
    return px.withUnsafeBufferPointer { LogoTone(rgba: $0, width: 20, height: 20) }
}

@Test func logosGetATileThatShowsThem() {
    let bar: (Int, Int) -> Bool = { x, _ in x % 2 == 0 }
    #expect(tone { x, y in bar(x, y) ? (0, 0, 0, 255) : (0, 0, 0, 0) }?.tile == .light)
    #expect(tone { x, y in bar(x, y) ? (255, 255, 255, 255) : (0, 0, 0, 0) }?.tile == .dark)
    #expect(tone { x, y in bar(x, y) ? (250, 220, 60, 255) : (0, 0, 0, 0) }?.tile == .dark)
    #expect(tone { x, y in bar(x, y) ? (220, 40, 40, 255) : (0, 0, 0, 0) }?.tile == .light)
    // A red shield with a white cross stays on white.
    #expect(tone { x, _ in x % 3 == 0 ? (255, 255, 255, 255) : (220, 40, 40, 255) }?.tile == .light)
    // Thin lines, scaled down, are only soft pixels.
    #expect(tone { x, y in bar(x, y) ? (0, 0, 0, 90) : (0, 0, 0, 0) }?.tile == .light)
    #expect(tone { x, y in bar(x, y) ? (255, 255, 255, 90) : (0, 0, 0, 0) }?.tile == .dark)
    #expect(tone { _, _ in (0, 0, 0, 0) } == nil)

    let square = tone { _, _ in (10, 20, 200, 255) }!
    #expect(square.fills && (square.x, square.y, square.width, square.height) == (4, 4, 12, 12))
    let disc = tone(margin: 0) { x, y in (x - 10) * (x - 10) + (y - 10) * (y - 10) <= 81 ? (10, 20, 200, 255) : (0, 0, 0, 0) }!
    #expect(!disc.fills)
    #expect(tone(margin: 0) { _, y in y < 5 ? (0, 0, 0, 255) : (0, 0, 0, 0) }?.fills == false)
}

@Test func accountsShowTheirProvider() {
    #expect(AccountBrand.id(icon: "brand:gmail") == "gmail")
    #expect(AccountBrand.id(icon: "brand:microsoft365") == "outlook")
    #expect(AccountBrand.id(icon: "brand:unknown", provider: "icloud") == "icloud")
    #expect(AccountBrand.id(provider: "microsoft365", email: "a@firm.ch") == "outlook")
    #expect(AccountBrand.id(icon: "image:1", provider: "gmail") == nil)
    #expect(AccountBrand.id(icon: "label:heart-3", provider: "gmail") == nil)
    #expect(AccountBrand.id(provider: "other", email: "A@Proton.me", host: "vps.example.ts.net") == "proton")
    #expect(AccountBrand.id(email: "me@own.org", host: "imap.gmail.com") == "gmail")
    #expect(AccountBrand.id(email: "me@own.org", host: "notgmail.com") == nil)
}

@Test func troubleIsSaidInPlainWords() {
    for kind in ["dns", "connect", "timeout"] {
        #expect(ConnectionTrouble.reason(kind: kind, host: "vps.tail1.ts.net").contains("Tailscale"))
        #expect(ConnectionTrouble.reason(kind: kind, host: "100.91.1.2").contains("Tailscale"))
        #expect(!ConnectionTrouble.reason(kind: kind, host: "imap.gmail.com").contains("Tailscale"))
    }
    #expect(!ConnectionTrouble.isOnTailnet("100.128.1.2") && !ConnectionTrouble.isOnTailnet("100.64.1") && !ConnectionTrouble.isOnTailnet("fts.net"))
    #expect(!ConnectionTrouble.reason(kind: "tls", host: "vps.tail1.ts.net").contains("Tailscale"))
}

private func account(_ id: Int, months: Int = 0, limit: Int = 0, kind: String = "") -> Core.Account {
    var a = Core.Account()
    (a.id, a.kind, a.sync.months, a.sync.limit) = (id, kind, months, limit)
    return a
}

@Test func keptMailMovesOnlyThreeMonths() {
    let all = [account(1, months: 3), account(2, months: 1), account(3), account(4, limit: 2000), account(5, months: 3, kind: "local_archive"), account(6, months: 3)]
    #expect(KeptMail.toMove(all) == [1, 6])
    #expect(KeptMail.common(all) == nil)
    #expect(KeptMail.common([account(1, months: 6), account(2, months: 6), account(3, kind: "local_archive")]) == 6)
    #expect(KeptMail.common([account(1), account(2)]) == 0)
    #expect(KeptMail.common([account(1, limit: 2000)]) == nil)
    #expect(KeptMail.common([]) == nil)
}

@Test func keptMailIsEstimated() {
    let three = account(1, months: 3).sync, all = account(1).sync
    let rate = KeptMail.Rate(bytes: 240, accounts: [(three, 10), (three, 30)])!
    #expect(rate.bytes(months: 6, stored: 240) == 480)
    // Nothing is erased.
    #expect(rate.bytes(months: 1, stored: 240) == 240)
    let mixed = KeptMail.Rate(bytes: 400, accounts: [(three, 10), (all, 10)])!
    #expect(mixed.bytes(months: 6, stored: 400) == 600)
    #expect(KeptMail.Rate(bytes: 400, accounts: [(all, 10)]) == nil)
    #expect(KeptMail.Rate(bytes: 0, accounts: [(three, 10)]) == nil)
}
