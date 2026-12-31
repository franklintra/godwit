import GodwitKit
import SwiftUI

/// SimpleLogin's and Apple's masked addresses.
struct MaskedSettings: View {
    @Environment(AppModel.self) private var model
    @State private var state: Core.SimpleLoginState?
    @State private var relay = ""
    @State private var key = ""
    @State private var server = ""
    @State private var busy = false
    @State private var asksForget = false
    @State private var failure = ""

    var body: some View {
        Form {
            if let state { simpleLogin(state) } else { Section { ProgressView() } }
            Section {
                mode("Messages transférés", relay) { v in run { relay = try await model.engine.setAppleRelayMailbox(mode: v).mailbox } }
            } header: { Text("Masquer mon adresse e-mail (Apple)") } footer: {
                Text("Pour créer ou désactiver une adresse, ouvrez Réglages › votre nom › iCloud › Masquer mon adresse e-mail.")
            }
        }
        .disabled(busy)
        .task { await load() }
        .failureAlert($failure)
        .confirmationDialog("Oublier la clé d'API ?", isPresented: $asksForget, titleVisibility: .visible) {
            Button("Oublier la clé", role: .destructive) { set { $0.forgetKey = true } }
        } message: { Text("SimpleLogin sera désactivé sur cet \(PairingUI.device). Vos adresses continuent de transférer vos messages.") }
    }

    @ViewBuilder private func simpleLogin(_ state: Core.SimpleLoginState) -> some View {
        Section {
            if state.keySet {
                Toggle("Utiliser SimpleLogin", isOn: Binding { state.enabled } set: { on in set { $0.enabled = on } })
            } else {
                SecureField("Clé d'API", text: $key).textInputAutocapitalization(.never).autocorrectionDisabled()
                LabeledContent("Serveur") {
                    TextField("https://app.simplelogin.io", text: $server).multilineTextAlignment(.trailing)
                        .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                }
                Button("Activer SimpleLogin") { let k = key; set { $0.enabled = true; $0.apiKey = k; $0.baseURL = server } }.disabled(key.isEmpty)
            }
        } header: { Text("SimpleLogin") } footer: {
            Text(state.keySet ? "Godwit lit vos adresses masquées toutes les heures." : "Créez une clé dans SimpleLogin, sous API Keys. Elle reste dans le trousseau. Le serveur ne change que si vous hébergez le vôtre.")
        }
        if state.keySet {
            Section {
                if state.enabled {
                    LabeledContent("Dernière lecture") {
                        if state.refreshedAt.isZero { Text("Jamais") } else { Text(state.refreshedAt.date, format: .relative(presentation: .named)) }
                    }
                    if !state.lastError.isEmpty { Label("La dernière lecture a échoué. Réessayez.", systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange) }
                    ForEach(state.mailboxes, id: \.id) { box in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: box.email)
                            Text(verbatim: model.account(box.accountID).map { "Envoie par \($0.email)" } ?? "Aucun compte d'ici n'a cette adresse").font(.footnote).foregroundStyle(.secondary)
                        }
                    }
                    mode("Messages transférés", state.mailbox) { v in run { self.state = try await model.engine.setSimpleLoginMailbox(mode: v) } }
                    Button("Actualiser") { run { self.state = try await model.engine.refreshSimpleLogin() } }
                }
                Button("Oublier la clé d'API", role: .destructive) { asksForget = true }
            }
        }
    }

    private func mode(_ title: String, _ value: String, _ set: @escaping (String) -> Void) -> some View {
        Picker(title, selection: Binding { value.isEmpty ? "also" : value } set: { set($0) }) {
            Text("Aussi dans la boîte de réception").tag("also")
            Text("Seulement dans les adresses masquées").tag("only")
            Text("Boîte de réception seule").tag("off")
        }
        .pickerStyle(.navigationLink)
    }

    private func load() async {
        do {
            let now = try await model.engine.simpleLogin()
            (state, relay) = (now, try await model.engine.appleRelay().mailbox)
        } catch { failure = EngineMessage.text(error) }
    }

    /// The address goes along: the engine never sends a stored key to another one.
    private func set(_ edit: (inout Core.SimpleLoginSetup) -> Void) {
        var setup = Core.SimpleLoginSetup()
        (setup.enabled, setup.baseURL) = (state?.enabled ?? false, state?.baseURL ?? "")
        edit(&setup)
        run { state = try await model.engine.setSimpleLogin(in: setup); key = "" }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body() } catch { failure = EngineMessage.text(error) }
            busy = false
        }
    }
}
