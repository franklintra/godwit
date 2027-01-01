import Foundation

/// A call of one of Wit's tools.
public struct WitCall: Hashable, Sendable, Identifiable {
    public enum Phase: Hashable, Sendable {
        case running, done
        /// It waits for the user.
        case waiting
        /// Why, as the engine told the model.
        case failed(String)
        case refused
        /// What it was about changed before the user decided.
        case stale
    }
    /// The engine's, but for a skill's proposal: these all have one.
    public var id: String
    public var name: String
    public var args: JSONValue
    public var output = JSONValue.null
    public var approval: Core.Approval?
    var isOver = false
    var error = ""

    public init(id: String, name: String, args: JSONValue) { (self.id, self.name, self.args) = (id, name, args) }

    public var phase: Phase {
        switch approval?.state {
        case "pending": .waiting
        case "executing": .running
        case "done": .done
        case "failed": .failed(approval?.error ?? "")
        case "rejected": .refused
        case "stale": .stale
        default: !isOver ? .running : error.isEmpty ? .done : .failed(error)
        }
    }
}

public enum WitPart: Hashable, Sendable {
    case text(WitText)
    case thought(String)
    case call(WitCall)
}

/// A question and its answer, its parts in the order they came.
public struct WitTurn: Hashable, Sendable, Identifiable {
    /// Its own, the same from the moment it is asked to the end.
    public let id: Int
    /// The engine's, for AskAgain; "" until a run names it.
    public internal(set) var turn = ""
    public internal(set) var question = ""
    /// A skill run on the draft, in place of a question.
    public internal(set) var command: Core.Command?
    public internal(set) var quoted: [Core.Citation] = []
    public internal(set) var parts: [WitPart] = []
    /// The mail that its runs showed the model.
    public internal(set) var shown: [Core.Cited] = []
    var runs: Set<Int> = []
    public internal(set) var elapsed: Duration = .zero
    public internal(set) var masked = 0
    public internal(set) var warned = 0
    public internal(set) var canAskAgain = false
    /// Why there is no answer, or not all of it, for WitWords.failure: "ai:" and a
    /// code of ai.Code, maybe with the server's own, or a code of ErrorCode; "" for no failure.
    public internal(set) var failed = ""
    public internal(set) var isStopped = false
    /// A run works on it now.
    public internal(set) var isLive = false

    public var calls: [WitCall] { parts.compactMap { if case .call(let c) = $0 { c } else { nil } } }
    public var waiting: [Core.Approval] { calls.compactMap(\.approval).filter { $0.state == "pending" } }
    /// Its text, as copying it gives.
    public var text: String { parts.compactMap { if case .text(let t) = $0 { t.plain } else { nil } }.joined(separator: "\n\n") }
    /// The mail its text cites, each once.
    public var cited: [Core.Cited] {
        let numbers = parts.reduce(into: Set<Int>()) { if case .text(let t) = $1 { $0.formUnion(t.cited) } }
        return shown.filter { numbers.contains($0.n) }
    }
}

/// A conversation as it shows: what the engine has saved of it, and the events
/// of its runs since. Loading and following are the session's; this says what
/// they come to, and never shows an event twice.
public struct WitTalk: Hashable, Sendable {
    public enum Signal: Hashable, Sendable {
        /// The run is over: its saved history is there to read.
        case ended(run: Int)
        /// It waits for the user.
        case waits(run: Int)
    }

    public private(set) var conversation = 0
    public private(set) var title = ""
    public private(set) var model = ""
    public private(set) var effort = ""
    public private(set) var turns: [WitTurn] = []
    /// The run at work, for Stop; nil when none is, or while it starts.
    public private(set) var run: Int?
    /// Each mail shown to the model by its number.
    public private(set) var mail: [Int: Core.Cited] = [:]
    /// How full the model's memory of the conversation is, from 0 to 1.
    public private(set) var memory = 0.0

    private var nextID = 0
    private var filter = WitFilter()
    /// The runs that ended: nothing more comes of them.
    private var over: Set<Int> = []
    /// What asking in place took off, back if it comes to nothing.
    private var shelved: [WitTurn]?

    public init() {}
    public init(_ c: Core.Conversation) { load(c) }

    public var isLive: Bool { turns.last?.isLive == true }
    public var waiting: [Core.Approval] { turns.last?.waiting ?? [] }

    // MARK: What is saved

    /// Takes the conversation as read. since: the events that came while it was
    /// read, from a subscription opened before.
    public mutating func load(_ c: Core.Conversation, since events: [Core.WitEvent] = []) {
        (conversation, title, model, effort) = (c.id, c.title, c.model, c.effort)
        memory = min(1, max(0, c.historyUse))
        filter = WitFilter(c, events)
        // The runs tell a turn: the engine gives the number of one it did not save to the next.
        func own(_ t: Core.Turn) -> WitTurn? { turns.last { !$0.runs.isDisjoint(with: t.runs) || t.runs.isEmpty && !t.id.isEmpty && $0.turn == t.id } }
        var read = c.turns, last = turns.last
        let saved = Set(read.flatMap(\.runs))
        if let now = last, now.isLive, let run = now.runs.max(), c.activeRunID != run {
            // It ended unseen.
            last?.isLive = false
            last?.isStopped = !saved.contains(run)
            turns[turns.count - 1] = last!
        }
        // The engine kept a question with why it has no answer; what came of one is here.
        if let failed = read.last, failed.id == "failed", let now = last, !now.isLive, now.question == failed.question, saved.isDisjoint(with: now.runs) {
            read.removeLast()
            (turns[turns.count - 1].failed, turns[turns.count - 1].isStopped) = (failed.failed, false)
        }
        // A question on its way in place of others: they are only put aside.
        if let first = shelved?.first { if last?.isLive == true { read = Array(read.prefix { $0.id != first.turn }) } else { shelved = nil } }
        // At work on what comes after the saved part: what is here is newer.
        let isAhead = last?.isLive == true && !c.awaiting
        var merged: [WitTurn] = []
        for t in read {
            if isAhead, let mine = own(t), mine.id == last?.id { merged.append(mine) } else { merged.append(turn(of: t, id: own(t)?.id)) }
        }
        // What the engine did not save, where it was asked.
        for (i, mine) in turns.enumerated() where !merged.contains(where: { $0.id == mine.id }) && (mine.isLive || mine.isStopped || !mine.failed.isEmpty) && mine.turn != "failed" {
            let before = turns[..<i].last { t in merged.contains { $0.id == t.id } }
            merged.insert(mine, at: before.flatMap { b in merged.firstIndex { $0.id == b.id } }.map { $0 + 1 } ?? (i == 0 ? 0 : merged.count))
        }
        turns = merged
        if c.activeRunID != 0, !c.awaiting, let i = turns.lastIndex(where: { $0.runs.contains(c.activeRunID) }) { turns[i].isLive = true }
        run = turns.last?.isLive == true && c.activeRunID != 0 && !c.awaiting ? c.activeRunID : nil
        number()
        for event in events { take(event) }
    }

    private mutating func turn(of t: Core.Turn, id: Int?) -> WitTurn {
        var out = WitTurn(id: id ?? newID())
        (out.turn, out.question, out.command, out.quoted) = (t.id, t.question, t.command, t.quoted)
        (out.shown, out.masked, out.warned, out.canAskAgain, out.failed) = (t.cited, t.masked, t.warned, t.canAskAgain, t.failed)
        out.elapsed = .nanoseconds(t.elapsed)
        out.runs = Set(t.runs)
        for step in t.steps {
            switch step.kind {
            case "reasoning": out.parts.append(.thought(step.text))
            // A command's text is the draft it proposed, not an answer.
            case "text": if t.command == nil { out.parts.append(.text(WitText(step.text))) }
            default:
                guard t.calls.indices.contains(step.call) else { continue }
                let c = t.calls[step.call]
                var call = WitCall(id: c.id, name: c.name, args: c.args)
                if let r = c.result { (call.isOver, call.output, call.error) = (true, r.output, r.error) }
                call.approval = c.approval
                // A run cut short leaves a call with no result: it is not at work any more.
                if c.result == nil, c.approval == nil { call.isOver = true }
                out.parts.append(.call(call))
            }
        }
        for a in t.approvals { out.parts.append(.call(Self.call(for: a))) }
        return out
    }

    private mutating func newID() -> Int { nextID += 1; return nextID }

    // MARK: Asking

    /// Shows a question before the engine has it, in place of the turn replaced.
    /// It returns what AskAgain takes: nil for a turn that the engine did not save, which just goes.
    @discardableResult
    public mutating func ask(_ question: String, quoted: [Core.Citation] = [], command: Core.Command? = nil, replacing: WitTurn? = nil) -> String? {
        shelved = nil
        var again: String?
        if let replacing, let at = turns.firstIndex(where: { $0.id == replacing.id }) {
            if replacing.canAskAgain {
                shelved = Array(turns[at...])
                again = replacing.turn
                turns.removeSubrange(at...)
            } else { turns.remove(at: at) }
        }
        // The next run drops a question that was never answered (FailQuestion).
        if let last = turns.last, last.turn == "failed" || !last.failed.isEmpty && last.parts.isEmpty { turns.removeLast() }
        // Asking ends what waited.
        for i in turns.indices { turns[i].refuseWaiting() }
        var new = WitTurn(id: newID())
        (new.question, new.quoted, new.command, new.isLive) = (question, quoted, command, true)
        turns.append(new)
        run = nil
        return again
    }

    /// The engine refused the question: it goes, and what it replaced is back.
    /// Without a turn to put back, it stays with why, as the engine keeps it.
    public mutating func refuse(_ reason: String) {
        guard let last = turns.indices.last, turns[last].isLive else { return }
        if shelved != nil { unshelve() } else {
            turns[last].isLive = false
            turns[last].failed = reason
        }
        run = nil
    }

    private mutating func unshelve() {
        guard let back = shelved else { return }
        turns.removeLast()
        turns += back
        shelved = nil
    }

    // MARK: Events

    @discardableResult
    public mutating func take(_ event: Core.WitEvent) -> Signal? {
        guard filter.keeps(event) else { return nil }
        let at = index(for: event)
        turns[at].runs.insert(event.runID)
        if event.kind != "text" { turns[at].closeText() }
        if !event.citations.isEmpty { cite(event, at) }
        switch event.kind {
        case "start":
            (turns[at].isLive, turns[at].isStopped, turns[at].failed) = (true, false, "")
            run = event.runID
        case "text":
            go(on: event, at)
            if case .text(var text)? = turns[at].parts.last, text.isOpen {
                // Out of the array while it grows, or each word would copy the answer.
                turns[at].parts.removeLast()
                text.append(event.text)
                turns[at].parts.append(.text(text))
            } else if !event.text.isEmpty, turns[at].command == nil {
                var text = WitText()
                text.append(event.text)
                turns[at].parts.append(.text(text))
            }
        case "reasoning":
            go(on: event, at)
            if case .thought(var thought)? = turns[at].parts.last {
                turns[at].parts.removeLast()
                thought += event.text
                turns[at].parts.append(.thought(thought))
            } else if !event.text.isEmpty { turns[at].parts.append(.thought(event.text)) }
        case "tool_call":
            go(on: event, at)
            if let c = event.call, !turns[at].calls.contains(where: { $0.id == c.id && $0.phase == .running }) {
                turns[at].parts.append(.call(WitCall(id: c.id, name: c.name, args: c.args)))
            }
        case "tool_result":
            go(on: event, at)
            if let r = event.result { turns[at].change(r.callID) { ($0.isOver, $0.output, $0.error) = (true, r.output, r.error) } }
        case "interrupted":
            for c in event.interrupts where !turns[at].calls.contains(where: { $0.id == c.id }) && !event.approvals.contains(where: { $0.callID == c.id }) {
                turns[at].parts.append(.call(WitCall(id: c.id, name: c.name, args: c.args)))
            }
            settle(event.approvals, at)
            guard event.ends else { return nil } // all decided at once: the run goes on
            turns[at].isLive = false
            run = nil
            return .waits(run: event.runID)
        case "done", "error":
            turns[at].isLive = false
            if event.kind == "error" {
                let code = event.err?.code.rawValue ?? "", detail = event.err?.detail ?? ""
                turns[at].isStopped = code == "canceled"
                // As the engine keeps it (core's failReason).
                if code != "canceled" { turns[at].failed = "ai:" + code + (detail.hasPrefix("wit_") ? ":" + detail : "") }
            }
            for i in turns[at].parts.indices {
                if case .call(var c) = turns[at].parts[i], c.phase == .running { c.isOver = true; turns[at].parts[i] = .call(c) }
            }
            run = nil
            over.insert(event.runID)
            // Asked in place, stopped or failed: it replaced nothing.
            if event.kind == "error", shelved != nil { unshelve() } else { shelved = nil }
            return .ended(run: event.runID)
        default: break
        }
        return nil
    }

    /// The turn an event is of; the question on its way takes the name of its run's.
    private mutating func index(for event: Core.WitEvent) -> Int {
        if let i = turns.lastIndex(where: { $0.runs.contains(event.runID) }) { return i }
        if let last = turns.indices.last, turns[last].turn.isEmpty, turns[last].isLive {
            turns[last].turn = event.turn
            return last
        }
        if !event.turn.isEmpty, let i = turns.lastIndex(where: { $0.turn == event.turn }) { return i }
        // A run that began elsewhere, or before this was followed.
        var new = WitTurn(id: newID())
        (new.turn, new.isLive) = (event.turn, true)
        turns.append(new)
        return turns.count - 1
    }

    /// The run is at work, also one that goes on after a decision.
    private mutating func go(on event: Core.WitEvent, _ at: Int) {
        if !turns[at].isLive { turns[at].isLive = true }
        if run != event.runID { run = event.runID }
    }

    private mutating func cite(_ event: Core.WitEvent, _ at: Int) {
        for c in event.citations {
            if let i = turns[at].shown.firstIndex(where: { $0.messageID == c.messageID }) {
                if !c.callID.isEmpty, !turns[at].shown[i].callIDs.contains(c.callID) { turns[at].shown[i].callIDs.append(c.callID) }
                turns[at].shown[i].suspect = turns[at].shown[i].suspect || c.suspect
                if turns[at].shown[i].quote.isEmpty { turns[at].shown[i].quote = c.quote }
            } else { turns[at].shown.append(Core.Cited(c)) }
        }
        number()
    }

    /// Takes the approvals as they are now: decided here, elsewhere, or new.
    public mutating func settle(_ approvals: [Core.Approval]) {
        let waited = turns.last.flatMap { $0.waiting.last?.runID }
        for a in approvals {
            if let at = turns.lastIndex(where: { $0.runs.contains(a.runID) || $0.calls.contains { $0.approval?.id == a.id } }) { settle([a], at) }
        }
        // The last word given, the run goes on: its next event can take a while.
        if let waited, !over.contains(waited), let last = turns.indices.last, turns[last].waiting.isEmpty { (turns[last].isLive, run) = (true, waited) }
    }

    private mutating func settle(_ approvals: [Core.Approval], _ at: Int) {
        for a in approvals {
            if let i = turns[at].parts.lastIndex(where: { if case .call(let c) = $0 { c.approval?.id == a.id || c.approval == nil && c.id == a.callID } else { false } }),
               case .call(var c) = turns[at].parts[i] {
                c.approval = a
                turns[at].parts[i] = .call(c)
            } else { turns[at].parts.append(.call(Self.call(for: a))) }
        }
    }

    private static func call(for a: Core.Approval) -> WitCall {
        var call = WitCall(id: "\(a.callID)-\(a.id)", name: a.tool, args: a.args)
        call.approval = a
        return call
    }

    /// A mail found deleted since.
    public mutating func lose(_ message: Int) {
        for i in turns.indices { for j in turns[i].shown.indices where turns[i].shown[j].messageID == message { turns[i].shown[j].gone = true } }
        number()
    }

    public mutating func choose(model: String, effort: String) { (self.model, self.effort) = (model, effort) }

    private mutating func number() {
        mail = [:]
        for c in turns.flatMap(\.shown) {
            guard var had = mail[c.n] else { mail[c.n] = c; continue }
            had.suspect = had.suspect || c.suspect
            had.gone = had.gone || c.gone
            if had.quote.isEmpty { had.quote = c.quote }
            mail[c.n] = had
        }
    }
}

extension WitTurn {
    fileprivate mutating func closeText() {
        guard case .text(var text)? = parts.last, text.isOpen else { return }
        text.close()
        parts[parts.count - 1] = .text(text)
    }

    /// The newest call of this number: a service may use one again.
    fileprivate mutating func change(_ id: String, _ edit: (inout WitCall) -> Void) {
        guard let i = parts.lastIndex(where: { if case .call(let c) = $0 { c.id == id } else { false } }), case .call(var c) = parts[i] else { return }
        edit(&c)
        parts[i] = .call(c)
    }

    fileprivate mutating func refuseWaiting() {
        for i in parts.indices {
            if case .call(var c) = parts[i], c.approval?.state == "pending" { c.approval?.state = "rejected"; parts[i] = .call(c) }
        }
    }
}

extension Core.Cited {
    public init(_ c: Core.Citation) {
        self.init()
        (n, messageID, subject, from, date) = (c.n, c.messageID, c.subject, c.from, c.date)
        (suspect, quote, snippet, gone) = (c.suspect, c.quote, c.snippet, c.gone)
        if c.callID.isEmpty { inContext = c.source != "quote" } else { callIDs = [c.callID] }
    }
}

/// Which events of a subscription are news, beside the conversation as read: a
/// run whose history was read tells nothing more, and one that waits for the
/// user only what comes after its question (webui's followConversation).
struct WitFilter: Hashable, Sendable {
    private var read: Set<Int> = []
    private var active = 0
    private var isAwaiting = false
    /// The approvals as read, each with its form: one asked again has another.
    private var forms: [Int: JSONValue] = [:]
    /// What the run sent up to its question is in what was read: to pass over.
    private var skips = 0
    private var waitsForInterrupt = false

    init() {}

    init(_ c: Core.Conversation, _ buffer: [Core.WitEvent]) {
        (active, isAwaiting) = (c.activeRunID, c.awaiting)
        for t in c.turns {
            read.formUnion(t.runs)
            for a in t.calls.compactMap(\.approval) + t.approvals { forms[a.id] = a.form }
        }
        guard active != 0 else { return }
        let own = buffer.filter { $0.runID == active }
        skips = (own.lastIndex { $0.kind == "interrupted" && (isKnown($0) || c.awaiting && !isAskedAgain($0)) }).map { $0 + 1 } ?? 0
        waitsForInterrupt = c.awaiting && skips == 0 && own.contains { $0.kind == "start" }
    }

    private func isKnown(_ e: Core.WitEvent) -> Bool { e.approvals.first.map { forms[$0.id] == $0.form } ?? false }
    private func isAskedAgain(_ e: Core.WitEvent) -> Bool { e.approvals.first.map { a in forms[a.id].map { $0 != a.form } ?? false } ?? false }

    mutating func keeps(_ e: Core.WitEvent) -> Bool {
        guard e.runID == active, active != 0 else {
            // A run that is over, and was read, or an older one.
            return !read.contains(e.runID) && e.runID > active
        }
        if skips > 0 { skips -= 1; return false }
        guard isAwaiting else { return true }
        if waitsForInterrupt {
            if e.kind == "interrupted" { waitsForInterrupt = false }
            return false
        }
        if e.kind == "start" { waitsForInterrupt = true; return false }
        return !(e.kind == "interrupted" && isKnown(e))
    }
}
