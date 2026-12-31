import GodwitKit
import SwiftUI

/// An account's picture: its own icon, else its first letter on a colour that
/// stays the same from one launch to the next.
struct AccountMark: View {
    var name = ""
    var email = ""
    var account: Core.Account?
    var size: CGFloat = 32
    @Environment(AppModel.self) private var model
    @State private var image: UIImage?

    init(name: String, email: String) { (self.name, self.email) = (name, email) }
    init(_ account: Core.Account, size: CGFloat = 32) { (self.account, name, email, self.size) = (account, account.name, account.email, size) }

    private var icon: String { account?.icon ?? "" }

    var body: some View {
        Group {
            if let image {
                Image(uiImage: image).resizable().scaledToFill()
            } else {
                ZStack {
                    Rectangle().fill(colour.gradient)
                    if let symbol = SettingsPalette.symbol(ofIcon: icon) ?? (account?.kind == "local_archive" ? "archivebox" : nil) {
                        Image(systemName: symbol).font(.system(size: size * 0.5, weight: .medium))
                    } else {
                        Text(verbatim: letter).font(.system(size: size * 0.5, weight: .semibold, design: .rounded))
                    }
                }
                .foregroundStyle(.white)
            }
        }
        .frame(width: size, height: size).clipShape(.rect(cornerRadius: size * 0.25))
        .accessibilityHidden(true)
        .task(id: icon) {
            guard let account, icon.hasPrefix("image:") else { image = nil; return }
            // An SVG has no UIImage: the letter stands in for it.
            image = (try? await model.engine.accountIcon(id: account.id)).flatMap { UIImage(data: $0.data)?.preparingThumbnail(of: CGSize(width: 96, height: 96)) }
        }
    }

    private var letter: String { (email.first ?? name.first).map { String($0).uppercased() } ?? "@" }
    private var colour: Color {
        let colours: [Color] = [.blue, .indigo, .purple, .pink, .red, .orange, .green, .teal]
        return colours[email.lowercased().utf8.reduce(0) { ($0 &* 31 &+ Int($1)) & 0xffff } % colours.count]
    }
}

/// The engine's names for the colours and icons of labels, views and accounts.
enum SettingsPalette {
    /// core.LabelColors, in its order.
    static let colours = ["gray", "red", "orange", "amber", "yellow", "lime", "green", "emerald", "teal", "cyan", "sky", "blue", "indigo", "violet", "fuchsia", "pink"]

    static func colour(_ name: String) -> Color {
        switch name {
        case "red": .red
        case "orange": .orange
        case "amber": .orange.mix(with: .yellow, by: 0.5)
        case "yellow": .yellow
        case "lime": .green.mix(with: .yellow, by: 0.5)
        case "green": .green
        case "emerald": .green.mix(with: .teal, by: 0.5)
        case "teal": .teal
        case "cyan": .cyan
        case "sky": .cyan.mix(with: .blue, by: 0.5)
        case "blue": .blue
        case "indigo": .indigo
        case "violet": .purple
        case "fuchsia": .purple.mix(with: .pink, by: 0.5)
        case "pink": .pink
        default: .gray
        }
    }

    static func colourName(_ name: String) -> String {
        ["gray": "Gris", "red": "Rouge", "orange": "Orange", "amber": "Ambre", "yellow": "Jaune", "lime": "Citron vert", "green": "Vert", "emerald": "Émeraude",
         "teal": "Sarcelle", "cyan": "Cyan", "sky": "Bleu ciel", "blue": "Bleu", "indigo": "Indigo", "violet": "Violet", "fuchsia": "Fuchsia", "pink": "Rose"][name] ?? name
    }

    /// core.LabelIcons, in its order, each with its symbol and its name.
    static let icons: [(name: String, symbol: String, title: String)] = [
        ("shield-keyhole", "lock.shield", "Bouclier"), ("bill", "doc.text", "Facture"), ("truck", "shippingbox", "Colis"), ("plane", "airplane", "Avion"),
        ("calendar-event", "calendar", "Calendrier"), ("notification-3", "bell", "Cloche"), ("newspaper", "newspaper", "Journal"), ("shopping-bag-3", "bag", "Sac"),
        ("folder-3", "folder", "Dossier"), ("money-dollar-circle", "dollarsign.circle", "Argent"), ("book-2", "book", "Livre"), ("graduation-cap", "graduationcap", "Études"),
        ("pencil", "pencil", "Crayon"), ("quill-pen", "pencil.and.scribble", "Plume"), ("braces", "curlybraces", "Code"), ("terminal-box", "terminal", "Terminal"),
        ("music-2", "music.note", "Musique"), ("movie-2", "film", "Film"), ("tools", "wrench.and.screwdriver", "Outils"), ("palette", "paintpalette", "Palette"),
        ("stethoscope", "stethoscope", "Santé"), ("first-aid-kit", "cross.case", "Secours"), ("seedling", "leaf", "Pousse"), ("briefcase-4", "briefcase", "Travail"),
        ("bar-chart-box", "chart.bar", "Graphique"), ("run", "figure.run", "Course"), ("sticky-note", "note.text", "Note"), ("scales-3", "scalemass", "Balance"),
        ("earth", "globe.europe.africa", "Terre"), ("global", "globe", "Globe"), ("hammer", "hammer", "Marteau"), ("footprint", "shoeprints.fill", "Pas"),
        ("flask", "flask", "Laboratoire"), ("brain", "brain", "Cerveau"), ("heart-3", "heart", "Cœur"), ("plant", "tree", "Plante"),
        ("team", "person.3", "Équipe"), ("home-4", "house", "Maison"), ("key-2", "key", "Clé"), ("chat-3", "bubble", "Bulle"),
    ]

    static func symbol(_ name: String) -> String? { icons.first { $0.name == name }?.symbol }
    /// An account's icon: "label:<name>".
    static func symbol(ofIcon icon: String) -> String? { icon.hasPrefix("label:") ? symbol(String(icon.dropFirst(6))) : nil }
}
