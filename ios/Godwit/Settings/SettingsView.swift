import GodwitKit
import SwiftUI

struct SettingsView: View {
    /// The account whose page opens first.
    var account: Int?
    var page: SettingsPage?
    @Environment(AppModel.self) private var model
    var body: some View { SettingsRoot(model: model, account: account, page: page) }
}

enum SettingsPage: String, Hashable {
    case godwit, notifications, reading, swipes, compose, views, labels, masked, archive, wit, privacy, storage, about

    var title: String {
        switch self {
        case .godwit: "Compte Godwit"
        case .notifications: "Notifications"
        case .reading: "Liste et lecture"
        case .swipes: "Balayages"
        case .compose: "Rédaction et signatures"
        case .views: "Vues"
        case .labels: "Étiquettes"
        case .masked: "Adresses masquées"
        case .archive: "Archive"
        case .wit: "Wit"
        case .privacy: "Confidentialité"
        case .storage: "Stockage"
        case .about: "À propos"
        }
    }

    var icon: (symbol: String, colour: Color) {
        switch self {
        case .godwit: ("arrow.triangle.2.circlepath", .cyan)
        case .notifications: ("bell.badge.fill", .red)
        case .reading: ("list.bullet.rectangle.fill", .blue)
        case .swipes: ("hand.draw.fill", .green)
        case .compose: ("square.and.pencil", .indigo)
        case .views: ("rectangle.stack.fill", .teal)
        case .labels: ("tag.fill", .orange)
        case .masked: ("theatermasks.fill", .purple)
        case .archive: ("archivebox.fill", .brown)
        case .wit: ("sparkles", .indigo)
        case .privacy: ("hand.raised.fill", .blue)
        case .storage: ("internaldrive.fill", .gray)
        case .about: ("info.circle.fill", .gray)
        }
    }
}

private struct SettingsRoot: View {
    let model: AppModel
    @State private var draft: SettingsDraft
    @State private var adds = false
    @State private var order: [Core.Account] = []
    @State private var path: NavigationPath
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss

    init(model: AppModel, account: Int?, page: SettingsPage?) {
        self.model = model
        var path = NavigationPath()
        if let account { path.append(account) } else if let page { path.append(page) }
        _path = State(initialValue: path)
        _draft = State(initialValue: SettingsDraft(model))
    }

    var body: some View {
        NavigationStack(path: $path) {
            List {
                accounts
                Section { row(.godwit).badge(godwit.isEmpty ? nil : Text(verbatim: godwit)) }
                Section { row(.notifications); row(.reading); row(.swipes); row(.compose) }
                Section { row(.views); row(.labels); row(.masked); row(.archive) }
                Section { row(.wit) }
                Section { row(.privacy); row(.storage); row(.about) }
            }
            .navigationTitle("Réglages").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { EditButton().disabled(model.accounts.count < 2) }
                ToolbarItem(placement: .confirmationAction) { Button("Terminé", systemImage: "checkmark") { dismiss() } }
            }
            .navigationDestination(for: Int.self) { AccountSettings(id: $0) }
            .navigationDestination(for: SettingsPage.self) { page in
                Group {
                    switch page {
                    case .godwit: GodwitSettings()
                    case .notifications: NotificationSettings()
                    case .reading: ReadingSettings()
                    case .swipes: SwipeSettings()
                    case .compose: ComposeSettings()
                    case .views: ViewSettings()
                    case .labels: LabelSettings()
                    case .masked: MaskedSettings()
                    case .archive: ArchiveSettings()
                    case .wit: WitSettings()
                    case .privacy: PrivacySettings()
                    case .storage: StorageSettings()
                    case .about: AboutSettings()
                    }
                }
                .navigationTitle(page.title).navigationBarTitleDisplayMode(.inline)
            }
        }
        .environment(draft)
        .onChange(of: model.accounts, initial: true) { order = model.accounts }
        .onChange(of: model.settings) { draft.follow(model.settings) }
        .failureAlert($draft.failure)
        .sheet(isPresented: $adds) { AddAccountView() }
    }

    private func row(_ page: SettingsPage) -> some View {
        NavigationLink(value: page) {
            Label {
                Text(page.title)
            } icon: {
                Image(systemName: page.icon.symbol).font(.system(size: 15)).foregroundStyle(.white)
                    .frame(width: 29, height: 29).background(page.icon.colour.gradient, in: .rect(cornerRadius: 7))
            }
        }
    }

    private var accounts: some View {
        Section("Comptes") {
            ForEach(order, id: \.id) { account in
                NavigationLink(value: account.id) {
                    HStack(spacing: 12) {
                        AccountMark(account)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: account.alias.isEmpty ? account.email : account.alias)
                            if let note = note(account) { Text(verbatim: note.text).font(.footnote).foregroundStyle(note.colour) }
                        }
                    }
                }
            }
            .onMove { from, to in
                order.move(fromOffsets: from, toOffset: to)
                let ids = order.map(\.id)
                Task {
                    do { try await model.engine.reorderAccounts(ids: ids) } catch { order = model.accounts; draft.failure = EngineMessage.text(error) }
                }
            }
            ForEach(GodwitAccount.shared.state.toConnect, id: \.email) { ToConnectRow(account: $0) }
            Button("Ajouter un compte", systemImage: "plus") { adds = true }
            Button("Scanner le code d'un autre appareil", systemImage: "qrcode.viewfinder") { router.sheet = .pairing(link: nil) }
            if !model.accounts.isEmpty {
                Button("Configurer un autre appareil", systemImage: "qrcode") { router.sheet = .sharing }
            }
        }
    }

    /// The Godwit account in a word.
    private var godwit: String {
        let account = GodwitAccount.shared
        guard account.isLoaded else { return "" }
        guard account.state.on else { return account.state.problem.isEmpty ? "" : "Interrompu" }
        return switch GodwitAccountWords(account.state).tone {
        case .fine: "À jour"
        case .busy: "En cours"
        case .trouble: "À vérifier"
        }
    }

    private func note(_ account: Core.Account) -> (text: String, colour: Color)? {
        if account.status == "reauth_required" { return ("Connexion requise", .orange) }
        if account.status == "error" { return ("Synchronisation arrêtée", .orange) }
        if account.receiveOnly { return ("Réception seule", .secondary) }
        if account.isDefault && model.accounts.count > 1 { return ("Compte par défaut", .secondary) }
        return account.alias.isEmpty ? nil : (account.email, .secondary)
    }
}
