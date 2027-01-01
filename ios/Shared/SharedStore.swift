import Foundation
import Security

/// Names the app and its extensions agree on.
enum SharedNames {
    static let service = "org.tranie.godwit.shared"
    /// The team's prefix is part of a keychain group's name. The profiles of
    /// Tools/provision.py grant every group of the team, so no portal entry is needed.
    static let accessGroup = "PR275K8GK8.org.tranie.godwit.shared"
    static let widgetKind = "org.tranie.godwit.inbox"
    static let countKind = "org.tranie.godwit.unread"
    static let composeKind = "org.tranie.godwit.compose"
}

/// Small values the app and its extensions share, each one a keychain item:
/// readable after the first unlock, on this device only. An unsigned build (the
/// simulator's) has no keychain group, and keeps them in its own defaults.
enum SharedStore {
    enum Key: String { case unread, inbox, preferences, pushKey, shares, marks }

    static func get<T: Decodable>(_ key: Key, as type: T.Type = T.self) -> T? {
        var query = item(key)
        query[kSecReturnData] = true
        var found: CFTypeRef?
        let data = switch SecItemCopyMatching(query as CFDictionary, &found) {
        case errSecSuccess: found as? Data
        case errSecMissingEntitlement: UserDefaults.standard.data(forKey: name(key))
        default: Data?.none
        }
        return data.flatMap { try? JSONDecoder().decode(T.self, from: $0) }
    }

    /// Whether it was kept; nil removes it.
    @discardableResult
    static func set(_ value: (some Encodable)?, _ key: Key) -> Bool {
        guard let value else {
            let status = SecItemDelete(item(key) as CFDictionary)
            UserDefaults.standard.removeObject(forKey: name(key))
            return status == errSecSuccess || status == errSecItemNotFound
        }
        guard let data = try? JSONEncoder().encode(value) else { return false }
        let content: [CFString: Any] = [
            kSecValueData: data,
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        var status = SecItemUpdate(item(key) as CFDictionary, content as CFDictionary)
        if status == errSecItemNotFound { status = SecItemAdd(item(key).merging(content) { $1 } as CFDictionary, nil) }
        if status == errSecDuplicateItem { status = SecItemUpdate(item(key) as CFDictionary, content as CFDictionary) }
        if status == errSecMissingEntitlement {
            UserDefaults.standard.set(data, forKey: name(key))
            return true
        }
        return status == errSecSuccess
    }

    private static func name(_ key: Key) -> String { SharedNames.service + "." + key.rawValue }

    private static func item(_ key: Key) -> [CFString: Any] {
        [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: SharedNames.service,
            kSecAttrAccount: key.rawValue,
            kSecAttrAccessGroup: SharedNames.accessGroup,
        ]
    }
}

/// The user's choices that the notification extension follows.
struct SharedPreferences: Codable, Equatable {
    /// Settings.NotifyPreview: who writes and what, or "Nouveau message" alone.
    var showsContent = true
    /// Settings.UnreadOnAppIcon.
    var showsBadge = true
}

/// One mail as the widgets show it.
struct InboxMail: Codable, Hashable, Identifiable {
    /// Where a tap leads: godwit://thread?id=…, or godwit://message?id=… for a mail the app has not seen yet.
    var link: URL
    var sender: String
    var subject: String
    var snippet: String
    var date: Date
    var isUnread: Bool
    /// The address of the account it came to: its picture is in `marks`.
    var account: String?
    var id: URL { link }
}

/// The newest mail of the inbox, newest first, as the app last wrote it.
struct InboxSnapshot: Codable, Equatable {
    /// What the large widget shows, and a few more for a push that comes on top.
    static let limit = 8
    var mail: [InboxMail] = []

    static var stored: InboxSnapshot { SharedStore.get(.inbox) ?? InboxSnapshot() }
}

/// The accounts' pictures as the app draws them, PNG by address in lower case;
/// none for a single account. The widgets cannot ask the engine for them.
typealias AccountMarks = [String: Data]

/// A link of the app's own scheme.
func appLink(_ host: String, id: String? = nil) -> URL {
    var parts = URLComponents()
    (parts.scheme, parts.host) = ("godwit", host)
    if let id { parts.queryItems = [URLQueryItem(name: "id", value: id)] }
    return parts.url ?? URL(string: "godwit://inbox")!
}
