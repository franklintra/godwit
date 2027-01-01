import GodwitKit
import SwiftUI

/// The drafts of an account, or of all: Godwit's own, then those that another
/// app left on the server.
struct DraftListView: View {
    let mailbox: Mailbox
    /// nil for every account.
    let account: Int?

    private struct Item: Identifiable, Sendable {
        var id: Int
        var account = 0
        var who: String
        var subject: String
        var preview: String
        var date: Date
        var time: String
        var hasAttachments = false
        /// Written by a program: the user checks it before it goes.
        var byProgram = false
        /// A draft of another app: its message.
        var message: MailTarget?
    }

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @State private var drafts: [Item] = []
    @State private var elsewhere: [Item] = []
    @State private var isLoaded = false
    @State private var problem: String?
    @State private var deleting: Item?
    @State private var refresher = Refresher()

    var body: some View {
        let shown = elsewhere.filter { d in d.message.map { model.actions.leaving[$0.id] == nil } ?? true }
        List {
            ForEach(drafts) { row($0) }
            if !shown.isEmpty { Section("Sur le serveur") { ForEach(shown) { row($0) } } }
        }
        .listStyle(.plain)
        .overlay {
            if drafts.isEmpty, shown.isEmpty {
                if !isLoaded { ProgressView() }
                else if let problem { ContentUnavailableView("Impossible d'afficher les brouillons", systemImage: "exclamationmark.triangle", description: Text(verbatim: problem)) }
                else { ContentUnavailableView("Aucun brouillon", systemImage: "doc") }
            }
        }
        .navigationTitle(Text(verbatim: account == nil ? mailbox.title(model) : "Brouillons"))
        .toolbar {
            // The iPad has it in the reader's bar.
            if width == .compact { ToolbarItem(placement: .topBarTrailing) {
                Button("Nouveau message", systemImage: "square.and.pencil") { router.sheet = .compose(.new(accountID: account ?? 0)) }
            } }
        }
        .task(id: [model.draftChanges, model.changes]) { await refresher.run { await read() } }
        .refreshable { await model.syncAll() }
        .confirmationDialog("Supprimer ce brouillon ?", isPresented: Binding { deleting != nil } set: { if !$0 { deleting = nil } }, titleVisibility: .visible, presenting: deleting) { item in
            Button("Supprimer le brouillon", role: .destructive) { delete(item) }
            Button("Annuler", role: .cancel) {}
        } message: { _ in Text("Vous ne pourrez pas le récupérer.") }
    }

    private func row(_ item: Item) -> some View {
        Button { open(item) } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline) {
                    Text(verbatim: item.who).font(.headline).foregroundStyle(Color.primary).lineLimit(1)
                    Spacer(minLength: 4)
                    if item.hasAttachments { Image(systemName: "paperclip").font(.footnote).foregroundStyle(.secondary).accessibilityLabel("Pièce jointe") }
                    Text(verbatim: item.time).font(.subheadline).foregroundStyle(.secondary)
                }
                Text(verbatim: item.subject).font(.subheadline).foregroundStyle(Color.primary).lineLimit(1)
                if !item.preview.isEmpty { Text(verbatim: item.preview).font(.subheadline).foregroundStyle(.secondary).lineLimit(2) }
                if item.byProgram { Label("Écrit par un programme, à relire", systemImage: "gearshape.2").font(.caption).foregroundStyle(.secondary) }
            }
            .padding(.vertical, 2).contentShape(.rect)
        }
        .rowFrame(leavesDot: true)
        .swipeActions(allowsFullSwipe: false) { remove(item).tint(.red) }
        .contextMenu {
            Button("Continuer", systemImage: "pencil") { open(item) }
            remove(item)
        }
    }

    private func remove(_ item: Item) -> some View {
        Button("Supprimer", systemImage: "trash") {
            // One on the server goes to the trash and can come back; Godwit's own goes for good.
            if let target = item.message { Task { await model.actions.perform(.trash, on: [target], in: mailbox) } } else { deleting = item }
        }
    }

    private func open(_ item: Item) {
        guard item.message != nil else { router.sheet = .compose(.init(start: .draft(item.id))); return }
        Task {
            do { router.sheet = .compose(.init(start: .draft(try await model.engine.openServerDraft(messageID: item.id)))) } catch { model.actions.fail(error) }
        }
    }

    private func delete(_ item: Item) {
        Task {
            do {
                try await model.engine.deleteDraft(id: item.id)
                withAnimation { drafts.removeAll { $0.id == item.id } }
            } catch { model.actions.fail(error) }
        }
    }

    private func read() async {
        let written = model.actions.written
        let accounts = model.accounts.filter { a in account.map { $0 == a.id } ?? (a.kind != "local_archive") }.map(\.id)
        let folders = accounts.compactMap { id in model.folders[id]?.first { $0.role == "drafts" }?.id }
        do {
            let (own, others) = try await Self.items(model.engine, accounts: accounts, folders: folders)
            (drafts, elsewhere, problem) = (own, others, nil)
            model.actions.settle(written)
        } catch {
            guard let why = MailActions.explain(error) else { return }
            problem = why
        }
        isLoaded = true
    }

    private nonisolated static func items(_ engine: Engine, accounts: [Int], folders: [Int]) async throws -> ([Item], [Item]) {
        let text = ListText()
        var own: [Item] = [], others: [Item] = []
        for account in accounts {
            var cursor = ""
            repeat {
                let page = try await engine.listDraftsPage(accountID: account, cursor: cursor, limit: 0)
                own += page.drafts.map { d in
                    let to = (d.to + d.cc + d.bcc).map(ListText.sender).joined(separator: ", ")
                    return Item(
                        id: d.id, account: d.accountID, who: to.isEmpty ? "(Aucun destinataire)" : to, subject: d.subject.isEmpty ? "(Sans objet)" : d.subject,
                        preview: ListText.preview(html: d.html), date: d.updatedAt.date, time: text.time(d.updatedAt.date),
                        hasAttachments: d.attachments.contains { $0.contentID.isEmpty }, byProgram: d.fromProgram)
                }
                cursor = page.nextCursor
            } while !cursor.isEmpty
        }
        for folder in folders {
            var view = Core.View()
            view.folderID = folder
            others += try await engine.listMessages(v: view, cursor: "", limit: 200).items.map { m in
                Item(
                    id: m.id, who: m.to.isEmpty ? "(Aucun destinataire)" : m.to.map(ListText.sender).joined(separator: ", "), subject: m.subject.isEmpty ? "(Sans objet)" : m.subject,
                    preview: m.snippet, date: m.date.date, time: text.time(m.date.date), hasAttachments: m.hasAttachments,
                    message: MailTarget(threadID: m.threadID, message: m))
            }
        }
        return (own.sorted { $0.date > $1.date }, others.sorted { $0.date > $1.date })
    }
}
