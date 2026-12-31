import GodwitKit
import SwiftUI

/// The rows of a mailbox: what is read, what changed, what comes next. It
/// follows the engine's journal of changes (ADR 0051), so that new mail costs
/// the reading of the rows it touches and not of the whole list.
@MainActor @Observable
final class MailList {
    enum Older: Equatable { case idle, loading, done, waiting, failed(String) }

    let mailbox: Mailbox
    private(set) var rows: [MailRow] = []
    /// A view's groups; empty for a mailbox without any.
    private(set) var groups: [MailGroup] = []
    /// The list was read once.
    private(set) var isLoaded = false
    private(set) var isPaging = false
    /// Nothing is left to read on this device.
    private(set) var isComplete = false
    private(set) var problem: String?
    /// The mail the server holds and this device does not.
    private(set) var older = Older.idle

    /// Coming near this row reads the next page.
    @ObservationIgnored private(set) var pagingRow: MailRowID?
    @ObservationIgnored private weak var model: AppModel?
    @ObservationIgnored private var keys: [MailRangeKey] = []
    @ObservationIgnored private var ranges: [LoadedRange<MailRow>] = []
    @ObservationIgnored private var generation: UInt = 0
    /// Moves when the ranges are read anew: a page asked before that no longer fits.
    @ObservationIgnored private var epoch = 0
    @ObservationIgnored private let refresher = Refresher()
    @ObservationIgnored private var stale = false
    @ObservationIgnored private var day = Calendar.current.startOfDay(for: .now)

    init(mailbox: Mailbox) { self.mailbox = mailbox }

    /// The engine's lists shown, for an action on all of them.
    var views: [Core.View] { keys.map(\.view) }
    private var viewID: Int? { if case .view(let id) = mailbox { id } else { nil } }
    /// The folders whose older mail can be asked of the servers: the mailbox's
    /// own, or that of every account. A label, a view and the starred mail have none.
    private func folders(_ model: AppModel) -> [Core.Folder] {
        switch mailbox {
        case .folder(let account, let id): model.folders[account]?.filter { $0.id == id } ?? []
        case .unified(let role): model.accounts.compactMap { a in model.folders[a.id]?.first { $0.role == role } }
        default: []
        }
    }
    /// Whether the mail of the servers can follow this device's.
    var goesOn: Bool {
        switch mailbox {
        case .folder: true
        case .unified(let role): !role.hasPrefix("starred")
        default: false
        }
    }

    // MARK: Reading

    /// Follows what changed; `everything` reads the rows that did not change too.
    func refresh(_ model: AppModel, everything: Bool = false) async {
        self.model = model
        stale = stale || everything
        await refresher.run { await self.read(model) }
    }

    private func read(_ model: AppModel) async {
        let written = model.actions.written
        let everything = stale || day != Calendar.current.startOfDay(for: .now)
        stale = false
        do {
            // The generation first: what is read after it holds every change up to it.
            let delta = try await model.engine.changes(since: generation)
            // What every row shows may differ, or the engine cannot name the conversations (the desktop's changes.rows).
            let all = everything || !isLoaded || delta.reset || delta.allThreads || delta.settings || delta.senderLists || delta.addressBooks || delta.allAccounts
            if let viewID {
                if all || delta.allMail || !delta.mail.isEmpty || !delta.threads.isEmpty || delta.views || delta.labels { try await readView(viewID, model) }
            } else {
                try await readRanges(delta, all: all, model)
            }
            generation = delta.generation
            day = Calendar.current.startOfDay(for: .now)
            isLoaded = true
            problem = nil
            withAnimation { model.actions.settle(written) }
        } catch {
            stale = stale || everything
            // The rows stay: only an empty list has nothing better to say.
            problem = MailActions.explain(error)
            isLoaded = true
        }
    }

    private func readView(_ id: Int, _ model: AppModel) async throws {
        let want = Dictionary(uniqueKeysWithValues: (groups.isEmpty ? [MailGroup(id: "other", name: "", total: 0, rows: rows, cursor: "")] : groups).map { ($0.id, $0.rows.count) })
        let read = try await MailReader(model).groups(view: id, want: want)
        epoch += 1
        // A view without groups of its own is one plain list, which the engine calls "other".
        let grouped = model.views.first { $0.id == id }?.doc.groups.isEmpty == false
        flatView = grouped ? nil : read.first
        show(rows: grouped ? [] : read.first?.rows ?? [], groups: grouped ? read : [])
        isComplete = !read.contains { !$0.cursor.isEmpty }
    }
    @ObservationIgnored private var flatView: MailGroup?

    private func readRanges(_ delta: Core.Delta, all: Bool, _ model: AppModel) async throws {
        let reader = MailReader(model)
        let now = Self.ranges(of: mailbox, model)
        if all || now != keys {
            let want = now == keys ? ranges.map(\.rows.count) : now.map { _ in 0 }
            // Several lists show as one: a small page of each fills the screen.
            let size = now.count > 1 ? 30 : 50
            var read = [LoadedRange<MailRow>](repeating: .init(), count: now.count)
            try await withThrowingTaskGroup(of: (Int, LoadedRange<MailRow>).self) { group in
                for (i, key) in now.enumerated() { group.addTask { (i, try await reader.start(key, want: want[i], page: size)) } }
                for try await (i, range) in group { read[i] = range }
            }
            epoch += 1
            (keys, ranges) = (now, read)
        } else {
            for (i, key) in keys.enumerated() where key.account == 0 || delta.allMail || delta.labels || delta.mail.contains(key.account) {
                if key.flat {
                    if !delta.threads.isEmpty || delta.allMail || !delta.mail.isEmpty {
                        ranges[i] = try await reader.start(key, want: ranges[i].rows.count, page: 50)
                        epoch += 1
                    }
                } else if !delta.threads.isEmpty {
                    ranges[i].merge(try await reader.changed(key, ids: delta.threads), of: Set(delta.threads))
                }
            }
        }
        show(rows: ranges.merged(), groups: [])
        isComplete = ranges.nextToRead() == nil
    }

    private func show(rows new: [MailRow], groups: [MailGroup]) {
        if new != rows { rows = new }
        if groups != self.groups { self.groups = groups }
        pagingRow = new.count > 15 ? new[new.count - 15].id : nil
    }

    /// The engine's lists that make up a mailbox. It has unified lists of the
    /// inboxes and of the starred mail only (core.View): the others are one
    /// folder of each account.
    private static func ranges(of mailbox: Mailbox, _ model: AppModel) -> [MailRangeKey] {
        let flat = !model.settings.threadView
        func view(_ set: (inout Core.View) -> Void) -> Core.View { var v = Core.View(); set(&v); return v }
        func folder(_ f: Core.Folder) -> MailRangeKey {
            MailRangeKey(view: view { $0.folderID = f.id }, account: f.accountID, flat: flat || f.role == "sent")
        }
        switch mailbox {
        case .unified(let role) where role == "inbox" || role.hasPrefix("starred"): return [MailRangeKey(view: view { $0.unified = role }, flat: flat)]
        case .unified(let role): return model.accounts.compactMap { a in model.folders[a.id]?.first { $0.role == role } }.map(folder)
        case .folder(let account, let id):
            if let f = model.folders[account]?.first(where: { $0.id == id }) { return [folder(f)] }
            return [MailRangeKey(view: view { $0.folderID = id }, account: account, flat: flat)]
        case .label(let id): return [MailRangeKey(view: view { $0.labelID = id }, flat: flat)]
        case .view, .masked: return []
        }
    }

    // MARK: Going on

    func loadMore() async {
        guard let model, isLoaded, !isPaging else { return }
        if viewID != nil { if let flatView { await loadMore(group: flatView.id) }; return }
        guard ranges.nextToRead() != nil else { return await loadOlder() }
        isPaging = true
        defer { isPaging = false }
        let reader = MailReader(model), before = rows.count
        do {
            // One of several lists can bring rows that must wait for another's.
            while rows.count == before, let i = ranges.nextToRead() {
                let asked = epoch
                let next = try await reader.page(keys[i], cursor: ranges[i].cursor, limit: keys.count > 1 ? 30 : 50)
                guard asked == epoch else { continue } // read anew meanwhile: ask again from its end
                ranges[i].append(next.rows, cursor: next.cursor)
                show(rows: ranges.merged(), groups: [])
                isComplete = ranges.nextToRead() == nil
            }
        } catch { model.actions.fail(error) }
    }

    func loadMore(group id: String) async {
        guard let model, let viewID, !isPaging else { return }
        let group = flatView.map { $0.id == id ? $0 : nil } ?? groups.first { $0.id == id }
        guard let group, !group.cursor.isEmpty else { return }
        isPaging = true
        defer { isPaging = false }
        let epoch = epoch
        do {
            let page = try await model.engine.viewGroupPage(id: viewID, groupID: id, cursor: group.cursor, limit: 50)
            let more = try await MailReader(model).rows(page.items)
            guard epoch == self.epoch else { return }
            let have = Set(group.rows.map(\.id))
            var grown = group
            grown.rows += more.filter { !have.contains($0.id) }
            grown.cursor = page.nextCursor
            if flatView != nil {
                flatView = grown
                show(rows: grown.rows, groups: [])
                isComplete = grown.cursor.isEmpty
            } else {
                show(rows: [], groups: groups.map { $0.id == id ? grown : $0 })
                isComplete = !groups.contains { !$0.cursor.isEmpty }
            }
        } catch { model.actions.fail(error) }
    }

    /// Asks a server for a page of mail from before what this device keeps.
    /// Of several accounts, the one whose mail stops first is asked, so that
    /// the list goes on by date: one page each time its end is reached.
    func loadOlder(retry: Bool = false) async {
        guard let model, isComplete, older == .idle || retry else { return }
        if retry { refused = [:] }
        guard let folder = nextFolder(model) else { return older = rest }
        older = .loading
        do {
            if try await !model.engine.loadOlder(folderID: folder.id) { ended.insert(folder.id) }
            // The new rows come before the state moves: the foot, still in sight, would ask again.
            await refresh(model, everything: true)
        } catch let error as EngineError where error.is(ErrorCode.notSynced) {
            unsynced.insert(folder.id)
        } catch {
            if let why = MailActions.explain(error) { refused[folder.id] = why }
        }
        older = nextFolder(model) == nil ? rest : .idle
    }

    @ObservationIgnored private var ended: Set<Int> = []
    @ObservationIgnored private var unsynced: Set<Int> = []
    @ObservationIgnored private var refused: [Int: String] = [:]

    private func nextFolder(_ model: AppModel) -> Core.Folder? {
        let left = folders(model).filter { !ended.contains($0.id) && !unsynced.contains($0.id) && refused[$0.id] == nil }
        guard left.count > 1 else { return left.first }
        var oldest: [Int: Int] = [:]
        for row in rows { oldest[row.target.accountID] = row.date } // newest first: the last one stays
        return left.max { oldest[$0.accountID] ?? .max < oldest[$1.accountID] ?? .max }
    }

    /// Where the list stands with nothing left to ask.
    private var rest: Older {
        // The first sync fills the folder; its end asks again.
        if !unsynced.isEmpty { return .waiting }
        return refused.values.first.map(Older.failed) ?? .done
    }

    /// The first sync ended: older mail can be asked for.
    func synced() {
        unsynced = []
        if older == .waiting { older = .idle }
    }

    // MARK: Showing an action at once

    /// Shows op on the rows before the engine has done it; the next read says what is true.
    func patch(_ op: MailOperation, _ ids: Set<MailRowID>, _ model: AppModel) {
        func patched(_ row: MailRow) -> MailRow {
            guard ids.contains(row.id) else { return row }
            var row = row
            switch op {
            case .read(let on): row.unread = on ? 0 : row.count
            case .star(let on): row.starred = on ? row.count : 0
            case .label(let id, let on):
                row.chips.removeAll { $0.id == id }
                if on, let l = model.labels.first(where: { $0.id == id }) { row.chips.append(.init(l)) }
            default: break
            }
            return row
        }
        for i in ranges.indices where ranges[i].rows.contains(where: { ids.contains($0.id) }) {
            ranges[i].replace(ranges[i].rows.map(patched), cursor: ranges[i].cursor)
        }
        if let rows = flatView?.rows { flatView?.rows = rows.map(patched) }
        show(rows: rows.map(patched), groups: groups.map { g in var g = g; g.rows = g.rows.map(patched); return g })
    }
}
