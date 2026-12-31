import GodwitKit
import SwiftUI

struct NotificationSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @State private var relay: Core.PushRelay?
    @State private var busy = false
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
            }
        }
        .task { relay = (try? await model.engine.pushRelay()) ?? Core.PushRelay() }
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
