import GodwitKit
import SwiftUI

/// A search of the mail on this device: people, mail and attachments. The
/// archive is asked apart, when the user wants it.
@MainActor @Observable
final class MailSearch {
    enum Scope: Hashable { case mailbox, everywhere }
    struct Request: Hashable { var text: String; var filters: SearchFilters; var scope: Scope; var changes: Int }

    var text = "" { didSet { if Self.trimmed(oldValue) != words { forgetArchive() } } }
    var filters = SearchFilters() { didSet { if filters != oldValue { forgetArchive() } } }
    var scope = Scope.mailbox
    /// The filter on a person, as the search field's token.
    var people: [SearchPerson] {
        get { filters.sender.map { [$0] } ?? [] }
        set { filters.sender = newValue.last }
    }

    private(set) var contacts: [SearchPerson] = []
    private(set) var mail: [MailRow] = []
    private(set) var files: [Core.FoundAttachment] = []
    private(set) var isSearching = false
    private(set) var hasMore = false
    private(set) var problem: String?
    /// What the results answer: an empty list says so only once it knows.
    private(set) var answered: Request?

    /// The user's archive is set up on this device.
    private(set) var hasArchive = false
    private(set) var archive = ArchiveResults()
    @ObservationIgnored private var asking: Task<Void, Never>?

    var words: String { Self.trimmed(text) }
    var isOn: Bool { !words.isEmpty || filters.isOn }
    func request(_ changes: Int) -> Request { Request(text: words, filters: filters, scope: scope, changes: changes) }
    private static func trimmed(_ s: String) -> String { s.trimmingCharacters(in: .whitespacesAndNewlines) }

    func clear() {
        (text, filters, contacts, mail, files) = ("", SearchFilters(), [], [], [])
        (isSearching, hasMore, problem, answered) = (false, false, nil, nil)
    }

    /// Searches again for something: a shortcut's words, a recent search.
    func start(_ words: String, _ person: SearchPerson? = nil, scope: Scope) {
        var new = SearchFilters()
        new.sender = person
        (text, filters, self.scope) = (words, new, scope)
    }

    /// The mail of an account; of another one than the mailbox's, it is everywhere.
    func choose(account id: Int, in mailbox: Mailbox) {
        filters.account = id
        if let own = mailbox.account, id != 0, id != own { scope = .everywhere }
    }

    /// Answers request, unless the task is cancelled by the next one: the
    /// engine then stops the old search.
    func run(_ request: Request, in mailbox: Mailbox, _ model: AppModel) async {
        guard isOn else { return clear() }
        // The mail changed under the same search: no wait, and no spinner.
        let same = answered.map { ($0.text, $0.filters, $0.scope) == (request.text, request.filters, request.scope) } ?? false
        if !same {
            isSearching = true
            try? await Task.sleep(for: .milliseconds(250))
            if Task.isCancelled { return }
        }
        let engine = model.engine
        // Attachments are found by their names: without words, only when they are asked for.
        let wantsFiles = request.scope == .everywhere && (!request.text.isEmpty || request.filters.attachments)
        let query = Core.FindQuery(attachments: request.filters.query(request.text), limit: 20)
        do {
            async let people = request.filters.sender == nil ? engine.completeContacts(query: request.text, limit: 4) : []
            async let found = pages(request, mailbox, model, before: nil, want: same ? max(50, mail.count) : 50)
            async let files = wantsFiles ? engine.find(q: query).attachments.items : []
            let (p, m, f) = try await (people, found, files)
            if Task.isCancelled { return }
            contacts = p.map { SearchPerson(name: $0.name, address: $0.address) }
            (mail, hasMore) = m
            self.files = f
            problem = nil
        } catch {
            if Task.isCancelled || MailActions.explain(error) == nil { return }
            problem = MailActions.explain(error)
        }
        (isSearching, answered) = (false, request)
    }

    func more(in mailbox: Mailbox, _ model: AppModel) async {
        guard hasMore, !isSearching, let request = answered, let last = mail.last else { return }
        isSearching = true
        defer { isSearching = false }
        do {
            let next = try await pages(request, mailbox, model, before: last.date, want: 50)
            guard answered == request else { return }
            let have = Set(mail.map(\.id))
            let new = next.rows.filter { !have.contains($0.id) }
            mail += new
            hasMore = next.more && !new.isEmpty
        } catch { model.actions.fail(error) }
    }

    // MARK: The archive

    /// Whether there is an archive to ask: this asks the engine alone.
    func findArchive(_ model: AppModel) async {
        // An engine that cannot say knows no archive.
        let known = try? await model.engine.getArchiveServer()
        if !Task.isCancelled { hasArchive = known.map { $0.keySet && !$0.url.isEmpty } ?? false }
    }

    func archiveQuery(_ model: AppModel) -> Core.ArchiveQuery? {
        filters.archiveQuery(words, account: model.account(filters.account)?.email ?? "")
    }

    /// The archive's mail that the results above do not show.
    var archiveHits: [Core.ArchiveHit] {
        var messages: Set<Int> = [], threads: Set<Int> = []
        for row in mail { if let m = row.target.message { messages.insert(m.id) } else { threads.insert(row.target.threadID) } }
        return archive.hits(besideMessages: messages, threads: threads)
    }

    /// Asks the archive for this search: only ever on the user's tap.
    func askArchive(_ model: AppModel) {
        guard let query = archiveQuery(model) else { return }
        ask(query, archive.ask(query), model)
    }

    /// Its next page, or the one that failed.
    func askArchiveNext(_ model: AppModel) {
        if let (query, ticket) = archive.askNext() { ask(query, ticket, model) }
    }

    private func ask(_ query: Core.ArchiveQuery, _ ticket: ArchiveResults.Ticket, _ model: AppModel) {
        asking?.cancel()
        asking = Task {
            let before = archiveHits.count
            do {
                let page = try await model.engine.searchArchive(q: query)
                guard archive.take(page, for: ticket) else { return }
                let new = archiveHits.count - before
                AccessibilityNotification.Announcement(new == 0 ? archive.hasMore ? "Rien pour l'instant dans l'archive" : "Rien de plus dans l'archive" : new == 1 ? "1 message de l'archive" : "\(new) messages de l'archive").post()
            } catch {
                let trouble = ArchiveTrouble(error)
                if archive.fail(trouble, for: ticket) { AccessibilityNotification.Announcement(trouble.text).post() }
            }
        }
    }

    private func forgetArchive() {
        asking?.cancel()
        asking = nil
        archive.clear()
    }

    // MARK: Pages

    /// Mail that matches and is in the mailbox, newest first. The engine takes
    /// one account and one label: a folder, a view and a second label are told
    /// apart here, a page after the other by date.
    private func pages(_ request: Request, _ mailbox: Mailbox, _ model: AppModel, before: Int?, want: Int) async throws -> (rows: [MailRow], more: Bool) {
        let engine = model.engine
        var q = request.filters.query(request.text)
        var folders: Set<Int>?, threads: Set<Int>?, alsoLabel: Int?
        if request.scope == .mailbox {
            if let own = mailbox.account {
                // No mail of another account is in this mailbox.
                guard q.accountID == 0 || q.accountID == own else { return ([], false) }
                q.accountID = own
            }
            switch mailbox {
            case .unified(let role) where role.hasPrefix("starred"): q.starred = true
            case .unified(let role): folders = Set(model.folders.values.joined().filter { $0.role == role }.map(\.id))
            case .folder(_, let id): folders = [id]
            case .label(let id): if q.labelID == 0 || q.labelID == id { q.labelID = id } else { alsoLabel = id }
            case .view(let id): threads = try await Self.threads(ofView: id, engine)
            case .masked: break
            }
        }
        let page = 200 // the most the engine gives (clampLimit)
        var out: [Core.MessageSummary] = [], seen: Set<Int> = [], end = before
        // A bound for a word found everywhere but in this mailbox: 4000 messages.
        for _ in 0..<20 {
            // Until is exclusive and counts whole seconds: one more, and what came before is dropped.
            if let end { q.until = GoTime(Date(timeIntervalSince1970: Double(end + 1))) }
            let found = try await engine.searchWith(q: q, limit: page)
            let last = found.last
            var new = found.filter { seen.insert($0.id).inserted }
            let isOver = found.count < page || new.isEmpty
            if let alsoLabel, !new.isEmpty {
                let labels = try await engine.messageLabels(ids: new.map(\.id))
                new = new.filter { labels[$0.id]?.contains { $0.labelID == alsoLabel } == true }
            }
            out += new.filter { m in (folders.map { !$0.isDisjoint(with: m.folderIDs) } ?? true) && (threads?.contains(m.threadID) ?? true) }
            if isOver { return (try await MailReader(model).rows(out, place: true), false) }
            if out.count >= want { break }
            end = last.map { Int($0.date.seconds) }
        }
        return (try await MailReader(model).rows(Array(out.prefix(max(want, 1))), place: true), true)
    }

    private nonisolated static func threads(ofView id: Int, _ engine: Engine) async throws -> Set<Int> {
        var out: Set<Int> = []
        for g in try await engine.viewContents(id: id, limit: 200).groups {
            out.formUnion(g.items.map(\.id))
            var cursor = g.nextCursor
            while !cursor.isEmpty {
                let next = try await engine.viewGroupPage(id: id, groupID: g.id, cursor: cursor, limit: 200)
                out.formUnion(next.items.map(\.id))
                cursor = next.nextCursor
            }
        }
        return out
    }
}

extension Mailbox {
    /// The one account whose mail it holds; nil for several.
    var account: Int? {
        switch self {
        case .folder(let account, _): account
        case .unified(let role): role.split(separator: ":").dropFirst().first.flatMap { Int($0) }
        default: nil
        }
    }
}

/// The results, by group. Mail rows act as those of a list.
struct SearchResults<Row: View>: View {
    let search: MailSearch
    let mailbox: Mailbox
    @Binding var selection: Set<MailRowID>
    let openFile: (Core.FoundAttachment) -> Void
    /// The user found or looks further: the search is one to keep.
    let remember: () -> Void
    @ViewBuilder let row: (MailRow) -> Row
    @Environment(AppModel.self) private var model

    private var isEmpty: Bool { search.contacts.isEmpty && search.mail.isEmpty && search.files.isEmpty }
    /// Once this device has answered: a tap must not land on what moves.
    private var showsArchive: Bool { search.hasArchive && search.answered != nil }

    var body: some View {
        List(selection: $selection) {
            if !search.contacts.isEmpty {
                Section("Contacts") {
                    ForEach(search.contacts) { person in
                        Button { (search.filters.sender, search.text) = (person, "") } label: {
                            Label {
                                VStack(alignment: .leading) {
                                    Text(verbatim: person.name.isEmpty ? person.address : person.name).foregroundStyle(Color.primary)
                                    if !person.name.isEmpty { Text(verbatim: person.address).font(.footnote).foregroundStyle(.secondary) }
                                }
                            } icon: { Image(systemName: "person.crop.circle") }
                        }
                        .accessibilityHint("Montre ses messages")
                        .rowFrame(isMail: false)
                        .selectionDisabled()
                    }
                }
            }
            if !search.mail.isEmpty {
                Section("Messages") {
                    ForEach(search.mail) { row($0) }
                    if search.hasMore, search.hasArchive, !search.isSearching {
                        // Not by itself: the archive's button would move away for ever.
                        Button("Afficher plus") { Task { await search.more(in: mailbox, model) } }
                            .frame(maxWidth: .infinity, minHeight: 44).selectionDisabled()
                    } else if search.hasMore {
                        ProgressView().frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
                            .task(id: search.mail.count) { if !search.hasArchive { Task { await search.more(in: mailbox, model) } } }
                    }
                }
            }
            if !search.files.isEmpty {
                Section("Pièces jointes") {
                    ForEach(search.files, id: \.id) { file in
                        Button { openFile(file) } label: {
                            Label {
                                VStack(alignment: .leading) {
                                    Text(verbatim: file.filename.isEmpty ? "Sans nom" : file.filename).foregroundStyle(Color.primary).lineLimit(1)
                                    Text(verbatim: "\(ListText.sender(file.from)) · \(file.subject)").font(.footnote).foregroundStyle(.secondary).lineLimit(1)
                                }
                            } icon: { Image(systemName: "paperclip") }
                        }
                        .accessibilityHint("Ouvre le message")
                        .rowFrame(isMail: false)
                        .selectionDisabled()
                    }
                }
            }
            // Mail of last year may be on the server alone: a short answer must not pass for the whole one.
            if showsArchive {
                if isEmpty { nothing }
                ArchiveSection(search: search, remember: remember)
            } else if search.answered != nil, !search.hasMore, !search.mail.isEmpty || !search.files.isEmpty { OnlyHere() }
        }
        .listStyle(.plain)
        .overlay {
            if isEmpty, !showsArchive {
                if let problem = search.problem {
                    ContentUnavailableView("Recherche impossible", systemImage: "exclamationmark.magnifyingglass", description: Text(verbatim: problem))
                } else if search.answered == nil || search.isSearching {
                    ProgressView()
                } else {
                    ContentUnavailableView("Aucun résultat", systemImage: "magnifyingglass", description: Text("La recherche porte sur les messages gardés sur cet appareil."))
                }
            }
        }
    }

    /// The same in a row, over the archive's.
    private var nothing: some View {
        Group {
            if search.isSearching { ProgressView() } else { Text(verbatim: search.problem ?? "Aucun résultat sur cet \(PairingUI.device)") }
        }
        .foregroundStyle(.secondary).multilineTextAlignment(.center)
        .frame(maxWidth: .infinity, minHeight: 88).listRowSeparator(.hidden).selectionDisabled()
    }
}
