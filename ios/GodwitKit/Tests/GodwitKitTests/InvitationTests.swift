import Foundation
import Testing
@testable import GodwitKit

private func at(_ text: String) -> GoTime { try! JSONDecoder().decode(GoTime.self, from: Data("\"\(text)\"".utf8)) }

private func invite(_ start: String, _ end: String, _ change: (inout Core.Invitation) -> Void = { _ in }) -> Core.Invitation {
    var i = Core.Invitation()
    (i.method, i.start, i.end, i.canAnswer, i.mine, i.status) = ("REQUEST", at(start), at(end), true, "alice@demo.example", "needs-action")
    change(&i)
    return i
}

private func words(_ i: Core.Invitation, zone: String = "Europe/Paris", now: String = "2027-01-05T09:00:00Z") -> InvitationWords {
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = TimeZone(identifier: zone)!
    return InvitationWords(i, now: at(now).date, calendar: calendar, locale: Locale(identifier: "fr_FR"))
}

@Test func invitationTimes() {
    let hour = invite("2027-01-14T14:00:00+01:00", "2027-01-14T15:00:00+01:00") { ($0.zone, $0.zoneOffset) = ("Europe/Paris", 3600) }
    #expect(words(hour).when == "jeudi 14 janvier 2027 de 14:00 à 15:00")
    #expect(words(hour).there == nil)
    #expect(words(hour).leaf.day == "14")
    // In New York, the user reads his own time and Paris's.
    #expect(words(hour, zone: "America/New_York").when == "jeudi 14 janvier 2027 de 08:00 à 09:00")
    #expect(words(hour, zone: "America/New_York").there == "14:00 à 15:00, heure de Paris")
    #expect(words(hour, zone: "Asia/Tokyo").when == "jeudi 14 janvier 2027 de 22:00 à 23:00")

    let late = invite("2027-01-14T15:30:00-08:00", "2027-01-14T16:30:00-08:00") { $0.zoneOffset = -8 * 3600 }
    #expect(words(late).when == "vendredi 15 janvier 2027 de 00:30 à 01:30")
    #expect(words(late).there == "jeudi 15:30 à 16:30, heure UTC−8")
    #expect(words(invite("2027-01-14T13:00:00Z", "2027-01-14T14:00:00Z")).there == nil)
    #expect(words(invite("2027-01-14T22:00:00Z", "2027-01-15T01:00:00Z")).when == "du jeudi 14 janvier 2027 à 23:00 au vendredi 15 janvier 2027 à 02:00")
    #expect(words(invite("2027-01-14T13:00:00Z", "2027-01-14T13:00:00Z")).when == "jeudi 14 janvier 2027 à 14:00")
    #expect(InvitationWords.place("America/Argentina/Ushuaia", .gmt) == "heure d'Ushuaia")
}

@Test func allDayInvitations() {
    let one = invite("2027-02-13T00:00:00Z", "2027-02-14T00:00:00Z") { $0.allDay = true }
    let three = invite("2027-02-13T00:00:00Z", "2027-02-16T00:00:00Z") { $0.allDay = true }
    for zone in ["Europe/Paris", "Pacific/Auckland", "America/Los_Angeles"] {
        #expect(words(one, zone: zone).when == "samedi 13 février 2027, toute la journée")
        #expect(words(three, zone: zone).when == "du samedi 13 février 2027 au lundi 15 février 2027")
        #expect(words(one, zone: zone).leaf.day == "13")
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: zone)!
        let start = words(three, zone: zone).span.start
        #expect(calendar.component(.day, from: start) == 13 && calendar.component(.hour, from: start) == 0)
        #expect(calendar.component(.day, from: words(three, zone: zone).span.end) == 15)
    }
    #expect(!words(one, now: "2027-02-13T20:00:00Z").isOver)
    #expect(words(one, now: "2027-02-14T01:00:00Z").isOver)
}

@Test func allDaySeriesKeepItsLastDay() {
    let days = invite("2027-02-13T00:00:00Z", "2027-02-14T00:00:00Z") {
        $0.allDay = true
        var weekly = Core.InviteRule()
        (weekly.freq, weekly.interval, weekly.until) = ("weekly", 1, at("2027-06-26T00:00:00Z"))
        $0.rule = weekly
    }
    for zone in ["Europe/Paris", "Pacific/Auckland", "America/Los_Angeles"] {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: zone)!
        let until = words(days, zone: zone).rule?.until
        #expect(until.map { calendar.component(.day, from: $0) } == 26, "\(zone)")
    }
}

@Test func whatAnInvitationSaysFirst() {
    func i(_ change: @escaping (inout Core.Invitation) -> Void) -> InvitationWords { words(invite("2027-01-14T13:00:00Z", "2027-01-14T14:00:00Z", change)) }
    #expect(i { _ in }.news == nil)
    #expect(i { $0.cancelled = true }.news?.text == "Annulé par l'organisateur")
    #expect(i { $0.cancelled = true }.isEvent == false)
    #expect(i { $0.changed = true }.news?.tone == .warning)
    var guest = Core.Invitee()
    (guest.name, guest.email, guest.status) = ("Louis Petit", "louis@projet.example", "declined")
    #expect(i { ($0.method, $0.attendees, $0.status) = ("REPLY", [guest], "declined") }.news?.text == "Louis Petit a refusé")
    #expect(i { $0.warning = "organizer"; $0.organizer.email = "x@y.example" }.warning == "L'organisateur, x@y.example, n'est pas l'expéditeur de ce message.")
    var failed = Core.InvitationAnswer()
    failed.state = "failed"
    #expect(i { $0.answer = failed }.news?.tone == .bad)
    #expect(i { $0.status = "tentative" }.answered == "Vous avez répondu « peut-être »")
    #expect(i { $0.mine = ""; $0.status = "" }.answered == nil)

    var me = Core.Invitee(), room = Core.Invitee()
    (me.email, me.status, room.email, room.status, room.resource) = ("alice@demo.example", "needs-action", "salle@x.example", "accepted", true)
    #expect(i { $0.attendees = [guest, me, room]; $0.status = "accepted" }.guests == "2 invités · 1 oui · 1 non")
    #expect(i { $0.attendees = [me] }.guests == "1 invité")
    #expect(i { _ in }.guests == nil)
}

@Test func pastInvitations() {
    let past = invite("2027-01-04T13:00:00Z", "2027-01-04T14:00:00Z")
    #expect(!words(past).canAnswer)
    #expect(words(invite("2027-01-04T13:00:00Z", "2027-01-04T14:00:00Z") { $0.recurrence = "Tous les jours" }).canAnswer)
}

@Test func rulesForTheCalendar() {
    func rule(_ freq: String, _ change: (inout Core.InviteRule) -> Void = { _ in }) -> CalendarRule? {
        var r = Core.InviteRule()
        (r.freq, r.interval) = (freq, 1)
        change(&r)
        return CalendarRule(r)
    }
    func day(_ d: Int, _ w: Int = 0) -> Core.InviteDay {
        var x = Core.InviteDay()
        (x.day, x.week) = (d, w)
        return x
    }
    #expect(CalendarRule(nil) == nil)
    #expect(rule("daily")?.frequency == .daily)
    #expect(rule("weekly") { $0.days = [day(2)]; $0.interval = 2; $0.until = at("2027-06-29T08:00:00Z") }?.days == [.init(weekday: 3, week: 0)])
    #expect(rule("weekly") { $0.days = [day(2, 1)] } == nil)
    #expect(rule("monthly") { $0.days = [day(5, -1)]; $0.count = 6 }?.count == 6)
    #expect(rule("monthly") { $0.days = [day(1), day(2)]; $0.setPos = [1] }?.positions == [1])
    #expect(rule("monthly") { $0.setPos = [1] } == nil)
    #expect(rule("monthly") { $0.monthDays = [-1] }?.monthDays == [-1])
    #expect(rule("yearly") { $0.monthDays = [14]; $0.months = [7] }?.monthDays == [])
    #expect(rule("yearly") { $0.monthDays = [14] } == nil)
    #expect(rule("yearly") { $0.days = [day(0, 9)]; $0.months = [5] } == nil)
    #expect(rule("hourly") == nil)
    #expect(rule("daily") { $0.partial = true } == nil)
    #expect(rule("daily") { $0.interval = 0 } == nil)
}
