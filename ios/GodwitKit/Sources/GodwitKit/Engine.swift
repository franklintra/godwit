import Foundation

/// An error the engine answered.
public struct EngineError: LocalizedError, Sendable, Hashable {
    /// The JSON-RPC code.
    public var number: Int
    /// The stable code (ErrorCode), or "" for none.
    public var code: String
    /// The code of the sentinel a typed error also is.
    public var cause: String
    public var message: String
    public var detail: JSONValue

    public init(number: Int = 0, code: String = "", cause: String = "", message: String, detail: JSONValue = .null) {
        (self.number, self.code, self.cause, self.message, self.detail) = (number, code, cause, message, detail)
    }

    public var errorDescription: String? { message }
    public func `is`(_ code: String) -> Bool { self.code == code || cause == code }

    /// The connection to the engine ended: it was stopped, or it broke.
    public static let closed = EngineError(code: "closed", message: "The engine is not running.")
}

/// The engine's Local API under the ui role, over any transport that carries
/// lines. Its calls are in Generated/Service.swift.
public actor Engine {
    public typealias Send = @Sendable (Data) -> Void

    private let write: Send
    private var nextID = 0
    private var calls: [Int: CheckedContinuation<Data, any Error>] = [:]
    private var streams: [Int: @Sendable (Result<Data, any Error>?) -> Void] = [:]
    private var pending = Data()
    private var isClosed = false

    /// write sends whole lines, in the order it is called.
    public init(write: @escaping Send) { self.write = write }

    /// The first call: token is the engine's.
    public func hello(token: String, client: String = "godwit-ios") async throws {
        _ = try await request("hello", [token, "ui", client])
    }

    // MARK: Calls

    nonisolated func send(_ method: String, _ args: [any Encodable & Sendable]) async throws {
        _ = try await request(method, args)
    }

    nonisolated func call<T: Decodable & Sendable>(_ method: String, _ args: [any Encodable & Sendable], zero: T) async throws -> T {
        let line = try await request(method, args)
        return try JSONDecoder().decode(Answer<T>.self, from: line).result ?? zero
    }

    nonisolated func results(_ method: String, _ args: [any Encodable & Sendable]) async throws -> Results {
        let line = try await request(method, args)
        return Results(values: try JSONDecoder().decode(Answer<[JSONValue]>.self, from: line).result ?? [])
    }

    /// A stream ends when the engine ends it, and stops when its reader does.
    nonisolated func stream<T: Decodable & Sendable>(_ method: String, _ args: [any Encodable & Sendable]) -> AsyncThrowingStream<T, any Error> {
        AsyncThrowingStream { out in
            let task = Task {
                do {
                    let line = try await request(method, args)
                    guard let id = try JSONDecoder().decode(Answer<StreamID>.self, from: line).result?.stream else {
                        throw EngineError(message: "\(method) answered no stream")
                    }
                    await open(id) { event in
                        switch event {
                        case .success(let line):
                            do { out.yield(try JSONDecoder().decode(Event<T>.self, from: line).value) } catch { out.finish(throwing: error) }
                        case .failure(let error): out.finish(throwing: error)
                        case nil: out.finish()
                        }
                    }
                    if Task.isCancelled { await cancelStream(id) }
                    out.onTermination = { why in
                        if case .cancelled = why { Task { await self.cancelStream(id) } }
                    }
                } catch { out.finish(throwing: error) }
            }
            out.onTermination = { why in if case .cancelled = why { task.cancel() } }
        }
    }

    /// A stream that is open once this returns: nothing the engine says after it
    /// is missed, and a refusal is thrown here.
    nonisolated func opened<T: Decodable & Sendable>(_ method: String, _ args: [any Encodable & Sendable]) async throws -> AsyncThrowingStream<T, any Error> {
        let line = try await request(method, args)
        guard let id = try JSONDecoder().decode(Answer<StreamID>.self, from: line).result?.stream else {
            throw EngineError(message: "\(method) answered no stream")
        }
        let (events, out) = AsyncThrowingStream<T, any Error>.makeStream()
        out.onTermination = { why in if case .cancelled = why { Task { await self.cancelStream(id) } } }
        await open(id) { event in
            switch event {
            case .success(let line):
                do { out.yield(try JSONDecoder().decode(Event<T>.self, from: line).value) } catch { out.finish(throwing: error) }
            case .failure(let error): out.finish(throwing: error)
            case nil: out.finish()
            }
        }
        return events
    }

    private func request(_ method: String, _ args: [any Encodable & Sendable]) async throws -> Data {
        guard !isClosed else { throw EngineError.closed }
        try Task.checkCancellation()
        nextID += 1
        let id = nextID
        let line = try encoded(Request(id: id, method: method, params: args.map(AnyParam.init)))
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { k in
                calls[id] = k
                write(line)
            }
        } onCancel: {
            Task { await self.cancel(id) }
        }
    }

    private func cancel(_ id: Int) {
        guard let k = calls.removeValue(forKey: id) else { return }
        notify("$/cancel", id)
        k.resume(throwing: CancellationError())
    }

    // MARK: Streams

    /// Events that came before open: the engine may send some right behind the answer.
    private var early: [Int: [Result<Data, any Error>?]] = [:]

    private func open(_ id: Int, _ sink: @escaping @Sendable (Result<Data, any Error>?) -> Void) {
        streams[id] = sink
        for e in early.removeValue(forKey: id) ?? [] { deliver(id, e) }
    }

    private func deliver(_ id: Int, _ event: Result<Data, any Error>?) {
        guard let sink = streams[id] else { early[id, default: []].append(event); return }
        sink(event)
        if case .success = event { return }
        streams[id] = nil
    }

    private func cancelStream(_ id: Int) {
        guard streams.removeValue(forKey: id) != nil else { return }
        notify("$/stream.cancel", id)
    }

    private func notify(_ method: String, _ id: Int) {
        if let line = try? encoded(Request(id: nil, method: method, params: [AnyParam(id)])) { write(line) }
    }

    // MARK: Reading

    /// Takes bytes from the engine, in order; nil when the connection ended.
    public func receive(_ bytes: Data?) {
        guard let bytes else { close(); return }
        pending.append(bytes)
        while let end = pending.firstIndex(of: 10) {
            let line = Data(pending[pending.startIndex..<end])
            pending = Data(pending[(end + 1)...])
            if !line.isEmpty { handle(line) }
        }
    }

    private func handle(_ line: Data) {
        guard let head = try? JSONDecoder().decode(Head.self, from: line) else { return }
        if let id = head.id {
            guard let k = calls.removeValue(forKey: id) else {
                // Cancelled here while the engine opened its stream.
                if let s = (try? JSONDecoder().decode(Answer<StreamID>.self, from: line))?.result?.stream { notify("$/stream.cancel", s) }
                return
            }
            if let e = head.error { k.resume(throwing: e.engineError) } else { k.resume(returning: line) }
            return
        }
        guard let stream = head.stream else { return }
        switch head.method {
        case "$/stream": deliver(stream, .success(line))
        case "$/stream.end": deliver(stream, (try? JSONDecoder().decode(Event<WireError>.self, from: line).value).map { .failure($0.engineError) })
        default: break
        }
    }

    private func close() {
        isClosed = true
        let (waiting, open) = (calls, streams)
        calls = [:]; streams = [:]; early = [:]
        waiting.values.forEach { $0.resume(throwing: EngineError.closed) }
        open.values.forEach { $0(.failure(EngineError.closed)) }
    }
}

// MARK: - Wire

private func encoded(_ r: Request) throws -> Data {
    let e = JSONEncoder()
    e.outputFormatting = .withoutEscapingSlashes
    return try e.encode(r) + [10]
}

private struct Request: Encodable {
    var id: Int?
    var method: String
    var params: [AnyParam]
    enum CodingKeys: String, CodingKey { case jsonrpc, id, method, params }
    func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode("2.0", forKey: .jsonrpc)
        try c.encodeIfPresent(id, forKey: .id)
        try c.encode(method, forKey: .method)
        try c.encode(params, forKey: .params)
    }
}

private struct AnyParam: Encodable {
    let value: any Encodable
    init(_ value: any Encodable) { self.value = value }
    func encode(to encoder: any Encoder) throws { try value.encode(to: encoder) }
}

private struct StreamID: Decodable, Sendable { var stream: Int }
private struct Answer<T: Decodable>: Decodable { var result: T? }

/// [stream, value] in params.
private struct Event<T: Decodable>: Decodable {
    var value: T
    enum CodingKeys: CodingKey { case params }
    init(from decoder: any Decoder) throws {
        var p = try decoder.container(keyedBy: CodingKeys.self).nestedUnkeyedContainer(forKey: .params)
        _ = try p.decode(Int.self)
        value = try p.decode(T.self)
    }
}

private struct WireError: Decodable {
    struct Info: Decodable { var code: String?; var detail: JSONValue?; var cause: String? }
    var code: Int
    var message: String
    var data: Info?
    var engineError: EngineError {
        EngineError(number: code, code: data?.code ?? "", cause: data?.cause ?? "", message: message, detail: data?.detail ?? .null)
    }
}

/// What a line is, without its payload.
private struct Head: Decodable {
    var id: Int?
    var method: String?
    var error: WireError?
    var stream: Int?
    enum CodingKeys: CodingKey { case id, method, error, params }
    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(Int.self, forKey: .id)
        method = try c.decodeIfPresent(String.self, forKey: .method)
        error = try c.decodeIfPresent(WireError.self, forKey: .error)
        if id == nil, var p = try? c.nestedUnkeyedContainer(forKey: .params) { stream = try p.decode(Int.self) }
    }
}

/// Several results of one call.
struct Results: Sendable {
    var values: [JSONValue]
    func value<T: Decodable>(_ i: Int, zero: T) throws -> T {
        guard i < values.count, values[i] != .null else { return zero }
        return try values[i].decode(T.self)
    }
}
