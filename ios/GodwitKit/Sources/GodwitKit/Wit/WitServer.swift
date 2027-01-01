/// Where Wit's models and context tools answer (docs/ios.md, ADR 0077): the one
/// place that names the engine's calls for it. They are core's GetWitServer,
/// SetWitServer and CheckWitServer, asked by name, so that this builds with an
/// engine that does not have them yet.
public struct WitServer: Codable, Hashable, Sendable {
    public var url = ""
    public var key = ""
    /// A key is in the keychain.
    public var keySet = false
    public var defaultModel = ""
    public var smallModel = ""
    public var models: [String] = []
    public init() {}

    enum CodingKeys: String, CodingKey { case url = "URL", key = "Key", keySet = "KeySet", defaultModel = "DefaultModel", smallModel = "SmallModel", models = "Models" }
    public init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        key = try c.decodeIfPresent(String.self, forKey: .key) ?? ""
        keySet = try c.decodeIfPresent(Bool.self, forKey: .keySet) ?? false
        defaultModel = try c.decodeIfPresent(String.self, forKey: .defaultModel) ?? ""
        smallModel = try c.decodeIfPresent(String.self, forKey: .smallModel) ?? ""
        models = try c.decodeIfPresent([String].self, forKey: .models) ?? []
    }
}

extension Engine {
    /// An engine without these calls has no server: nil, not a failure.
    public nonisolated func witServer() async throws -> WitServer? {
        do { return try await call("GetWitServer", [], zero: WitServer()) } catch let e as EngineError where e.isUnknownCall { return nil }
    }
    public nonisolated func setWitServer(_ server: WitServer) async throws { try await send("SetWitServer", [server]) }
    /// Asks the server whether it answers, with the key it has; throws why not.
    public nonisolated func checkWitServer() async throws { try await send("CheckWitServer", []) }
}

extension EngineError {
    /// JSON-RPC's "method not found".
    public var isUnknownCall: Bool { number == -32601 }
}
