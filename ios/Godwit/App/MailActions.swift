import GodwitKit
import SwiftUI

/// A row of a list: conversations and messages have separate numbers.
enum MailRowID: Hashable, Sendable { case thread(Int), message(Int) }

/// What an action takes: a conversation, or one message of it (a search's result, sent mail).
struct MailTarget: Hashable, Sendable {
    var threadID: Int
    /// 0 when unknown.
    var accountID = 0
    /// Set when the row is this message alone.
    var message: Core.MessageSummary?

    var id: MailRowID { message.map { .message($0.id) } ?? .thread(threadID) }
}

enum MailOperation: Hashable, Sendable {
    case archive, trash, junk
    /// Back to its account's inbox: out of the archive, the junk or the trash.
    case inbox
    case move(Core.Folder)
    /// Out of the trash or the junk, for good.
    case purge
    case read(Bool), star(Bool)
    case label(Int, Bool)
    /// Out of the inbox until a time; what waits already gets the new one.
    case snooze(Date)

    /// The engine's feature it needs (core.ActionFeatures).
    fileprivate var feature: String? {
        switch self {
        case .archive, .trash, .junk, .inbox, .move: "move"
        case .purge: "purge"
        case .read: "seen"
        case .star: "flagged"
        case .label, .snooze: nil
        }
    }
    /// Whether it takes only the mail that the mailbox shows: the rest of the conversation stays where it is.
    fileprivate var moves: Bool { feature == "move" || feature == "purge" }
}

/// What the user does to conversations, each with its undo. A row leaves the
/// lists at once (`leaving`) and comes back if the engine refuses.
@MainActor @Observable
final class MailActions {
    struct Done: Identifiable {
        let id = UUID()
        var text: LocalizedStringKey
        var undo: (() async -> Void)?
        /// How long it shows.
        var seconds = 6.0
        /// What undo is called: some lead somewhere instead.
        var button: LocalizedStringKey = "Annuler"
    }

    /// The last action, shown by UndoToast until it is replaced or times out.
    private(set) var last: Done?
    /// What went wrong, in the user's words; UndoToast shows it.
    var failure: String?
    /// Rows an action takes out of the lists: true once the engine has written it.
    private(set) var leaving: [MailRowID: Bool] = [:]
    @ObservationIgnored private unowned let model: AppModel
    /// The write under way: the next one waits, so that they land in the user's order.
    @ObservationIgnored private var tail: Task<Void, Never>?
    private var engine: Engine { model.engine }

    init(model: AppModel) { self.model = model }

    /// Shows an action done elsewhere (a send with its undo).
    func show(_ done: Done) { withAnimation { (failure, last) = (nil, done) } }
    /// Waits until no sheet hides the toast, and until the last one is over: the « Annuler » of a send.
    func untilFree() async {
        let router = Router.shared
        for await isFree in Observations({ !router.isCovered && self.last == nil && self.failure == nil }) where isFree { break }
    }
    func dismiss(_ id: UUID) { if last?.id == id { withAnimation { last = nil } } }
    func fail(_ error: any Error) { if let text = Self.explain(error) { withAnimation { failure = text } } }

    func undo() async {
        guard let done = last else { return }
        withAnimation { last = nil }
        await done.undo?()
    }

    // MARK: The rows that leave

    /// The rows whose action the engine has written: a list that reads itself
    /// again after this has what it needs to `settle` them.
    var written: Set<MailRowID> { Set(leaving.filter(\.value).keys) }

    /// A list has read the mail again since these were written: it shows them if they are still there.
    func settle(_ rows: Set<MailRowID>) {
        for row in rows where leaving[row] == true { leaving[row] = nil }
    }

    /// Whether op takes mail out of what the mailbox lists (the desktop's leavesView).
    func leaves(_ op: MailOperation, _ mailbox: Mailbox?) -> Bool {
        if op == .purge { return true }
        switch mailbox {
        case .folder(let account, let id):
            return leaves(op, role: role(of: id, in: account), folder: id, account: account)
        case .unified(let role) where role != "starred" && !role.contains(":"):
            return leaves(op, role: role, folder: 0, account: 0)
        case .label, .view: return op == .trash || op == .junk
        default: return false
        }
    }

    private func leaves(_ op: MailOperation, role: String, folder: Int, account: Int) -> Bool {
        switch op {
        case .trash: role != "trash"
        case .junk: role != "junk"
        // Where a server keeps all mail in one place (Gmail), archiving only takes it out of the inbox.
        case .archive: role != "archive" && (role == "inbox" || account != 0 && !keepsAllMail(account))
        case .inbox: role != "inbox"
        case .move(let to): to.id != folder
        case .snooze: role == "inbox"
        default: false
        }
    }

    private func role(of folder: Int, in account: Int) -> String {
        model.folders[account]?.first { $0.id == folder }?.role ?? ""
    }

    private func keepsAllMail(_ id: Int) -> Bool {
        guard let account = model.account(id) else { return false }
        return account.features.isEmpty ? account.provider == "gmail" : account.features["all_mail"]?.level == .supported
    }

    // MARK: Doing it

    /// Does op to the targets as the mailbox shows them; nil when they are in
    /// no mailbox, as a search's results. false when a part of it failed.
    /// wherever is for the reader: it can show mail that the mailbox does not
    /// (from a notification, or a search closed since), which is taken where it is.
    @discardableResult
    func perform(_ op: MailOperation, on targets: [MailTarget], in mailbox: Mailbox?, wherever: Bool = false) async -> Bool {
        guard !targets.isEmpty else { return true }
        let op = plain(op, in: mailbox)
        if leaves(op, mailbox) { withAnimation { for t in targets { leaving[t.id] = false } } }
        let before = tail
        let work = Task {
            await before?.value
            return await run(op, targets, mailbox, wherever)
        }
        tail = Task { _ = await work.value }
        return await work.value
    }

    /// A move to a folder with a role is that role's action, as on the desktop:
    /// only a move into the archive from a folder other than the inbox stays a move.
    private func plain(_ op: MailOperation, in mailbox: Mailbox?) -> MailOperation {
        guard case .move(let to) = op else { return op }
        switch to.role {
        case "trash": return .trash
        case "junk": return .junk
        case "inbox": return .inbox
        case "archive":
            if case .folder(let account, let id) = mailbox, role(of: id, in: account) != "inbox" { return op }
            return .archive
        default: return op
        }
    }

    /// What one action did, account by account.
    private struct Outcome {
        /// The targets the engine changed.
        var changed: Set<MailRowID> = []
        var failed: Set<MailRowID> = []
        var problems: [String] = []
        var archives: [Core.ArchiveUndo] = []
        /// Where an undo puts mail back: from the folder it went to, to the one it was in.
        var returns: [Return: [Int]] = [:]
        /// The other labels that Gmail's trash took off, put on again after that.
        var labels = Core.ArchiveUndo()
        var purged: [Int] = []
        var snoozes: [Core.SnoozeUndo] = []
        /// The accounts of those.
        var snoozed: Set<Int> = []
        /// All of it was already where op puts mail.
        var wasThere = false
        struct Return: Hashable { var from: Int; var to: Int }
    }

    private func run(_ op: MailOperation, _ targets: [MailTarget], _ mailbox: Mailbox?, _ wherever: Bool) async -> Bool {
        var out = Outcome()
        var conversations = op == .archive && archivesConversations(targets, mailbox)
        if conversations, wherever, mailbox?.role(model) == "inbox" { conversations = await isInInbox(targets) }
        if case .snooze(let until) = op {
            await snooze(targets, until, &out)
        } else if conversations {
            await archiveConversations(targets, &out)
        } else {
            await change(op, targets, mailbox, wherever, &out)
        }
        withAnimation {
            // Another action on the same row has its own say on whether it leaves.
            for t in targets where leaves(op, mailbox) {
                leaving[t.id] = out.changed.contains(t.id) && !out.failed.contains(t.id) ? true : nil
            }
            if let problem = out.problems.first {
                failure = out.problems.count > 1 ? out.problems.formatted(.list(type: .and, width: .narrow)) : problem
            }
            if let done = done(op, out, targets) { last = done }
        }
        return out.failed.isEmpty
    }

    /// The engine archives whole conversations in one call: it takes their mail
    /// out of the inbox and leaves the rest. From another folder, the mail that
    /// the folder shows is archived instead.
    private func archivesConversations(_ targets: [MailTarget], _ mailbox: Mailbox?) -> Bool {
        if targets.contains(where: { $0.message != nil }) { return false }
        switch mailbox {
        case .folder(let account, let id): return role(of: id, in: account) == "inbox"
        case .unified(let role): return role == "inbox" || role.hasPrefix("starred")
        default: return true
        }
    }

    private func isInInbox(_ targets: [MailTarget]) async -> Bool {
        var unread = Outcome() // what cannot be read is said by the action itself
        let inboxes = Set(model.folders.values.joined().filter { $0.role == "inbox" }.map(\.id))
        return await messages(of: targets, &unread).contains { !inboxes.isDisjoint(with: $0.message.folderIDs) }
    }

    private func archiveConversations(_ targets: [MailTarget], _ out: inout Outcome) async {
        // An account without an archive refuses the whole call: each has its own.
        for (account, targets) in Dictionary(grouping: targets, by: \.accountID).sorted(by: { $0.key < $1.key }) {
            let ids = targets.map(\.id)
            do {
                if account != 0 { try check(.archive, account) }
                let undo = try await engine.archiveThreads(threadIDs: targets.map(\.threadID))
                out.changed.formUnion(ids)
                if !undo.moved.isEmpty || !undo.marks.isEmpty { out.archives.append(undo) }
            } catch {
                out.failed.formUnion(ids)
                note(error, account, &out)
            }
        }
    }

    /// The engine puts whole conversations away, of one account at a time so
    /// that one that refuses leaves the others. Only their mail in the inbox goes.
    private func snooze(_ targets: [MailTarget], _ until: Date, _ out: inout Outcome) async {
        let awake = Awake() // the first time of an account asks its server
        defer { awake.end() }
        for (account, targets) in Dictionary(grouping: targets, by: \.accountID).sorted(by: { $0.key < $1.key }) {
            let known = targets.filter { $0.threadID != 0 }
            do {
                let undo = try await engine.snooze(threadIDs: Array(Set(known.map(\.threadID))), until: GoTime(until))
                out.changed.formUnion(known.map(\.id))
                out.snoozes.append(undo)
                out.snoozed.insert(account)
            } catch {
                out.failed.formUnion(targets.map(\.id))
                note(error, account, &out)
            }
        }
        Snoozes.shared.push(out.snoozed)
        await Snoozes.shared.refresh()
        if !out.changed.isEmpty { Task { await Snoozes.shared.allow() } }
    }

    /// Brings conversations back to the inbox now. The undo puts only that mail away again, until its time.
    func unsnooze(_ threads: [Int]) async {
        let accounts = Set(Snoozes.shared.waiting.filter { threads.contains($0.thread.id) }.map(\.thread.accountID))
        do {
            let undo = try await engine.unsnooze(threadIDs: threads)
            Snoozes.shared.push(accounts)
            show(Done(text: threads.count > 1 ? "\(threads.count) de retour dans la boîte de réception" : "De retour dans la boîte de réception") {
                do { try await self.engine.undoUnsnooze(u: undo) } catch { self.fail(error) }
                Snoozes.shared.push(accounts)
                await Snoozes.shared.refresh()
            })
        } catch { fail(error) }
        await Snoozes.shared.refresh()
    }

    private struct Piece { var row: MailRowID; var message: Core.MessageSummary; var whole: Bool }

    private func change(_ op: MailOperation, _ targets: [MailTarget], _ mailbox: Mailbox?, _ wherever: Bool, _ out: inout Outcome) async {
        var pieces = await messages(of: targets, &out)
        let accountOf = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0.accountID) })
        let roles = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0.role) })
        if op.moves {
            let goal = switch op { case .trash: "trash"; case .archive: "archive"; default: "" }
            out.wasThere = !pieces.isEmpty && pieces.allSatisfy { Self.isIn([goal], $0, roles) }
            do {
                let all = pieces
                pieces = try await shown(all, in: mailbox, roles)
                if wherever {
                    let here = Set(pieces.map(\.row))
                    pieces += elsewhere(all.filter { !here.contains($0.row) }, op, roles)
                }
            } catch { return refuse(targets, error, &out) }
        }
        if case .label(let label, let on) = op {
            do {
                try await engine.setLabel(messageIDs: pieces.map(\.message.id), labelID: label, on: on)
                out.changed.formUnion(pieces.map(\.row))
            } catch { refuse(targets, error, &out) }
            return
        }
        var byAccount: [Int: [Piece]] = [:]
        for p in pieces {
            // Gmail kept it under no label that shows: there is nothing on the server to change.
            guard p.message.folderID != 0, let account = accountOf[p.message.folderID] else { continue }
            if op.moves, op != .trash, op != .purge, op != .archive, p.whole, roles[p.message.folderID] == "sent", !isFolder(mailbox) {
                continue // a whole conversation moves, but what the user sent stays sent
            }
            if case .move(let to) = op, to.accountID != account { continue }
            byAccount[account, default: []].append(p)
        }
        for (account, pieces) in byAccount.sorted(by: { $0.key < $1.key }) {
            do {
                try check(op, account)
                for start in stride(from: 0, to: pieces.count, by: 500) {
                    try await write(op, Array(pieces[start..<min(start + 500, pieces.count)]), account, mailbox, &out)
                }
                out.changed.formUnion(pieces.map(\.row))
            } catch {
                out.failed.formUnion(pieces.map(\.row))
                note(error, account, &out)
            }
        }
    }

    /// One account's messages: the engine takes no others in the same call.
    private func write(_ op: MailOperation, _ pieces: [Piece], _ account: Int, _ mailbox: Mailbox?, _ out: inout Outcome) async throws {
        let from = if case .folder(_, let id) = mailbox { id } else { 0 }
        let ids = pieces.map(\.message.id)
        /// Notes the folders that each message leaves (core's target.leaves), but for those already where they go.
        func remember(_ to: Int, _ out: inout Outcome) {
            for m in pieces.map(\.message) {
                let inbox = m.folderIDs.first { role(of: $0, in: account) == "inbox" }
                let origin = from != 0 && m.folderIDs.contains(from) ? from : inbox ?? m.folderID
                guard to != 0, origin != to else { continue }
                out.returns[.init(from: to, to: origin), default: []].append(m.id)
                guard op == .trash || op == .junk, keepsAllMail(account) else { continue }
                for other in m.folderIDs where other != origin && other != to && role(of: other, in: account) != "archive" {
                    var label = Core.ArchivedMessage()
                    (label.id, label.from, label.to) = (m.id, other, origin)
                    out.labels.moved.append(label)
                }
            }
        }
        func folder(_ role: String) -> Int { model.folders[account]?.first { $0.role == role }?.id ?? 0 }
        switch op {
        case .archive:
            // 0: the engine finds the account's archive.
            let undo = try await engine.archiveMessages(ids: ids, folderID: 0)
            if !undo.moved.isEmpty { out.archives.append(undo) }
        case .trash:
            try await engine.delete(ids: ids)
            remember(folder("trash"), &out)
        case .junk:
            try await engine.moveToRole(ids: ids, role: "junk")
            remember(folder("junk"), &out)
        case .inbox:
            let to = folder("inbox")
            guard to != 0 else { throw Refusal(text: "Boîte de réception introuvable.") }
            try await engine.moveFrom(ids: ids, from: from, folderID: to)
            remember(to, &out)
        case .move(let to):
            try await engine.moveFrom(ids: ids, from: from, folderID: to.id)
            remember(to.id, &out)
        case .purge:
            try await engine.deleteForever(ids: ids)
            // A local archive's are gone at once.
            if model.account(account)?.kind != "local_archive" { out.purged += ids }
        // Sent mail reads as read whatever its flags (core.Thread): there is nothing to mark.
        case .read(let on): try await flag(#"\Seen"#, on, pieces.filter { role(of: $0.message.folderID, in: account) != "sent" })
        case .star(let on): try await flag(#"\Flagged"#, on, pieces)
        case .label, .snooze: break
        }
    }

    private func flag(_ flag: String, _ on: Bool, _ pieces: [Piece]) async throws {
        let ids = pieces.filter { $0.message.flags.contains(flag) != on }.map(\.message.id)
        if !ids.isEmpty { try await engine.setFlags(ids: ids, add: on ? [flag] : [], remove: on ? [] : [flag]) }
    }

    /// The messages of the targets, in order. The engine has no call that reads
    /// several conversations: a few are read at a time.
    private func messages(of targets: [MailTarget], _ out: inout Outcome) async -> [Piece] {
        var found: [Int: Result<[Core.MessageSummary], any Error>] = [:]
        let threads = Array(Set(targets.filter { $0.message == nil }.map(\.threadID)))
        await withTaskGroup(of: (Int, Result<[Core.MessageSummary], any Error>).self) { [engine] group in
            func read(_ id: Int) {
                group.addTask {
                    do { return (id, .success(try await engine.getThread(id: id).messages)) } catch { return (id, .failure(error)) }
                }
            }
            threads.prefix(6).forEach(read)
            var next = threads.dropFirst(6)
            for await (id, result) in group {
                found[id] = result
                if let id = next.popFirst() { read(id) }
            }
        }
        var pieces: [Piece] = []
        for t in targets {
            if let m = t.message { pieces.append(.init(row: t.id, message: m, whole: false)); continue }
            switch found[t.threadID] {
            case .success(let ms): pieces += ms.map { .init(row: t.id, message: $0, whole: true) }
            case .failure(let error): refuse([t], error, &out)
            case nil: break
            }
        }
        return pieces
    }

    /// The messages the mailbox lists: an action on a conversation in the inbox
    /// leaves its mail in other folders alone (the desktop's inView). A view's
    /// rows and a search's are whole, wherever their mail is.
    private func shown(_ pieces: [Piece], in mailbox: Mailbox?, _ roles: [Int: String]) async throws -> [Piece] {
        switch mailbox {
        case .folder(_, let id):
            let sent = roles[id] == "sent"
            return pieces.filter { p in
                // A list's mail through the user's address is in Sent on Gmail, but Sent does not list it while it is in the inbox.
                p.message.folderIDs.contains(id) && !(sent && p.message.listMail && p.message.folderIDs.contains { roles[$0] == "inbox" })
            }
        case .unified(let role) where role.hasPrefix("starred"):
            return pieces.filter { $0.message.flags.contains(#"\Flagged"#) }
        case .unified(let role):
            return pieces.filter { $0.message.folderIDs.contains { roles[$0] == role } }
        case .label(let label):
            let labels = try await engine.messageLabels(ids: pieces.map(\.message.id))
            return pieces.filter { p in labels[p.message.id]?.contains { $0.labelID == label } == true }
        default: return pieces
        }
    }

    /// Mail of the reader that its mailbox does not show. A message alone is
    /// taken as it is. Of a conversation, only a delete takes what the user sent
    /// or is writing, and what was already thrown away stays unless it is all there is.
    private func elsewhere(_ pieces: [Piece], _ op: MailOperation, _ roles: [Int: String]) -> [Piece] {
        if op == .trash || op == .purge { return pieces }
        let received = pieces.filter { !$0.whole || !Self.isIn(["sent", "drafts"], $0, roles) }
        let kept = received.filter { !$0.whole || !Self.isIn(["trash", "junk"], $0, roles) }
        return kept.isEmpty ? received : kept
    }

    private static func isIn(_ names: Set<String>, _ piece: Piece, _ roles: [Int: String]) -> Bool {
        piece.message.folderIDs.contains { names.contains(roles[$0] ?? "") }
    }

    private func isFolder(_ mailbox: Mailbox?) -> Bool { if case .folder = mailbox { true } else { false } }

    // MARK: What is said of it

    private func done(_ op: MailOperation, _ out: Outcome, _ targets: [MailTarget]) -> Done? {
        let n = targets.filter { out.changed.contains($0.id) && !out.failed.contains($0.id) }.count
        guard n > 0 else {
            guard out.failed.isEmpty, op.moves else { return nil }
            if out.wasThere { return Done(text: op == .trash ? "Déjà dans la corbeille" : "Déjà archivé") }
            return Done(text: "Rien à déplacer : le message n'est plus ici")
        }
        let rows = Set(targets.map(\.id))
        switch op {
        case .read, .star, .label: return nil
        case .snooze(let until): return Done(text: "\(SnoozeWords.returns(until))", undo: back(rows, out))
        case .purge: return Done(text: n > 1 ? "\(n) supprimés définitivement" : "Supprimé définitivement", undo: out.purged.isEmpty ? nil : back(rows, out))
        case .archive:
            // The engine moves nothing that is out of the inbox already.
            return out.archives.isEmpty ? Done(text: out.wasThere ? "Déjà archivé" : "Déjà hors de la boîte de réception") : Done(text: n > 1 ? "\(n) archivés" : "Archivé", undo: back(rows, out))
        case .trash:
            if out.wasThere { return Done(text: "Déjà dans la corbeille") }
            return Done(text: n > 1 ? "\(n) supprimés" : "Supprimé", undo: out.returns.isEmpty ? nil : back(rows, out))
        case .junk: return Done(text: "Déplacé dans les indésirables", undo: out.returns.isEmpty ? nil : back(rows, out))
        case .inbox: return Done(text: "Déplacé dans la boîte de réception", undo: out.returns.isEmpty ? nil : back(rows, out))
        case .move(let to): return Done(text: "Déplacé dans « \(to.shownName) »", undo: out.returns.isEmpty ? nil : back(rows, out))
        }
    }

    private func back(_ rows: Set<MailRowID>, _ out: Outcome) -> () async -> Void {
        { [weak self] in
            guard let self else { return }
            withAnimation { for row in rows { self.leaving[row] = nil } }
            // One that fails leaves the others to come back.
            for undo in out.archives {
                do { try await engine.undoArchiveThreads(u: undo) } catch { fail(error) }
            }
            for undo in out.snoozes {
                do { try await engine.undoSnooze(u: undo) } catch { fail(error) }
            }
            if !out.snoozes.isEmpty {
                Snoozes.shared.push(out.snoozed)
                await Snoozes.shared.refresh()
            }
            for (way, ids) in out.returns {
                do { try await engine.moveFrom(ids: ids, from: way.from, folderID: way.to) } catch { fail(error) }
            }
            if !out.labels.moved.isEmpty {
                do { try await engine.undoArchiveThreads(u: out.labels) } catch { fail(error) }
            }
            if !out.purged.isEmpty {
                do {
                    let gone = try await engine.undoPurge(ids: out.purged)
                    if gone > 0 { throw Refusal(text: "Une partie était déjà supprimée définitivement. Le reste est rétabli.") }
                } catch { fail(error) }
            }
        }
    }

    /// Empties the trash or the junk that the mailbox shows, in each of its accounts.
    func empty(_ mailbox: Mailbox) async {
        let folders: [Core.Folder] = switch mailbox {
        case .folder(let account, let id): model.folders[account]?.filter { $0.id == id } ?? []
        case .unified(let role): model.accounts.compactMap { a in model.folders[a.id]?.first { $0.role == role } }
        default: []
        }
        var out = Outcome()
        for folder in folders where folder.role == "trash" || folder.role == "junk" {
            do {
                try check(.purge, folder.accountID)
                out.purged += try await engine.emptyFolder(folderID: folder.id)
            } catch { note(error, folder.accountID, &out) }
        }
        withAnimation {
            if !out.problems.isEmpty { failure = out.problems.formatted(.list(type: .and, width: .narrow)) }
            if !out.purged.isEmpty { last = Done(text: out.purged.count > 1 ? "\(out.purged.count) supprimés définitivement" : "Supprimé définitivement", undo: back([], out)) }
            else if out.problems.isEmpty { last = Done(text: "Il n'y a rien à supprimer") }
        }
    }

    private struct Refusal: Error { var text: String }

    private func check(_ op: MailOperation, _ account: Int) throws {
        guard let f = op.feature, let support = model.account(account)?.features[f], support.level == .unsupported else { return }
        let why = switch op {
        case .purge: "Son serveur ne permet pas de supprimer un message définitivement."
        case .read, .star: "Son serveur ne garde pas cette marque."
        default: "Son serveur ne permet pas de déplacer les messages."
        }
        throw Refusal(text: why)
    }

    private func refuse(_ targets: [MailTarget], _ error: any Error, _ out: inout Outcome) {
        out.failed.formUnion(targets.map(\.id))
        note(error, 0, &out)
    }

    /// Keeps a problem once, with its account's name when there are several.
    private func note(_ error: any Error, _ account: Int, _ out: inout Outcome) {
        guard var text = Self.explain(error) else { return }
        if model.accounts.count > 1, let a = model.account(account) { text = "\(a.shownName) : \(text)" }
        if !out.problems.contains(text) { out.problems.append(text) }
    }

    /// An error of the engine in the user's words; nil for a cancellation.
    static func explain(_ error: any Error) -> String? {
        if let refusal = error as? Refusal { return refusal.text }
        // Away from the settings, it also says where to go.
        if let code = (error as? EngineError)?.code, [ErrorCode.authFailed, ErrorCode.invalidGrant, ErrorCode.secretNotFound].contains(code) {
            return "Le serveur a refusé la connexion. Reconnectez le compte dans les réglages."
        }
        let text = EngineMessage.text(error)
        return text.isEmpty ? nil : text
    }
}

extension Core.Account {
    /// How the lists name it.
    var shownName: String { alias.isEmpty ? (kind == "local_archive" && !name.isEmpty ? name : email) : alias }
}

extension Core.Folder {
    /// Mail's name for a folder with a role, else the last part of its own.
    var shownName: String {
        switch role {
        case "inbox": "Boîte de réception"
        case "flagged": "Suivis"
        case "drafts": "Brouillons"
        case "sent": "Envoyés"
        case "archive": "Archives"
        case "junk": "Indésirables"
        case "trash": "Corbeille"
        default: delim.isEmpty ? name : name.components(separatedBy: delim).last { !$0.isEmpty } ?? name
        }
    }
}

/// « Archivé · Annuler » for a few seconds, or what went wrong.
struct UndoToast: View {
    /// Over a sheet, which hides the toast of the lists: only what went wrong.
    var inSheet = false
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        let actions = model.actions
        Group {
            if inSheet, router.isSheetSmall { EmptyView() } else if let failure = actions.failure {
                HStack(spacing: 12) {
                    Label(failure, systemImage: "exclamationmark.triangle.fill")
                        .symbolRenderingMode(.multicolor).fixedSize(horizontal: false, vertical: true)
                    Button("OK") { withAnimation { actions.failure = nil } }.fontWeight(.semibold).frame(minWidth: 44, minHeight: 44)
                }
                .modifier(Toast(bottom: bottom))
                .task(id: failure) {
                    if !inSheet { AccessibilityNotification.Announcement(failure).post() }
                    try? await Task.sleep(for: .seconds(10))
                    if !Task.isCancelled, actions.failure == failure { withAnimation { actions.failure = nil } }
                }
            } else if !inSheet, let done = actions.last {
                HStack(spacing: 16) {
                    Text(done.text)
                    if done.undo != nil {
                        Button(done.button) { Task { await actions.undo() } }.fontWeight(.semibold).frame(minHeight: 44)
                    }
                }
                .modifier(Toast(bottom: bottom))
                .task(id: done.id) {
                    try? await Task.sleep(for: .seconds(done.seconds))
                    if !Task.isCancelled { actions.dismiss(done.id) }
                }
            }
        }
    }

    /// Above the lists' bottom bar, and above a compose sheet that is down to its title.
    private var bottom: CGFloat { inSheet ? 12 : router.isSheetSmall ? 92 : 64 }

    private struct Toast: ViewModifier {
        let bottom: CGFloat
        func body(content: Content) -> some View {
            content
                .padding(.horizontal, 20).padding(.vertical, 4).frame(minHeight: 52)
                .glassEffect()
                .padding(.horizontal, 16).padding(.bottom, bottom)
                .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }
}

extension View {
    /// Says what goes wrong while this sheet is open.
    func showsFailures() -> some View { overlay(alignment: .bottom) { UndoToast(inSheet: true) } }
}
