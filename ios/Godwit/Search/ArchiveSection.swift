import GodwitKit
import SwiftUI

/// The archive under a search's results: a button, and what it found once the
/// user tapped it.
struct ArchiveSection: View {
    let search: MailSearch
    let remember: () -> Void
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width

    var body: some View {
        let hits = search.archiveHits, text = ListText()
        Section("Archive") {
            ForEach(hits, id: \.id) { hit in
                let isOpen = width == .regular && isOpen(hit)
                Button { open(hit) } label: { MailRowView(row: MailRow(hit, model, text)).equatable().contentShape(.rect) }
                    .buttonStyle(.plain)
                    .listRowBackground(isOpen ? Color(.secondarySystemFill) : nil)
                    .accessibilityAddTraits(isOpen ? .isSelected : [])
            }
            foot(hits.isEmpty)
            notes
        }
        .selectionDisabled()
    }

    @ViewBuilder private func foot(_ isEmpty: Bool) -> some View {
        switch search.archive.phase {
        case .idle where search.archiveQuery(model) == nil:
            line("Pour chercher aussi dans l'archive, écrivez un mot ou choisissez une personne.")
        case .idle:
            Button {
                remember()
                search.askArchive(model)
            } label: {
                Label {
                    VStack(alignment: .leading) {
                        Text("Chercher dans l'archive")
                        Text("Tous vos mails, même anciens").font(.footnote).foregroundStyle(.secondary)
                    }
                } icon: { Image(systemName: "archivebox") }
                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            }
        case .searching:
            HStack(spacing: 12) {
                ProgressView()
                Text("Recherche dans l'archive…").foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, minHeight: 44)
            .accessibilityElement(children: .combine)
        case .done:
            if isEmpty { line(nothing) }
            if search.archive.hasMore {
                Button("Afficher plus") { search.askArchiveNext(model) }.frame(maxWidth: .infinity, minHeight: 44)
            }
        case .failed(let trouble):
            VStack(spacing: 10) {
                Text(verbatim: trouble.text).font(.subheadline).foregroundStyle(.secondary).multilineTextAlignment(.center)
                HStack(spacing: 12) {
                    Button("Réessayer") { search.askArchiveNext(model) }
                    if trouble.isInSettings { Button("Réglages") { router.sheet = .settings(account: nil, page: .archive) } }
                }
                .buttonStyle(.bordered)
            }
            .frame(maxWidth: .infinity).padding(.vertical, 6)
        }
    }

    /// What an archive without a hit to show says: it may have left out all of a page, and have more.
    private var nothing: String {
        if search.archive.hasMore { return search.archive.hits.isEmpty ? "Rien pour l'instant. L'archive peut chercher plus loin." : "Les premiers résultats de l'archive sont déjà au-dessus." }
        return search.mail.isEmpty ? "Aucun résultat dans l'archive." : "Rien de plus dans l'archive."
    }

    /// What the archive did not do.
    @ViewBuilder private var notes: some View {
        let unknown = search.filters.unknownToArchive
        if !unknown.isEmpty, search.archiveQuery(model) != nil {
            line("L'archive ne connaît pas \(unknown.count == 1 ? "ce filtre" : "ces filtres") : \(unknown.joined(separator: ", ")).")
        }
        if search.archive.phase == .done, !search.archive.byMeaning {
            line("L'archive n'a pu chercher que les mots exacts.")
        }
    }

    private func line(_ text: String) -> some View {
        Text(verbatim: text).font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
            .frame(maxWidth: .infinity).listRowSeparator(.hidden)
    }

    private func isOpen(_ hit: Core.ArchiveHit) -> Bool {
        hit.local == 0 ? router.archived?.id == hit.id : router.place == Router.Place(thread: hit.localThread, message: hit.local)
    }

    private func open(_ hit: Core.ArchiveHit) {
        remember()
        // The mail is on this device after all: it opens as any other, with its actions.
        if hit.local != 0, hit.localThread != 0 { router.open(.init(thread: hit.localThread, message: hit.local)) } else { router.open(archived: hit) }
    }
}

extension MailRow {
    /// A mail of the archive: it takes no action, so it has no conversation.
    @MainActor init(_ hit: Core.ArchiveHit, _ model: AppModel, _ text: ListText) {
        self.init(
            target: MailTarget(threadID: 0),
            who: hit.fromName.isEmpty ? ListText.sender(hit.from) : hit.fromName,
            subject: hit.subject.isEmpty ? "(Sans objet)" : hit.subject, snippet: hit.snippet,
            date: Int(hit.date.seconds), time: text.time(hit.date.date), hasAttachments: hit.hasAttachments)
        if model.accounts.count > 1 { place = model.account(address: hit.account)?.shownName ?? hit.account }
    }
}

extension AppModel {
    func account(address: String) -> Core.Account? { accounts.first { $0.email.lowercased() == address.lowercased() } }
}

extension ArchiveTrouble {
    /// What happened and what to do.
    var text: String {
        switch self {
        case .off: "Aucune archive n'est indiquée. Ajoutez-la dans Réglages › Archive."
        case .address: "Indiquez l'adresse https de l'archive et sa clé."
        case .offline: "L'archive est injoignable. Vérifiez votre connexion et Tailscale, puis réessayez."
        case .slow: "L'archive met trop de temps à répondre. Réessayez dans un instant."
        case .refused: "L'archive refuse la clé. Vérifiez-la dans Réglages › Archive."
        case .unavailable: "L'archive n'est pas disponible pour le moment. Réessayez plus tard."
        case .stranger: "Ce n'est pas la réponse d'une archive. Vérifiez l'adresse dans Réglages › Archive."
        case .gone: "L'archive n'a plus cet élément."
        case .query: "Écrivez un mot (500 caractères au plus) ou choisissez une personne."
        case .other: "L'archive n'a pas répondu comme prévu. Réessayez."
        }
    }
}
