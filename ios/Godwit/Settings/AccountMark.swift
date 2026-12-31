import GodwitKit
import ImageIO
import SwiftUI

/// An account's picture, the same everywhere: the image or the symbol the user
/// chose, else its provider's mark, else its first letter on a colour that
/// stays the same from one launch to the next. It shows on black and on white.
struct AccountMark: View {
    private let account: Core.Account?
    private let name: String
    private let email: String
    private let brand: String?
    private let size: CGFloat
    private var store: MarkStore { .shared }

    init(_ account: Core.Account, size: CGFloat = 32) {
        (self.account, name, email, self.size) = (account, account.name, account.email, size)
        brand = account.kind == "local_archive" && account.icon.isEmpty ? nil
            : AccountBrand.id(icon: account.icon, provider: account.provider, email: account.email, host: account.receiving.host)
    }

    /// An account that is not here yet: host is its server, when it is known.
    init(name: String, email: String, host: String = "") {
        (account, self.name, self.email, size) = (nil, name, email, 32)
        brand = AccountBrand.id(email: email, host: host)
    }

    var body: some View {
        content
            .frame(width: size, height: size)
            .clipShape(shape)
            // A white tile has no edge on a white page, nor a dark one on black.
            .overlay { shape.strokeBorder(Color.primary.opacity(0.14), lineWidth: 0.5) }
            .accessibilityHidden(true)
            .task(id: account?.icon) { if let account { await store.load(account) } }
    }

    private var shape: some InsettableShape { RoundedRectangle(cornerRadius: size * 0.25, style: .continuous) }

    @ViewBuilder private var content: some View {
        if let account, account.icon.hasPrefix("image:") {
            switch store.state(account) {
            case .ready(let logo):
                Image(uiImage: logo.image).resizable().interpolation(.high).scaledToFit()
                    .padding(logo.fills ? 0 : size * 0.13)
                    .frame(width: size, height: size)
                    .background(logo.tile == .light ? Color.white : Color(white: LogoTone.darkGrey))
            case .loading: Rectangle().fill(.quaternary)
            // An SVG has no UIImage: the letter stands in for it.
            case .unreadable: letter
            }
        } else if let brand { BrandMark(id: brand) } else if let symbol {
            tinted { Image(systemName: symbol).font(.system(size: size * 0.5, weight: .medium)) }
        } else { letter }
    }

    private var symbol: String? {
        SettingsPalette.symbol(ofIcon: account?.icon ?? "") ?? (account?.kind == "local_archive" ? "archivebox" : nil)
    }

    private var letter: some View {
        tinted { Text(verbatim: (email.first ?? name.first).map { String($0).uppercased() } ?? "@").font(.system(size: size * 0.5, weight: .semibold, design: .rounded)) }
    }

    private func tinted(@ViewBuilder _ content: () -> some View) -> some View {
        let colours: [Color] = [.blue, .indigo, .purple, .pink, .red, .orange, .green, .teal]
        let colour = colours[email.lowercased().utf8.reduce(0) { ($0 &* 31 &+ Int($1)) & 0xffff } % colours.count]
        return ZStack {
            Rectangle().fill(colour.gradient)
            content().foregroundStyle(.white)
        }
    }
}

/// A provider's mark on the white tile it is drawn for (AccountBrand).
struct BrandMark: View {
    let id: String
    var body: some View { Image("brand-\(id)").resizable().interpolation(.high).scaledToFit().background(.white) }
}

/// The images the users gave their accounts, each read and measured once, off
/// the main thread.
@MainActor @Observable
final class MarkStore {
    static let shared = MarkStore()

    struct Logo: Sendable {
        var image: UIImage
        var tile: LogoTone.Tile
        var fills: Bool
    }
    enum State { case loading, ready(Logo), unreadable }

    private var states: [String: State] = [:]
    @ObservationIgnored private var reading: [String: Task<Void, Never>] = [:]

    /// The engine gives each upload a name of its own.
    private func key(_ account: Core.Account) -> String { "\(account.id)/\(account.icon)" }

    func state(_ account: Core.Account) -> State { states[key(account)] ?? .loading }

    func load(_ account: Core.Account) async {
        let key = key(account)
        guard account.icon.hasPrefix("image:"), states[key] == nil else { return }
        let task = reading[key] ?? Task {
            // An engine that cannot answer now is asked again by the next view.
            if let icon = try? await AppModel.shared.engine.accountIcon(id: account.id) {
                let logo = await Task.detached(priority: .userInitiated) { Self.read(icon.data) }.value
                states[key] = logo.map(State.ready) ?? .unreadable
            }
            reading[key] = nil
        }
        reading[key] = task
        await task.value
    }

    /// The mark as an image, for where no view of the app can draw it; nil while its image cannot be read.
    func png(_ account: Core.Account) async -> Data? {
        await load(account)
        if account.icon.hasPrefix("image:"), case .loading = state(account) { return nil }
        let renderer = ImageRenderer(content: AccountMark(account, size: 20))
        renderer.scale = 3
        return renderer.uiImage?.pngData()
    }

    /// The image cut to what shows of it, and the tile it needs.
    private nonisolated static func read(_ data: Data) -> Logo? {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceThumbnailMaxPixelSize: 256,
        ]
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let small = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary),
              let space = CGColorSpace(name: CGColorSpace.sRGB),
              let page = CGContext(data: nil, width: small.width, height: small.height, bitsPerComponent: 8, bytesPerRow: small.width * 4,
                                   space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        else { return nil }
        page.draw(small, in: CGRect(x: 0, y: 0, width: small.width, height: small.height))
        guard let bytes = page.data else { return nil }
        let count = small.width * small.height * 4
        let pixels = UnsafeBufferPointer(start: bytes.bindMemory(to: UInt8.self, capacity: count), count: count)
        guard let tone = LogoTone(rgba: pixels, width: small.width, height: small.height),
              let cut = page.makeImage()?.cropping(to: CGRect(x: tone.x, y: tone.y, width: tone.width, height: tone.height))
        else { return nil }
        return Logo(image: UIImage(cgImage: cut), tile: tone.tile, fills: tone.fills)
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
