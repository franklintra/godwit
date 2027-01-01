import Foundation
import Testing
@testable import GodwitKit

private let now = Date(timeIntervalSince1970: 1_798_800_000)

private func account(_ problem: String = "", pending: Int = 0, url: String = "https://vps.example.ts.net:18453", last: Date? = now - 5) -> Core.SyncAccount {
    var a = Core.SyncAccount()
    (a.on, a.problem, a.pending, a.url) = (true, problem, pending, url)
    if let last { a.lastSync = GoTime(last) }
    return a
}

@Test func theAccountSaysHowItGoes() {
    let fine = GodwitAccountWords(account(), now: now)
    #expect(fine.tone == .fine)
    #expect(fine.title == "À jour")
    #expect(fine.detail == "Dernier échange à l'instant.")
    #expect(GodwitAccountWords(account(last: nil), now: now).tone == .busy)
    #expect(GodwitAccountWords(account(pending: 1), now: now).title == "1 modification à envoyer")
    #expect(GodwitAccountWords(account(pending: 3), now: now).title == "3 modifications à envoyer")
}

@Test func theAccountSaysWhatToDo() {
    let away = GodwitAccountWords(account("unreachable", pending: 2), now: now)
    #expect(away.tone == .trouble)
    #expect(away.detail == "Vérifiez que Tailscale est activé. 2 modifications attendent ici.")
    #expect(GodwitAccountWords(account("unreachable", url: "https://godwit.example.com"), now: now).detail == "Vérifiez la connexion.")
    // One that this app does not know is a trouble all the same.
    for problem in ["revoked", "server", "full", "damaged", "something new"] {
        let words = GodwitAccountWords(account(problem), now: now)
        #expect(words.tone == .trouble)
        #expect(!words.title.contains(problem) && !words.detail.isEmpty)
    }
}

@Test func timesOfASentence() {
    var paris = Calendar(identifier: .gregorian)
    paris.timeZone = TimeZone(identifier: "Europe/Paris")!
    let fr = Locale(identifier: "fr_FR")
    let now = try! Date("2026-12-31T15:00:00Z", strategy: .iso8601)
    func ago(_ seconds: Double) -> String { ListText.ago(now - seconds, now: now, calendar: paris, locale: fr) }
    #expect(ago(20) == "à l'instant")
    #expect(ago(-20) == "à l'instant")
    #expect(ago(3600) == "à 15:00")
    #expect(ago(24 * 3600) == "hier")
    #expect(ago(3 * 24 * 3600) == "lundi")
    #expect(ago(30 * 24 * 3600) == "le 01/12/26")
}

private func draft(_ id: Int, by program: String = "Hermes", to: [String] = ["Camille Moreau <camille@atelier.example>"], _ subject: String = "Week-end", at date: Date = now) -> Core.Draft {
    var d = Core.Draft()
    (d.id, d.fromProgram, d.program, d.to, d.subject, d.updatedAt) = (id, true, program, to, subject, GoTime(date))
    return d
}

@Test func aPreparedDraftIsToldOnce() {
    var marks = PreparedDrafts(since: now - 60)
    let one = [draft(4)]
    #expect(marks.news(one, shows: true) == .init(title: "Hermes a préparé un brouillon", body: "À Camille Moreau : Week-end", draft: 4))
    #expect(marks.waits(one))
    // Hermes goes on writing in it.
    #expect(marks.news([draft(4, "Week-end en Normandie", at: now + 50)], shows: true) == nil)
    // Another one: one alert for both, until he looks.
    let two = one + [draft(5, to: ["hugo@projet.example"])]
    #expect(marks.news(two, shows: true) == .init(title: "Hermes a préparé 2 brouillons", body: "À hugo@projet.example, Camille Moreau", draft: 0))
    marks.looked(at: two)
    #expect(!marks.waits(two))
    #expect(marks.news(two, shows: true) == nil)
    #expect(marks.news(two + [draft(6, by: "Wit Pro")], shows: false) == .init(title: "Wit Pro a préparé un brouillon", body: "À relire dans Godwit.", draft: 6))
    #expect(marks.news(two + [draft(6, by: "Wit Pro"), draft(7)], shows: true)?.title == "2 brouillons préparés pour vous")
}

@Test func whatIsNoNews() {
    var marks = PreparedDrafts(since: now - 60)
    var own = draft(1), nameless = draft(2, by: ""), leaving = draft(3)
    own.fromProgram = false
    nameless.program = ""
    leaving.sendingFrom = "Mac"
    // The user's own, one of Wit's, one that another device sends, one from before, the other version of a draft.
    #expect(marks.news([own, nameless, leaving, draft(4, at: now - 3600), draft(5)], except: [5], shows: true) == nil)
    #expect(PreparedDrafts.of([own, nameless, draft(4), draft(5, at: now - 9)]).map(\.id) == [5, 4])
    #expect(marks.news([], shows: true) == nil)
    // None of them comes back as news later.
    leaving.sendingFrom = ""
    #expect(marks.news([leaving, draft(5)], shows: true) == nil)
}

@Test func marksOutliveTheApp() throws {
    var marks = PreparedDrafts(since: now)
    marks.looked(at: [draft(9)])
    var again = try JSONDecoder().decode(PreparedDrafts.self, from: JSONEncoder().encode(marks))
    #expect(again == marks)
    #expect(again.news([draft(9)], shows: true) == nil)
}
