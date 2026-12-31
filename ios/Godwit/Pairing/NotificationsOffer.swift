import GodwitKit
import SwiftUI

/// A sentence before the system's own question, which it asks only once.
struct NotificationsOffer: View {
    let done: () -> Void
    @Environment(AppModel.self) private var model
    @State private var busy = false
    @State private var asked = false

    /// Pushes come from the user's relay, which the other device hands over.
    static func isUseful(_ model: AppModel) async -> Bool {
        if case .on = PushRegistration.shared.state { return false }
        return ((try? await model.engine.pushRelay())?.url.isEmpty) == false
    }

    var body: some View {
        PairingPage(icon: "bell.badge", title: "Être prévenu de chaque nouveau message ?", text: text) {
            switch outcome {
            case .denied:
                PairingButton(title: "Ouvrir les réglages") { PairingUI.openSystemSettings() }
                Button("Terminer", action: done).frame(minHeight: 44)
            case .failed:
                PairingButton(title: "Réessayer", busy: busy, action: enable)
                Button("Plus tard", action: done).frame(minHeight: 44)
            default:
                PairingButton(title: "Activer les notifications", busy: busy, action: enable)
                Button("Plus tard", action: done).frame(minHeight: 44).disabled(busy)
            }
        }
        .navigationBarBackButtonHidden()
    }

    private var outcome: PushRegistration.State { asked && !busy ? PushRegistration.shared.state : .off }

    private var text: String {
        switch outcome {
        case .denied: "Les notifications sont refusées pour Godwit. Vous pouvez les autoriser dans les réglages de l'\(PairingUI.device)."
        case .failed(let why): "Les notifications n'ont pas pu être activées. \(why)"
        default: "Votre serveur prévient cet \(PairingUI.device) dès qu'un message arrive. Son contenu est chiffré : Apple ne peut pas le lire."
        }
    }

    private func enable() {
        busy = true
        Task {
            await PushRegistration.shared.enable(model: model)
            asked = true
            busy = false
            if case .on = PushRegistration.shared.state { done() }
        }
    }
}
