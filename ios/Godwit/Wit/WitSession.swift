import GodwitKit
import SwiftUI

/// One conversation with Wit: what it shows, what is typed, and its runs. The
/// calls follow the desktop's (webui/witpage.go): follow the conversation, then ask.
@MainActor @Observable
final class WitSession {
    private(set) var talk = WitTalk()
    /// The engine's number; nil until the first question.
    private(set) var id: Int?
    /// The mail thread it is about.
    private(set) var thread: Int?

    // What the field holds.
    var draft = ""
    var quoted: [Core.Citation] = []
    /// The question that the next one takes the place of.
    private(set) var editing: WitTurn?

    private(set) var problem: String?
    /// The approvals under way, so that their buttons wait.
    private(set) var deciding: Set<Int> = []

    /// Chosen before the conversation exists.
    @ObservationIgnored private var choice: (model: String, effort: String)?
    /// The mail that came by itself, as the reader showed it: the next one takes its place.
    @ObservationIgnored private(set) var attached: Int?
    /// The reading under way: whoever asks for one meanwhile waits for it.
    @ObservationIgnored private var reading: Task<Void, Never>?
    @ObservationIgnored private var following: Task<Void, Never>?
    @ObservationIgnored private var isFollowed = false
    /// Events that came since the view was last brought up to date.
    @ObservationIgnored private var inbox: [Core.WitEvent] = []
    @ObservationIgnored private var flushing: Task<Void, Never>?
    @ObservationIgnored private var starting: Task<Void, Never>?
    @ObservationIgnored private var wantsStop = false
    @ObservationIgnored private var failures = 0
    /// Told once a run is over, or waits.
    @ObservationIgnored var onSignal: ((WitTalk.Signal) -> Void)?

    static let maxQuoted = 10
    private var engine: Engine { AppModel.shared.engine }
    private var isDemo: Bool { Wit.shared.isDemo }

    /// It writes a draft: it has no page of its own.
    @ObservationIgnored private(set) var isWriting = false

    init(id: Int? = nil, thread: Int? = nil) { (self.id, self.thread) = (id, thread) }
    deinit { following?.cancel() }

    var isNew: Bool { id == nil && talk.turns.isEmpty }
    var title: String { talk.title.isEmpty ? talk.turns.first?.question ?? "Nouvelle conversation" : talk.title }
    var canSend: Bool { !talk.isLive && !draft.allSatisfy(\.isWhitespace) }
    var model: String { choice?.model ?? talk.model }
    var effort: String { choice?.effort ?? talk.effort }

    // MARK: Reading

    /// Once its view shows. A conversation already followed is as it should be.
    func open() async {
        guard id != nil, !isFollowed, !isDemo else { return }
        await follow()
    }

    /// Reads the conversation, and takes the events of its runs from then on.
    private func follow() async {
        // A task of its own: the view that asked can go away in the middle.
        let task = reading ?? Task { await followNow(); reading = nil }
        reading = task
        await task.value
    }

    private func followNow() async {
        guard let id else { return }
        following?.cancel()
        problem = nil
        do {
            let (conversation, events) = try await engine.followWit(id: id)
            flush()
            talk.load(conversation)
            (isFollowed, failures) = (true, 0)
            following = Task { [weak self] in
                do { for try await event in events { self?.came(event) } } catch {}
                if !Task.isCancelled { self?.lost() }
            }
        } catch {
            isFollowed = false
            if (error as? EngineError)?.message.hasSuffix("not found") == true { Wit.shared.forget(id) } else if talk.turns.isEmpty { problem = WitWords.sentence(error) }
        }
    }

    /// The stream ended by itself: what is saved says how far the answer is.
    private func lost() {
        isFollowed = false
        failures += 1
        guard failures < 6 else { return }
        Task {
            try? await Task.sleep(for: .seconds(failures))
            if !isFollowed { await follow() }
        }
    }

    func retryOpening() { Task { await follow() } }

    /// Reads it again: after a run, and after events were lost.
    func reload() async {
        await starting?.value
        guard let id, isFollowed, let c = try? await engine.getConversation(id: id) else { return }
        // At work again meanwhile: the read is older than what shows, and the end reads once more.
        guard starting == nil, !talk.isLive else { return }
        talk.load(c)
    }

    private func came(_ event: Core.WitEvent) {
        inbox.append(event)
        guard flushing == nil else { return }
        // Words come faster than anyone reads: the view follows 20 times a second.
        flushing = Task {
            if event.kind == "text" || event.kind == "reasoning" { try? await Task.sleep(for: .milliseconds(50)) }
            flushing = nil
            flush()
        }
    }

    private func flush() {
        guard !inbox.isEmpty else { return }
        var now = talk, signal: WitTalk.Signal?
        for event in inbox { signal = now.take(event) ?? signal }
        inbox = []
        talk = now
        WitAway.shared.progressed(self)
        if wantsStop, let run = talk.run { stop(run) }
        guard let signal else { return }
        putBack()
        WitAway.shared.ended(self, signal)
        onSignal?(signal)
        Task { await reload() }
    }

    // MARK: Asking

    /// Sends what the field holds.
    func send() {
        guard canSend else { return }
        let (question, mail, over) = (draft.trimmingCharacters(in: .whitespacesAndNewlines), quoted, editing)
        (draft, quoted, editing, attached) = ("", [], nil, nil)
        ask(question, quoted: mail, replacing: over)
    }

    func ask(_ question: String, quoted mail: [Core.Citation] = [], replacing: WitTurn? = nil) {
        guard !talk.isLive, starting == nil else { return }
        let again = talk.ask(question, quoted: mail, replacing: replacing)
        wantsStop = false
        guard !isDemo else { return }
        WitAway.shared.began(self)
        starting = Task {
            do { try await start(question, mail, again) } catch {
                // Nothing typed is lost: the engine keeps the question with why, and so does the view.
                let why = WitWords.reason(error)
                if again == nil, let id, (error as? EngineError)?.is(ErrorCode.runActive) != true {
                    try? await engine.failQuestion(conv: id, question: question, quoted: mail.map(\.messageID), reason: why)
                }
                talk.refuse(why)
                putBack()
                WitAway.shared.gaveUp(self)
            }
            starting = nil
        }
    }

    /// A question asked in place of another that came to nothing goes back to
    /// the field, still an edit, unless something was typed since.
    private func putBack() {
        guard let back = talk.takeReturned() else { return }
        if !back.failed.isEmpty { AppModel.shared.actions.failure = WitWords.failure(back.failed) }
        if draft.isEmpty { (draft, quoted, editing, attached) = (back.question, back.quoted, back.replacing, nil) }
    }

    private func start(_ question: String, _ mail: [Core.Citation], _ again: String?) async throws {
        if id == nil {
            id = try await engine.newConversation(kind: "ask", draftID: 0).id
            remember()
        }
        guard let id else { return }
        if !isFollowed { await follow() }
        // Without the events the answer would never show.
        guard isFollowed else { throw EngineError.closed }
        if let choice {
            try await engine.setConversationModel(id: id, ref: choice.model, effort: choice.effort)
            talk.choose(model: choice.model, effort: choice.effort)
            self.choice = nil
        }
        // One deleted since would make the engine refuse the whole question.
        var there: [Int] = []
        for m in mail.map(\.messageID) where (try? await engine.messageExists(id: m)) != false { there.append(m) }
        let run = try await engine.startAsk(conversationID: id, input: question, quoted: there, again: again)
        // The subscription shows the same events, but a run ends with the stream of who asked.
        Task { do { for try await _ in run {} } catch {} }
    }

    /// A run on a draft (WitWriter). begin starts it; its conversation is followed
    /// before, or is the run's own when this has none yet: its stream then tells all.
    func work(_ question: String, command: Core.Command? = nil, _ begin: () async throws -> Engine.WitEvents?) async throws {
        guard !talk.isLive else { return }
        if id != nil, !isFollowed {
            await follow()
            guard isFollowed else { throw EngineError.closed }
        }
        talk.ask(question, command: command)
        (wantsStop, isWriting) = (false, true)
        WitAway.shared.began(self)
        do {
            guard let run = try await begin() else { throw EngineError(code: ErrorCode.staleDraft, message: "not saved") }
            let isOwn = id == nil
            Task {
                do {
                    for try await event in run where isOwn {
                        if id == nil { id = event.conversationID }
                        came(event)
                    }
                } catch {}
            }
        } catch {
            talk.refuse(WitWords.reason(error))
            WitAway.shared.gaveUp(self)
            throw error
        }
    }

    /// Asks the same again, in the place of an answer, or after one that failed.
    func retry(_ turn: WitTurn) { ask(turn.question, quoted: turn.quoted.filter { !$0.gone }, replacing: turn) }

    func edit(_ turn: WitTurn) { (editing, draft, quoted, attached) = (turn, turn.question, turn.quoted.filter { !$0.gone }, nil) }
    func stopEditing() { (editing, draft, quoted) = (nil, "", []) }

    func stop() {
        guard talk.isLive else { return }
        // A run that is still starting has no number yet: it stops once it has.
        if let run = talk.run { stop(run) } else { wantsStop = true }
    }

    /// iOS ends the answer while the app is away. The engine keeps no question that
    /// was stopped, and iOS may end the app next: it is kept as one cut short, to ask again.
    func cut() async {
        guard talk.isLive else { return }
        stop()
        for _ in 0..<60 where talk.isLive { try? await Task.sleep(for: .milliseconds(50)) }
        await reload()
        // One that went on after an approval is saved, and is not stopped any more.
        guard !isWriting, !isDemo, !talk.isLive, let id, let turn = talk.turns.last, turn.isStopped else { return }
        try? await engine.failQuestion(conv: id, question: turn.question, quoted: turn.quoted.map(\.messageID), reason: "ai:cut")
        await reload()
    }

    private func stop(_ run: Int) {
        wantsStop = false
        Task { do { try await engine.cancelRun(runID: run) } catch { AppModel.shared.actions.failure = WitWords.sentence(error) } }
    }

    func choose(model: String? = nil, effort: String? = nil) {
        let now = (model: model ?? self.model, effort: effort ?? self.effort)
        choice = now
        talk.choose(model: now.model, effort: now.effort) // shown at once; the next question sets it
    }

    // MARK: Mail

    /// The mail on screen joins the next question, once per conversation.
    func attach(_ mail: Core.Citation, thread: Int) {
        if isNew { self.thread = thread }
        if let attached, attached != mail.messageID { quoted.removeAll { $0.messageID == attached } }
        guard editing == nil, !talk.turns.contains(where: { $0.quoted.contains { $0.messageID == mail.messageID } }) else { attached = nil; return }
        quote(mail)
        attached = mail.messageID
    }

    func quote(_ mail: Core.Citation) {
        if quoted.count < Self.maxQuoted, !quoted.contains(where: { $0.messageID == mail.messageID }) { quoted.append(mail) }
    }

    func unquote(_ mail: Core.Citation) { quoted.removeAll { $0.messageID == mail.messageID } }

    /// The thread of a mail to open; nil once the mail is gone, which the view then says.
    func thread(of message: Int) async -> Int? {
        if isDemo { return nil }
        if (try? await engine.messageExists(id: message)) == true, let text = try? await engine.getMessageText(id: message) { return text.threadID }
        talk.lose(message)
        AppModel.shared.actions.failure = "Cet e-mail n'est plus là."
        return nil
    }

    // MARK: Deciding

    enum Decision { case accept, refuse, acceptForConversation, acceptEdited(JSONValue), answer(round: Int, [[String]]) }

    func decide(_ a: Core.Approval, _ decision: Decision) async {
        guard !isDemo, deciding.insert(a.id).inserted else { return }
        defer { deciding.remove(a.id) }
        do {
            switch decision {
            case .accept: try await engine.resolveApproval(id: a.id, accept: true)
            case .refuse: try await engine.resolveApproval(id: a.id, accept: false)
            case .acceptForConversation: try await engine.resolveApprovalForConversation(id: a.id)
            case .acceptEdited(let args): try await engine.resolveApprovalWithArgs(id: a.id, accept: true, args: args)
            case .answer(let round, let answers): try await engine.answerQuestion(id: a.id, round: round, answers: answers)
            }
        } catch { AppModel.shared.actions.failure = WitWords.sentence(error) }
        // The engine tells no event of what was decided, only what the model says next.
        await settle()
    }

    /// Takes the approvals as they are now, decided here or on a notification.
    func settle() async {
        guard let id, !isDemo, let all = try? await engine.listApprovals(conversationID: id) else { return }
        talk.settle(all)
    }

    #if DEBUG
    convenience init(demo c: Core.Conversation, draft: String = "", quoted: [Core.Citation] = [], events: [Core.WitEvent] = []) {
        self.init(id: c.id)
        talk = WitTalk(c)
        for e in events { talk.take(e) }
        (self.draft, self.quoted, isFollowed) = (draft, quoted, true)
    }
    #endif
}
