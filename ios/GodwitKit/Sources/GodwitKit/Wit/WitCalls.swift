/// Wit's runs, with what the generated calls cannot tell: when they have begun.
extension Engine {
    public typealias WitEvents = AsyncThrowingStream<Core.WitEvent, any Error>

    /// The conversation as it is, and the events of its runs since: none missed,
    /// none twice (core's FollowConversationStream, asked by name as WitServer's calls are).
    public nonisolated func followWit(id: Int) async throws -> (conversation: Core.Conversation, events: WitEvents) {
        let items: AsyncThrowingStream<WitFollow, any Error> = try await opened("FollowConversationStream", [id])
        let (events, out) = WitEvents.makeStream()
        return try await withCheckedThrowingContinuation { first in
            let task = Task {
                var first: CheckedContinuation? = first
                do {
                    for try await item in items {
                        if let event = item.event { out.yield(event) } else if let c = item.conversation { first?.resume(returning: (c, events)); first = nil }
                    }
                    first?.resume(throwing: EngineError.closed)
                    out.finish()
                } catch {
                    first?.resume(throwing: error)
                    out.finish(throwing: error)
                }
            }
            out.onTermination = { _ in task.cancel() }
        }
    }

    /// AskWith, or AskAgain in place of a turn; it throws what the engine
    /// refuses. The run ends when its stream is let go of: read it to the end.
    public nonisolated func startAsk(conversationID: Int, input: String, quoted: [Int], again turn: String? = nil) async throws -> WitEvents {
        if let turn { return try await opened("AskAgain", [conversationID, turn, input, quoted]) }
        return try await opened("AskWith", [conversationID, input, quoted])
    }

    /// AssistWith, AssistSkill and RewriteSelection, in the same way.
    public nonisolated func startAssist(draftID: Int, input: String) async throws -> WitEvents { try await opened("AssistWith", [draftID, input, [Int]()]) }
    public nonisolated func startSkill(draftID: Int, skill: String, options: Core.SkillOptions) async throws -> WitEvents { try await opened("AssistSkill", [draftID, skill, options]) }
    public nonisolated func startRewrite(draftID: Int, selection: Core.Selection, instruction: String) async throws -> WitEvents {
        try await opened("RewriteSelection", [draftID, selection, instruction])
    }
}

/// An item of FollowConversationStream: the conversation first, then each event.
private struct WitFollow: Decodable, Sendable {
    var conversation: Core.Conversation?
    var event: Core.WitEvent?
    enum CodingKeys: String, CodingKey { case conversation = "Conversation", event = "Event" }
}
