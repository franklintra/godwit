import Foundation
import GodwitKit

/// A godwit://setup link: where the other device waits, and the one-time key
/// that protects the transfer. The key is a secret, so nothing prints it.
struct SetupLink: Sendable, Equatable, CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
    /// The whole link, for the engine only.
    let text: String
    private let version: String

    /// The version of the link this app reads.
    var isSupported: Bool { version == "2" }

    /// nil for anything that is not a set-up link of Godwit.
    init?(_ raw: String) {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard text.utf8.count <= 2048, let parts = URLComponents(string: text),
              parts.scheme?.lowercased() == "godwit", parts.host?.lowercased() == "setup",
              parts.user == nil, parts.password == nil, parts.port == nil, ["", "/"].contains(parts.path) else { return nil }
        func value(_ name: String) -> String { parts.queryItems?.first { $0.name == name }?.value ?? "" }
        version = value("v")
        // Another version may hold other fields: it is a link all the same.
        guard !version.isEmpty, version != "2" || !["h", "p", "k"].contains(where: { value($0).isEmpty }) else { return nil }
        self.text = text
    }

    var description: String { "SetupLink" }
    var debugDescription: String { description }
    var customMirror: Mirror { Mirror(self, children: [:]) }
}

/// Why a transfer did not come through, in the user's words.
enum TransferFailure: Equatable {
    case unreachable, wrongCode, refused, version, fromOutside, other(String)

    init(_ error: any Error) {
        let engine = error as? EngineError
        func isOne(_ code: String) -> Bool { engine?.is(code) == true }
        if isOne(ErrorCode.deviceTransferUnreachable) { self = .unreachable }
        else if isOne(ErrorCode.deviceTransferCode) { self = .wrongCode }
        else if isOne(ErrorCode.deviceTransferRefused) { self = .refused }
        else if isOne(ErrorCode.deviceTransferVersion) { self = .version }
        else if isOne(ErrorCode.keychainUnavailable) || isOne(ErrorCode.closed) { self = .other(EngineMessage.text(error)) }
        // The engine's other texts are English.
        else { self = .other("Affichez un nouveau code sur l'autre appareil, puis scannez-le.") }
    }

    var title: String {
        switch self {
        case .unreachable: "Appareil introuvable"
        case .wrongCode: "Ce code ne marche pas"
        case .refused: "L'autre appareil a refusé"
        case .version: "Versions différentes"
        case .fromOutside: "Scannez le code depuis Godwit"
        case .other: "La configuration a échoué"
        }
    }

    var icon: String {
        switch self {
        case .unreachable: "wifi.exclamationmark"
        case .wrongCode, .fromOutside: "qrcode"
        case .refused: "hand.raised"
        case .version: "arrow.triangle.2.circlepath"
        case .other: "exclamationmark.triangle"
        }
    }

    /// Whether the same code can still work.
    var canRetry: Bool { self == .unreachable }
}

extension Core.DeviceTransferFailure {
    /// Why this device did not add the account.
    var reason: String {
        switch code {
        case "loopback": "Ce compte passe par un programme de l'ordinateur."
        case "credentials": "L'autre appareil n'a pas pu lire son mot de passe."
        case "settings": "Ses serveurs ne conviennent pas à cet appareil."
        case "keychain": "Son mot de passe n'a pas pu être enregistré ici."
        default: "Ce compte n'a pas pu être ajouté."
        }
    }
}
