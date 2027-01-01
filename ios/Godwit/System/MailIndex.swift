import CoreSpotlight
import GodwitKit
import SwiftUI

/// The kept mail in the device's own search (Spotlight): its sender, its subject
/// and the start of its text. The index stays on the device, and is closed while
/// it is locked.
///
/// The engine compares what Spotlight was given with the mail it holds and gives
/// the difference in small steps (core/deviceindex.go): a pass that iOS cuts
/// short goes on at the next one, and what was deleted always leaves. Mail of the
/// trash and the junk and sign-in codes never come out of it.
@MainActor
final class MailIndex {
    static let shared = MailIndex()

    /// Réglages › Confidentialité. On until the user turns it off.
    static let key = "spotlight"
    private static let tokenKey = "spotlightToken"
    private static let faultsKey = "spotlight.faults"
    private static let step = 200

    private let index = CSSearchableIndex(name: "mail", protectionClass: .complete)
    private let keeper = Keeper()
    private var engine: Engine { AppModel.shared.engine }
    private let refresher = Refresher()
    private var soon: Task<Void, Never>?
    /// The engine's journal (Changes): what changed since this.
    private var generation: UInt = 0
    /// Conversations that changed and were not compared yet; all: any mail may have.
    private var changed: Set<Int> = []
    private var all = true
    private var lastFull = ContinuousClock.now - .seconds(3600)
    /// The index is known to be the one that the engine's notes are about.
    private var isClaimed = false

    private var isOn: Bool { UserDefaults.standard.object(forKey: Self.key) as? Bool ?? true }
    private var defaults: UserDefaults { .standard }

    private init() {
        keeper.lost = { [weak self] in self?.startOver() }
        index.indexDelegate = keeper
        for name in [UIApplication.protectedDataDidBecomeAvailableNotification, .NSProcessInfoPowerStateDidChange] {
            NotificationCenter.default.addObserver(forName: name, object: nil, queue: .main) { _ in
                MainActor.assumeIsolated { MailIndex.shared.wake(after: .seconds(3)) }
            }
        }
    }

    // MARK: When

    func take(_ event: Core.Event) {
        switch event.type {
        case "messages.changed", "message.received", "labels.changed", "accounts.changed", "folders.changed", "sync.finished", "snoozed.changed", "events.dropped": wake(after: .seconds(1))
        default: break
        }
    }

    /// Events come in bursts: one pass takes them all.
    func wake(after wait: Duration) {
        guard isOn || defaults.string(forKey: Self.tokenKey) != nil, soon == nil else { return }
        soon = Task {
            try? await Task.sleep(for: wait)
            guard !Task.isCancelled else { return }
            soon = nil
            await refresher.run { await self.pass() }
        }
    }

    /// The user's switch.
    func turn(on: Bool) {
        defaults.set(on, forKey: Self.key)
        all = true
        soon?.cancel()
        soon = nil
        wake(after: .zero)
    }

    /// iOS lost its index, or asks for all of it again.
    private func startOver() {
        defaults.removeObject(forKey: Self.tokenKey)
        (isClaimed, all) = (false, true)
        if isOn { wake(after: .seconds(1)) }
    }

    // MARK: A pass

    /// Whether work that the user does not wait for may go on: it is for a phone that is at ease.
    private var mayFill: Bool { !ProcessInfo.processInfo.isLowPowerModeEnabled && ProcessInfo.processInfo.thermalState.rawValue < ProcessInfo.ThermalState.serious.rawValue }

    private func pass() async {
        // Locked, the index cannot be written: what changes meanwhile waits for the unlock.
        guard AppModel.shared.state == .ready, CSSearchableIndex.isIndexingAvailable(), UIApplication.shared.isProtectedDataAvailable else { return }
        do {
            guard isOn else { return try await empty() }
            let token = try await claim()
            let delta = try await engine.changes(since: generation)
            generation = delta.generation
            if delta.reset || delta.allMail || delta.allThreads || delta.allAccounts || !delta.accounts.isEmpty { all = true }
            changed.formUnion(delta.threads)
            // Comparing all mail reads every row: a third of a second for 50,000, and not at each event.
            if all, ContinuousClock.now - lastFull < .seconds(20) {
                wake(after: .seconds(20))
                if changed.isEmpty { return }
                let some = changed
                if try await compare(Array(some), token) { changed.subtract(some) }
                return
            }
            guard all || !changed.isEmpty else { return }
            let (wasAll, some) = (all, changed)
            if wasAll { lastFull = .now }
            (all, changed) = (false, [])
            do {
                if try await !compare(wasAll ? [] : Array(some), token) { // locked, or a low battery
                    all = all || wasAll
                    changed.formUnion(some)
                }
            } catch {
                // Nothing is forgotten: the next pass compares again.
                all = all || wasAll
                changed.formUnion(some)
                throw error
            }
        } catch {
            // No space, no index or an engine that stopped: the next event tries again.
        }
    }

    /// Steps through the difference; false when it stopped before the end.
    private func compare(_ threads: [Int], _ token: Data) async throws -> Bool {
        var before = 0
        while true {
            let step = try await engine.nextDeviceIndex(threadIDs: threads, before: before, limit: Self.step)
            if !step.add.isEmpty || !step.remove.isEmpty {
                // Turned off or locked meanwhile.
                guard isOn, UIApplication.shared.isProtectedDataAvailable else { return false }
                try await Self.write(step, token, to: Shared(index: index))
                try await engine.deviceIndexed(added: step.add.map { mail in
                    var ref = Core.IndexedRef()
                    (ref.id, ref.threadID, ref.stamp) = (mail.id, mail.threadID, mail.stamp)
                    return ref
                }, removed: step.remove)
            }
            before = step.next
            if step.more { continue }
            guard before != 0 else { return true }
            // A long fill leaves the phone to the user between two steps, and waits for better days on a low battery.
            guard mayFill else { return false }
            try await Task.sleep(for: .milliseconds(150))
        }
    }

    /// The system's index takes calls from any thread.
    private struct Shared: @unchecked Sendable { let index: CSSearchableIndex }

    /// Off the main thread: a step makes 200 items.
    @concurrent nonisolated private static func write(_ step: Core.DeviceIndexStep, _ token: Data, to shared: Shared) async throws {
        let index = shared.index, items = step.add.map(item)
        index.beginBatch()
        if !items.isEmpty { index.indexSearchableItems(items, completionHandler: nil) }
        if !step.remove.isEmpty { index.deleteSearchableItems(withIdentifiers: step.remove.map(name), completionHandler: nil) }
        // The index tells by this that it is still the one the engine's notes are about.
        try await index.endBatch(withClientState: token)
    }

    nonisolated private static func name(_ id: Int) -> String { "mail-\(id)" }
    nonisolated static func id(_ name: String) -> Int? { name.hasPrefix("mail-") ? Int(name.dropFirst(5)) : nil }

    nonisolated private static func item(_ mail: Core.IndexedMail) -> CSSearchableItem {
        let entity = MailEntity(mail)
        let item = CSSearchableItem(uniqueIdentifier: name(mail.id), domainIdentifier: "account-\(mail.accountID)", attributeSet: entity.attributeSet)
        item.associateAppEntity(entity, priority: 0)
        // Without it, iOS forgets an item after a month.
        item.expirationDate = .distantFuture
        return item
    }

    // MARK: Whose index it is

    /// The engine's notes can be about another index: a restored iPhone has the mail and no index. Both start over then.
    private func claim() async throws -> Data {
        if isClaimed, let token = defaults.string(forKey: Self.tokenKey) { return Data(token.utf8) }
        var state: Data?
        do { state = try await index.fetchLastClientState() } catch {
            // A passing fault must not cost the whole index; one that lasts does.
            let faults = defaults.integer(forKey: Self.faultsKey) + 1
            defaults.set(faults, forKey: Self.faultsKey)
            if defaults.string(forKey: Self.tokenKey) != nil, faults < 4 { throw error }
        }
        defaults.removeObject(forKey: Self.faultsKey)
        if let token = defaults.string(forKey: Self.tokenKey), state == Data(token.utf8) {
            isClaimed = true
            return Data(token.utf8)
        }
        try await index.deleteAllSearchableItems()
        try await engine.resetDeviceIndex()
        let token = UUID().uuidString
        index.beginBatch()
        try await index.endBatch(withClientState: Data(token.utf8))
        defaults.set(token, forKey: Self.tokenKey)
        (isClaimed, all) = (true, true)
        return Data(token.utf8)
    }

    /// The switch is off: nothing stays. It is tried again until iOS has done it.
    private func empty() async throws {
        guard defaults.string(forKey: Self.tokenKey) != nil else { return }
        try await index.deleteAllSearchableItems()
        try await engine.resetDeviceIndex()
        defaults.removeObject(forKey: Self.tokenKey)
        isClaimed = false
    }

    /// iOS asks for items again here, on a queue of its own.
    private final class Keeper: NSObject, CSSearchableIndexDelegate, @unchecked Sendable {
        @MainActor var lost: (() -> Void)?

        func searchableIndex(_ index: CSSearchableIndex, reindexAllSearchableItemsWithAcknowledgementHandler done: @escaping () -> Void) {
            nonisolated(unsafe) let done = done
            Task { @MainActor in
                lost?()
                done()
            }
        }

        func searchableIndex(_ index: CSSearchableIndex, reindexSearchableItemsWithIdentifiers ids: [String], acknowledgementHandler done: @escaping () -> Void) {
            self.searchableIndex(index, reindexAllSearchableItemsWithAcknowledgementHandler: done)
        }
    }
}
