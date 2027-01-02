import AppIntents
import GodwitKit
import SwiftUI

// What Siri and Shortcuts do with mail. None of it sends any. On a locked device
// each one that shows or changes mail asks to unlock it first.

struct OpenMailIntent: OpenIntent {
    static let title: LocalizedStringResource = "Ouvrir un mail"
    static let description = IntentDescription("Ouvre ce mail dans Godwit.")
    static let supportedModes: IntentModes = .foreground(.immediate)
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Mail", requestValueDialog: "Quel mail ?") var target: MailEntity

    static var parameterSummary: some ParameterSummary { Summary("Ouvrir \(\.$target)") }

    @MainActor func perform() async throws -> some IntentResult {
        await SystemServices.shared.open(message: target.id)
        return .result()
    }
}

struct FindMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Chercher un mail"
    static let description = IntentDescription("Cherche dans les mails gardés sur cet appareil et donne les plus récents.")
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Mots", requestValueDialog: "Que cherchez-vous ?") var words: String
    @Parameter(title: "Expéditeur", description: "Une partie de son nom ou de son adresse") var sender: String?
    @Parameter(title: "Non lus seulement", default: false) var unread: Bool

    static var parameterSummary: some ParameterSummary {
        Summary("Chercher un mail avec \(\.$words)") {
            \.$sender
            \.$unread
        }
    }

    func perform() async throws -> some IntentResult & ReturnsValue<[MailEntity]> & ProvidesDialog {
        let found: [MailEntity]
        do { found = try await MailQuery.find(words, from: sender ?? "", unread: unread) } catch { throw IntentTrouble(error) }
        let text = switch found.count {
        case 0: "Aucun mail ne correspond."
        case 1: "J'ai trouvé un mail : « \(found[0].subject) », de \(found[0].sender)."
        default: "J'ai trouvé \(found.count) mails. Le plus récent : « \(found[0].subject) », de \(found[0].sender)."
        }
        return .result(value: found, dialog: IntentDialog(stringLiteral: text))
    }
}

struct ArchiveMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Archiver"
    static let description = IntentDescription("Archive la conversation de chacun de ces mails.")
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Mails", requestValueDialog: "Quel mail voulez-vous archiver ?") var mails: [MailEntity]

    static var parameterSummary: some ParameterSummary { Summary("Archiver \(\.$mails)") }

    @MainActor func perform() async throws -> some IntentResult & ProvidesDialog {
        let (threads, accounts) = try await MailJobs.conversations(mails)
        var moved = 0
        do {
            // An account without an archive refuses the whole call: each has its own.
            for account in accounts {
                let undo = try await AppModel.shared.engine.archiveThreads(threadIDs: threads.filter { $0.account == account }.map(\.thread))
                moved += undo.moved.count + undo.marks.count
            }
        } catch { throw IntentTrouble(error) }
        guard moved > 0 else { return .result(dialog: "C'est déjà hors de la boîte de réception.") }
        await MailJobs.hand(accounts)
        return .result(dialog: threads.count > 1 ? "C'est archivé : \(threads.count) conversations." : "C'est archivé.")
    }
}

struct SnoozeMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Mettre en attente"
    static let description = IntentDescription("Sort la conversation de la boîte de réception. Elle y revient à l'heure choisie.")
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Mail", requestValueDialog: "Quel mail voulez-vous mettre en attente ?") var mail: MailEntity
    @Parameter(title: "Jusqu'à", kind: .dateTime, requestValueDialog: "Quand doit-il revenir ?") var until: Date

    static var parameterSummary: some ParameterSummary { Summary("Mettre \(\.$mail) en attente jusqu'à \(\.$until)") }

    @MainActor func perform() async throws -> some IntentResult & ProvidesDialog {
        let (threads, accounts) = try await MailJobs.conversations([mail])
        do { _ = try await AppModel.shared.engine.snooze(threadIDs: threads.map(\.thread), until: GoTime(until)) } catch { throw IntentTrouble(error) }
        Snoozes.shared.push(accounts)
        await Snoozes.shared.refresh()
        await MailJobs.hand(accounts)
        return .result(dialog: IntentDialog(stringLiteral: "\(SnoozeWords.returns(until))."))
    }
}

struct SummarizeMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Résumer un mail"
    static let description = IntentDescription("Résume ce mail avec le modèle que vous avez choisi pour Wit.")
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Mail", requestValueDialog: "Quel mail voulez-vous résumer ?") var mail: MailEntity

    static var parameterSummary: some ParameterSummary { Summary("Résumer \(\.$mail)") }

    func perform() async throws -> some IntentResult & ReturnsValue<String> & ProvidesDialog {
        let text = try await WitLink.summary(of: mail.id)
        return .result(value: text, dialog: IntentDialog(stringLiteral: SpokenText.start(text)))
    }
}

struct AskWitIntent: AppIntent {
    static let title: LocalizedStringResource = "Demander à Wit"
    static let description = IntentDescription("Pose une question sur votre courrier. Wit répond. Il peut aussi trier des mails, ce que vous pouvez annuler dans Godwit, et il demande votre accord avant d'écrire un brouillon. Il n'envoie aucun mail.")
    static let supportedModes: IntentModes = [.background, .foreground(.dynamic)]
    static let authenticationPolicy = IntentAuthenticationPolicy.requiresAuthentication

    @Parameter(title: "Question", inputOptions: String.IntentInputOptions(multiline: true), requestValueDialog: "Que voulez-vous demander à Wit ?") var question: String

    static var parameterSummary: some ParameterSummary { Summary("Demander à Wit \(\.$question)") }

    func perform() async throws -> some IntentResult & ReturnsValue<String> & ProvidesDialog {
        // iOS ends an intent after about 30 s: what takes longer goes on in the conversation.
        let answer = try await WitLink.ask(question, for: .seconds(23))
        let why: String
        switch answer.state {
        case .done: return .result(value: answer.text, dialog: IntentDialog(stringLiteral: SpokenText.start(answer.text)))
        case .waits: why = "Wit attend votre accord dans Godwit."
        case .goesOn: why = "Wit cherche encore. Sa réponse sera dans Godwit."
        }
        await WitLink.open(answer.conversation)
        // From a watch or a speaker, the conversation is there the next time Godwit opens.
        if systemContext.currentMode.canContinueInForeground, (try? await continueInForeground(IntentDialog(stringLiteral: why), alwaysConfirm: answer.state == .goesOn)) != nil {
            await Windows.shared.raise(.shared)
        }
        return .result(value: answer.text, dialog: IntentDialog(stringLiteral: why))
    }
}

/// All that Siri and Shortcuts need of Wit. Its conversations open in Wit's own interface, by `open`.
enum WitLink {
    struct Answer: Sendable {
        /// Over, waiting for the user's approval, or still at work.
        enum State { case done, waits, goesOn }
        var state: State
        var text: String
        var conversation: Int
    }

    /// The one tie to Wit's interface: it opens this conversation in the window in front.
    @MainActor static func open(_ conversation: Int) { Wit.shared.open(conversation, .shared) }

    static func ask(_ question: String, for limit: Duration) async throws -> Answer {
        let engine = try await IntentTrouble.engine()
        let conversation: Int
        do { conversation = try await engine.newConversation(kind: "ask", draftID: 0).id } catch { throw IntentTrouble(error) }
        let heard = Heard()
        Task {
            do {
                for try await event in engine.ask(conversationID: conversation, input: question) { if await heard.take(event) { return } }
                await heard.stop()
            } catch { await heard.fail(error) }
        }
        // The run is the engine's: it goes on when nobody listens any more.
        let clock = Task {
            try await Task.sleep(for: limit)
            await heard.stop()
        }
        await heard.end()
        clock.cancel()
        if let trouble = await heard.trouble { throw IntentTrouble(trouble) }
        return Answer(state: await heard.state ?? .goesOn, text: await heard.words, conversation: conversation)
    }

    /// The summary that the reader's button gives, kept by the engine: the second time costs nothing.
    static func summary(of message: Int) async throws -> String {
        let engine = try await IntentTrouble.engine()
        var target = Core.Target()
        (target.kind, target.id) = ("message", message)
        let heard = Heard()
        do { for try await event in engine.runSkill(name: "summarize", t: target) { if await heard.take(event) { break } } } catch { throw IntentTrouble(error) }
        if let trouble = await heard.trouble { throw IntentTrouble(trouble) }
        let text = await heard.words
        guard !text.isEmpty else { throw IntentTrouble("Le modèle n'a rien répondu. Réessayez.") }
        return text
    }

    /// What a run says, put together.
    private actor Heard {
        private var text = ""
        private var cites: [Int: String] = [:]
        private(set) var state: Answer.State?
        private(set) var trouble: (any Error)?
        private var waiting: CheckedContinuation<Void, Never>?
        private var isOver = false

        var words: String { SpokenText.plain(text, cites: cites) }

        /// Whether the run is over, for now.
        func take(_ event: Core.WitEvent) -> Bool {
            for c in event.citations { cites[c.n] = "\(c.subject.isEmpty ? "(Sans objet)" : c.subject), de \(ReaderText.Address(c.from).shown)" }
            switch event.kind {
            case "text": text += event.text
            // What it said before it looked something up is no part of the answer.
            case "tool_call": text = ""
            case "done": state = .done
            case "interrupted": state = .waits
            case "error": (state, trouble) = (.done, EngineError(code: event.err?.code.rawValue ?? "", message: event.err?.msg ?? ""))
            default: return false
            }
            guard state != nil else { return false }
            stop()
            return true
        }

        func fail(_ error: any Error) {
            trouble = error
            stop()
        }

        func stop() {
            isOver = true
            waiting?.resume()
            waiting = nil
        }

        func end() async {
            guard !isOver else { return }
            await withCheckedContinuation { waiting = $0 }
        }
    }
}

extension MailJobs {
    /// The conversations of these mails, each once, with their accounts.
    static func conversations(_ mails: [MailEntity]) async throws -> (threads: [(thread: Int, account: Int)], accounts: Set<Int>) {
        let engine = try await IntentTrouble.engine()
        var out: [Int: Int] = [:]
        do {
            for mail in mails {
                let read = try await engine.getMessageText(id: mail.id)
                if read.threadID != 0 { out[read.threadID] = read.accountID }
            }
        } catch { throw IntentTrouble("Ce mail n'est plus sur cet appareil.") }
        guard !out.isEmpty else { throw IntentTrouble("Ce mail n'est plus sur cet appareil.") }
        return (out.map { ($0.key, $0.value) }, Set(out.values))
    }

    /// Hands the servers what was just done, before iOS suspends the app.
    static func hand(_ accounts: Set<Int>) async {
        let model = AppModel.shared
        await within(.seconds(8)) { await SystemServices.shared.sync(model.accounts.filter { accounts.contains($0.id) }) }
        await SystemServices.shared.publish()
    }
}
