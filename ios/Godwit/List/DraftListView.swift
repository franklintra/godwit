import GodwitKit
import SwiftUI

/// The drafts of an account, or of all: what the user's programs prepared for
/// him to read and send, Godwit's own, then those that another app left on the
/// server.
struct DraftListView: View {
    let mailbox: Mailbox
    /// nil for every account.
    let account: Int?
    /// The one program whose drafts show, nil for all there are.
    var program: String?

    private struct Item: Identifiable, Equatable, Sendable {
        var id: Int
        var account = 0
        var who: String
        var subject: String
        var preview: String
        var date: Date
        var time: String
        var hasAttachments = false
        /// Written by a program: the user checks it before it goes. program is its name, "" for none.
        var byProgram = false
        var program = ""
        /// Another device sends it, and this says so: it is read-only here.
        var held = ""
        /// A draft of another app: its message.
        var message: MailTarget?
    }

    private struct Pair: Identifiable {
        var own, other: Item
        var id: Int { own.id }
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
    @State private var onScreen = false
    @Environment(\.scenePhase) private var phase

    var body: some View {
        let shown = elsewhere.filter { d in d.message.map { model.actions.leaving[$0.id] == nil } ?? true }
        let pairs = versions, paired = Set(pairs.flatMap { [$0.own.id, $0.other.id] })
        let rest = drafts.filter { !paired.contains($0.id) }
        let prepared = rest.filter { !$0.program.isEmpty }, own = rest.filter(\.program.isEmpty)
        List {
            ForEach(pairs) { pair in
                Section("Deux versions, à vous de choisir") {
                    row(pair.own, note: "Écrite sur cet \(PairingUI.device)")
                    row(pair.other, note: "Écrite sur un autre appareil")
                }
            }
            ForEach(programs(prepared), id: \.self) { name in
                Section {
                    ForEach(prepared.filter { $0.program == name }) { row($0) }
                } header: { if program == nil { Text("Préparés par \(name)") } }
            }
            if !own.isEmpty {
                // A heading only where there is something else to tell them from.
                Section { ForEach(own) { row($0) } } header: { if own.count < drafts.count { Text("Autres brouillons") } }
            }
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
        .onAppear { onScreen = true }
        .onDisappear {
            onScreen = false
            GodwitAccount.shared.looks(at: mailbox, false)
        }
        .onChange(of: onScreen && phase == .active, initial: true) { _, now in GodwitAccount.shared.looks(at: mailbox, now) }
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
        } message: { _ in
            Text(GodwitAccount.shared.state.on ? "Il sera supprimé sur tous vos appareils. Vous ne pourrez pas le récupérer." : "Vous ne pourrez pas le récupérer.")
        }
    }

    /// Both versions of a draft that two devices changed, as long as both are in this list.
    private var versions: [Pair] {
        GodwitAccount.shared.versions.compactMap { pair in
            guard let own = drafts.first(where: { $0.id == pair.own }), let other = drafts.first(where: { $0.id == pair.other }) else { return nil }
            return Pair(own: own, other: other)
        }
    }

    /// The programs that wrote items, in the list's order.
    private func programs(_ items: [Item]) -> [String] { items.reduce(into: []) { if !$0.contains($1.program) { $0.append($1.program) } } }

    private func row(_ item: Item, note: String = "") -> some View {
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
                if !note.isEmpty { Text(verbatim: note).font(.caption.weight(.medium)).foregroundStyle(.tint) }
                if !item.held.isEmpty { Label { Text(verbatim: item.held) } icon: { Image(systemName: "paperplane") }.font(.caption).foregroundStyle(.secondary) }
                if item.byProgram, item.program.isEmpty { Label("Écrit par un programme, à relire", systemImage: "gearshape.2").font(.caption).foregroundStyle(.secondary) }
                // Which of his addresses it would leave from: he did not choose it.
                if !item.program.isEmpty, account == nil, model.accounts.count > 1, let from = model.account(item.account) {
                    HStack(spacing: 6) {
                        AccountMark(from, size: 16)
                        Text(verbatim: from.shownName).lineLimit(1)
                    }
                    .font(.caption).foregroundStyle(.secondary)
                    .accessibilityElement(children: .ignore).accessibilityLabel(Text(verbatim: "Depuis \(from.shownName)"))
                }
            }
            .padding(.vertical, 2).contentShape(.rect)
        }
        .rowFrame(leavesDot: true)
        .swipeActions(allowsFullSwipe: false) { if item.held.isEmpty { remove(item).tint(.red) } }
        .contextMenu {
            Button(item.program.isEmpty && item.held.isEmpty ? "Continuer" : "Ouvrir", systemImage: item.held.isEmpty ? "pencil" : "doc.text") { open(item) }
            if item.held.isEmpty { remove(item) }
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
        let folders = program != nil ? [] : accounts.compactMap { id in model.folders[id]?.first { $0.role == "drafts" }?.id }
        do {
            let (all, others) = try await Self.items(model.engine, accounts: accounts, folders: folders)
            let own = program == nil ? all : all.filter { $0.program == program }
            // Live: what another device or Hermes writes changes its row, and the rest stays still.
            if own != drafts || others != elsewhere { withAnimation(isLoaded ? .default : nil) { (drafts, elsewhere) = (own, others) } }
            problem = nil
            model.actions.settle(written)
        } catch {
            guard let why = MailActions.explain(error) else { return }
            problem = why
        }
        isLoaded = true
    }

    private nonisolated static func items(_ engine: Engine, accounts: [Int], folders: [Int]) async throws -> ([Item], [Item]) {
        let text = ListText()
        var others: [Item] = []
        let written = try await GodwitAccount.drafts(engine, accounts: accounts)
        // Theirs come first, and stay in place while they are being written.
        let prepared = PreparedDrafts.of(written), isPrepared = Set(prepared.map(\.id))
        let own = (prepared + written.filter { !isPrepared.contains($0.id) }.sorted { $0.updatedAt > $1.updatedAt }).map { d in
            let to = (d.to + d.cc + d.bcc).map(ListText.sender).joined(separator: ", ")
            return Item(
                id: d.id, account: d.accountID, who: to.isEmpty ? "(Aucun destinataire)" : to, subject: d.subject.isEmpty ? "(Sans objet)" : d.subject,
                preview: ListText.preview(html: d.html), date: d.updatedAt.date, time: text.time(d.updatedAt.date),
                hasAttachments: d.attachments.contains { $0.contentID.isEmpty }, byProgram: d.fromProgram, program: isPrepared.contains(d.id) ? d.program : "",
                held: d.sendingFrom.isEmpty ? "" : HeldDraft.words(d))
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
        return (own, others.sorted { $0.date > $1.date })
    }
}

/// A draft that another device of the user's sends (Core.Draft.SendingFrom).
enum HeldDraft {
    static func words(_ d: Core.Draft) -> String {
        d.sendingAt.isZero ? "En cours d'envoi depuis « \(d.sendingFrom) »" : "Partira depuis « \(d.sendingFrom) » le \(ListText().moment(d.sendingAt.date))"
    }
}
