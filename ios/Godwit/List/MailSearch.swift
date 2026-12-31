import GodwitKit
import SwiftUI

/// Someone whose mail alone a search shows, as a token in the search field.
struct SearchPerson: Identifiable, Hashable, Sendable {
    var name: String
    var address: String
    var id: String { address }
}

/// A search of the mail on this device: people, mail and attachments.
@MainActor @Observable
final class MailSearch {
    enum Scope: Hashable { case mailbox, everywhere }
    struct Request: Hashable { var text: String; var people: [SearchPerson]; var scope: Scope; var changes: Int }

    var text = ""
    var people: [SearchPerson] = []
    var scope = Scope.mailbox

    private(set) var contacts: [SearchPerson] = []
    private(set) var mail: [MailRow] = []
    private(set) var files: [Core.FoundAttachment] = []
    private(set) var isSearching = false
    private(set) var hasMore = false
    private(set) var problem: String?
    /// What the results answer: an empty list says so only once it knows.
    private(set) var answered: Request?

    var words: String { text.trimmingCharacters(in: .whitespacesAndNewlines) }
    var isOn: Bool { !words.isEmpty || !people.isEmpty }
    func request(_ changes: Int) -> Request { Request(text: words, people: people, scope: scope, changes: changes) }

    func clear() {
        (text, people, contacts, mail, files) = ("", [], [], [], [])
        (isSearching, hasMore, problem, answered) = (false, false, nil, nil)
    }

    /// Answers request, unless the task is cancelled by the next one: the
    /// engine then stops the old search.
    func run(_ request: Request, in mailbox: Mailbox, _ model: AppModel) async {
        guard isOn else { return clear() }
        // The mail changed under the same search: no wait, and no spinner.
        let same = answered.map { ($0.text, $0.people, $0.scope) == (request.text, request.people, request.scope) } ?? false
        if !same {
            isSearching = true
            try? await Task.sleep(for: .milliseconds(250))
            if Task.isCancelled { return }
        }
        let engine = model.engine, everywhere = request.scope == .everywhere
        do {
            async let people = request.people.isEmpty ? engine.completeContacts(query: request.text, limit: 4) : []
            async let found = pages(request, mailbox, model, before: nil, want: same ? max(50, mail.count) : 50)
            async let files = everywhere ? engine.find(q: Self.files(request)).attachments.items : []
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

    /// Mail that matches and is in the mailbox, newest first. The engine
    /// filters by account, label, star and sender: of a folder or a view, its
    /// answers are kept here, a page after the other by date.
    private func pages(_ request: Request, _ mailbox: Mailbox, _ model: AppModel, before: Int?, want: Int) async throws -> (rows: [MailRow], more: Bool) {
        let engine = model.engine
        var q = Core.SearchQuery()
        q.text = request.text
        q.fromAddr = request.people.first?.address ?? ""
        var folders: Set<Int>?, threads: Set<Int>?
        if request.scope == .mailbox {
            switch mailbox {
            case .unified(let role) where role.hasPrefix("starred"):
                q.starred = true
                q.accountID = role.split(separator: ":").dropFirst().first.flatMap { Int($0) } ?? 0
            case .unified(let role): folders = Set(model.folders.values.joined().filter { $0.role == role }.map(\.id))
            case .folder(let account, let id): (q.accountID, folders) = (account, [id])
            case .label(let id): q.labelID = id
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
            let new = found.filter { seen.insert($0.id).inserted }
            out += new.filter { m in (folders.map { !$0.isDisjoint(with: m.folderIDs) } ?? true) && (threads?.contains(m.threadID) ?? true) }
            if found.count < page || new.isEmpty { return (try await MailReader(model).rows(out, place: true), false) }
            if out.count >= want { break }
            end = found.last.map { Int($0.date.seconds) }
        }
        return (try await MailReader(model).rows(Array(out.prefix(max(want, 1))), place: true), true)
    }

    private static func files(_ request: Request) -> Core.FindQuery {
        var q = Core.FindQuery()
        (q.kind, q.text, q.fromAddr, q.limit) = ("attachment", request.text, request.people.first?.address ?? "", 20)
        return q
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

/// The results, by group. Mail rows act as those of a list.
struct SearchResults<Row: View>: View {
    let search: MailSearch
    let mailbox: Mailbox
    @Binding var selection: Set<MailRowID>
    let openFile: (Core.FoundAttachment) -> Void
    @ViewBuilder let row: (MailRow) -> Row
    @Environment(AppModel.self) private var model

    var body: some View {
        List(selection: $selection) {
            if !search.contacts.isEmpty {
                Section("Contacts") {
                    ForEach(search.contacts) { person in
                        Button { (search.people, search.text) = ([person], "") } label: {
                            Label {
                                VStack(alignment: .leading) {
                                    Text(verbatim: person.name.isEmpty ? person.address : person.name).foregroundStyle(Color.primary)
                                    if !person.name.isEmpty { Text(verbatim: person.address).font(.footnote).foregroundStyle(.secondary) }
                                }
                            } icon: { Image(systemName: "person.crop.circle") }
                        }
                        .accessibilityHint("Montre ses messages")
                        .selectionDisabled()
                    }
                }
            }
            if !search.mail.isEmpty {
                Section("Messages") {
                    ForEach(search.mail) { row($0) }
                    if search.hasMore {
                        ProgressView().frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
                            .task(id: search.mail.count) { Task { await search.more(in: mailbox, model) } }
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
                        .selectionDisabled()
                    }
                }
            }
            // Mail of last year may be on the server alone: a short answer must not pass for the whole one.
            if search.answered != nil, !search.hasMore, !search.mail.isEmpty || !search.files.isEmpty { OnlyHere() }
        }
        .listStyle(.plain)
        .overlay {
            if search.contacts.isEmpty, search.mail.isEmpty, search.files.isEmpty {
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
}
