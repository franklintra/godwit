import GodwitKit
import SwiftUI

/// A row as Mail draws it: who and when, the subject, two lines of the text.
/// Equatable, so that a list that changes redraws only the rows that did.
struct MailRowView: View, Equatable {
    let row: MailRow
    @ScaledMetric(relativeTo: .headline) private var dot = 11

    nonisolated static func == (a: MailRowView, b: MailRowView) -> Bool { a.row == b.row }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Circle().fill(row.unread > 0 ? AnyShapeStyle(.tint) : AnyShapeStyle(.clear)).frame(width: dot, height: dot)
                .accessibilityLabel("Non lu").accessibilityHidden(row.unread == 0)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: row.who).font(.headline).fontWeight(row.unread > 0 ? .bold : .semibold).lineLimit(1)
                    Spacer(minLength: 4)
                    if row.hasAttachments { Image(systemName: "paperclip").font(.footnote).foregroundStyle(.secondary).accessibilityLabel("Pièce jointe") }
                    Text(verbatim: row.time).font(.subheadline).foregroundStyle(.secondary).lineLimit(1).layoutPriority(1)
                }
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: row.subject).font(.subheadline).lineLimit(1)
                    Spacer(minLength: 4)
                    if row.starred > 0 { Image(systemName: "star.fill").font(.footnote).foregroundStyle(.yellow).accessibilityLabel("Suivi") }
                    if row.count > 1 {
                        Text(row.count, format: .number).font(.caption.weight(.medium)).foregroundStyle(.secondary)
                            .padding(.horizontal, 6).padding(.vertical, 1).background(.quaternary, in: .capsule)
                            .accessibilityLabel("\(row.count) messages")
                    }
                }
                if !row.snippet.isEmpty {
                    Text(verbatim: row.snippet).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                }
                if let note = row.note {
                    Label { Text(verbatim: note.text) } icon: { Image(systemName: note.symbol) }
                        .font(.caption).foregroundStyle(note.urgent ? AnyShapeStyle(.red) : AnyShapeStyle(.secondary)).lineLimit(1)
                }
                if !row.place.isEmpty {
                    Label { Text(verbatim: row.place) } icon: { Image(systemName: "folder") }
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                if !row.chips.isEmpty {
                    HStack(spacing: 4) {
                        ForEach(row.chips.prefix(3), id: \.id) { MailLabelChip(name: $0.name, color: $0.color) }
                        if row.chips.count > 3 { Text(verbatim: "+\(row.chips.count - 3)").font(.caption2).foregroundStyle(.secondary) }
                    }
                    .padding(.top, 2)
                }
            }
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
    }
}

/// A label's name on its colour.
struct MailLabelChip: View {
    let name: String
    let color: String

    var body: some View {
        let color = MailColor.of(color)
        Text(verbatim: name).font(.caption2.weight(.medium)).lineLimit(1)
            .padding(.horizontal, 7).padding(.vertical, 2)
            .background(color.opacity(0.18), in: .capsule)
            .overlay { Capsule().strokeBorder(color.opacity(0.35), lineWidth: 0.5) }
    }
}

/// core.LabelColors in the system's colours.
enum MailColor {
    static func of(_ name: String) -> Color {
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
}

/// core.LabelIcons, which labels, views and accounts take, in SF Symbols.
enum MailSymbol {
    static func of(_ icon: String) -> String {
        symbols[icon] ?? "folder"
    }

    private static let symbols = [
        "shield-keyhole": "lock.shield", "bill": "doc.text", "truck": "shippingbox", "plane": "airplane", "calendar-event": "calendar",
        "notification-3": "bell", "newspaper": "newspaper", "shopping-bag-3": "bag", "folder-3": "folder", "money-dollar-circle": "dollarsign.circle",
        "book-2": "book", "graduation-cap": "graduationcap", "pencil": "pencil", "quill-pen": "pencil.and.scribble", "braces": "curlybraces",
        "terminal-box": "terminal", "music-2": "music.note", "movie-2": "film", "tools": "wrench.and.screwdriver", "palette": "paintpalette",
        "stethoscope": "stethoscope", "first-aid-kit": "cross.case", "seedling": "leaf", "briefcase-4": "briefcase", "bar-chart-box": "chart.bar",
        "run": "figure.run", "sticky-note": "note.text", "scales-3": "scalemass", "earth": "globe.europe.africa", "global": "globe",
        "hammer": "hammer", "footprint": "shoeprints.fill", "flask": "flask", "brain": "brain", "heart-3": "heart", "plant": "tree",
        "team": "person.3", "home-4": "house", "key-2": "key", "chat-3": "bubble",
    ]
}

extension Mailbox {
    /// The outbox and the mail to send later: the engine lists them apart from mail (Engine.listOutbox).
    static let outbox = Mailbox.unified("outbox")

    /// The name over its list, as Mail words it.
    @MainActor func title(_ model: AppModel) -> String {
        switch self {
        case .unified(let role):
            switch role {
            case "inbox": model.accounts.count > 1 ? "Toutes les boîtes" : "Boîte de réception"
            case "drafts": "Tous les brouillons"
            case "sent": "Tous les envoyés"
            case "archive": "Toutes les archives"
            case "junk": "Tous les indésirables"
            case "trash": "Toute la corbeille"
            case "outbox": "Boîte d'envoi"
            default: "Suivis"
            }
        case .view(let id): model.views.first { $0.id == id }?.name ?? "Vue"
        case .folder(let account, let id): model.folders[account]?.first { $0.id == id }?.shownName ?? "Boîte"
        case .label(let id): model.labels.first { $0.id == id }?.name ?? "Étiquette"
        case .masked: "Adresses masquées"
        }
    }

    /// The role its mail has, "" for none: what the actions of its rows depend on.
    @MainActor func role(_ model: AppModel) -> String {
        switch self {
        case .unified(let role): role
        case .folder(let account, let id): model.folders[account]?.first { $0.id == id }?.role ?? ""
        default: ""
        }
    }

    static func symbol(role: String) -> String {
        switch role {
        case "inbox": "tray"
        case "flagged", "starred": "star"
        case "drafts": "doc"
        case "sent": "paperplane"
        case "archive": "archivebox"
        case "junk": "xmark.bin"
        case "trash": "trash"
        case "outbox": "tray.and.arrow.up"
        default: "folder"
        }
    }
}
