import GodwitKit
import Observation
import SwiftUI
import UserNotifications
import WidgetKit

/// What the app shows outside its window, and what comes from there: the badge,
/// the widgets, the notifications, the shares. It needs no scene, because iOS
/// also starts the app without one.
@MainActor
final class SystemServices {
    static let shared = SystemServices()

    private let model = AppModel.shared
    /// Of the main window in front.
    private var router: Router { .shared }
    private var engine: Engine { model.engine }
    private var publishing: Task<Void, Never>?
    /// The accounts whose marks the widgets have.
    private var marked: [String]?
    /// The last tap on a notification: an older one that still waits gives way.
    private var opening = UUID()

    func launched() {
        SharedInbox.sweep()
        MailExport.sweep()
        model.observers.append { Snoozes.shared.take($0) }
        model.observers.append { GodwitAccount.shared.take($0) }
        model.observers.append { MailIndex.shared.take($0) }
        NewMailIntent.open = {
            Router.shared.sheet = .compose(.new())
            Windows.shared.raise(.shared)
        }
        let model = model
        watch { model.accounts.map { "\($0.email) \($0.icon)" } } then: { [weak self] _ in self?.publishSoon() }
        watch { [model.state == .ready ? 1 : 0, model.changes, model.unread] } then: { [weak self] _ in self?.publishSoon() }
        watch { [model.settings.notifyPreview, model.settings.unreadOnAppIcon] } then: { [weak self] _ in self?.publishSoon() }
        // What still waits, and its notifications.
        watch { [model.state == .ready, model.settings.notifyPreview] } then: { state in if state[0] { await Snoozes.shared.refresh() } }
        watch { model.state == .ready } then: { ready in if ready { await KeptRange.shared.moveOnce() } }
        watch { model.state == .ready } then: { ready in if ready { await GodwitAccount.shared.refresh() } }
        watch { Windows.shared.threads } then: { $0.forEach(Snoozes.shared.seen) }
        watch { model.views.map(\.name) } then: { _ in GodwitShortcuts.updateAppShortcutParameters() }
        watch { PushRegistration.Wish(model) } then: { wish in if wish.isReady { await PushRegistration.shared.refresh(model: model) } }
        watch { Router.shared.pendingMessageID } then: { [weak self] (id: String?) in
            guard let id else { return }
            Router.shared.pendingMessageID = nil
            var mail = PushedMail()
            mail.messageID = id
            Task { await self?.open(mail) }
        }
        // Several shares can wait: the next one comes when the sheet of the last is gone.
        watch { Router.shared.sheet == nil } then: { [weak self] free in if free, model.state == .ready { await self?.takeShare() } }
    }

    func phaseChanged(_ phase: ScenePhase) {
        switch phase {
        case .active:
            Task {
                await model.start()
                await takeShare()
                await Snoozes.shared.refresh()
                await publish()
                await PushRegistration.shared.refresh(model: model)
                await MailJobs.shared.resume()
                // Once the user has what they came for.
                MailIndex.shared.wake(after: .seconds(4))
            }
        case .background:
            BackgroundRefresh.schedule()
            GodwitAccount.shared.handOver()
            Task { await publish() }
        default: break
        }
    }

    private func watch<Value: Equatable & Sendable>(
        _ value: @escaping @MainActor @Sendable () -> Value, then: @escaping @MainActor (Value) async -> Void
    ) {
        Task {
            var last: Value?
            for await now in Observations(value) where now != last {
                last = now
                await then(now)
            }
        }
    }

    /// Opens what the share extension left as a new mail.
    func takeShare() async {
        await model.start()
        // Without an account it waits in its box for one.
        guard model.state == .ready, !model.accounts.isEmpty else { return }
        // Each has a window of its own where there are windows, else the next waits for the end of this one's sheet.
        repeat {
            guard let request = SharedInbox.take() else { return }
            router.sheet = .compose(request)
        } while router.sheet == nil
    }

    // MARK: Finding a mail

    /// The accounts with this address; every account when there is none.
    func accounts(_ email: String) -> [Core.Account] {
        let own = model.accounts.filter { $0.email.caseInsensitiveCompare(email) == .orderedSame }
        return own.isEmpty ? model.accounts : own
    }

    /// Asks these accounts for new mail, all at once, and hands them what waits here.
    func sync(_ accounts: [Core.Account]) async {
        let engine = engine
        await withTaskGroup(of: Void.self) { group in
            for id in accounts.map(\.id) { group.addTask { try? await engine.syncNow(accountID: id) } }
        }
    }

    /// The copies of the mail, from the sender the push named, in the account it was pushed for. One that is not
    /// here yet is asked of the server: a push can be faster than the engine.
    func find(_ mail: PushedMail, for limit: Duration) async throws -> [Core.MessageRef] {
        guard !mail.messageID.isEmpty else { return [] }
        let accounts = accounts(mail.account)
        let ids = Set(accounts.map(\.id))
        func stored() async throws -> [Core.MessageRef] {
            PushMatch.copies(try await engine.findMessagesByMessageID(messageID: mail.messageID), from: mail.from).filter { ids.contains($0.accountID) }
        }
        var found = try await stored()
        guard found.isEmpty else { return found }
        // The inbox comes first in a sync: the mail is here long before the end of it.
        let synced = Flag()
        Task { await sync(accounts); synced.isUp = true }
        let end = ContinuousClock.now + limit
        while found.isEmpty, ContinuousClock.now < end {
            let last = synced.isUp
            try await Task.sleep(for: .milliseconds(400))
            found = try await stored()
            if last { break }
        }
        return found
    }

    private final class Flag { var isUp = false }

    // MARK: Notifications

    /// A push came while the app is on screen.
    func arrived(_ mail: PushedMail?) async {
        await model.start()
        await sync(accounts(mail?.account ?? ""))
        await publish()
    }

    /// The user tapped a push, or one of its actions.
    func answered(_ action: String, text: String?, mail: PushedMail?) async {
        switch action {
        case UNNotificationDefaultActionIdentifier:
            guard let mail else { return router.show(.inbox) }
            // iOS shows the app when this returns: the mail opens as soon as it is there.
            Task { await open(mail) }
        case MailNotification.read: await MailJobs.shared.sort(mail, .read)
        case MailNotification.archive: await MailJobs.shared.sort(mail, .archive)
        case MailNotification.reply: await MailJobs.shared.reply(text ?? "", to: mail)
        default: break
        }
    }

    /// Opens a conversation that came back. The engine, asleep at the time,
    /// brings it back as it starts.
    func open(thread id: Int) async {
        opening = UUID()
        let router = router
        router.show(.inbox)
        await model.start()
        guard model.state == .ready else { return }
        await Snoozes.shared.refresh()
        router.show(thread: id)
        Snoozes.shared.seen(id)
    }

    /// Opens a message that the engine holds, by its number: a result of Spotlight, a shortcut.
    func open(message id: Int) async {
        opening = UUID()
        let router = router
        await model.start()
        guard model.state == .ready else { return }
        guard let thread = try? await engine.getMessageText(id: id).threadID, thread != 0 else {
            model.actions.failure = "Ce message n'est plus sur cet \(PairingUI.device)."
            return
        }
        router.show(router.mailbox)
        router.open(.init(thread: thread, message: id))
    }

    /// Opens a draft that a notification or a toast is about, or the list of them for 0. What the user does in a sheet goes first.
    func open(draft id: Int) async {
        opening = UUID()
        let router = router
        router.show(.unified("drafts"))
        await model.start()
        guard id != 0, model.state == .ready, router.sheet == nil, (try? await engine.getDraft(id: id)) != nil, router.sheet == nil else { return }
        router.sheet = .compose(.init(start: .draft(id)))
    }

    /// Opens a mail, waiting for the sync that brings it.
    func open(_ mail: PushedMail) async {
        let turn = UUID()
        opening = turn
        let router = router
        router.show(.inbox)
        await model.start()
        guard model.state == .ready else { return }
        let found = (try? await find(mail, for: .seconds(25))) ?? []
        // The user went elsewhere meanwhile: stay there.
        guard opening == turn, router.mailbox == .inbox, router.thread == nil, router.archived == nil else { return }
        if let ref = found.first {
            router.show(thread: ref.threadID)
        } else {
            model.actions.failure = "Ce message n'est pas encore arrivé dans Godwit. Vérifiez la connexion, puis actualisez la boîte de réception."
        }
    }

    // MARK: Badge, widgets and delivered notifications

    private func publishSoon() {
        guard publishing == nil else { return }
        publishing = Task {
            try? await Task.sleep(for: .seconds(1))
            publishing = nil
            await publish()
        }
    }

    /// Writes what the engine knows now over what the notification extension guessed.
    func publish() async {
        guard model.state == .ready else { return }
        let settings = model.settings
        var inboxes: [Core.Folder] = []
        var inbox = Core.View()
        inbox.unified = "inbox"
        guard let page = try? await engine.listThreads(v: inbox, cursor: "", limit: InboxSnapshot.limit) else { return }
        for account in model.accounts {
            guard let folders = try? await engine.listFolders(accountID: account.id) else { return }
            inboxes += folders.filter { $0.role == "inbox" }
        }
        let unread = inboxes.reduce(0) { $0 + $1.unread }
        let snapshot = InboxSnapshot(mail: page.items.map { thread in
            InboxMail(
                link: appLink("thread", id: String(thread.id)), sender: Self.name(of: thread.from),
                subject: thread.subject, snippet: thread.snippet, date: thread.lastDate.date, isUnread: thread.unread > 0,
                account: model.account(thread.accountID)?.email)
        })
        let preferences = SharedPreferences(showsContent: settings.notifyPreview, showsBadge: settings.unreadOnAppIcon)
        if SharedStore.get(.preferences) != preferences { SharedStore.set(preferences, .preferences) }
        let redrawn = await publishMarks()
        if redrawn || SharedStore.get(.unread) != unread || SharedStore.get(.inbox) != snapshot {
            SharedStore.set(unread, .unread)
            SharedStore.set(snapshot, .inbox)
            WidgetCenter.shared.reloadAllTimelines()
        }
        try? await UNUserNotificationCenter.current().setBadgeCount(preferences.showsBadge ? unread : 0)
        await clearDelivered(inboxes: Set(inboxes.map(\.id)))
    }

    /// Draws the accounts' marks for the widgets; true when they changed.
    private func publishMarks() async -> Bool {
        let accounts = model.accounts.count > 1 ? model.accounts : []
        let now = accounts.map { "\($0.id) \($0.email) \($0.icon) \($0.provider)" }
        guard now != marked else { return false }
        var marks: AccountMarks = [:], whole = true
        for account in accounts {
            if let png = await MarkStore.shared.png(account) { marks[account.email.lowercased()] = png } else { whole = false }
        }
        // One that could not be read yet is tried again the next time.
        if whole { marked = now }
        guard SharedStore.get(.marks) != marks else { return false }
        SharedStore.set(marks, .marks)
        return true
    }

    /// Takes away the notifications of mail that was read, archived or deleted, here or elsewhere.
    private func clearDelivered(inboxes: Set<Int>) async {
        var done: [String] = []
        for (id, sealed) in await Self.delivered() {
            guard let mail = PushedMail(sealed: sealed), !mail.messageID.isEmpty else { continue }
            let own = Set(accounts(mail.account).map(\.id))
            let found = PushMatch.copies((try? await engine.findMessagesByMessageID(messageID: mail.messageID)) ?? [], from: mail.from).filter { own.contains($0.accountID) }
            // None: its sync has not come yet.
            guard !found.isEmpty else { continue }
            if found.allSatisfy({ $0.flags.contains(#"\Seen"#) || inboxes.isDisjoint(with: $0.folderIDs + [$0.folderID]) }) { done.append(id) }
        }
        if !done.isEmpty { UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: done) }
    }

    private nonisolated static func delivered() async -> [(id: String, sealed: String)] {
        await UNUserNotificationCenter.current().deliveredNotifications().compactMap { note in
            (note.request.content.userInfo[MailNotification.sealed] as? String).map { (note.request.identifier, $0) }
        }
    }

    /// The name in "Name <address>", or the address.
    static func name(of from: String) -> String {
        guard let end = from.lastIndex(of: "<") else { return from }
        let name = from[..<end].trimmingCharacters(in: .whitespaces.union(["\""]))
        return name.isEmpty ? from[from.index(after: end)...].trimmingCharacters(in: ["<", ">", " "]) : name
    }
}

/// Runs body for at most limit. What takes longer goes on by itself: a sync is
/// not worth breaking off, and the engine takes up what is left of it later.
@MainActor
func within(_ limit: Duration, _ body: @escaping @MainActor () async -> Void) async {
    let (over, end) = AsyncStream<Void>.makeStream()
    Task { await body(); end.finish() }
    let clock = Task { try? await Task.sleep(for: limit); end.finish() }
    for await _ in over {}
    clock.cancel()
}

/// Keeps iOS from suspending the app, from its making to `end`: about 30 s at
/// most once the user has left. Each one must end.
@MainActor
final class Awake {
    private var id = UIBackgroundTaskIdentifier.invalid

    init() { id = UIApplication.shared.beginBackgroundTask { self.end() } }

    func end() {
        guard id != .invalid else { return }
        UIApplication.shared.endBackgroundTask(id)
        id = .invalid
    }
}
