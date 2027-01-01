import GodwitKit
import SwiftUI
import UserNotifications

/// The Godwit account (core/syncaccount.go, ADR 0078): how it goes, and what
/// comes by it that the user is told of: a draft that Hermes prepared, and one
/// that two devices changed.
@MainActor @Observable
final class GodwitAccount {
    static let shared = GodwitAccount()

    private(set) var state = Core.SyncAccount()
    /// It was read once.
    private(set) var isLoaded = false
    /// Moves when the account or its devices changed.
    private(set) var changes = 0
    /// The programs whose drafts wait for the user, with how many.
    private(set) var prepared: [Core.ProgramDrafts] = []
    /// The drafts with two versions, until the user has thrown one away.
    private(set) var versions: [DraftVersions] = GodwitAccount.kept("draftVersions") ?? [] { didSet { Self.keep(versions, "draftVersions") } }
    /// The lists of drafts that the user looks at: what comes shows there, and is not announced.
    @ObservationIgnored private var lists: Set<Mailbox> = []

    /// Whether a prepared draft is announced. A choice of this device, as the account's other notifications are.
    static let announces = "announcesPreparedDrafts"

    @ObservationIgnored private var marks = GodwitAccount.kept("preparedDrafts") ?? PreparedDrafts(since: .now) { didSet { if marks != oldValue { Self.keep(marks, "preparedDrafts") } } }
    @ObservationIgnored private let refresher = Refresher()
    @ObservationIgnored private var waiting: Task<Void, Never>?
    private var model: AppModel { .shared }
    private var engine: Engine { model.engine }

    private init() {}

    // MARK: Following the engine

    func take(_ event: Core.Event) {
        switch event.type {
        case "syncaccount.changed":
            changes += 1
            soon()
        case "drafts.conflict":
            tell(event)
            soon()
        case "drafts.changed", "outbox.changed", "accounts.changed", "events.dropped": soon()
        default: break
        }
    }

    /// Hermes writes a draft in several steps: one reading takes them all.
    private func soon() {
        guard waiting == nil else { return }
        waiting = Task {
            try? await Task.sleep(for: .milliseconds(700))
            waiting = nil
            await refresh()
        }
    }

    func refresh() async {
        guard model.state == .ready else { return }
        await refresher.run { await self.read() }
    }

    /// The account alone, for the page that shows when it was last heard: no event says so.
    func readState() async {
        guard model.state == .ready, var now = try? await engine.getSyncAccount() else { return }
        #if DEBUG
        now = Demo.account ?? now
        #endif
        // What its other devices had before is no news here.
        if now.on, !state.on, isLoaded { marks.since = .now }
        if now != state { withAnimation { state = now } }
        isLoaded = true
    }

    private func read() async {
        await readState()
        guard let drafts = try? await Self.drafts(engine, accounts: model.accounts.map(\.id)) else { return }
        let counts = Dictionary(grouping: PreparedDrafts.of(drafts), by: \.program).map { program, all in
            var n = Core.ProgramDrafts()
            (n.program, n.count) = (program, all.count)
            return n
        }.sorted { ($1.count, $0.program) < ($0.count, $1.program) }
        if counts != prepared { withAnimation { prepared = counts } }
        let ids = Set(drafts.map(\.id))
        let both = versions.filter { ids.contains($0.own) && ids.contains($0.other) }
        if both != versions { withAnimation { versions = both } }
        await announce(drafts)
    }

    /// The drafts of these accounts that are not in the outbox.
    nonisolated static func drafts(_ engine: Engine, accounts: [Int]) async throws -> [Core.Draft] {
        var all: [Core.Draft] = []
        for account in accounts {
            var cursor = ""
            repeat {
                let page = try await engine.listDraftsPage(accountID: account, cursor: cursor, limit: 0)
                all += page.drafts
                cursor = page.nextCursor
            } while !cursor.isEmpty
        }
        #if DEBUG
        return await Demo.signed(all)
        #else
        return all
        #endif
    }

    // MARK: When iOS lets the app run

    /// One exchange in the background, with what it brings announced. It ends by
    /// itself: the engine gives up on a server that does not answer.
    func round() async {
        guard (try? await engine.getSyncAccount().on) == true else { return }
        try? await engine.syncAccountNow()
        await refresh()
    }

    /// The user leaves: the last words typed go to the other devices before iOS suspends the app.
    func handOver() {
        guard state.on else { return }
        let awake = Awake()
        Task {
            try? await Task.sleep(for: .seconds(1)) // an open draft is being saved
            try? await engine.syncAccountNow()
            awake.end()
        }
    }

    // MARK: Prepared drafts

    /// Whether the list of this mailbox, which has them, is in sight.
    func looks(at list: Mailbox, _ on: Bool) {
        if !on { lists.remove(list) } else if lists.insert(list).inserted { soon() }
    }

    private func announce(_ drafts: [Core.Draft]) async {
        let center = UNUserNotificationCenter.current()
        if !lists.isEmpty { marks.looked(at: drafts) }
        // Read, sent or deleted, here or elsewhere.
        if !marks.waits(drafts) { center.removeDeliveredNotifications(withIdentifiers: [Self.preparedID]) }
        guard let news = marks.news(drafts, except: Set(versions.map(\.other)), shows: model.settings.notifyPreview),
              UserDefaults.standard.object(forKey: Self.announces) as? Bool ?? true else { return }
        // iOS asks the user once, the first time there is something to say.
        if UIApplication.shared.applicationState == .active { await Self.allow() }
        await post(news.title, news.body, as: Self.preparedID, draft: news.draft)
    }

    private static let preparedID = "prepared"

    /// Whether iOS shows the app's notifications; it asks the user who was never asked.
    @discardableResult
    static func allow() async -> Bool { (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge, .sound])) ?? false }

    nonisolated static func isRefused() async -> Bool {
        await UNUserNotificationCenter.current().notificationSettings().authorizationStatus == .denied
    }

    /// draft: what a tap opens, 0 for the list of them.
    private func post(_ title: String, _ body: String, as id: String, draft: Int) async {
        let content = UNMutableNotificationContent()
        (content.title, content.body, content.sound, content.threadIdentifier) = (title, body, .default, id)
        content.userInfo = [MailNotification.draft: draft]
        try? await UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: id, content: content, trigger: nil))
    }

    // MARK: Two versions

    /// What to say of a drafts.conflict. leads: the draft to open, 0 for the list of them, nil for nothing to see.
    private static func words(_ event: Core.Event) -> (title: String, text: String, leads: Int?)? {
        switch event.kind {
        case "device_newer", "device_older":
            ("Deux versions d'un brouillon", "Un brouillon a aussi été modifié sur un autre appareil. Les deux versions sont gardées.", 0)
        case "server_newer", "local_newer":
            ("Deux versions d'un brouillon", "Un brouillon a aussi été modifié dans une autre app. Les deux versions sont gardées.", 0)
        case "server_gone": ("Brouillon supprimé ailleurs", "Une autre app a envoyé ou supprimé un brouillon. Il reste ici.", 0)
        case "sent_elsewhere" where event.draftID != 0:
            ("Message envoyé ailleurs", "Un autre appareil envoie ce message. Ce que vous avez ajouté ici reste dans les brouillons.", event.draftID)
        case "sent_elsewhere": ("Message envoyé ailleurs", "Un autre appareil envoie ce message. Il ne part donc pas d'ici.", nil)
        case "taken_back": ("Envoi repris ailleurs", "Vous avez repris ce message sur un autre appareil. Il ne part donc pas d'ici.", nil)
        default: nil
        }
    }

    private func tell(_ event: Core.Event) {
        if event.ownDraftID != 0, event.draftID != 0 { versions.append(.init(own: event.ownDraftID, other: event.draftID)) }
        guard let (title, text, leads) = Self.words(event) else { return }
        // Nobody sees the app: what it shows would be gone when it opens.
        guard UIApplication.shared.applicationState != .background else {
            Task { await post(title, text, as: "draft-\(event.kind)", draft: leads ?? 0) }
            return
        }
        let actions = model.actions
        Task {
            await actions.untilFree()
            var done = MailActions.Done(text: "\(text)", seconds: 10)
            if let leads {
                done.undo = { await SystemServices.shared.open(draft: leads) }
                done.button = leads == 0 ? "Voir" : "Ouvrir"
            }
            actions.show(done)
        }
    }

    // MARK: Kept between launches

    private static func kept<T: Decodable>(_ key: String) -> T? { UserDefaults.standard.data(forKey: key).flatMap { try? JSONDecoder().decode(T.self, from: $0) } }
    private static func keep(_ value: some Encodable, _ key: String) { UserDefaults.standard.set(try? JSONEncoder().encode(value), forKey: key) }
}
