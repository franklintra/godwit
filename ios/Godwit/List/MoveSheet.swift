import GodwitKit
import SwiftUI

/// « Déplacer vers » : the folders of the mail's account, with a search.
struct MoveSheet: View {
    private let targets: [MailTarget]
    /// What a choice does; without it, the action runs on what the list on screen shows.
    private let perform: ((MailOperation) -> Void)?
    private let current: Mailbox?

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""
    /// The accounts of the mail, once known.
    @State private var accounts: Set<Int>?

    init(threadIDs: [Int]) {
        (targets, perform, current) = (threadIDs.map { MailTarget(threadID: $0) }, nil, nil)
    }

    init(targets: [MailTarget], from mailbox: Mailbox?, perform: @escaping (MailOperation) -> Void) {
        (self.targets, self.perform, current) = (targets, perform, mailbox)
    }

    var body: some View {
        NavigationStack {
            Group {
                if let accounts {
                    if accounts.count == 1, let account = accounts.first { folders(of: account) } else {
                        ContentUnavailableView(
                            accounts.isEmpty ? "Messages introuvables" : "Plusieurs comptes", systemImage: "folder.badge.questionmark",
                            description: Text(accounts.isEmpty ? "Ils ont peut-être été supprimés ailleurs." : "Un message reste dans son compte. Choisissez des messages d'un seul compte."))
                    }
                } else { ProgressView() }
            }
            .navigationTitle("Déplacer vers").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
        .task { accounts = await accountsOfMail() }
    }

    private struct Entry: Identifiable { var folder: Core.Folder; var name: String; var path = ""; var depth = 0; var id: Int { folder.id } }

    private func entries(_ account: Int) -> [Entry] {
        let tree = FolderTree(model.folders[account] ?? [])
        // Mail cannot be moved to these (the desktop's folderDroppable).
        var out = tree.roles.filter { !["drafts", "sent", "flagged"].contains($0.role) }.map { Entry(folder: $0, name: $0.shownName) }
        out += tree.flat.compactMap { item in
            item.node.folder.map { f in
                let path = f.delim.isEmpty ? f.name : f.name.components(separatedBy: f.delim).filter { !$0.isEmpty }.joined(separator: " › ")
                return Entry(folder: f, name: item.node.name, path: path, depth: item.depth)
            }
        }
        if case .folder(_, let id) = current { out.removeAll { $0.id == id } }
        let words = query.trimmingCharacters(in: .whitespaces)
        return words.isEmpty ? out : out.filter { $0.name.localizedStandardContains(words) || $0.path.localizedStandardContains(words) }
    }

    @ViewBuilder private func folders(of account: Int) -> some View {
        let entries = entries(account), searching = !query.isEmpty
        List(entries) { entry in
            Button { choose(entry.folder) } label: {
                Label {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(verbatim: entry.name).foregroundStyle(Color.primary)
                        if searching, entry.path != entry.name, !entry.path.isEmpty {
                            Text(verbatim: entry.path).font(.caption).foregroundStyle(.secondary)
                        }
                    }
                } icon: { Image(systemName: Mailbox.symbol(role: entry.folder.role)) }
                    .padding(.leading, searching ? 0 : CGFloat(entry.depth) * 20)
            }
        }
        .listStyle(.plain)
        .overlay { if entries.isEmpty { searching ? AnyView(ContentUnavailableView.search(text: query)) : AnyView(ContentUnavailableView("Aucun dossier", systemImage: "folder")) } }
        .searchable(text: $query, placement: .navigationBarDrawer(displayMode: .always), prompt: "Rechercher un dossier")
    }

    private func choose(_ folder: Core.Folder) {
        dismiss()
        if let perform { return perform(.move(folder)) }
        Task { await model.actions.perform(.move(folder), on: targets, in: model.actions.mailbox) }
    }

    private func accountsOfMail() async -> Set<Int> {
        var out = Set(targets.map(\.accountID).filter { $0 != 0 })
        let folders = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0.accountID) })
        for t in targets where t.accountID == 0 {
            let messages = try? await model.engine.getThread(id: t.threadID).messages
            if let account = messages?.lazy.compactMap({ folders[$0.folderID] }).first { out.insert(account) }
        }
        return out
    }
}
