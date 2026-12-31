import Foundation
import GodwitEngine
import Security

/// The Go engine in this process: bytes of line-delimited JSON-RPC in and out.
/// One per process, as the engine owns its data directory.
final class EngineBridge: @unchecked Sendable {
    static let shared = EngineBridge()

    /// Takes the engine's bytes, on the engine's thread; nil when it ended.
    /// Set before `start`.
    nonisolated(unsafe) static var receive: (@Sendable (Data?) -> Void)?

    private let sending = DispatchQueue(label: "godwit.engine.send")

    struct StartFailure: LocalizedError {
        let message: String
        var errorDescription: String? { message }
    }

    /// Opens the data directory and returns the token `hello` takes. Blocks
    /// while the database migrates.
    func start(dataDir: URL, language: String, version: String) throws -> String {
        struct Answer: Decodable { var token: String?; var error: String? }
        let raw = GodwitStart(
            strdupped(dataDir.path), strdupped(language), strdupped(version),
            { data, count in
                guard let data, count > 0 else { EngineBridge.receive?(nil); return }
                EngineBridge.receive?(Data(bytes: data, count: Int(count)))
            },
            { service, user, out in
                guard let service, let user, let out else { return errSecParam }
                let (status, secret) = Keychain.get(String(cString: service), String(cString: user))
                if let secret { out.pointee = strdup(secret) }
                return status
            },
            { service, user, secret in
                guard let service, let user, let secret else { return errSecParam }
                return Keychain.set(String(cString: service), String(cString: user), String(cString: secret))
            },
            { service, user in
                guard let service, let user else { return errSecParam }
                return Keychain.delete(String(cString: service), String(cString: user))
            })
        guard let raw else { throw StartFailure(message: "no answer") }
        defer { GodwitFree(raw) }
        let answer = try JSONDecoder().decode(Answer.self, from: Data(String(cString: raw).utf8))
        if let error = answer.error { throw StartFailure(message: error) }
        return answer.token ?? ""
    }

    func send(_ line: Data) {
        sending.async {
            line.withUnsafeBytes { raw in
                let bytes = UnsafeMutablePointer(mutating: raw.bindMemory(to: CChar.self).baseAddress!)
                _ = GodwitSend(bytes, Int64(raw.count))
            }
        }
    }

    func stop() { GodwitStop() }

    // Three small strings, once per launch.
    private func strdupped(_ s: String) -> UnsafeMutablePointer<CChar> { strdup(s) }
}

/// The engine's secrets, readable after the first unlock so that a background
/// refresh can sign in, and never moved to another device by a backup. A new
/// item goes to the first group of the entitlements, the app's own
/// (Entitlements/Godwit.entitlements): the extensions cannot read it.
enum Keychain {
    private static func query(_ service: String, _ user: String) -> [CFString: Any] {
        [kSecClass: kSecClassGenericPassword, kSecAttrService: service, kSecAttrAccount: user]
    }

    private static func status(_ s: OSStatus) -> Int32 { s == errSecItemNotFound ? 1 : s }

    static func get(_ service: String, _ user: String) -> (Int32, String?) {
        var q = query(service, user)
        q[kSecReturnData] = true
        var item: CFTypeRef?
        let s = SecItemCopyMatching(q as CFDictionary, &item)
        guard s == errSecSuccess, let data = item as? Data else { return (status(s), nil) }
        return (0, String(decoding: data, as: UTF8.self))
    }

    static func set(_ service: String, _ user: String, _ secret: String) -> Int32 {
        let value: [CFString: Any] = [
            kSecValueData: Data(secret.utf8),
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        func update() -> OSStatus { SecItemUpdate(query(service, user) as CFDictionary, value as CFDictionary) }
        let s = update()
        guard s == errSecItemNotFound else { return s }
        let added = SecItemAdd(query(service, user).merging(value) { $1 } as CFDictionary, nil)
        return added == errSecDuplicateItem ? update() : added
    }

    static func delete(_ service: String, _ user: String) -> Int32 {
        status(SecItemDelete(query(service, user) as CFDictionary))
    }
}
