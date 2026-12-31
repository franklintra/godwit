import Foundation

/// The provider's mark an account shows, by the desktop's rules
/// (app/sync_status.go, accountIcon). Each one is "brand-<id>" in the app's
/// assets (Tools/brand-icons.py).
public enum AccountBrand {
    /// In the order the settings offer them, with their names.
    public static let all: [(id: String, name: String)] = [
        ("gmail", "Gmail"), ("icloud", "iCloud"), ("outlook", "Outlook"), ("yahoo", "Yahoo"), ("proton", "Proton Mail"), ("fastmail", "Fastmail"), ("aol", "AOL"),
        ("qq", "QQ Mail"), ("exmail", "Tencent Exmail"), ("netease163", "163 Mail"), ("netease126", "126 Mail"), ("feishu", "Feishu"), ("lark", "Lark"), ("dingtalk", "DingTalk"),
    ]

    private static let domains: [String: String] = [
        "gmail.com": "gmail", "googlemail.com": "gmail", "icloud.com": "icloud", "me.com": "icloud", "mac.com": "icloud",
        "outlook.com": "outlook", "hotmail.com": "outlook", "hotmail.fr": "outlook", "live.com": "outlook", "live.fr": "outlook", "msn.com": "outlook",
        "yahoo.com": "yahoo", "yahoo.fr": "yahoo", "ymail.com": "yahoo", "rocketmail.com": "yahoo", "aol.com": "aol", "aim.com": "aol",
        "proton.me": "proton", "protonmail.com": "proton", "protonmail.ch": "proton", "pm.me": "proton", "fastmail.com": "fastmail", "fastmail.fm": "fastmail",
        "qq.com": "qq", "foxmail.com": "qq", "163.com": "netease163", "126.com": "netease126", "yeah.net": "netease126",
    ]
    private static let hosts: [(suffix: String, id: String)] = [
        ("gmail.com", "gmail"), ("googlemail.com", "gmail"), ("mail.me.com", "icloud"), ("office365.com", "outlook"), ("outlook.com", "outlook"), ("graph.microsoft.com", "outlook"),
        ("mail.yahoo.com", "yahoo"), ("aol.com", "aol"), ("fastmail.com", "fastmail"), ("exmail.qq.com", "exmail"), ("qq.com", "qq"),
        ("163.com", "netease163"), ("126.com", "netease126"), ("feishu.cn", "feishu"), ("larksuite.com", "lark"), ("dingtalk.com", "dingtalk"),
    ]

    /// icon is Core.Account.icon. nil when the account shows something else: an
    /// image, a symbol, or its letter.
    public static func id(icon: String = "", provider: String = "", email: String = "", host: String = "") -> String? {
        if icon.hasPrefix("brand:") { return known(String(icon.dropFirst(6))) ?? id(provider: provider, email: email, host: host) }
        guard icon.isEmpty else { return nil }
        if let id = known(provider) { return id }
        if let domain = email.split(separator: "@").last.map({ $0.lowercased() }), let id = domains[domain] { return id }
        let host = host.lowercased()
        return hosts.first { host == $0.suffix || host.hasSuffix("." + $0.suffix) }?.id
    }

    private static func known(_ id: String) -> String? {
        let id = id == "microsoft365" ? "outlook" : id
        return all.contains { $0.id == id } ? id : nil
    }
}
