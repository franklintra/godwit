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

    /// The engine's feature it needs (core.ActionFeatures).
    fileprivate var feature: String? {
        switch self {
        case .archive, .trash, .junk, .inbox, .move: "move"
        case .purge: "purge"
        case .read: "seen"
        case .star: "flagged"
        case .label: nil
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
    /// What the list on screen shows, for the actions of the reader and the
    /// menus; nil for a search, whose mail can be anywhere.
    @ObservationIgnored var mailbox: Mailbox?

    @ObservationIgnored private unowned let model: AppModel
    /// The write under way: the next one waits, so that they land in the user's order.
    @ObservationIgnored private var tail: Task<Void, Never>?
    private var engine: Engine { model.engine }

    init(model: AppModel) { self.model = model }

    func archive(_ threads: [Int]) async { await perform(.archive, on: targets(threads), in: mailbox) }
    func trash(_ threads: [Int]) async { await perform(.trash, on: targets(threads), in: mailbox) }
    func junk(_ threads: [Int]) async { await perform(.junk, on: targets(threads), in: mailbox) }
    func setRead(_ read: Bool, _ threads: [Int]) async { await perform(.read(read), on: targets(threads), in: mailbox) }
    func setStarred(_ on: Bool, _ threads: [Int]) async { await perform(.star(on), on: targets(threads), in: mailbox) }
    private func targets(_ threads: [Int]) -> [MailTarget] { threads.map { MailTarget(threadID: $0) } }

    /// Shows an action done elsewhere (a send with its undo).
    func show(_ done: Done) { withAnimation { (failure, last) = (nil, done) } }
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
    @discardableResult
    func perform(_ op: MailOperation, on targets: [MailTarget], in mailbox: Mailbox?) async -> Bool {
        guard !targets.isEmpty else { return true }
        let op = plain(op, in: mailbox)
        if leaves(op, mailbox) { withAnimation { for t in targets { leaving[t.id] = false } } }
        let before = tail
        let work = Task {
            await before?.value
            return await run(op, targets, mailbox)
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
        struct Return: Hashable { var from: Int; var to: Int }
    }

    private func run(_ op: MailOperation, _ targets: [MailTarget], _ mailbox: Mailbox?) async -> Bool {
        var out = Outcome()
        if op == .archive, archivesConversations(targets, mailbox) {
            await archiveConversations(targets, &out)
        } else {
            await change(op, targets, mailbox, &out)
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

    private struct Piece { var row: MailRowID; var message: Core.MessageSummary; var whole: Bool }

    private func change(_ op: MailOperation, _ targets: [MailTarget], _ mailbox: Mailbox?, _ out: inout Outcome) async {
        var pieces = await messages(of: targets, &out)
        let accountOf = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0.accountID) })
        let roles = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0.role) })
        if op.moves {
            do { pieces = try await shown(pieces, in: mailbox, roles) } catch { return refuse(targets, error, &out) }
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
        case .label: break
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

    private func isFolder(_ mailbox: Mailbox?) -> Bool { if case .folder = mailbox { true } else { false } }

    // MARK: What is said of it

    private func done(_ op: MailOperation, _ out: Outcome, _ targets: [MailTarget]) -> Done? {
        let n = targets.filter { out.changed.contains($0.id) && !out.failed.contains($0.id) }.count
        guard n > 0 else {
            return op == .trash && out.failed.isEmpty ? Done(text: "Déjà dans la corbeille") : nil
        }
        let rows = Set(targets.map(\.id))
        switch op {
        case .read, .star, .label: return nil
        case .purge: return Done(text: n > 1 ? "\(n) supprimés définitivement" : "Supprimé définitivement", undo: out.purged.isEmpty ? nil : back(rows, out))
        case .archive:
            return out.archives.isEmpty ? Done(text: "Déjà archivé") : Done(text: n > 1 ? "\(n) archivés" : "Archivé", undo: back(rows, out))
        case .trash:
            return out.returns.isEmpty ? Done(text: "Déjà dans la corbeille") : Done(text: n > 1 ? "\(n) supprimés" : "Supprimé", undo: back(rows, out))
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
        if error is CancellationError { return nil }
        if let refusal = error as? Refusal { return refusal.text }
        guard let error = error as? EngineError else { return error.localizedDescription }
        switch error.code {
        case ErrorCode.canceled: return nil
        case ErrorCode.closed: return "Godwit s'est arrêté. Fermez l'app, puis rouvrez-la."
        case ErrorCode.purgeTooLate: return "Trop tard : le message est déjà supprimé définitivement."
        case ErrorCode.invalidState: return "Trop tard : ce message a changé entre-temps."
        case ErrorCode.keychainUnavailable: return "Le trousseau est indisponible. Déverrouillez l'appareil, puis réessayez."
        case ErrorCode.authFailed, ErrorCode.invalidGrant, ErrorCode.secretNotFound: return "Le serveur a refusé la connexion. Reconnectez le compte dans les réglages."
        case ErrorCode.deadline: return "Le serveur ne répond pas. Réessayez dans un instant."
        case ErrorCode.simpleloginOff: return "SimpleLogin n'est pas activé. Ajoutez sa clé d'API dans les réglages."
        case ErrorCode.simpleloginAuth: return "SimpleLogin a refusé la clé d'API. Vérifiez-la dans les réglages."
        case ErrorCode.simpleloginAliasNotFound: return "Cette adresse n'existe plus chez SimpleLogin."
        case ErrorCode.staleDraft: return "Ce brouillon est en cours d'envoi ou a changé ailleurs."
        default: break
        }
        // These have no code (core.ErrNoRoleFolder, core.requireFeature).
        let text = error.message.lowercased()
        for (role, name) in [("archive", "archives"), ("junk", "indésirables"), ("trash", "corbeille"), ("inbox", "boîte de réception")]
        where text.contains("the account has no \(role) folder") { return "Ce compte n'a pas de dossier « \(name) »." }
        if text.hasPrefix("unsupported") { return "Le serveur de ce compte ne le permet pas." }
        if ["no such host", "refused", "timeout", "timed out", "unreachable", "network"].contains(where: text.contains) {
            return "Le serveur est injoignable. Vérifiez votre connexion, puis réessayez."
        }
        return "L'action a échoué. Réessayez."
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
    @Environment(AppModel.self) private var model

    var body: some View {
        let actions = model.actions
        Group {
            if let failure = actions.failure {
                HStack(spacing: 12) {
                    Label(failure, systemImage: "exclamationmark.triangle.fill")
                        .symbolRenderingMode(.multicolor).fixedSize(horizontal: false, vertical: true)
                    Button("OK") { withAnimation { actions.failure = nil } }.fontWeight(.semibold).frame(minWidth: 44, minHeight: 44)
                }
                .modifier(Toast())
                .task(id: failure) {
                    AccessibilityNotification.Announcement(failure).post()
                    try? await Task.sleep(for: .seconds(10))
                    if !Task.isCancelled, actions.failure == failure { withAnimation { actions.failure = nil } }
                }
            } else if let done = actions.last {
                HStack(spacing: 16) {
                    Text(done.text)
                    if done.undo != nil {
                        Button(done.button) { Task { await actions.undo() } }.fontWeight(.semibold).frame(minHeight: 44)
                    }
                }
                .modifier(Toast())
                .task(id: done.id) {
                    try? await Task.sleep(for: .seconds(done.seconds))
                    if !Task.isCancelled { actions.dismiss(done.id) }
                }
            }
        }
    }

    private struct Toast: ViewModifier {
        func body(content: Content) -> some View {
            content
                .padding(.horizontal, 20).padding(.vertical, 4).frame(minHeight: 52)
                .glassEffect()
                .padding(.horizontal, 16).padding(.bottom, 64) // above the lists' bottom bar
                .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }
}
