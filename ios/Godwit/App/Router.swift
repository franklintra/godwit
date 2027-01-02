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
    /// The draft of `draft` was made for this sheet: it goes when the user writes nothing in it.
    var isFresh = false
    /// Added once to the new draft: a share, a shortcut.
    var to: [String] = []
    var subject = ""
    var text = ""
    var files: [URL] = []
    /// What the sheet says above the mail: files of a share that were lost.
    var warning = ""

    /// accountID 0 is the default account.
    static func new(accountID: Int = 0) -> ComposeRequest { .init(start: .new(accountID: accountID)) }
}

enum AppSheet: Identifiable, Hashable {
    case compose(ComposeRequest)
    /// account: opens on its page; else on page, when there is one.
    case settings(account: Int?, page: SettingsPage? = nil)
    /// An account typed in by hand.
    case addAccount
    /// The set-up from another device. link is a godwit://setup link opened from outside the app, which the sheet refuses.
    case pairing(link: URL?)
    /// The code that sets another device up from this one.
    case sharing
    /// Wit's conversation about the mail behind it.
    case wit

    var id: String {
        switch self {
        case .compose(let r): r.id.uuidString
        case .settings: "settings"
        case .addAccount: "addAccount"
        case .pairing: "pairing"
        case .sharing: "sharing"
        case .wit: "wit"
        }
    }
}

/// Where the user is in a window. Views read and set it; it holds no mail.
/// Each window has its own (Windows); `Router.shared` is that of the main window in front.
@MainActor @Observable
final class Router {
    enum Answer: Hashable { case reply, replyAll, forward }
    enum Filing: Hashable { case archive, trash }

    /// What the reader shows: a conversation, or one message of it when the
    /// list's row is that message alone (a search's result, sent mail).
    struct Place: Hashable { var thread: Int; var message: Int? }

    /// What the menu bar, the keyboard and a selection ask of the mail chosen.
    enum Command: Hashable {
        case archive, trash, junk, inbox, snooze, move, labels
        /// On or off, as the mail is.
        case read, star
        case moveTo(Core.Folder)
        case save, print, window
        /// The reader by a page; past the end, the next mail.
        case page(Bool)
        case next, previous
        /// Of the whole list.
        case readAll, empty
    }

    /// What the window is for: the mail, a mail alone, or a draft.
    enum Kind { case main, mail, draft }
    let kind: Kind
    /// A mail alone in its window: there is no list beside it.
    var isAlone: Bool { kind == .mail }
    var isWriting: Bool { kind == .draft }

    init(_ kind: Kind = .main) { self.kind = kind }

    /// The rows chosen in the list, for the menu's words and what applies.
    struct Chosen: Equatable {
        var count = 0
        var hasUnread = false
        /// Some are not starred.
        var hasPlain = false
        /// The one account of all of them, where they can move.
        var account: Int?
        var canSnooze = false
    }

    var mailbox = Mailbox.inbox { didSet { if mailbox != oldValue { (thread, listed, searching, compactColumn, chosen, listCommand) = (nil, [], false, .content, .init(), nil) } } }
    /// The open conversation; set alone, it is open as a whole.
    var thread: Int? {
        didSet {
            // A delete asked of the mail before must not reach this one.
            (message, pendingFiling, archived) = (nil, nil, nil)
            if thread != nil { compactColumn = .detail }
        }
    }
    /// The one message of it that the reader's actions are for (`open(_:)`).
    private(set) var message: Int?
    var place: Place? { thread.map { Place(thread: $0, message: message) } }
    /// A mail of the archive that shows in the reader's place, as the search found
    /// it. It is in no list and `place` is nil: no action on mail can reach it.
    private(set) var archived: Core.ArchiveHit? {
        // An answer asked of it must not reach the next mail.
        didSet { if oldValue != nil, archived != oldValue { pendingAnswer = nil } }
    }
    /// What the list shows, in its order: the reader's next and previous.
    var listed: [Place] = []
    /// A mail that opens in a window of its own never comes here. This is decided before the change: in an
    /// @Observable class a didSet that sets its own property calls itself, without end over a mail already in the sheet.
    var sheet: AppSheet? {
        get { shownSheet }
        set {
            if case .compose(let request) = newValue, newValue?.id != shownSheet?.id {
                if opensWindow?(request) == true { return }
                composeDetent = .large
            }
            shownSheet = newValue
        }
    }
    private var shownSheet: AppSheet?
    /// The draft in this window's sheet, for Windows: the sheet says nothing when its window goes with it.
    @ObservationIgnored weak var writes: DraftSession?
    /// Opens a mail to write in a window of its own; false where it stays a sheet. Set by the window.
    @ObservationIgnored var opensWindow: ((ComposeRequest) -> Bool)?
    /// How much of the compose sheet shows: all, or its title over the mail behind it.
    var composeDetent = PresentationDetent.large
    static let titleOnly = PresentationDetent.height(76)
    /// A sheet hides the mail: the keyboard's menu must not reach behind it.
    var isCovered: Bool { sheet != nil && !isSheetSmall }
    /// The compose sheet is down to its title: the mail behind it is in use.
    var isSheetSmall: Bool { if case .compose = sheet { composeDetent == Self.titleOnly } else { false } }
    /// Wit's column beside the mail, on a wide screen; on a narrow one it is a sheet.
    var showsWit = false
    /// The column is on screen: the page « Wit » and a narrow window have none (WitColumn).
    @ObservationIgnored var hasWitColumn = false
    /// The mail that this window's reader shows: a question asked here is about it.
    @ObservationIgnored var reads: WitMail?
    var searching = false
    /// What a shortcut searches for; the list takes it with `searching` and clears it.
    var pendingSearch: String?
    /// The list stays beside the open mail, also on an upright iPad, as in Mail.
    var columns = NavigationSplitViewVisibility.doubleColumn
    var compactColumn = NavigationSplitViewColumn.content
    /// Set by a menu or a shortcut; ReaderView or ArchivedMailView answers the open message and clears it.
    var pendingAnswer: Answer?
    /// Set by a menu; ReaderView does it to what it shows and clears it.
    var pendingFiling: Filing?
    /// The list does these to the rows chosen in it, the reader to the mail it shows. Each clears its own.
    var listCommand: Command?
    var readerCommand: Command?
    var chosen = Chosen()
    /// The same for the mail on screen, where no row of a list is chosen: from a notification, or alone in its window.
    var reading = Chosen()
    /// The mail that the menu's commands are for.
    var target: Chosen { chosen.count > 0 ? chosen : reading }
    enum Column: Hashable { case sidebar, list }
    /// The column that the arrow keys go to next; it takes the focus and clears this.
    var focusNext: Column?
    /// A message to open, by its Message-ID header (a notification, a link); resolved by AppModel users in System/.
    var pendingMessageID: String?

    /// Leads to a list from outside the app, over whatever was open.
    func show(_ mailbox: Mailbox) {
        switch sheet {
        case .compose: composeDetent = Self.titleOnly
        case .settings, .addAccount, .wit: sheet = nil
        case .pairing, .sharing, nil: break
        }
        self.mailbox = mailbox
        thread = nil
        compactColumn = .content
        Windows.shared.raise(self)
    }

    /// Leads to a conversation of the inbox.
    func show(thread id: Int) {
        show(.inbox)
        thread = id
    }

    /// The account that a new mail is from: that of the folder on screen, else 0, the default one.
    var writer: Int { if case .folder(let account, _) = mailbox { account } else { 0 } }

    func open(_ place: Place) { (thread, message) = (place.thread, place.message) }

    /// Opens a mail that the archive alone has.
    func open(archived hit: Core.ArchiveHit) {
        thread = nil
        archived = hit
        compactColumn = .detail
    }

    // MARK: Where the user was

    /// A mailbox and what was open in it.
    private struct Spot: Equatable { var mailbox: Mailbox; var place: Place? }
    private var past: [Spot] = []
    private var ahead: [Spot] = []
    /// The spot on screen, as last written down.
    @ObservationIgnored private var spot: Spot?
    @ObservationIgnored private var isReturning = false
    var canGoBack: Bool { !past.isEmpty }
    var canGoForward: Bool { !ahead.isEmpty }

    /// The window shows something else: where it was is kept, once what it shows is settled.
    func moved() {
        let now = Spot(mailbox: mailbox, place: place)
        guard now != spot else { return }
        defer { (spot, isReturning) = (now, false) }
        // An empty reader between two mails, or a mailbox as it opens, is no place to go back to.
        guard let last = spot, !isReturning, last.place != nil || last.mailbox != now.mailbox else { return }
        past.append(last)
        past.removeFirst(max(0, past.count - 50))
        ahead = []
    }

    func goBack() {
        guard let to = past.popLast() else { return }
        ahead.append(Spot(mailbox: mailbox, place: place))
        go(to)
    }

    func goForward() {
        guard let to = ahead.popLast() else { return }
        past.append(Spot(mailbox: mailbox, place: place))
        go(to)
    }

    private func go(_ to: Spot) {
        isReturning = true
        mailbox = to.mailbox
        if let place = to.place { open(place) } else { thread = nil }
    }

    func reply(_ how: Answer) { if thread != nil || archived != nil { pendingAnswer = how } }
    func file(_ how: Filing) { if thread != nil { pendingFiling = how } }

    /// Does a command to the rows chosen in the list, else to the mail on screen.
    func perform(_ command: Command) {
        switch command {
        case .save, .print, .page: if reading.count > 0 { readerCommand = command }
        case .next, .previous, .readAll, .empty: listCommand = command
        // The mail on screen, not its row: both are the same when one is chosen.
        default: if chosen.count > 0 { listCommand = command } else if reading.count > 0 { readerCommand = command }
        }
    }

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
