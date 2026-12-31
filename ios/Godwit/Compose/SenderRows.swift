import GodwitKit
import SwiftUI

/// « De : » with the accounts, their identities and the masked addresses, and
/// « Masquer mon adresse » (ADR 0073).
struct SenderRows: View {
    let session: DraftSession

    @Environment(AppModel.self) private var model
    @State private var identities: [Core.Identity] = []
    @State private var aliases: [Core.SimpleLoginAlias] = []
    /// The accounts SimpleLogin knows: a new masked address can forward to them.
    @State private var known: Set<Int> = []
    @State private var mask = Core.MaskChoice()
    @State private var isPicking = false

    private var draft: Core.Draft { session.draft }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text("De :").foregroundStyle(.secondary)
                Menu { choices } label: {
                    HStack(spacing: 4) {
                        if session.isHidden { Image(systemName: "theatermasks").accessibilityHidden(true) }
                        else if model.accounts.count > 1, let account = model.account(draft.accountID) { AccountMark(account, size: 22).padding(.trailing, 2) }
                        Text(verbatim: shown).lineLimit(1).truncationMode(.middle)
                        Image(systemName: "chevron.up.chevron.down").imageScale(.small).foregroundStyle(.secondary)
                    }
                    .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                    .contentShape(.rect)
                }
                .accessibilityLabel("Expéditeur")
                .accessibilityValue(Text(verbatim: shown))
                if session.isChangingSender { ProgressView() }
            }
            .padding(.horizontal)
            Divider().padding(.leading)
            if canMask || session.isHidden {
                Toggle(isOn: Binding { session.isHidden } set: { on in Task { await session.choose(.masked(on)) } }) {
                    Text("Masquer mon adresse")
                    if let help { Text(verbatim: help) }
                }
                .padding(.horizontal).padding(.vertical, 6)
                .frame(minHeight: 44)
                Divider().padding(.leading)
            }
            if let problem = session.senderProblem {
                VStack(alignment: .leading, spacing: 8) {
                    Label("Expéditeur à vérifier", systemImage: "exclamationmark.triangle.fill").font(.headline).foregroundStyle(.orange)
                    Text(verbatim: problem)
                    Button { Task { await session.confirmSender() } } label: { Text(verbatim: "Garder \(shown)") }
                        .buttonStyle(.bordered)
                }
                .font(.subheadline)
                .padding()
                Divider().padding(.leading)
            }
        }
        .disabled(session.isLocked)
        .task { await load() }
        .task(id: MaskQuestion(recipient: session.recipients.first ?? "", account: draft.accountID, masked: draft.masked)) { await askMask() }
        .sheet(isPresented: $isPicking) {
            AliasPicker(aliases: usable) { alias in Task { await session.choose(.alias(alias.id, account: account(for: alias))) } }
        }
    }

    /// Who the recipient will see: never the account's own address under the mask.
    private var shown: String {
        if draft.masked { return mask.address.isEmpty ? "Nouvelle adresse masquée" : mask.address }
        if draft.appleRelay { return draft.appleRelayAlias.isEmpty ? "Alias du relais Apple" : draft.appleRelayAlias }
        return Addresses.key(draft.from)
    }

    // MARK: Menu

    @ViewBuilder private var choices: some View {
        let accounts = model.accounts.filter { $0.kind != "local_archive" && !$0.receiveOnly }
        let own = !session.isHidden && !draft.appleRelay
        ForEach(accounts, id: \.id) { account in
            Section {
                item(account.parentID != 0 && !account.name.isEmpty ? "\(account.name) <\(account.email)>" : account.email,
                     on: own && draft.accountID == account.id && draft.identityID == 0) { .account(account.id, identity: 0) }
                ForEach(identities.filter { $0.accountID == account.id }, id: \.id) { identity in
                    item(identity.name.isEmpty ? identity.email : "\(identity.name) <\(identity.email)>",
                         on: own && draft.accountID == account.id && draft.identityID == identity.id) { .account(account.id, identity: identity.id) }
                }
            }
        }
        if !usable.isEmpty {
            Section("Adresses masquées") {
                ForEach(recent, id: \.id) { alias in
                    item(alias.email, on: draft.simpleLoginAlias == alias.email.lowercased()) { .alias(alias.id, account: account(for: alias)) }
                }
                if usable.count > recent.count { Button("Autre adresse…", systemImage: "magnifyingglass") { isPicking = true } }
            }
        }
    }

    private func item(_ label: String, on: Bool, _ sender: @escaping () -> DraftSession.Sender) -> some View {
        Button {
            Task { await session.choose(sender()) }
        } label: {
            if on { Label { Text(verbatim: label) } icon: { Image(systemName: "checkmark") } } else { Text(verbatim: label) }
        }
    }

    /// The aliases one of the accounts can send from.
    private var usable: [Core.SimpleLoginAlias] { aliases.filter { $0.enabled && !$0.accountIDs.isEmpty } }

    /// The one in use, then the four used last.
    private var recent: [Core.SimpleLoginAlias] {
        let current = usable.filter { $0.email.lowercased() == draft.simpleLoginAlias }
        let used = usable.filter { !$0.lastSentAt.isZero && $0.email.lowercased() != draft.simpleLoginAlias }.sorted { $1.lastSentAt < $0.lastSentAt }
        return current + used.prefix(4)
    }

    private func account(for alias: Core.SimpleLoginAlias) -> Int {
        alias.accountIDs.contains(draft.accountID) ? draft.accountID : alias.accountIDs.first ?? draft.accountID
    }

    // MARK: Mask

    private struct MaskQuestion: Hashable { var recipient: String; var account: Int; var masked: Bool }

    private var canMask: Bool { !draft.appleRelay && !known.isEmpty && (!mask.address.isEmpty || known.contains(draft.accountID)) }

    private var help: String? {
        if draft.masked { return mask.address.isEmpty ? "Elle est créée à l'envoi." : nil }
        if !session.isHidden, !mask.address.isEmpty { return "Vous avez déjà une adresse masquée pour \(mask.site.isEmpty ? mask.address : mask.site)." }
        return nil
    }

    /// Only what the switch says: the engine decides again when it sends.
    private func askMask() async {
        let to = session.recipients.first ?? ""
        guard !to.isEmpty else { mask = Core.MaskChoice(); return }
        let choice = (try? await session.engine.maskFor(accountID: draft.accountID, recipient: to, own: draft.masked)) ?? Core.MaskChoice()
        if !Task.isCancelled { mask = choice }
    }

    private func load() async {
        identities = (try? await session.engine.listIdentities(accountID: 0)) ?? []
        guard let state = try? await session.engine.simpleLogin(), state.enabled else { return }
        known = Set(state.mailboxes.map(\.accountID).filter { $0 != 0 })
        aliases = (try? await session.engine.listSimpleLoginAliases(accountID: 0)) ?? []
    }
}

/// All the masked addresses, to search.
private struct AliasPicker: View {
    let aliases: [Core.SimpleLoginAlias]
    let pick: (Core.SimpleLoginAlias) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    var body: some View {
        NavigationStack {
            List(found, id: \.id) { alias in
                Button {
                    pick(alias)
                    dismiss()
                } label: {
                    VStack(alignment: .leading) {
                        Text(verbatim: alias.email)
                        if !alias.note.isEmpty { Text(verbatim: alias.note).font(.subheadline).foregroundStyle(.secondary).lineLimit(1) }
                    }
                }
                .tint(.primary)
            }
            .overlay { if found.isEmpty { ContentUnavailableView.search(text: query) } }
            .searchable(text: $query, placement: .navigationBarDrawer(displayMode: .always), prompt: "Rechercher une adresse")
            .navigationTitle("Adresses masquées")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } } }
        }
    }

    private var found: [Core.SimpleLoginAlias] {
        query.isEmpty ? aliases : aliases.filter { "\($0.email) \($0.name) \($0.note)".localizedStandardContains(query) }
    }
}
