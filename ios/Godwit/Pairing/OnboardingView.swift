import GodwitKit
import SwiftUI

/// The first screen, while there is no account.
struct OnboardingView: View {
    @Environment(Router.self) private var router

    var body: some View {
        PairingPage(icon: "envelope.fill", title: "Retrouvez tout votre courrier sur cet \(PairingUI.device).",
                    text: "Votre Mac ou votre autre appareil peut tout préparer : comptes, signatures et vues.") {
            // The root's sheets: this screen goes away with the first account.
            PairingButton(title: "Scanner le code") { router.sheet = .pairing(link: nil) }
            Button("Ajouter un compte à la main") { router.sheet = .addAccount }
                .buttonStyle(.borderless).controlSize(.large).frame(minHeight: 44)
        }
    }
}
