/// Wit's runs, with what the generated calls cannot tell: when they have begun.
extension Engine {
    public typealias WitEvents = AsyncThrowingStream<Core.WitEvent, any Error>

    /// SubscribeConversation, open once this returns.
    public nonisolated func witEvents(id: Int) async throws -> WitEvents { try await opened("SubscribeConversation", [id]) }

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
