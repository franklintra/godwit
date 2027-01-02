import AuthenticationServices
import GodwitKit
import SwiftUI

struct NotificationSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @State private var relay: Core.PushRelay?
    @State private var busy = false
    @State private var forgets = false
    @State private var failure = ""
    @State private var refused = false
    @AppStorage(GodwitAccount.announces) private var announces = true
    @Environment(\.scenePhase) private var phase
    private var push: PushRegistration { .shared }

    private var isOn: Bool { if case .on = push.state { true } else { false } }

    var body: some View {
        Form {
            if let relay, relay.url.isEmpty {
                Section {
                    Text("Les notifications viennent de votre propre serveur, que cet \(PairingUI.device) ne connaît pas encore. Configurez-le avec le code de votre Mac.")
                        .foregroundStyle(.secondary)
                }
            } else {
                Section {
                    Toggle("Nouveaux messages", isOn: Binding { isOn } set: { turn($0) }).disabled(busy || relay == nil)
                    switch push.state {
                    case .denied: Button("Autoriser dans les réglages") { PairingUI.openSystemSettings() }
                    case .failed(let why): Label(why, systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    default: EmptyView()
                    }
                } footer: { Text("Le contenu est chiffré : Apple ne peut pas le lire. Le style et le son se choisissent dans les réglages de l'\(PairingUI.device).") }
                Section("Comptes") {
                    ForEach(model.accounts, id: \.id) { account in
                        Toggle(isOn: Binding { draft.value.notifyNewMailDisabledAccounts[account.id] != true } set: { mute(account.id, !$0) }) {
                            HStack(spacing: 12) {
                                AccountMark(account, size: 28)
                                Text(verbatim: account.alias.isEmpty ? account.email : account.alias)
                            }
                        }
                    }
                }
                .disabled(!isOn || busy)
                Section {
                    Button("Choisir les apps qui proposent un code") { Task { try? await ASSettingsHelper.openVerificationCodeAppSettings() } }
                } header: { Text("Codes de connexion") } footer: {
                    Text("Quand un code arrive par mail, la notification l'affiche et iOS le propose au-dessus du clavier. Activez Godwit dans cette liste, et gardez les aperçus des notifications.")
                }
                .disabled(!isOn)
                if let relay {
                    Section {
                        LabeledContent("Adresse") { Text(verbatim: URLComponents(string: relay.url)?.host ?? relay.url).textSelection(.enabled) }
                        Button("Oublier ce serveur", role: .destructive) { forgets = true }
                            .disabled(busy)
                            .confirmationDialog("Oublier ce serveur ?", isPresented: $forgets, titleVisibility: .visible) {
                                Button("Oublier", role: .destructive, action: forget)
                            } message: { Text("Cet \(PairingUI.device) ne recevra plus de notifications. Pour les retrouver, scannez à nouveau le code de votre Mac.") }
                    } header: { Text("Votre serveur") } footer: { Text("Il surveille vos comptes et prévient cet \(PairingUI.device).") }
                }
            }
            if account.state.on || !account.prepared.isEmpty { prepared }
        }
        .task(id: phase) { refused = await GodwitAccount.isRefused() }
        .task { relay = (try? await model.engine.pushRelay()) ?? Core.PushRelay() }
        .failureAlert($failure)
    }

    private var account: GodwitAccount { .shared }

    /// What Hermes writes: this device says so itself, without the relay.
    private var prepared: some View {
        Section {
            Toggle("Brouillons préparés", isOn: $announces)
                .onChange(of: announces) { _, on in if on { Task { refused = await !GodwitAccount.allow() } } }
            if announces, refused { Button("Autoriser dans les réglages") { PairingUI.openSystemSettings() } }
        } footer: { Text("Quand un programme comme Hermes prépare un brouillon pour vous. Si Godwit est fermé, iOS peut l'annoncer plus tard.") }
    }

    private func forget() {
        busy = true
        Task {
            // First, while its key is still there: the server forgets this device too.
            await push.disable(model: model)
            do {
                try await model.engine.setPushRelay(r: Core.PushRelay())
                relay = Core.PushRelay()
            } catch { failure = EngineMessage.text(error) }
            busy = false
        }
    }

    private func turn(_ on: Bool) {
        busy = true
        draft.change { $0.notifyNewMail = on }
        Task {
            await draft.saved()
            if on { await push.enable(model: model) } else { await push.disable(model: model) }
            busy = false
        }
    }

    /// The relay keeps the list of accounts: it needs the new one.
    private func mute(_ id: Int, _ muted: Bool) {
        draft.change { $0.notifyNewMailDisabledAccounts[id] = muted ? true : nil }
        Task {
            await draft.saved()
            if isOn { await push.enable(model: model) }
        }
    }
}
