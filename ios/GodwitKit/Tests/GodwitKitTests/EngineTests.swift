import Foundation
import Testing
@testable import GodwitKit

/// An engine whose other end is this test: it answers each line by hand.
final class Peer: @unchecked Sendable {
    private let lock = NSLock()
    private var lines: [String] = []
    private(set) var engine: Engine!
    init(_ answer: @escaping @Sendable (String, Int?) -> [String]) {
        engine = Engine { [weak self] data in
            let line = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .newlines)
            guard let self else { return }
            lock.withLock { self.lines.append(line) }
            let id = (try? JSONDecoder().decode([String: JSONValue].self, from: data))?["id"]
            var n: Int?
            if case .int(let v) = id { n = v }
            let out = answer(line, n)
            Task { for l in out { await self.engine.receive(Data((l + "\n").utf8)) } }
        }
    }
    var sent: [String] { lock.withLock { lines } }
}

@Test func callDecodesAndSendsPositionalParams() async throws {
    let p = Peer { _, id in [#"{"jsonrpc":"2.0","id":\#(id!),"result":{"Items":null,"NextCursor":"abc"}}"#] }
    let page = try await p.engine.listThreads(v: Core.View(), cursor: "", limit: 50)
    #expect(page.nextCursor == "abc")
    #expect(page.items.isEmpty)
    #expect(p.sent[0].contains(#""method":"ListThreads""#))
    #expect(p.sent[0].contains(#","",50]"#) || p.sent[0].contains(#"50]"#))
}

@Test func errorsKeepTheirCode() async throws {
    let p = Peer { _, id in [#"{"jsonrpc":"2.0","id":\#(id!),"error":{"code":-32010,"message":"gone","data":{"code":"stale_draft"}}}"#] }
    await #expect(throws: EngineError.self) { try await p.engine.deleteDraft(id: 3) }
    do { try await p.engine.deleteDraft(id: 3) } catch let e as EngineError { #expect(e.is(ErrorCode.staleDraft)) }
}

@Test func streamDeliversEventsThenEnds() async throws {
    let p = Peer { line, id in
        guard let id else { return [] }
        return [#"{"jsonrpc":"2.0","id":\#(id),"result":{"stream":7}}"#,
                #"{"jsonrpc":"2.0","method":"$/stream","params":[7,{"Type":"mail.changed","ThreadIDs":[1,2]}]}"#,
                #"{"jsonrpc":"2.0","method":"$/stream.end","params":[7]}"#]
    }
    var got: [Core.Event] = []
    for try await e in p.engine.subscribe() { got.append(e) }
    #expect(got.map(\.type) == ["mail.changed"])
    #expect(got[0].threadIDs == [1, 2])
}

/// Following Wit gives the conversation, then what comes after it; a refusal is thrown at once.
@Test func followingStartsWithTheConversation() async throws {
    let p = Peer { line, id in
        guard let id else { return [] }
        if line.contains("AskWith") { return [#"{"jsonrpc":"2.0","id":\#(id),"error":{"code":-32000,"message":"busy","data":{"code":"run_active"}}}"#] }
        // The engine may send the first items right behind its answer.
        return [#"{"jsonrpc":"2.0","id":\#(id),"result":{"stream":4}}"#, #"{"jsonrpc":"2.0","method":"$/stream","params":[4,{"Conversation":{"ID":7,"Title":"T"}}]}"#,
                #"{"jsonrpc":"2.0","method":"$/stream","params":[4,{"Event":{"Kind":"start","RunID":9}}]}"#]
    }
    let (conversation, events) = try await p.engine.followWit(id: 7)
    #expect(conversation.title == "T")
    await p.engine.receive(Data((#"{"jsonrpc":"2.0","method":"$/stream","params":[4,{"Event":{"Kind":"text","Text":"a"}}]}"# + "\n").utf8))
    await p.engine.receive(Data((#"{"jsonrpc":"2.0","method":"$/stream.end","params":[4]}"# + "\n").utf8))
    var kinds: [String] = []
    for try await e in events { kinds.append(e.kind) }
    #expect(kinds == ["start", "text"])
    await #expect(throws: EngineError.self) { _ = try await p.engine.startAsk(conversationID: 1, input: "?", quoted: []) }
}

@Test func aConversationThatIsGoneIsAnError() async throws {
    let p = Peer { _, id in id.map { [#"{"jsonrpc":"2.0","id":\#($0),"result":{"stream":4}}"#, #"{"jsonrpc":"2.0","method":"$/stream.end","params":[4]}"#] } ?? [] }
    await #expect(throws: EngineError.self) { _ = try await p.engine.followWit(id: 7) }
}

@Test func aStreamLetGoOfIsCancelled() async throws {
    let p = Peer { _, id in id.map { [#"{"jsonrpc":"2.0","id":\#($0),"result":{"stream":4}}"#, #"{"jsonrpc":"2.0","method":"$/stream","params":[4,{"Conversation":{"ID":7}}]}"#] } ?? [] }
    let (_, events) = try await p.engine.followWit(id: 7)
    let reader = Task { for try await _ in events {} }
    try await Task.sleep(for: .milliseconds(20))
    reader.cancel()
    for _ in 0..<200 where !p.sent.contains(where: { $0.contains("stream.cancel") }) { try await Task.sleep(for: .milliseconds(10)) }
    #expect(p.sent.last?.contains("$/stream.cancel") == true && p.sent.last?.contains("[4]") == true)
}

/// An engine from before the Wit server says so, and that is no failure.
@Test func anEngineWithoutAWitServerHasNone() async throws {
    let p = Peer { _, id in [#"{"jsonrpc":"2.0","id":\#(id!),"error":{"code":-32601,"message":"method not found"}}"#] }
    #expect(try await p.engine.witServer() == nil)
    let q = Peer { _, id in [#"{"jsonrpc":"2.0","id":\#(id!),"result":{"URL":"https://w.example","KeySet":true,"DefaultModel":"a","Models":["a","b"],"Tools":4}}"#] }
    let server = try await q.engine.witServer()
    #expect(server?.models == ["a", "b"] && server?.tools == 4 && server?.keySet == true)
}

@Test func closingFailsWaitingCalls() async throws {
    let p = Peer { _, _ in [] }
    let call = Task { try await p.engine.listAccounts() }
    while p.sent.isEmpty { await Task.yield() }
    await p.engine.receive(nil)
    await #expect(throws: EngineError.closed) { try await call.value }
}

@Test func goTimes() {
    func t(_ s: String) -> GoTime { try! JSONDecoder().decode(GoTime.self, from: Data("\"\(s)\"".utf8)) }
    #expect(t("1970-01-01T00:00:00Z").seconds == 0)
    #expect(t("2026-12-31T18:03:29+01:00").seconds == 1_798_736_609)
    #expect(abs(t("2026-12-31T17:03:29.25Z").seconds - 1_798_736_609.25) < 0.001)
    #expect(GoTime().isZero)
    let now = Date()
    #expect(abs(GoTime(now).seconds - now.timeIntervalSince1970) < 0.01)
}

/// Go reads an empty list or Data as "set it to nothing", so none must be sent.
@Test func emptyValuesAreLeftOut() throws {
    func json(_ v: some Encodable) throws -> String { String(decoding: try JSONEncoder().encode(v), as: UTF8.self) }
    #expect(!(try json(Core.AccountPatch())).contains("IconImage"))
    #expect(!(try json(Core.RuleCondition())).lowercased().contains("\"group\""))
    var patch = Core.AccountPatch()
    patch.iconImage = Data([1, 2, 3])
    #expect(try json(patch).contains(#""IconImage":"AQID""#))
}
