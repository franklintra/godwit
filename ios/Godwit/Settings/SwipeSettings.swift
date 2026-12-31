import GodwitKit
import SwiftUI

/// « Balayages » : what each swipe of a mail does, on this device.
struct SwipeSettings: View {
    @AppStorage(SwipeChoices.key) private var swipes = SwipeChoices()

    var body: some View {
        Form {
            Section {
                SwipePreview(swipes: swipes, left: true)
                picker("Court", $swipes.leftShort)
                picker("Complet", $swipes.leftFull)
            } header: { Text("Vers la gauche") }
            Section {
                SwipePreview(swipes: swipes, left: false)
                picker("Court", $swipes.rightShort)
                picker("Complet", $swipes.rightFull)
            } header: { Text("Vers la droite") } footer: {
                Text("Un balayage complet agit aussitôt. Un balayage court montre les boutons. Dans les archives, les indésirables et la corbeille, « Archiver » remet le message dans la boîte de réception.")
            }
            Section {
                Button("Rétablir les balayages d'origine") { withAnimation { swipes = SwipeChoices() } }.disabled(swipes == SwipeChoices())
            }
        }
    }

    private func picker(_ title: String, _ choice: Binding<SwipeAction>) -> some View {
        Picker(title, selection: choice.animation()) { ForEach(SwipeAction.allCases, id: \.self) { Text(verbatim: $0.title).tag($0) } }
    }
}

/// A mail half swiped, with the buttons it shows.
private struct SwipePreview: View {
    let swipes: SwipeChoices
    let left: Bool

    var body: some View {
        // From the edge inwards: the row lies on the other side of them.
        let buttons = swipes.buttons(left: left, role: "inbox").buttons
        HStack(spacing: 6) {
            if !left { ForEach(buttons, id: \.self) { tile($0.symbol(), $0.colour) } }
            mail
            if left {
                tile("ellipsis", .gray)
                ForEach(buttons.reversed(), id: \.self) { tile($0.symbol(), $0.colour) }
            }
        }
        .frame(height: 52)
        .padding(.vertical, 4)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(verbatim: buttons.isEmpty ? "Aperçu : aucun bouton" : "Aperçu : " + buttons.map { $0.title() }.joined(separator: ", ")))
    }

    private var mail: some View {
        HStack(spacing: 8) {
            Circle().fill(.tint).frame(width: 9, height: 9)
            VStack(alignment: .leading, spacing: 6) {
                Capsule().fill(.secondary).frame(width: 84, height: 8)
                Capsule().fill(.quaternary).frame(maxWidth: .infinity).frame(height: 7)
                Capsule().fill(.quaternary).frame(width: 110, height: 7)
            }
        }
        .padding(.horizontal, 12)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(.quinary, in: .rect(cornerRadius: 12))
    }

    private func tile(_ symbol: String, _ colour: Color) -> some View {
        Image(systemName: symbol).font(.body.weight(.medium)).foregroundStyle(.white)
            .frame(width: 52).frame(maxHeight: .infinity)
            .background(colour.gradient, in: .rect(cornerRadius: 12))
    }
}
