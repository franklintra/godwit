import Foundation
import GodwitKit
import SwiftUI

/// The engine and what every screen shares. Screens keep their own lists and
/// reload them when `changes` moves.
@MainActor @Observable
final class AppModel {
    enum State: Equatable { case starting, ready, failed(String) }

    /// One per process, as the engine is: iOS starts the app without a window
    /// for a notification's action, a refresh or a shortcut (System/).
    static let shared = AppModel()

    private(set) var state = State.starting
    /// Calls before `ready` fail with EngineError.closed.
    let engine: Engine
    @ObservationIgnored private(set) lazy var actions = MailActions(model: self)
    let sync = SyncStatus()

    private(set) var accounts: [Core.Account] = []
    private(set) var folders: [Int: [Core.Folder]] = [:]
    private(set) var views: [Core.SavedView] = []
    private(set) var labels: [Core.Label] = []
    private(set) var codes: [Core.SignInCode] = []
    private(set) var settings = Core.Settings()
    /// Unread mail in every inbox: the app icon's badge and the widget.
    private(set) var unread = 0
    /// Accounts syncing now.
    private(set) var syncing: Set<Int> = []
    /// Moves when mail changed: `.task(id: model.changes)` reloads a list.
    private(set) var changes = 0
    /// Moves when drafts or the outbox changed.
    private(set) var draftChanges = 0
    /// Moves with a transfer to or from another device (deviceTransferStatus).
    private(set) var transfers = 0
    /// Every event, after the model took it.
    @ObservationIgnored var observers: [(Core.Event) -> Void] = []

    private var starting: Task<Void, Never>?
    private var dirty: Set<Part> = []
    private var refreshing: Task<Void, Never>?
    private enum Part { case accounts, folders, views, labels, codes, settings, mail, drafts }

    private init() {
        let engine = Engine { EngineBridge.shared.send($0) }
        self.engine = engine
        // One queue keeps the bytes in order on their way into the actor.
        let (bytes, into) = AsyncStream<Data?>.makeStream()
        EngineBridge.receive = { into.yield($0) }
        Task.detached { for await chunk in bytes { await engine.receive(chunk) } }
    }

    /// Starts the engine once: every caller waits for the same start. One that
    /// failed (before the first unlock, no file can be read) is tried again.
    func start() async {
        let task = starting ?? Task { await open() }
        starting = task
        await task.value
        if case .failed = state, starting == task { starting = nil }
    }

    private func open() async {
        state = .starting
        do {
            let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
            let language = Locale.preferredLanguages.first ?? "fr"
            let token = try await Task.detached(priority: .userInitiated) {
                try EngineBridge.shared.start(dataDir: .applicationSupportDirectory.appending(path: "Godwit"), language: language, version: version)
            }.value
            try await engine.hello(token: token)
            try await engine.setTimeZone(name: TimeZone.current.identifier)
            await DraftSession.sweep(engine, keeping: Windows.restoredDrafts())
            listen()
            await reload([.accounts, .folders, .views, .labels, .codes, .settings, .mail])
            state = .ready
            try? await engine.setUIReady(on: true)
            // iOS may have started the app without showing it.
            try? await engine.setUIForeground(on: UIApplication.shared.applicationState != .background)
        } catch {
            state = .failed(error.localizedDescription)
        }
        // The simulator run on GitHub waits for this line (fork-ios.yml).
        if ProcessInfo.processInfo.arguments.contains("--self-test") {
            print("GODWIT \(state) accounts=\(accounts.count) views=\(views.count)")
            fflush(stdout)
        }
    }

    func phaseChanged(_ phase: ScenePhase) {
        guard state == .ready else { return }
        switch phase {
        case .active:
            Task {
                // The user can have travelled: a time without a zone is read in his.
                try? await engine.setTimeZone(name: TimeZone.current.identifier)
                try? await engine.setUIForeground(on: true)
                await syncAll()
            }
        case .background:
            // Time to hand the last changes to the servers before iOS suspends the app.
            let app = UIApplication.shared
            var id = UIBackgroundTaskIdentifier.invalid
            id = app.beginBackgroundTask { app.endBackgroundTask(id) }
            Task {
                try? await engine.setUIForeground(on: false)
                try? await Task.sleep(for: .seconds(8))
                app.endBackgroundTask(id)
            }
        default: break
        }
    }

    /// Asks every account for new mail; the lists follow the events.
    func syncAll() async {
        await syncNow(accounts.filter { $0.kind != "local_archive" }.map(\.id))
    }

    func account(_ id: Int) -> Core.Account? { accounts.first { $0.id == id } }

    func save(_ settings: Core.Settings) async throws {
        self.settings = try await engine.setSettings(st: settings)
    }

    // MARK: Events

    private func listen() {
        Task { [engine] in
            do { for try await event in engine.subscribe() { take(event) } } catch {}
        }
    }

    private func take(_ event: Core.Event) {
        sync.take(event)
        switch event.type {
        case "sync.started": syncing.insert(event.accountID)
        case "sync.finished", "sync.failed":
            syncing.remove(event.accountID)
            mark([.accounts, .folders, .mail, .codes])
        case "message.received": mark([.mail, .codes, .folders, .views])
        case "messages.changed": mark(codes.isEmpty ? [.mail, .folders, .views] : [.mail, .folders, .views, .codes]) // a code's mail can leave the inbox
        case "accounts.changed", "identities.changed", "signatures.changed": mark([.accounts])
        case "folders.changed": mark([.folders])
        case "labels.changed": mark([.labels, .views, .mail]) // the engine announces a view's change with it too
        case "settings.changed": mark([.settings, .views, .mail])
        case "drafts.changed", "outbox.changed", "drafts.conflict": mark([.drafts])
        case "device_transfer.changed": transfers += 1
        case "simplelogin.changed": mark([.mail, .folders]) // which mail the inbox shows, and the names of its senders
        case "events.dropped":
            transfers += 1
            mark([.accounts, .folders, .views, .labels, .codes, .settings, .mail, .drafts])
        default: break
        }
        observers.forEach { $0(event) }
    }

    /// Events come in bursts: one reload every 300 ms takes them all.
    private func mark(_ parts: Set<Part>) {
        dirty.formUnion(parts)
        guard refreshing == nil else { return }
        refreshing = Task {
            try? await Task.sleep(for: .milliseconds(300))
            let parts = dirty
            dirty = []
            refreshing = nil
            await reload(parts)
        }
    }

    private func reload(_ parts: Set<Part>) async {
        if parts.contains(.settings), let v = try? await engine.getSettings() { settings = v }
        if parts.contains(.accounts), let v = try? await engine.listAccounts() { accounts = v.sorted { $0.position < $1.position } }
        if !parts.isDisjoint(with: [.accounts, .folders]) {
            for account in accounts { if let v = try? await engine.listFolders(accountID: account.id) { folders[account.id] = v } }
            unread = folders.values.joined().filter { $0.role == "inbox" }.reduce(0) { $0 + $1.unread }
        }
        if parts.contains(.views), let v = try? await engine.savedViews() { views = v }
        if parts.contains(.labels), let v = try? await engine.listLabels() { labels = v }
        if parts.contains(.codes), let v = try? await engine.recentSignInCodes(now: GoTime(Date())) { codes = v }
        if parts.contains(.mail) { changes += 1 }
        if parts.contains(.drafts) { draftChanges += 1 }
    }
}
