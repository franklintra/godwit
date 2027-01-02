import Foundation
import Testing
@testable import GodwitKit

/// The events of runs as the engine sent them, and the conversation as it saved
/// it after each (core/wit_sequences_test.go writes the file).
private struct Step: Decodable {
    var name: String
    var events: [Core.WitEvent]
    var after: Core.Conversation
    enum CodingKeys: String, CodingKey { case name = "Name", events = "Events", after = "After" }

    static let all: [Step] = {
        let file = URL(filePath: #filePath).deletingLastPathComponent().appending(path: "Fixtures/wit.json")
        return try! JSONDecoder().decode([Step].self, from: Data(contentsOf: file))
    }()
    static func named(_ name: String) -> Step { all.first { $0.name == name }! }
}

/// A turn's parts in one line.
private func shape(_ turn: WitTurn?) -> String {
    (turn?.parts ?? []).map { part in
        switch part {
        case .text(let t): return "text(\(t.plain))\(t.isOpen ? "…" : "")"
        case .thought(let s): return "thought(\(s.filter { !$0.isNewline }))"
        case .call(let c):
            switch c.phase {
            case .running: return "\(c.name)…"
            case .done: return "\(c.name)"
            case .waiting: return "\(c.name)?"
            case .failed(let why): return "\(c.name)!\(why)"
            case .refused: return "\(c.name)-"
            case .stale: return "\(c.name)~"
            }
        }
    }.joined(separator: " ")
}

private let searched = "thought(**Le port**Il faut chercher.) text(Je cherche.) search_mail text(Vendredi, au port [1].)"

@Test func anAnswerComesInOrder() {
    let step = Step.named("search")
    var talk = WitTalk()
    talk.ask("Quand ?")
    #expect(talk.isLive)
    let id = talk.turns[0].id
    var shapes: [String] = [], signals: [WitTalk.Signal] = []
    for e in step.events { if let s = talk.take(e) { signals.append(s) }; shapes.append(shape(talk.turns.last)) }
    #expect(shapes.contains("thought(**Le port**Il faut chercher.) text(Je cherche.)…"))
    #expect(shapes.contains("thought(**Le port**Il faut chercher.) text(Je cherche.) search_mail…"))
    #expect(shapes.last == searched)
    #expect(signals == [.ended(run: 1)])
    #expect(talk.turns.count == 1)
    #expect(talk.turns[0].turn == step.events[0].turn)
    #expect(talk.turns[0].cited.map(\.subject) == ["Plans"])
    #expect(talk.mail[1]?.messageID == step.events[1].citations[0].messageID)
    #expect(!talk.isLive)

    // What is saved takes its place, and its view stays the same one.
    talk.load(step.after)
    #expect(shape(talk.turns.last) == searched)
    #expect(talk.turns.map(\.id) == [id])
    #expect(talk.turns[0].canAskAgain)
}

@Test func anEventIsNeverShownTwice() {
    let step = Step.named("search")
    var talk = WitTalk(step.after)
    for e in step.events { #expect(talk.take(e) == nil) }
    #expect(shape(talk.turns.last) == searched)
}

@Test func aRunGoesOnAfterTheUserDecides() {
    let before = Step.named("search"), asked = Step.named("interrupted"), resumed = Step.named("resumed")
    var talk = WitTalk(before.after)
    talk.ask("Écris à Carol")
    var signal: WitTalk.Signal?
    for e in asked.events { signal = talk.take(e) ?? signal }
    #expect(signal == .waits(run: 2))
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft? unstar_mail?")
    #expect(talk.waiting.count == 2)
    #expect(!talk.isLive && talk.run == nil)
    talk.load(asked.after)
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft? unstar_mail?")

    // The engine says no more of what was decided: the approvals do.
    let decided = resumed.after.turns.last!.calls.compactMap(\.approval)
    talk.settle(decided)
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft unstar_mail-")
    #expect(talk.isLive && talk.run == 2)
    for e in resumed.events { signal = talk.take(e) ?? signal }
    #expect(signal == .ended(run: 2))
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft unstar_mail- text(C'est prêt.)")
    #expect(talk.turns.count == 2)
    talk.load(resumed.after)
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft unstar_mail- text(C'est prêt.)")
    #expect(talk.turns.last?.calls.first?.approval?.draftID != 0)
}

/// The run can be over before the app has read what was decided.
@Test func aRunThatIsOverDoesNotGoOn() {
    let asked = Step.named("interrupted"), resumed = Step.named("resumed")
    var talk = WitTalk(asked.after)
    let decided = resumed.after.turns.last!.calls.compactMap(\.approval)
    talk.settle([decided[0]])
    #expect(!talk.isLive, "one still waits")
    for e in resumed.events { talk.take(e) }
    talk.settle(decided)
    #expect(!talk.isLive && talk.run == nil)
    #expect(shape(talk.turns.last).hasPrefix("text(Je prépare.) create_draft unstar_mail-"))
}

/// Opened again while the approvals wait, it goes on from there.
@Test func aConversationThatWaitsGoesOn() {
    var talk = WitTalk(Step.named("interrupted").after)
    #expect(shape(talk.turns.last) == "text(Je prépare.) create_draft? unstar_mail?")
    #expect(!talk.isLive)
    for e in Step.named("resumed").events { talk.take(e) }
    #expect(shape(talk.turns.last).hasSuffix("text(C'est prêt.)"))
    #expect(talk.turns.count == 2)
}

/// The stream broke in the middle of an answer, and the run went on without it.
@Test func aLostStreamIsMadeGood() {
    let step = Step.named("search")
    // It ended meanwhile: what is saved is the answer.
    var talk = WitTalk()
    talk.ask("Quand ?")
    for e in step.events.prefix(5) { talk.take(e) }
    talk.load(step.after)
    #expect(shape(talk.turns.last) == searched)
    #expect(!talk.isLive && talk.turns.count == 1)

    // It is still at work: the engine has saved nothing of it yet.
    talk = WitTalk()
    talk.ask("Quand ?")
    for e in step.events.prefix(5) { talk.take(e) }
    var running = Core.Conversation()
    (running.id, running.activeRunID, running.answering) = (step.after.id, 1, true)
    talk.load(running)
    #expect(talk.isLive && talk.run == 1)
    for e in step.events.dropFirst(5) { talk.take(e) }
    #expect(shape(talk.turns.last) == searched)
    #expect(talk.turns.count == 1)

    // It came to nothing.
    talk = WitTalk()
    talk.ask("Quand ?")
    for e in step.events.prefix(5) { talk.take(e) }
    talk.load(Core.Conversation())
    #expect(!talk.isLive)
    #expect(talk.turns.last?.isStopped == true)
    #expect(talk.turns.last?.question == "Quand ?")
}

/// The engine gives the number of a turn it did not save to the next one.
@Test func aStoppedAnswerStays() {
    let stopped = Step.named("stopped"), failed = Step.named("failed")
    #expect(stopped.events[0].turn == failed.events[0].turn)
    var talk = WitTalk(Step.named("resumed").after)
    talk.ask("Stop ?")
    for e in stopped.events { talk.take(e) }
    #expect(talk.turns.last?.isStopped == true)
    talk.load(stopped.after)
    #expect(talk.turns.count == 3)
    #expect(shape(talk.turns.last) == "text(À moitié)")

    talk.ask("Et là ?")
    for e in failed.events { talk.take(e) }
    #expect(talk.turns.last?.failed == "ai:unauthorized")
    talk.load(failed.after)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Écris à Carol", "Stop ?", "Et là ?"])
    #expect(talk.turns.last?.failed == "ai:unauthorized")

    // Asked again, the one that failed is no more, as in the engine.
    #expect(talk.ask("Et là ?", replacing: talk.turns.last) == nil)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Écris à Carol", "Stop ?", "Et là ?"])
    #expect(talk.turns.last?.failed == "")
}

@Test func askingInPlaceReplacesWhatFollowed() {
    let failed = Step.named("failed"), again = Step.named("again")
    var talk = WitTalk(failed.after)
    let old = talk.turns[1]
    #expect(talk.ask("Écris plutôt à Dan", replacing: old) == old.turn)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Écris plutôt à Dan"])
    for e in again.events { talk.take(e) }
    talk.load(again.after)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Écris plutôt à Dan"])
    #expect(shape(talk.turns.last) == "text(Autrement.)")

    // Refused or stopped, it replaced nothing.
    talk = WitTalk(failed.after)
    talk.ask("Écris plutôt à Dan", replacing: talk.turns[1])
    talk.refuse("run_active")
    #expect(talk.turns.map(\.question) == failed.after.turns.map(\.question))
    #expect(talk.takeReturned()?.failed == "run_active")
    #expect(talk.takeReturned() == nil)
    var mail = Core.Citation()
    mail.messageID = 7
    talk.ask("Écris plutôt à Dan", quoted: [mail], replacing: talk.turns[1])
    talk.take(again.events[0])
    var canceled = again.events.last!
    (canceled.kind, canceled.err) = ("error", Core.Error())
    canceled.err?.code = Core.Code(rawValue: "canceled")
    talk.take(canceled)
    #expect(talk.turns.map(\.question) == failed.after.turns.map(\.question))
    // What was typed is not lost: the field has it back.
    var back = talk.takeReturned()
    #expect(back?.question == "Écris plutôt à Dan")
    #expect(back?.quoted.map(\.messageID) == [7])
    #expect(back?.failed == "")
    #expect(back?.replacing?.id == talk.turns[1].id)

    talk.ask("Écris plutôt à Dan", replacing: talk.turns[1])
    var start = again.events[0], cut = again.events.last!
    (start.runID, cut.runID) = (start.runID + 1, start.runID + 1)
    (cut.kind, cut.err) = ("error", Core.Error())
    cut.err?.code = Core.Code(rawValue: "cut")
    talk.take(start)
    talk.take(cut)
    back = talk.takeReturned()
    #expect(back?.question == "Écris plutôt à Dan")
    #expect(back?.failed == "ai:cut")
}

@Test func aRefusedQuestionStaysWithWhy() {
    var talk = WitTalk(Step.named("search").after)
    talk.ask("Encore ?")
    talk.refuse("ai_not_configured")
    #expect(talk.turns.last?.question == "Encore ?")
    #expect(talk.turns.last?.failed == "ai_not_configured")
    var kept = Step.named("search").after
    var turn = Core.Turn()
    (turn.id, turn.question, turn.failed) = ("failed", "Encore ?", "ai_not_configured")
    kept.turns.append(turn)
    talk.load(kept)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Encore ?"])
}

/// iOS ended the answer: the engine saved nothing of it, until the app keeps the question (WitSession.cut).
@Test func anAnswerThatIOSEndsCanBeAskedAgain() {
    let stopped = Step.named("stopped")
    #expect(!stopped.after.turns.contains { $0.question == "Stop ?" })
    var talk = WitTalk(Step.named("resumed").after)
    talk.ask("Stop ?")
    for e in stopped.events { talk.take(e) }
    talk.load(stopped.after)
    #expect(talk.turns.last?.isStopped == true)
    var kept = stopped.after, turn = Core.Turn()
    (turn.id, turn.question, turn.failed) = ("failed", "Stop ?", "ai:cut")
    kept.turns.append(turn)
    talk.load(kept)
    #expect(talk.turns.map(\.question) == ["Quand ?", "Écris à Carol", "Stop ?"])
    #expect(talk.turns.last?.failed == "ai:cut" && talk.turns.last?.isStopped == false)
}

@Test func anOlderRunSaysNothingNew() {
    var talk = WitTalk(Step.named("resumed").after)
    for e in Step.named("search").events + Step.named("interrupted").events { #expect(talk.take(e) == nil) }
    #expect(talk.turns.count == 2)
    #expect(!talk.isLive)
}

@Test func mailThatIsGoneHasNothingToOpen() {
    var talk = WitTalk(Step.named("search").after)
    let id = talk.mail[1]!.messageID
    talk.lose(id)
    #expect(talk.mail[1]?.gone == true)
}
