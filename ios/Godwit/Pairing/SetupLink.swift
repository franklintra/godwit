import Foundation
import GodwitKit

/// A godwit://setup link: where the other device waits, and the one-time key
/// that protects the transfer. The key is a secret, so nothing prints it.
struct SetupLink: Sendable, Equatable, CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
    /// The whole link, for the engine only.
    let text: String
    private let version: String

    /// The version of the link this app reads.
    var isSupported: Bool { version == "1" }

    /// nil for anything that is not a set-up link of Godwit.
    init?(_ raw: String) {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard text.utf8.count <= 2048, let parts = URLComponents(string: text),
              parts.scheme?.lowercased() == "godwit", parts.host?.lowercased() == "setup",
              parts.user == nil, parts.password == nil, parts.port == nil, ["", "/"].contains(parts.path) else { return nil }
        func value(_ name: String) -> String { parts.queryItems?.first { $0.name == name }?.value ?? "" }
        version = value("v")
        // Another version may hold other fields: it is a link all the same.
        guard !version.isEmpty, version != "1" || !["h", "p", "k"].contains(where: { value($0).isEmpty }) else { return nil }
        self.text = text
    }

    var description: String { "SetupLink" }
    var debugDescription: String { description }
    var customMirror: Mirror { Mirror(self, children: [:]) }
}

/// Why a transfer did not come through, in the user's words.
enum TransferFailure: Equatable {
    case unreachable, expired, wrongCode, version, other(String)

    /// The engine's codes and messages are English, and some errors are the
    /// system's own: both are read for what they say.
    init(_ error: any Error) {
        let engine = error as? EngineError
        let text = [engine?.code, engine?.cause, engine?.message ?? error.localizedDescription].compactMap(\.self).joined(separator: " ").lowercased()
        func says(_ words: String...) -> Bool { words.contains(where: text.contains) }
        if engine?.is(ErrorCode.keychainUnavailable) == true { self = .other(EngineMessage.text(error)) }
        else if says("version") { self = .version }
        else if says("expired", "already used", "already taken", "no longer valid") { self = .expired }
        else if says("reach", "refused", "timeout", "timed out", "deadline", "no route", "network is", "host is down", "dial", "connection") { self = .unreachable }
        else if says("wrong", "invalid", "decrypt", "authenticat", "key") { self = .wrongCode }
        // A text that quotes the link would show its key.
        else { self = .other(says("godwit:", "k=") ? "Affichez un nouveau code sur l'autre appareil, puis réessayez." : EngineMessage.text(error)) }
    }

    var title: String {
        switch self {
        case .unreachable: "Appareil introuvable"
        case .expired: "Ce code a expiré"
        case .wrongCode: "Ce code n'est pas valable"
        case .version: "Versions différentes"
        case .other: "La configuration a échoué"
        }
    }

    var icon: String {
        switch self {
        case .unreachable: "wifi.exclamationmark"
        case .expired: "clock.badge.exclamationmark"
        case .wrongCode: "qrcode"
        case .version: "arrow.triangle.2.circlepath"
        case .other: "exclamationmark.triangle"
        }
    }

    /// Whether the same code can still work.
    var canRetry: Bool {
        switch self {
        case .unreachable, .other: true
        case .expired, .wrongCode, .version: false
        }
    }
}
