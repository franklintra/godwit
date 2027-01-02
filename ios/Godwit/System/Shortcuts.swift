import AppIntents
import GodwitKit

/// "Écrire un mail": opens the compose sheet, filled in. It never sends.
struct WriteMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Écrire un mail"
    static let description = IntentDescription("Ouvre un nouveau message avec ces destinataires, cet objet et ce texte. Il n'est pas envoyé.")
    static let supportedModes: IntentModes = .foreground(.immediate)

    @Parameter(title: "Destinataires", default: []) var recipients: [String]
    @Parameter(title: "Objet") var subject: String?
    @Parameter(title: "Texte", inputOptions: String.IntentInputOptions(multiline: true)) var text: String?

    static var parameterSummary: some ParameterSummary {
        Summary("Écrire un mail à \(\.$recipients)") {
            \.$subject
            \.$text
        }
    }

    @MainActor func perform() async throws -> some IntentResult {
        var request = ComposeRequest.new()
        request.to = recipients.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        request.subject = subject ?? ""
        request.text = text ?? ""
        let router = Router.shared
        router.sheet = .compose(request)
        Windows.shared.raise(router)
        return .result()
    }
}

struct OpenMailboxIntent: AppIntent {
    static let title: LocalizedStringResource = "Ouvrir une boîte"
    static let description = IntentDescription("Ouvre une boîte aux lettres ou une vue de Godwit.")
    static let supportedModes: IntentModes = .foreground(.immediate)

    @Parameter(title: "Boîte") var mailbox: MailboxEntity

    static var parameterSummary: some ParameterSummary { Summary("Ouvrir \(\.$mailbox)") }

    @MainActor func perform() async throws -> some IntentResult {
        let router = Router.shared
        router.sheet = nil
        if let mailbox = mailbox.mailbox { router.show(mailbox) }
        return .result()
    }
}

struct UnreadCountIntent: AppIntent {
    static let title: LocalizedStringResource = "Nombre de messages non lus"
    static let description = IntentDescription("Relève le courrier, puis compte les messages non lus des boîtes de réception.")

    @MainActor func perform() async throws -> some IntentResult & ReturnsValue<Int> & ProvidesDialog {
        let model = AppModel.shared, system = SystemServices.shared
        await model.start()
        await within(.seconds(8)) { await system.sync(model.accounts) }
        await system.publish()
        let count = SharedStore.get(.unread) ?? model.unread
        let text = switch count {
        case 0: "Vous n'avez aucun message non lu."
        case 1: "Vous avez 1 message non lu."
        default: "Vous avez \(count) messages non lus."
        }
        return .result(value: count, dialog: IntentDialog(stringLiteral: text))
    }
}

struct SearchMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Rechercher dans le courrier"
    static let description = IntentDescription("Ouvre Godwit sur les messages qui contiennent ces mots.")
    static let supportedModes: IntentModes = .foreground(.immediate)

    @Parameter(title: "Mots", requestValueDialog: "Que cherchez-vous ?") var words: String

    static var parameterSummary: some ParameterSummary { Summary("Rechercher \(\.$words)") }

    @MainActor func perform() async throws -> some IntentResult {
        let router = Router.shared
        router.sheet = nil
        router.show(router.mailbox)
        router.pendingSearch = words
        router.searching = true
        return .result()
    }
}

/// A mailbox of the sidebar, as Shortcuts lists it.
struct MailboxEntity: AppEntity {
    static let typeDisplayRepresentation: TypeDisplayRepresentation = "Boîte"
    static let defaultQuery = MailboxQuery()

    /// The Mailbox as JSON: a shortcut keeps it.
    var id: String
    var name: String
    var detail = ""
    var symbol = "tray"

    var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(name)", subtitle: "\(detail)", image: .init(systemName: symbol))
    }

    var mailbox: Mailbox? { try? JSONDecoder().decode(Mailbox.self, from: Data(id.utf8)) }

    init(_ mailbox: Mailbox, _ name: String, detail: String = "", symbol: String) {
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        id = (try? encoder.encode(mailbox)).map { String(decoding: $0, as: UTF8.self) } ?? ""
        (self.name, self.detail, self.symbol) = (name, detail, symbol)
    }

    @MainActor static func all() async -> [MailboxEntity] {
        let model = AppModel.shared
        await model.start()
        let unified = [
            ("inbox", "Boîte de réception", "tray"), ("starred", "Suivis", "star"), ("drafts", "Brouillons", "doc"),
            ("sent", "Envoyés", "paperplane"), ("archive", "Archives", "archivebox"), ("junk", "Indésirables", "xmark.bin"),
            ("trash", "Corbeille", "trash"),
        ].map { MailboxEntity(.unified($0.0), $0.1, symbol: $0.2) }
        let views = model.views.map { MailboxEntity(.view($0.id), $0.name, detail: "Vue", symbol: "line.3.horizontal.decrease.circle") }
        let labels = model.labels.map { MailboxEntity(.label($0.id), $0.name, detail: "Libellé", symbol: "tag") }
        let inboxes = model.accounts.count < 2 ? [] : model.accounts.compactMap { account in
            model.folders[account.id]?.first { $0.role == "inbox" }.map {
                MailboxEntity(.folder(account: account.id, folder: $0.id), account.alias.isEmpty ? account.email : account.alias, detail: "Boîte de réception", symbol: "tray")
            }
        }
        return unified + views + labels + inboxes
    }
}

struct MailboxQuery: EntityStringQuery {
    func entities(for ids: [String]) async throws -> [MailboxEntity] { await MailboxEntity.all().filter { ids.contains($0.id) } }
    func entities(matching text: String) async throws -> [MailboxEntity] { await MailboxEntity.all().filter { $0.name.localizedStandardContains(text) } }
    func suggestedEntities() async throws -> [MailboxEntity] { await MailboxEntity.all() }
}

struct GodwitShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(
            intent: WriteMailIntent(),
            phrases: ["Écrire un mail avec \(.applicationName)", "Nouveau message dans \(.applicationName)"],
            shortTitle: "Écrire un mail", systemImageName: "square.and.pencil")
        AppShortcut(
            intent: UnreadCountIntent(),
            phrases: ["Combien de messages non lus dans \(.applicationName)", "Est-ce que j'ai du courrier dans \(.applicationName)"],
            shortTitle: "Messages non lus", systemImageName: "envelope.badge")
        AppShortcut(
            intent: OpenMailboxIntent(),
            phrases: ["Ouvrir \(\.$mailbox) dans \(.applicationName)", "Ouvrir une boîte dans \(.applicationName)"],
            shortTitle: "Ouvrir une boîte", systemImageName: "tray")
        AppShortcut(
            intent: SearchMailIntent(),
            phrases: ["Rechercher dans \(.applicationName)", "Chercher un mail dans \(.applicationName)"],
            shortTitle: "Rechercher", systemImageName: "magnifyingglass")
        // No phrase names a mail: iOS would keep the subjects of some for Siri. It asks which one.
        AppShortcut(
            intent: AskWitIntent(),
            phrases: ["Demander à Wit dans \(.applicationName)", "Demander à \(.applicationName)", "Poser une question à \(.applicationName)"],
            shortTitle: "Demander à Wit", systemImageName: "sparkles")
        AppShortcut(
            intent: SummarizeMailIntent(),
            phrases: ["Résumer un mail avec \(.applicationName)", "Résumer un mail dans \(.applicationName)"],
            shortTitle: "Résumer un mail", systemImageName: "text.append")
        AppShortcut(
            intent: ArchiveMailIntent(),
            phrases: ["Archiver un mail avec \(.applicationName)", "Archiver un mail dans \(.applicationName)"],
            shortTitle: "Archiver", systemImageName: "archivebox")
        AppShortcut(
            intent: SnoozeMailIntent(),
            phrases: ["Mettre un mail en attente avec \(.applicationName)", "Mettre un mail en attente dans \(.applicationName)"],
            shortTitle: "Mettre en attente", systemImageName: "clock")
        AppShortcut(
            intent: FindMailIntent(),
            phrases: ["Trouver un mail avec \(.applicationName)", "Trouver un mail dans \(.applicationName)"],
            shortTitle: "Chercher un mail", systemImageName: "text.magnifyingglass")
    }
}
