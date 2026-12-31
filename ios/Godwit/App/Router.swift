import Foundation
import GodwitKit
import SwiftUI

/// What a list shows.
enum Mailbox: Hashable, Codable, Sendable {
    /// Every account's mail of a role: "inbox", "starred", "sent", "drafts", "archive", "trash", "junk".
    case unified(String)
    /// One of the user's views (Core.SavedView).
    case view(Int)
    case folder(account: Int, folder: Int)
    case label(Int)
    /// The masked addresses, by site.
    case masked

    static let inbox = Mailbox.unified("inbox")
}

/// What a compose sheet starts from.
struct ComposeRequest: Identifiable, Hashable, Sendable {
    enum Start: Hashable, Sendable {
        case new(accountID: Int)
        /// mode: "reply", "reply_all" or "forward" (Engine.newDraft).
        case answer(accountID: Int, mode: String, messageID: Int)
        case draft(Int)
        case mailto(URL)
    }
    let id = UUID()
    var start: Start
    /// Added once to the new draft: a share, a shortcut.
    var to: [String] = []
    var subject = ""
    var text = ""
    var files: [URL] = []

    /// accountID 0 is the default account.
    static func new(accountID: Int = 0) -> ComposeRequest { .init(start: .new(accountID: accountID)) }
}

enum AppSheet: Identifiable, Hashable {
    case compose(ComposeRequest)
    /// account: opens on its page.
    case settings(account: Int?)
    /// An account typed in by hand.
    case addAccount
    /// The set-up from another device. link is a godwit://setup link opened from outside the app, which the sheet refuses.
    case pairing(link: URL?)

    var id: String {
        switch self {
        case .compose(let r): r.id.uuidString
        case .settings: "settings"
        case .addAccount: "addAccount"
        case .pairing: "pairing"
        }
    }
}

/// Where the user is. Views read and set it; it holds no mail.
@MainActor @Observable
final class Router {
    enum Answer: Hashable { case reply, replyAll, forward }
    enum Filing: Hashable { case archive, trash }

    /// What the reader shows: a conversation, or one message of it when the
    /// list's row is that message alone (a search's result, sent mail).
    struct Place: Hashable { var thread: Int; var message: Int? }

    /// One per process: notifications and shortcuts lead somewhere without a view.
    static let shared = Router()

    var mailbox = Mailbox.inbox { didSet { if mailbox != oldValue { (thread, listed, searching, compactColumn) = (nil, [], false, .content) } } }
    /// The open conversation; set alone, it is open as a whole.
    var thread: Int? {
        didSet {
            // A delete asked of the mail before must not reach this one.
            (message, pendingFiling) = (nil, nil)
            if thread != nil { compactColumn = .detail }
        }
    }
    /// The one message of it that the reader's actions are for (`open(_:)`).
    private(set) var message: Int?
    var place: Place? { thread.map { Place(thread: $0, message: message) } }
    /// What the list shows, in its order: the reader's next and previous.
    var listed: [Place] = []
    var sheet: AppSheet? { didSet { if sheet?.id != oldValue?.id { isSheetSmall = false } } }
    /// The compose sheet is down to its title: the mail behind it is in use.
    var isSheetSmall = false
    /// A sheet is over the mail: the keyboard's menu must not reach behind it.
    var isCovered: Bool { sheet != nil && !isSheetSmall }
    var searching = false
    /// What a shortcut searches for; the list takes it with `searching` and clears it.
    var pendingSearch: String?
    var columns = NavigationSplitViewVisibility.automatic
    var compactColumn = NavigationSplitViewColumn.content
    /// Set by a menu or a shortcut; ReaderView answers the open message and clears it.
    var pendingAnswer: Answer?
    /// Set by a menu; ReaderView does it to what it shows and clears it.
    var pendingFiling: Filing?
    /// A message to open, by its Message-ID header (a notification, a link); resolved by AppModel users in System/.
    var pendingMessageID: String?

    /// Leads to a list from outside the app, over whatever was open.
    func show(_ mailbox: Mailbox) {
        if case .settings = sheet { sheet = nil }
        self.mailbox = mailbox
        thread = nil
        compactColumn = .content
    }

    /// Leads to a conversation of the inbox.
    func show(thread id: Int) {
        show(.inbox)
        thread = id
    }

    func open(_ place: Place) { (thread, message) = (place.thread, place.message) }

    func reply(_ how: Answer) { if thread != nil { pendingAnswer = how } }
    func file(_ how: Filing) { if thread != nil { pendingFiling = how } }

    /// godwit://setup?…, godwit://compose, godwit://share, godwit://message?id=<Message-ID>, godwit://thread?id=<engine's id>, godwit://inbox, and mailto:.
    func open(_ url: URL) {
        if url.scheme == "mailto" { sheet = .compose(.init(start: .mailto(url))); return }
        guard url.scheme == "godwit" else { return }
        let query = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []
        switch url.host() {
        case "setup": sheet = .pairing(link: url)
        case "compose": sheet = .compose(.new())
        case "share": Task { await SystemServices.shared.takeShare() }
        case "message": pendingMessageID = query.first { $0.name == "id" }?.value
        case "thread": if let id = query.first(where: { $0.name == "id" })?.value.flatMap({ Int($0) }) { show(thread: id) }
        case "inbox": show(.inbox)
        default: break
        }
    }
}
