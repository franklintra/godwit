import GodwitKit
import SwiftUI

/// The mail not yet sent, and the mail to send later, of every account.
struct OutboxListView: View {
    private struct Entry: Identifiable { var item: Core.OutboxItem; var account: String; var id: Int { item.id } }

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @State private var entries: [Entry] = []
    @State private var isLoaded = false
    @State private var problem: String?
    @State private var discarding: Entry?
    @State private var refresher = Refresher()

    var body: some View {
        // The undo window and the next try depend on the time alone.
        TimelineView(.periodic(from: .now, by: 5)) { time in
            List {
                section(nil, entries.filter { !Self.isScheduled($0.item) }, time.date)
                section("Programmés", entries.filter { Self.isScheduled($0.item) }, time.date)
            }
            .listStyle(.plain)
        }
        .overlay {
            if entries.isEmpty {
                if !isLoaded { ProgressView() }
                else if let problem { ContentUnavailableView("Impossible d'afficher la boîte d'envoi", systemImage: "exclamationmark.triangle", description: Text(verbatim: problem)) }
                else { ContentUnavailableView("Rien à envoyer", systemImage: "tray.and.arrow.up") }
            }
        }
        .navigationTitle("Boîte d'envoi")
        .task(id: model.draftChanges) { await refresher.run { await read() } }
        .refreshable { await model.syncAll() }
        .confirmationDialog("Abandonner ce message ?", isPresented: Binding { discarding != nil } set: { if !$0 { discarding = nil } }, titleVisibility: .visible, presenting: discarding) { entry in
            Button("Abandonner", role: .destructive) { resolve(entry, "discard") }
            Button("Annuler", role: .cancel) {}
        } message: { _ in Text("Le message et son brouillon seront supprimés.") }
    }

    @ViewBuilder private func section(_ title: LocalizedStringKey?, _ entries: [Entry], _ now: Date) -> some View {
        if !entries.isEmpty {
            Section { ForEach(entries) { row($0, now) } } header: { if let title { Text(title) } }
        }
    }

    private func row(_ entry: Entry, _ now: Date) -> some View {
        let item = entry.item, to = item.to.map(ListText.sender).joined(separator: ", ")
        let failed = item.state == "failed", uncertain = item.state.hasSuffix("_uncertain")
        return VStack(alignment: .leading, spacing: 3) {
            Text(verbatim: to.isEmpty ? "(Aucun destinataire)" : to).font(.headline).lineLimit(1)
            Text(verbatim: item.subject.isEmpty ? "(Sans objet)" : item.subject).font(.subheadline).lineLimit(1)
            Label { Text(verbatim: status(item, now)) } icon: { Image(systemName: failed || uncertain ? "exclamationmark.triangle" : "clock") }
                .font(.footnote).foregroundStyle(failed ? AnyShapeStyle(.red) : uncertain ? AnyShapeStyle(.orange) : AnyShapeStyle(.secondary))
            if let said = item.failure?.message, failed, !said.isEmpty, said != Self.noSubmission { Text(verbatim: said).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(3) }
            if model.accounts.count > 1 { Text(verbatim: entry.account).font(.caption).foregroundStyle(.secondary) }
            ViewThatFits(in: .horizontal) {
                HStack { buttons(entry, now) }
                VStack(alignment: .leading) { buttons(entry, now) }
            }
            .buttonStyle(.bordered).font(.subheadline)
        }
        .padding(.vertical, 4)
        .rowFrame(leavesDot: true)
    }

    /// The desktop's choices (app/outbox.go, outboxActions).
    @ViewBuilder private func buttons(_ entry: Entry, _ now: Date) -> some View {
        let item = entry.item
        switch item.state {
        case "queued":
            if item.nextAttempt.date > now { Button("Réessayer") { resolve(entry, "retry_now") } }
            if item.draftID != 0 || item.invitation {
                if Self.isScheduled(item) { Button("Modifier") { cancel(entry, edit: true) } }
                Button("Annuler l'envoi") { cancel(entry, edit: false) }
            }
        case "failed":
            if item.draftID != 0 { Button("Modifier") { resolve(entry, "edit", then: item.draftID) } }
            Button("Renvoyer") { resolve(entry, "resend") }
            Button("Abandonner", role: .destructive) { discarding = entry }
        case "send_uncertain", "archive_uncertain":
            Button("Il est bien parti") { resolve(entry, "confirm_sent") }
            // The server took an archive_uncertain one: sending it again would deliver it twice.
            if item.state == "send_uncertain" { Button("Renvoyer") { resolve(entry, "resend") } }
            Button("Abandonner", role: .destructive) { discarding = entry }
        default: EmptyView()
        }
    }

    /// backend/jmap's ReasonNoSubmission: the account's token may not send.
    private static let noSubmission = "jmap.no_submission"

    private static func isScheduled(_ item: Core.OutboxItem) -> Bool { item.state == "queued" && !item.sendAt.isZero }

    private func status(_ item: Core.OutboxItem, _ now: Date) -> String {
        let text = ListText(now: now)
        var said = switch item.state {
        case "queued" where item.nextAttempt.date > now: "Nouvel essai à \(text.time(item.nextAttempt.date))"
        case "queued" where Self.isScheduled(item) && item.sendAt.date > now: "Envoi prévu le \(text.moment(item.sendAt.date))"
        case "queued" where (item.draftID != 0 || item.invitation) && item.attempts == 0 && item.sendAfter.date > now: "Envoi imminent, encore annulable"
        case "queued": "En attente d'envoi"
        case "sending": "Envoi en cours"
        case "sent", "archiving": "Envoyé, classement dans Envoyés"
        case "send_uncertain": "Peut-être envoyé : vérifiez avant de le renvoyer"
        case "archive_uncertain": "Envoyé, mais peut-être absent du dossier Envoyés"
        case "failed": failure(item)
        default: item.state
        }
        if item.state != "failed", !item.lastError.isEmpty { said += " · \(item.lastError)" }
        return said
    }

    /// The desktop's failureText.
    private func failure(_ item: Core.OutboxItem) -> String {
        guard let f = item.failure else { return item.lastError.isEmpty ? "Échec de l'envoi" : item.lastError }
        if f.reason == "expired" { return "Non envoyé : il a attendu trop longtemps" }
        // The engine asks before a mail leaves that another device may have sent too (ADR 0078).
        if f.reason == "unconfirmed" { return "Non envoyé : le compte Godwit ne répond pas, et un autre appareil l'a peut-être déjà envoyé. « Renvoyer » l'envoie quand même." }
        if f.message == Self.noSubmission { return "La connexion de ce compte ne permet pas d'envoyer. Dans ses réglages, mettez un jeton d'API qui autorise l'envoi." }
        let why = if ["5.3.4", "5.2.3"].contains(f.enhanced) || f.code == 552 && f.stage == "DATA" { "Le message est trop volumineux" }
        else if f.stage == "RCPT", !f.recipient.isEmpty { "Le serveur a refusé le destinataire \(f.recipient)" }
        else if f.stage == "MAIL" { "Le serveur a refusé l'adresse d'expéditeur" }
        else { "Le serveur a refusé le message" }
        return f.code == 0 ? why : "\(why) (\(f.code)\(f.enhanced.isEmpty ? "" : " \(f.enhanced)"))"
    }

    private func resolve(_ entry: Entry, _ action: String, then draft: Int = 0) {
        change { try await model.engine.resolveOutbox(id: entry.id, action: action) } then: { if draft != 0 { router.sheet = .compose(.init(start: .draft(draft))) } }
    }

    private func cancel(_ entry: Entry, edit: Bool) {
        change { try await model.engine.cancelOutbox(id: entry.id) } then: {
            if edit { router.sheet = .compose(.init(start: .draft(entry.item.draftID))) }
            else { model.actions.show(.init(text: entry.item.invitation ? "Réponse annulée" : "Envoi annulé : le message est dans les brouillons")) }
        }
    }

    private func change(_ write: @escaping () async throws -> Void, then: @escaping () -> Void) {
        Task {
            do {
                try await write()
                then()
            } catch let error as EngineError where error.is(ErrorCode.invalidState) {
                model.actions.failure = "L'envoi a commencé : il ne peut plus être annulé."
            } catch { model.actions.fail(error) }
            await refresher.run { await read() }
        }
    }

    private func read() async {
        do {
            var all: [Entry] = []
            for a in model.accounts { all += try await model.engine.listOutbox(accountID: a.id).map { Entry(item: $0, account: a.shownName) } }
            withAnimation { entries = all }
            problem = nil
        } catch {
            guard let why = MailActions.explain(error) else { return }
            problem = why
        }
        isLoaded = true
    }
}
