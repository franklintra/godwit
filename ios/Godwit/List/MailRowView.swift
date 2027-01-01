import GodwitKit
import SwiftUI

/// A row as Mail draws it: who and when, the subject, two lines of the text.
/// Equatable, so that a list that changes redraws only the rows that did.
struct MailRowView: View, Equatable {
    let row: MailRow
    @Environment(AppModel.self) private var model
    @Environment(\.showsAccount) private var showsAccount
    /// The dot of unread mail, and what is between it and the text: the other lists line up on them (RowFrame).
    static let dot: CGFloat = 11, gap: CGFloat = 8
    @ScaledMetric(relativeTo: .headline) private var dot = MailRowView.dot
    @ScaledMetric(relativeTo: .subheadline) private var mark = 17
    private var subjectFirst: Bool { model.settings.listRowOrder == "subject" }

    nonisolated static func == (a: MailRowView, b: MailRowView) -> Bool { a.row == b.row }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Self.gap) {
            Circle().fill(row.unread > 0 ? AnyShapeStyle(.tint) : AnyShapeStyle(.clear)).frame(width: dot, height: dot)
                .accessibilityLabel("Non lu").accessibilityHidden(row.unread == 0)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: subjectFirst ? row.subject : row.who).font(.headline).fontWeight(row.unread > 0 ? .bold : .semibold).lineLimit(1)
                    Spacer(minLength: 4)
                    if row.isInvitation { Image(systemName: "calendar").font(.footnote).foregroundStyle(.secondary).accessibilityLabel("Invitation") }
                    else if row.hasAttachments { Image(systemName: "paperclip").font(.footnote).foregroundStyle(.secondary).accessibilityLabel("Pièce jointe") }
                    Text(verbatim: row.time).font(.subheadline).foregroundStyle(.secondary).lineLimit(1).layoutPriority(1)
                }
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: subjectFirst ? row.who : row.subject).font(.subheadline).lineLimit(1)
                    Spacer(minLength: 4)
                    if row.starred > 0 { Image(systemName: "star.fill").font(.footnote).foregroundStyle(.yellow).accessibilityLabel("Suivi") }
                    if row.count > 1 {
                        Text(row.count, format: .number).font(.caption.weight(.medium)).foregroundStyle(.secondary)
                            .padding(.horizontal, 6).padding(.vertical, 1).background(.quaternary, in: .capsule)
                            .accessibilityLabel("\(row.count) messages")
                    }
                    if showsAccount, let account = model.account(row.target.accountID) {
                        AccountMark(account, size: mark).alignmentGuide(.firstTextBaseline) { $0[.bottom] - 3 }
                            .accessibilityHidden(false).accessibilityLabel(Text(verbatim: account.shownName))
                    }
                }
                if !row.snippet.isEmpty {
                    Text(verbatim: row.snippet).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                }
                if row.isBack {
                    Label("De retour", systemImage: "clock.arrow.circlepath").labelStyle(.tight).font(.caption.weight(.medium)).foregroundStyle(.tint)
                }
                if let note = row.note {
                    Label { Text(verbatim: note.text) } icon: { Image(systemName: note.symbol) }
                        .labelStyle(.tight).font(.caption).foregroundStyle(note.urgent ? AnyShapeStyle(.red) : AnyShapeStyle(.secondary)).lineLimit(1)
                }
                if !row.place.isEmpty {
                    Label { Text(verbatim: row.place) } icon: { Image(systemName: "folder") }
                        .labelStyle(.tight).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                if !row.chips.isEmpty {
                    let most = model.settings.labelDisplay == "icon" ? 6 : 3
                    HStack(spacing: 4) {
                        ForEach(row.chips.prefix(most), id: \.id) { MailLabelChip(label: $0) }
                        if row.chips.count > most { Text(verbatim: "+\(row.chips.count - most)").foregroundStyle(.secondary) }
                    }
                    .font(.caption2).padding(.top, 2)
                }
            }
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
    }
}

/// A label on its colour, with its icon, its name or both: the user's setting (core's LabelDisplay).
struct MailLabelChip: View {
    let label: MailRow.Chip
    @Environment(AppModel.self) private var model

    var body: some View {
        let color = SettingsPalette.colour(label.color), display = model.settings.labelDisplay
        let symbol = display == "text" ? nil : SettingsPalette.symbol(label.icon)
        HStack(spacing: 3) {
            if let symbol { Image(systemName: symbol) }
            if display != "icon" || symbol == nil { Text(verbatim: label.name).lineLimit(1) }
        }
        .fontWeight(.medium).padding(.horizontal, 7).padding(.vertical, 2)
        .background(color.opacity(0.18), in: .capsule)
        .overlay { Capsule().strokeBorder(color.opacity(0.35), lineWidth: 0.5) }
        .accessibilityElement(children: .ignore).accessibilityLabel(Text(verbatim: label.name))
    }
}

extension EnvironmentValues {
    /// The rows are of several accounts, and each shows its account's mark.
    @Entry var showsAccount = false
}

extension Mailbox {
    /// The outbox and the mail to send later: the engine lists them apart from mail (Engine.listOutbox).
    static let outbox = Mailbox.unified("outbox")
    /// Every account's drafts that one program prepared (Core.Draft.Program).
    static func prepared(by program: String) -> Mailbox { .unified(byProgram + program) }
    static let byProgram = "drafts-by:"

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
            case "snoozed": "En attente"
            case "wit": "Wit"
            case _ where role.hasPrefix(Self.byProgram): "Préparés par \(role.dropFirst(Self.byProgram.count))"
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
        case "snoozed": "clock"
        default: "folder"
        }
    }
}

/// The icon right by its text: a list's own style lines its icons up in a
/// wide column, which pulls the small marks of a row apart.
private struct TightLabelStyle: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 4) { configuration.icon; configuration.title }
    }
}

private extension LabelStyle where Self == TightLabelStyle {
    static var tight: TightLabelStyle { TightLabelStyle() }
}
