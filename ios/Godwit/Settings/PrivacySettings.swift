import GodwitKit
import SwiftUI

struct PrivacySettings: View {
    @Environment(SettingsDraft.self) private var draft
    /// This device's own choice: no other one follows it.
    @AppStorage(MailIndex.key) private var inSpotlight = true

    var body: some View {
        Form {
            Section {
                Toggle("Messages dans Spotlight", isOn: Binding { inSpotlight } set: { MailIndex.shared.turn(on: $0) })
            } footer: { Text("La recherche de cet \(PairingUI.device) trouve vos messages, sauf les indésirables, la corbeille et les codes de connexion. Rien ne quitte l'appareil.") }
            Section {
                Toggle("Avertir des expéditeurs suspects", isOn: draft.binding(\.securityWarnings))
                Toggle("Signaler les expéditeurs vérifiés", isOn: draft.binding(\.verifiedBadge))
            } header: { Text("Sécurité") } footer: { Text("Godwit vérifie l'authentification de chaque message sur cet \(PairingUI.device).") }
            Section {
                Toggle("Gravatar", isOn: draft.binding(\.gravatar))
                Toggle("Icônes des sites", isOn: draft.binding(\.favicons))
                Toggle("Logos des marques (BIMI)", isOn: draft.binding(\.bimi))
            } header: { Text("Photos des expéditeurs") } footer: {
                Text("Chaque source voit l'adresse IP de cet \(PairingUI.device). Aucune n'est consultée quand les images du message ne se chargent pas.")
            }
            if !draft.value.proxyURL.isEmpty {
                Section {
                    Toggle(isOn: Binding { draft.value.proxyMode == "custom" } set: { on in draft.change { $0.proxyMode = on ? "custom" : "system" } }) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("Utiliser un proxy")
                            Text(verbatim: proxyHost).font(.footnote).foregroundStyle(.secondary)
                        }
                    }
                } footer: { Text("Toutes les connexions de Godwit passent par ce serveur. Il vient du Mac qui a configuré cet \(PairingUI.device).") }
            }
            Section {
                NavigationLink("Expéditeurs de confiance") { SenderList(kind: .trusted) }
                NavigationLink("Expéditeurs bloqués") { SenderList(kind: .blocked) }
            }
        }
    }

    private var proxyHost: String {
        guard let parts = URLComponents(string: draft.value.proxyURL), let host = parts.host else { return draft.value.proxyURL }
        return parts.port.map { "\(host):\($0)" } ?? host
    }
}

/// The addresses the user trusted or blocked from a message, to take back.
private struct SenderList: View {
    enum Kind { case trusted, blocked }
    let kind: Kind
    @Environment(AppModel.self) private var model
    @State private var senders: [String]?
    @State private var failure = ""

    var body: some View {
        List {
            ForEach(senders ?? [], id: \.self) { Text(verbatim: $0) }
                .onDelete { rows in
                    let gone = rows.compactMap { senders?[$0] }
                    senders?.remove(atOffsets: rows)
                    Task {
                        do { for sender in gone { try await remove(sender) } } catch { failure = EngineMessage.text(error) }
                        await load()
                    }
                }
        }
        .overlay {
            if senders?.isEmpty == true {
                ContentUnavailableView(kind == .trusted ? "Aucun expéditeur de confiance" : "Aucun expéditeur bloqué", systemImage: kind == .trusted ? "checkmark.shield" : "hand.raised",
                                       description: Text(kind == .trusted ? "Leurs images se chargent toujours. Vous les ajoutez depuis un message." : "Vous les ajoutez depuis un message."))
            }
        }
        .navigationTitle(kind == .trusted ? "De confiance" : "Bloqués").navigationBarTitleDisplayMode(.inline)
        .toolbar { EditButton().disabled(senders?.isEmpty != false) }
        .task { await load() }
        .failureAlert($failure)
    }

    private func load() async {
        do { senders = kind == .trusted ? try await model.engine.trustedImageSenders() : try await model.engine.blockedSenders() } catch { failure = EngineMessage.text(error) }
    }

    private func remove(_ sender: String) async throws {
        if kind == .trusted { try await model.engine.untrustImageSender(addr: sender) } else { try await model.engine.unblockSender(addr: sender) }
    }
}
