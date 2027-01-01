import GodwitKit
import Network
import SwiftUI

/// What the user is told once a mail is in the outbox, until it is gone.
@MainActor
enum Outgoing {
    /// Shows « Envoyé · Annuler » for as long as the engine holds the mail
    /// (core UndoSendWindow). Annuler takes it back and opens it again.
    static func sent(_ draft: Core.Draft, at time: Date?, model: AppModel, router: Router) async {
        let engine = model.engine
        let item = try? await engine.listOutbox(accountID: draft.accountID).first { $0.draftID == draft.id }
        let offline = await isOffline()
        let text: LocalizedStringKey = if let time {
            "Envoi prévu \(day(time)) à \(time.formatted(date: .omitted, time: .shortened))"
        } else if offline {
            "Hors ligne : le message partira au retour du réseau"
        } else {
            "Envoyé"
        }
        guard let item else { model.actions.show(.init(text: text)); return }
        model.actions.show(.init(text: text, undo: { await undo(item, model: model, router: router) },
                                 seconds: time == nil ? min(10, max(3, item.sendAfter.seconds - Date.now.timeIntervalSince1970)) : 10))
        if time == nil { follow(item, account: draft.accountID, saidOffline: offline, model: model) }
    }

    /// The same for the answer to an invitation, which has no draft: Annuler
    /// takes it back, and its card asks again.
    static func answered(_ answer: Core.InvitationAnswer, model: AppModel) async {
        guard let item = try? await model.engine.listOutbox(accountID: answer.accountID).first(where: { $0.id == answer.outboxID }) else { return }
        let offline = await isOffline()
        let text: LocalizedStringKey = if offline { "Hors ligne : la réponse partira au retour du réseau" } else {
            switch answer.status {
            case "accepted": "Invitation acceptée"
            case "declined": "Invitation refusée"
            default: "Réponse envoyée : « peut-être »"
            }
        }
        model.actions.show(.init(text: text, undo: {
            do { try await model.engine.cancelOutbox(id: item.id) } catch { model.actions.show(.init(text: "\(ComposeError.text(error))")) }
        }, seconds: min(10, max(3, item.sendAfter.seconds - Date.now.timeIntervalSince1970))))
        follow(item, account: answer.accountID, saidOffline: offline, model: model)
    }

    private static func day(_ date: Date) -> String {
        if Calendar.current.isDateInToday(date) { return "aujourd'hui" }
        return Calendar.current.isDateInTomorrow(date) ? "demain" : "le \(date.formatted(.dateTime.day().month(.wide)))"
    }

    private static func undo(_ item: Core.OutboxItem, model: AppModel, router: Router) async {
        do {
            try await model.engine.cancelOutbox(id: item.id)
            router.sheet = .compose(ComposeRequest(start: .draft(item.draftID)))
        } catch { model.actions.show(.init(text: "\(ComposeError.text(error))")) }
    }

    /// The mail leaves ten seconds after the user sent it, often once they put
    /// the phone away: iOS is asked for that time. A mail that does not leave is said.
    private static func follow(_ item: Core.OutboxItem, account: Int, saidOffline: Bool, model: AppModel) {
        let app = UIApplication.shared
        var id = UIBackgroundTaskIdentifier.invalid
        func end() {
            app.endBackgroundTask(id)
            id = .invalid
        }
        id = app.beginBackgroundTask(withName: "send") { end() }
        Task {
            defer { end() }
            for _ in 0..<28 {
                try? await Task.sleep(for: .seconds(1))
                guard let now = try? await model.engine.listOutbox(accountID: account).first(where: { $0.id == item.id }) else { return }
                switch now.state {
                case "queued" where now.attempts > 0:
                    if !saidOffline { model.actions.show(.init(text: "Le serveur ne répond pas : le message attend dans la boîte d'envoi")) }
                    return
                case "failed":
                    model.actions.show(.init(text: "Le message n'est pas parti : \(reason(now))"))
                    return
                case "send_uncertain":
                    model.actions.show(.init(text: "Le message est peut-être parti : vérifiez la boîte d'envoi"))
                    return
                case "queued", "sending": continue
                default: return // sent; the Sent folder gets its copy with the next sync
                }
            }
        }
    }

    private static func reason(_ item: Core.OutboxItem) -> String {
        guard let f = item.failure else { return item.lastError }
        if f.reason == "expired" { return "il a attendu plus de trois jours." }
        if f.reason == "unconfirmed" { return "un autre appareil l'a peut-être déjà envoyé. Voyez la boîte d'envoi." }
        if f.stage == "RCPT", !f.recipient.isEmpty { return "le serveur refuse \(f.recipient)." }
        if f.stage == "MAIL" { return "le serveur refuse l'adresse d'expéditeur." }
        return f.message.isEmpty ? "le serveur l'a refusé." : f.message
    }

    private static func isOffline() async -> Bool {
        for await path in NWPathMonitor() { return path.status != .satisfied }
        return false
    }
}
