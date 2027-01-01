import CryptoKit
import Foundation

/// What a push says of its mail (docs/ios.md, "Notifications").
struct PushedMail: Codable, Hashable, Sendable {
    var from = ""
    var fromName = ""
    var subject = ""
    var snippet = ""
    /// The address of the account it came to.
    var account = ""
    /// Its Message-ID header; "" when the relay had no room for it.
    var messageID = ""
    var date = ""
    /// The sign-in code the relay found in the whole mail.
    var code: String?

    /// What the notification says of the text. iOS reads a code there and offers
    /// it above the keyboard, so it comes first, even when the preview lacks it.
    var preview: String {
        guard let code, !code.isEmpty else { return snippet }
        return "Code : \(code)" + (snippet.isEmpty ? "" : "\n" + snippet)
    }

    var sender: String { fromName.isEmpty ? from : fromName }
    var received: Date { (try? Date(date, strategy: .iso8601)) ?? (try? Date(date, strategy: .iso8601WithFractions)) ?? .now }

    /// Groups the notifications of one conversation: its account and its subject
    /// without the reply prefixes. The push does not know the engine's threads.
    var conversation: String { account.lowercased() + "\n" + Self.bareSubject(subject).lowercased() }

    static func bareSubject(_ subject: String) -> String {
        var rest = Substring(subject.trimmingCharacters(in: .whitespaces))
        while let colon = rest.firstIndex(of: ":"),
              ["re", "ré", "aw", "sv", "tr", "fwd", "fw", "wg"].contains(rest[..<colon].trimmingCharacters(in: .whitespaces).lowercased()) {
            rest = rest[rest.index(after: colon)...].drop { $0.isWhitespace }
        }
        return String(rest)
    }
}

extension PushedMail {
    /// Decrypts "e" of a push: AES-256-GCM in CryptoKit's combined form.
    /// nil without the device's key, or when the push is not made with it.
    init?(sealed: String?, key: Data? = SharedStore.get(.pushKey)) {
        guard let sealed, let key, key.count == 32,
              let data = Data(base64Encoded: sealed),
              let box = try? AES.GCM.SealedBox(combined: data),
              let plain = try? AES.GCM.open(box, using: SymmetricKey(data: key)),
              let mail = try? JSONDecoder().decode(PushedMail.self, from: plain)
        else { return nil }
        self = mail
    }
}

private extension ParseStrategy where Self == Date.ISO8601FormatStyle {
    static var iso8601WithFractions: Self { .iso8601.year().month().day().time(includingFractionalSeconds: true).timeZone(separator: .colon) }
}

/// The category of a push, its actions, and what the app's own notifications carry.
enum MailNotification {
    static let category = "MAIL"
    static let archive = "ARCHIVE"
    static let reply = "REPLY"
    static let read = "READ"
    /// userInfo: the sealed mail of a push.
    static let sealed = "e"
    /// userInfo: the reply a local notification is about (MailJobs).
    static let job = "job"
    /// userInfo: the engine's conversation that comes back (Snoozes).
    static let thread = "thread"
    /// userInfo: the draft that a local notification leads to, 0 for the list of them (GodwitAccount).
    static let draft = "draft"
}
