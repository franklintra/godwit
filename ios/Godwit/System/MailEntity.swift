import AppIntents
import CoreSpotlight
import GodwitKit
import UniformTypeIdentifiers

/// A mail, as Siri, Shortcuts and Spotlight know it.
///
/// It is no entity of Apple's mail schema: an app that takes one of these schemas
/// must take them all, and some send mail. Here only the user sends.
struct MailEntity: IndexedEntity {
    static let typeDisplayRepresentation = TypeDisplayRepresentation(name: "Mail", numericFormat: "\(placeholder: .int) mails")
    static let defaultQuery = MailQuery()

    /// The engine's number of the message.
    let id: Int
    @Property(title: "Objet") var subject: String
    @Property(title: "Expéditeur") var sender: String
    @Property(title: "Adresse de l'expéditeur") var address: String
    @Property(title: "Extrait") var snippet: String
    @Property(title: "Date") var date: Date

    var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(subject.isEmpty ? "(Sans objet)" : subject)", subtitle: "\(sender)", image: .init(systemName: "envelope"))
    }

    /// What Spotlight searches and shows.
    var attributeSet: CSSearchableItemAttributeSet {
        let set = CSSearchableItemAttributeSet(contentType: .emailMessage)
        set.title = subject.isEmpty ? "(Sans objet)" : subject
        set.displayName = set.title
        set.subject = subject
        set.authorNames = [sender]
        set.authorEmailAddresses = [address]
        set.contentDescription = [sender, snippet].filter { !$0.isEmpty }.joined(separator: " — ")
        set.contentCreationDate = date
        return set
    }

    private init(_ id: Int, subject: String, from: String, name: String, snippet: String, date: Date) {
        self.id = id
        let who = ReaderText.Address(from)
        (self.subject, self.snippet, self.date) = (subject, snippet, date)
        (sender, address) = (name.isEmpty ? who.shown : name, who.address)
    }

    init(_ mail: Core.IndexedMail) { self.init(mail.id, subject: mail.subject, from: mail.from, name: mail.fromName, snippet: mail.snippet, date: mail.date.date) }
    init(_ mail: Core.MessageText) { self.init(mail.id, subject: mail.subject, from: mail.from, name: mail.fromName, snippet: mail.snippet, date: mail.sentAt.date) }
    init(_ mail: Core.MessageSummary) { self.init(mail.id, subject: mail.subject, from: mail.from, name: mail.fromName, snippet: mail.snippet, date: mail.sentAt.date) }
}

struct MailQuery: EntityStringQuery {
    func entities(for ids: [Int]) async throws -> [MailEntity] {
        let engine = try await IntentTrouble.engine()
        var out: [MailEntity] = []
        // One that is gone is left out.
        for id in ids { if let mail = try? await engine.getMessageText(id: id) { out.append(MailEntity(mail)) } }
        return out
    }

    func entities(matching words: String) async throws -> [MailEntity] { try await Self.find(words) }

    /// The newest of the inbox.
    func suggestedEntities() async throws -> [MailEntity] {
        var inbox = Core.View()
        inbox.unified = "inbox"
        return try await IntentTrouble.engine().listMessages(v: inbox, cursor: "", limit: 12).items.map(MailEntity.init)
    }

    /// The kept mail with these words, newest first, without the trash and the junk.
    static func find(_ words: String, from sender: String = "", unread: Bool = false, limit: Int = 20) async throws -> [MailEntity] {
        var query = Core.SearchQuery()
        (query.text, query.from) = (words, sender)
        if unread { query.unread = true }
        let found = try await IntentTrouble.engine().searchWith(q: query, limit: 100)
        let bins = await AppModel.shared.folders.values.joined().filter { ["junk", "trash", "drafts"].contains($0.role) }.map(\.id)
        return found.filter { Set($0.folderIDs + [$0.folderID]).isDisjoint(with: bins) }.prefix(limit).map(MailEntity.init)
    }
}

/// What goes wrong in a shortcut, in words: Siri says only errors of this kind.
struct IntentTrouble: Error, CustomLocalizedStringResourceConvertible {
    let text: String
    var localizedStringResource: LocalizedStringResource { "\(text)" }

    init(_ text: String) { self.text = text }
    init(_ error: any Error) {
        if let error = error as? IntentTrouble { self = error; return }
        if (error as? EngineError)?.is(ErrorCode.aiNotConfigured) == true {
            text = "Choisissez d'abord un modèle pour Wit, dans les réglages de Godwit."
            return
        }
        let words = EngineMessage.text(error)
        text = words.isEmpty ? "Cela a été annulé." : words
    }

    /// The engine, started.
    @MainActor static func engine() async throws -> Engine {
        let model = AppModel.shared
        await model.start()
        guard model.state == .ready else { throw IntentTrouble("Godwit n'a pas pu s'ouvrir. Déverrouillez l'appareil, puis ouvrez l'app.") }
        guard !model.accounts.isEmpty else { throw IntentTrouble("Ajoutez d'abord un compte dans Godwit.") }
        return model.engine
    }
}
