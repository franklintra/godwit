import Foundation
import GodwitKit
import SwiftUI

/// How each account's sync goes: what the sidebar's foot and an empty list
/// say. AppModel hands it every event.
@MainActor @Observable
final class SyncStatus {
    struct Failure: Equatable {
        /// core/conn's FailureKind: dns, connect, timeout, tls, auth, protocol, proxy_…
        var kind: String
        /// The first of the failures in a row.
        var since: Date
    }
    enum Health: Equatable {
        case fine
        /// Failing, and tried again without the user.
        case retrying(String)
        /// Only the user can mend it.
        case broken(String)
    }

    private(set) var failures: [Int: Failure] = [:]
    /// The syncs under way that said how far they are.
    private(set) var progress: [Int: Core.Progress] = [:]
    /// The end of each account's last good sync, kept between launches.
    private(set) var synced: [Int: Date]

    private static let key = "syncedAt"
    /// How long a failure that may clear by itself is left to do so, as on the desktop.
    private static let patience: TimeInterval = 30 * 60

    init() {
        let kept = UserDefaults.standard.dictionary(forKey: Self.key) as? [String: Date] ?? [:]
        synced = Dictionary(uniqueKeysWithValues: kept.compactMap { k, v in Int(k).map { ($0, v) } })
    }

    func take(_ event: Core.Event) {
        let id = event.accountID
        switch event.type {
        case "sync.started": progress[id] = nil
        case "sync.progress": if let p = event.progress { progress[id] = p }
        case "sync.failed":
            progress[id] = nil
            failures[id] = Failure(kind: event.kind, since: failures[id]?.since ?? .now)
        case "sync.finished":
            progress[id] = nil
            failures[id] = nil
            synced[id] = .now
            UserDefaults.standard.set(Dictionary(uniqueKeysWithValues: synced.map { (String($0), $1) }), forKey: Self.key)
        default: break
        }
    }

    /// The desktop's rules (app/sync_status.go, syncHealth).
    func health(_ account: Core.Account) -> Health {
        let failure = failures[account.id], host = account.receiving.host
        if account.status == "reauth_required" || failure?.kind == "auth" { return .broken("Connexion requise") }
        if !["ok", ""].contains(account.status) { return .broken("Trousseau indisponible") }
        guard let failure else { return .fine }
        if failure.kind == "tls" { return .broken("Problème de certificat") }
        if Date.now.timeIntervalSince(failure.since) >= Self.patience { return .broken("Échec de la synchronisation") }
        return switch failure.kind {
        case "dns": .retrying("Serveur \(host) introuvable")
        case "connect": .retrying("Impossible de joindre \(host)")
        case "timeout": .retrying("\(host) ne répond pas")
        default: .retrying("Nouvel essai en cours")
        }
    }

    /// Whether the account has never finished a sync here.
    func isFirstSync(_ account: Core.Account) -> Bool {
        account.kind != "local_archive" && synced[account.id] == nil
    }
}

extension AppModel {
    /// Asks these accounts' servers for new mail, all at once as the desktop
    /// does. It waits for them, but no more than 15 seconds for one that is
    /// slow: its sync goes on, and the lists follow the events.
    func syncNow(_ accounts: [Int]) async {
        let engine = engine
        let syncs = Task {
            await withTaskGroup { group in
                for id in accounts { group.addTask { try? await engine.syncNow(accountID: id) } }
            }
        }
        // Not a task group, which would wait for the syncs all the same.
        let (ended, end) = AsyncStream<Void>.makeStream()
        let done = Task { await syncs.value; end.finish() }
        let limit = Task { try? await Task.sleep(for: .seconds(15)); end.finish() }
        for await _ in ended {}
        done.cancel()
        limit.cancel()
    }
}
