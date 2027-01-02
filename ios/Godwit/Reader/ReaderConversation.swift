import GodwitKit
import SwiftUI
import WebKit

/// The conversation on screen: its mails, which are open, and what was read of
/// each. It follows the desktop reader's order of calls (app/reader.go).
@MainActor @Observable
final class ReaderConversation {
    let id: Int
    /// The one mail of it that the list's row was: the reader opens it and acts on it alone.
    let messageID: Int?
    @ObservationIgnored let model: AppModel
    /// What Wit made of it, when asked.
    @ObservationIgnored let wit: WitReading
    private(set) var thread: Core.Thread?
    private(set) var labels: [Core.AppliedLabel] = []
    /// Oldest first.
    private(set) var mails: [ReaderMail] = []
    private(set) var failure: String?
    private(set) var open: Set<Int> = []
    /// Mails folded in sight stay out of the history card.
    private(set) var kept: Set<Int> = []
    var showsHistory = false
    /// The keys of the user's own addresses, identities included.
    private(set) var own: Set<String> = []
    private(set) var blocked: Set<String> = []
    /// Whether the user sees it: mail that arrives while they do not stays unread.
    @ObservationIgnored var visible = false { didSet { if visible { markRead() } } }
    @ObservationIgnored private var unread: Set<Int> = []

    var engine: Engine { model.engine }

    init(id: Int, messageID: Int?, model: AppModel) { (self.id, self.messageID, self.model, wit) = (id, messageID, model, Wit.shared.reading(of: id)) }

    // MARK: Reading

    /// Reads the thread; again, it keeps what is open and where it is.
    func load() async {
        do {
            if thread == nil, let opened = try? await engine.openThread(threadID: id, messageID: messageID ?? 0) {
                labels = opened.labels
                show(opened.thread, seed: opened)
            } else {
                // A thread whose newest body does not read still shows, with that body's own error.
                let read = try await engine.getThread(id: id)
                let marks = try await engine.threadLabels(threadIDs: [id])
                labels = marks[id] ?? []
                show(read, seed: nil)
            }
            failure = nil
        } catch is CancellationError {
        } catch {
            if thread == nil { failure = ReaderWords.sentence(error) }
        }
    }

    /// Who the user is and whom they blocked: neither changes what shows first.
    func loadPeople() async {
        own = await Self.ownAddresses(model)
        await loadBlocked()
    }

    /// The keys of the user's own addresses, identities included.
    static func ownAddresses(_ model: AppModel) async -> Set<String> {
        var keys = Set(model.accounts.map { $0.email.lowercased() })
        for account in model.accounts {
            for identity in (try? await model.engine.listIdentities(accountID: account.id)) ?? [] { keys.insert(identity.email.lowercased()) }
        }
        return keys
    }

    func loadBlocked() async {
        if let list = try? await engine.blockedSenders() { blocked = Set(list) }
    }

    private func show(_ read: Core.Thread, seed: Core.OpenedThread?) {
        let known = Dictionary(uniqueKeysWithValues: mails.map { ($0.id, $0) })
        thread = read
        mails = read.messages.map { known[$0.id] ?? ReaderMail($0, conversation: self) }
        for mail in known.values where !mails.contains(where: { $0 === mail }) {
            mail.stop()
            open.remove(mail.id)
        }
        for (mail, summary) in zip(mails, read.messages) {
            if known[mail.id] != nil {
                mail.update(summary, reads: open.contains(mail.id))
                continue
            }
            if !mail.isSeen { unread.insert(mail.id) }
            // One alone opens; the others are a line each.
            if mail === focus {
                open.insert(mail.id)
                mail.load(seed: seed?.messageID == mail.id ? seed : nil)
            }
        }
        // One avatar for each sender in sight, under the images policy (core asks it).
        var senders = Set<String>()
        for mail in mails.reversed() where !open.contains(mail.id) && senders.insert(mail.sender.key).inserted && !mail.askedAvatar && avatar(of: mail) == nil {
            mail.loadAvatar()
        }
        markRead()
    }

    /// Opening marks read, at once and with no setting, as the desktop does.
    private func markRead() {
        guard visible, !unread.isEmpty else { return }
        let ids = Array(unread)
        unread = []
        Task {
            do { try await engine.setFlags(ids: ids, add: [#"\Seen"#], remove: []) } catch { model.actions.failure = ReaderWords.sentence(error) }
        }
    }

    func toggle(_ mail: ReaderMail) {
        if open.remove(mail.id) != nil {
            kept.insert(mail.id)
            return
        }
        open.insert(mail.id)
        if mail.body == nil { mail.load() }
        if !mail.isSeen {
            unread.insert(mail.id)
            markRead()
        }
    }

    // MARK: What it holds

    /// The mails the bar's actions are for: all of them, or the one the row
    /// was. None once that one is gone: the rest was not chosen.
    var acted: [ReaderMail] { messageID.map { id in mails.filter { $0.id == id } } ?? mails }
    /// What MailActions takes for them.
    var targets: [MailTarget] {
        if messageID == nil { return mails.isEmpty ? [] : [MailTarget(threadID: id, accountID: mails.last.map(account) ?? 0)] }
        return acted.map { MailTarget(threadID: id, accountID: account(of: $0), message: $0.summary) }
    }
    private var one: ReaderMail? { messageID == nil ? nil : acted.first }
    /// The mail that shows first: the one chosen, else the newest.
    var focus: ReaderMail? { one ?? mails.last }
    /// The mail a reply answers.
    var replyTarget: ReaderMail? { one ?? mails.first { $0.id == thread?.replyTarget } ?? mails.last }
    /// The mail save and print act on: the newest open one.
    var target: ReaderMail? { one ?? mails.last { open.contains($0.id) } ?? mails.last }
    var isStarred: Bool { !acted.isEmpty && acted.allSatisfy { $0.summary.flags.contains(#"\Flagged"#) } }
    var isSeen: Bool { acted.allSatisfy(\.isSeen) }
    /// The newest open mail whose headers allow it, as the desktop chooses.
    var unsubscribable: ReaderMail? { mails.last { open.contains($0.id) && !$0.unsubscribe.method.isEmpty } }

    func folder(_ id: Int) -> Core.Folder? {
        for list in model.folders.values { if let f = list.first(where: { $0.id == id }) { return f } }
        return nil
    }
    func isIn(_ role: String, _ mail: ReaderMail) -> Bool {
        (mail.summary.folderIDs + [mail.summary.folderID]).contains { folder($0)?.role == role }
    }
    var isInInbox: Bool { acted.contains { isIn("inbox", $0) } }
    var isInTrash: Bool { !acted.isEmpty && acted.allSatisfy { isIn("trash", $0) } }
    var isInJunk: Bool { acted.contains { isIn("junk", $0) } }
    /// The user wrote all of it: it has no place in the inbox or the archive.
    var isOwn: Bool { acted.allSatisfy { isIn("sent", $0) || isIn("drafts", $0) } }
    /// The account a mail is in; 0 is the default one.
    func account(of mail: ReaderMail) -> Int { folder(mail.summary.folderID)?.accountID ?? 0 }
    func canReply(to mail: ReaderMail) -> Bool { !["junk", "trash"].contains(folder(mail.summary.folderID)?.role ?? "") }

    func isBlocked(_ mail: ReaderMail) -> Bool { blocked.contains(mail.sender.key) }

    func replyAllDiffers(_ mail: ReaderMail) -> Bool {
        ReaderText.replyAllDiffers(from: mail.summary.from, replyTo: mail.message?.replyTo ?? "", to: mail.summary.to, cc: mail.summary.cc, own: own)
    }

    /// The mail's avatar, else one the conversation has for the same sender;
    /// none in Junk or beside a fraud warning.
    func avatar(of mail: ReaderMail) -> UIImage? {
        guard !isIn("junk", mail), mail.security.status != ReaderVerdict.fraud else { return nil }
        return mail.avatar ?? mails.first { $0.avatar != nil && $0.sender.key == mail.sender.key && !isIn("junk", $0) }?.avatar
    }

    /// The mails before the newest few, by the setting, that a card stands for.
    var history: ArraySlice<ReaderMail> {
        let st = model.settings
        guard st.threadCollapse, !showsHistory else { return [] }
        return mails.prefix(max(0, mails.count - st.threadCollapseThreshold))
    }

    // MARK: Images

    /// Trusts the sender from now on, then reads their open mails again.
    func trust(_ mail: ReaderMail) async {
        do {
            try await engine.trustImageSender(from: mail.summary.from)
            for m in mails where m.sender.key == mail.sender.key && m.body != nil && m.message?.inJunk != true { m.load() }
        } catch { model.actions.failure = ReaderWords.sentence(error) }
    }

    func reload() { for mail in mails where mail.body != nil { mail.load() } }

    /// WebKit draws the part of a page in sight, and learns that an outer scroll
    /// view moved only when it lays out.
    func scrolled() { mails.forEach { $0.web?.setNeedsLayout() } }
}

/// A mail and what was read of it.
@MainActor @Observable
final class ReaderMail: Identifiable, ReaderBody {
    enum Rest { case none, loading, failed, tooLong }

    nonisolated let id: Int
    private(set) var summary: Core.MessageSummary
    private(set) var message: Core.Message?
    /// The page's HTML and images; html is "" for a mail with only text.
    private(set) var body: ReaderHTML.Prepared?
    /// Moves with each body read: the page loads again, even an identical one.
    private(set) var revision = 0
    private(set) var failure: String?
    /// The body on screen has its remote images.
    private(set) var showsImages = false
    /// The user's « Charger les images », for this mail while it is on screen.
    private(set) var allowsImages = false
    private(set) var isLoading = false
    private(set) var failedImages: Set<String> = []
    private(set) var avatar: UIImage?
    private(set) var unsubscribe = Core.Unsubscribe()
    var isUnsubscribing = false
    private(set) var rest = Rest.none
    /// The page's height at a width, both in its own pixels; nil until it told.
    var size: CGSize?
    /// The links whose text names another site, with that site.
    var lies: [String: String] = [:]

    @ObservationIgnored private(set) lazy var images = ReaderImages(mail: self, engine: engine)
    @ObservationIgnored weak var web: WKWebView?
    /// Its avatar was asked for: a sender without one is not asked again.
    @ObservationIgnored private(set) var askedAvatar = false
    /// The engine has the whole body now.
    @ObservationIgnored private var isWhole = false
    @ObservationIgnored private let engine: Engine
    @ObservationIgnored private var reading: Task<Void, Never>?
    @ObservationIgnored private var beside: Task<Void, Never>?

    init(_ summary: Core.MessageSummary, conversation: ReaderConversation) {
        id = summary.id
        self.summary = summary
        engine = conversation.engine
    }

    var isSeen: Bool { summary.flags.contains(#"\Seen"#) }
    var sender: ReaderText.Address { .init(summary.from) }
    /// SimpleLogin's real sender, else From's name or address.
    var senderName: String { summary.fromName.isEmpty ? sender.shown : summary.fromName }
    var senderAddress: String {
        if let via = summary.via, !via.senderEmail.isEmpty { return via.senderEmail }
        return sender.address
    }
    /// The body's verdict once read, or the listed one when it is graver.
    var security: Core.SecurityReport {
        guard let read = message?.security, ReaderVerdict.rank(read.status) >= ReaderVerdict.rank(summary.security.status) else { return summary.security }
        return read
    }
    var text: String { message?.text ?? "" }
    var messageID: Int? { id }
    var hasBlockedImages: Bool { (message?.remoteImagesBlocked ?? 0) > 0 && !showsImages }

    func update(_ new: Core.MessageSummary, reads: Bool) {
        let old = summary
        guard new != old else { return }
        summary = new
        if old.folderID != new.folderID {
            // A move to Junk takes back what the old folder allowed.
            avatar = nil
            askedAvatar = false
            if body != nil { if reads { load() } else { body = nil } }
        } else if old.security.status != new.security.status || old.security.reason != new.security.reason {
            message?.security = new.security
            loadAvatar()
        }
    }

    func stop() {
        reading?.cancel()
        beside?.cancel()
        images.stop()
    }

    // MARK: Body

    func loadImages() {
        allowsImages = true
        load()
    }

    func retryImages() {
        let failed = failedImages.filter { !$0.hasPrefix("cid:") }
        Task {
            if !failed.isEmpty { try? await engine.forgetImageFailure(urls: Array(failed)) }
            load()
        }
    }

    func load(seed: Core.OpenedThread? = nil) {
        reading?.cancel()
        isLoading = true
        failure = nil
        reading = Task { await read(seed) }
    }

    private func read(_ seed: Core.OpenedThread?) async {
        do {
            let allowed: Bool
            if allowsImages { allowed = true } else if let seed { allowed = seed.imagesAllowed } else { allowed = try await engine.imagesAllowed(message: id) }
            var read: Core.Message
            // With no remote image, both policies give the same body.
            if let seed, !allowed || seed.message.remoteImagesBlocked == 0 { read = seed.message } else {
                read = try await engine.getMessageLazyImages(id: id, loadRemoteImages: allowed)
            }
            let key = revision + 1, html = read.html
            let sizes = await sizes(of: allowed ? ReaderHTML.remoteImages(html) : [])
            let page = await Task.detached(priority: .userInitiated) { ReaderHTML.prepare(html, key: key) { sizes[$0] } }.value
            try Task.checkCancellation()
            read.html = ""
            images.reset()
            (message, body, revision, showsImages, failedImages, lies, isLoading) = (read, page, key, allowed, [], [:], false)
            loadBeside()
        } catch {
            // A read that replaced this one owns the state now.
            guard !Task.isCancelled, !(error is CancellationError) else { return }
            isLoading = false
            failure = ReaderWords.sentence(error)
        }
    }

    /// The pixels of the images already on disk, so that their space is kept.
    private func sizes(of urls: [String]) async -> [String: (width: Int, height: Int)] {
        await withTaskGroup(of: (String, Core.ImageDims?).self) { [engine] group in
            for url in urls.prefix(ReaderHTML.maxImages) { group.addTask { (url, try? await engine.cachedImageDims(src: url)) } }
            var out: [String: (width: Int, height: Int)] = [:]
            for await (url, size) in group { if let size, size.ok { out[url] = (size.width, size.height) } }
            return out
        }
    }

    /// What shows beside the body, read after it: never before its first paint.
    private func loadBeside() {
        beside?.cancel()
        beside = Task {
            await readAvatar()
            if !Task.isCancelled, let method = try? await engine.unsubscribeMethod(messageID: id) { unsubscribe = method }
        }
        guard message?.truncated == true else { rest = .none; return }
        if isWhole { rest = .tooLong } else if rest == .none || rest == .failed { loadRest() }
    }

    /// Completes a body the sync stored only the start of.
    func loadRest() {
        rest = .loading
        Task {
            do {
                if try await engine.loadFullBody(messageID: id).whole {
                    isWhole = true
                    load()
                } else { rest = .tooLong }
            } catch { rest = .failed }
        }
    }

    func imageFailed(_ src: String) { failedImages.insert(src) }

    // MARK: Avatar

    func loadAvatar() { Task { await readAvatar() } }

    /// Core answers none that the images setting does not allow, and asks no host then.
    private func readAvatar() async {
        askedAvatar = true
        guard let read = try? await engine.senderAvatar(messageID: id, allowRemote: allowsImages) else { return }
        let data = read.data
        let image = data.isEmpty ? nil : await Task.detached { UIImage(data: data)?.preparingForDisplay() }.value
        if !Task.isCancelled { avatar = image }
    }
}
