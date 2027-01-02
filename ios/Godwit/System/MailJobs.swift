import GodwitKit
import SwiftUI
import UserNotifications

/// What the user asked for on a notification: kept on disk until it is done,
/// because iOS can end the app at any time.
///
/// A reply is never lost and never silent. A notification that says "not sent
/// yet" is scheduled before anything else, and only a reply that went out takes
/// it back: it also shows when the app was stopped halfway. A reply that cannot
/// go becomes a draft, and nothing sends it a second time without the user.
@MainActor
final class MailJobs {
    static let shared = MailJobs()

    struct Job: Codable, Identifiable {
        enum Kind: String, Codable { case archive, read, reply }
        var id = UUID()
        var date = Date.now
        var kind: Kind
        var mail: PushedMail
        var text = ""
        /// Set once the reply is a draft, with its text.
        var draftID: Int?
        var accountID = 0
        var outboxID: Int?
        /// The draft is the user's now: a tap on its notification opens it.
        var isDraft = false
    }

    private let model = AppModel.shared
    private var engine: Engine { model.engine }
    private var system: SystemServices { .shared }
    private var running: Set<UUID> = []

    // MARK: From a notification

    func sort(_ mail: PushedMail?, _ kind: Job.Kind) async {
        guard let mail, !mail.messageID.isEmpty, !mail.from.isEmpty else {
            await tell("Message introuvable", "Ouvrez Godwit pour \(kind == .archive ? "archiver ce message" : "marquer ce message comme lu").")
            return
        }
        let job = Job(kind: kind, mail: mail)
        keep(job)
        await awake { await run(job) }
    }

    func reply(_ text: String, to mail: PushedMail?) async {
        let text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        let job = Job(kind: .reply, mail: mail ?? PushedMail(), text: text)
        keep(job)
        await warn(job)
        await awake { await run(job) }
    }

    /// Takes up what an earlier run of the app left.
    func resume() async {
        guard model.state == .ready else { return }
        for job in jobs where !running.contains(job.id) {
            if Task.isCancelled { return }
            if job.date < .now - 7 * 24 * 3600, job.isDraft || job.kind != .reply { drop(job.id); continue }
            if !job.isDraft { await run(job, again: true) }
        }
    }

    /// A tap on the notification of a reply that did not go.
    func open(_ id: UUID) async {
        await model.start()
        // Still on its way: nothing to finish by hand, and nothing to send twice.
        guard model.state == .ready, !running.contains(id), let job = jobs.first(where: { $0.id == id }) else { return }
        if !job.isDraft { await run(job, again: true) }
        // Gone: it was sent. In the outbox without being a draft: the engine sends it.
        guard let job = jobs.first(where: { $0.id == id }), job.isDraft || job.draftID == nil else { return }
        finish(job)
        var request = ComposeRequest.new()
        if let draft = job.draftID {
            // The user may have sent or deleted it since.
            guard (try? await engine.getDraft(id: draft)) != nil else { return }
            request.start = .draft(draft)
        } else {
            // No draft could be made: the sheet starts from the words themselves.
            (request.to, request.subject, request.text) = (job.mail.from.isEmpty ? [] : [job.mail.from], job.mail.subject, job.text)
        }
        let router = Router.shared
        router.sheet = .compose(request)
        // Nothing there: the draft has a window of its own.
        if router.sheet != nil { Windows.shared.raise(router) }
    }

    // MARK: Doing it

    private func run(_ job: Job, again: Bool = false) async {
        guard running.insert(job.id).inserted else { return }
        defer { running.remove(job.id) }
        await model.start()
        guard model.state == .ready else { return }
        switch job.kind {
        case .archive, .read: await sort(job)
        case .reply: await reply(job, again: again)
        }
    }

    /// A mail that is not there yet keeps its job for the next refresh.
    private func sort(_ job: Job) async {
        guard let found = try? await system.find(job.mail, for: .seconds(15)), !found.isEmpty else { return }
        do {
            switch job.kind {
            case .archive: try await archive(found)
            default: try await markRead(found)
            }
        } catch let error as EngineError where error.code != EngineError.closed.code {
            drop(job.id)
            let which = showsContent ? "« \(job.mail.subject) »" : "un message"
            await tell("Action impossible", job.kind == .archive ? "Godwit n'a pas pu archiver \(which)." : "Godwit n'a pas pu marquer \(which) comme lu.")
            return
        } catch { return }
        drop(job.id)
        // The engine has it; this hands it to the server before iOS suspends the app.
        await within(.seconds(min(15, timeLeft - 3))) { await self.system.sync(self.system.accounts(job.mail.account)) }
        await system.publish()
    }

    /// The job may run hours after the tap: mail that came since in the conversation stays in the inbox.
    private func archive(_ mail: [Core.MessageRef]) async throws {
        for (account, mine) in Dictionary(grouping: mail, by: \.accountID) {
            let inboxes = Set(try await engine.listFolders(accountID: account).filter { $0.role == "inbox" }.map(\.id))
            var ids: [Int] = []
            for (thread, copies) in Dictionary(grouping: mine, by: \.threadID) {
                let conversation = thread == 0 ? [] : try await engine.getThread(id: thread).messages
                ids += PushMatch.toArchive(copies, in: conversation, inboxes: inboxes)
            }
            // None: it left the inbox already.
            if !ids.isEmpty { _ = try await engine.archiveMessages(ids: ids, folderID: 0) }
        }
    }

    /// The engine takes the flags of one account at a time.
    private func markRead(_ mail: [Core.MessageRef]) async throws {
        for (_, mine) in Dictionary(grouping: mail, by: \.accountID) {
            try await engine.setFlags(ids: mine.map(\.id), add: [#"\Seen"#], remove: [])
        }
    }

    private func reply(_ job: Job, again: Bool) async {
        var job = job
        if job.draftID == nil {
            let found = (try? await system.find(job.mail, for: .seconds(12))) ?? []
            guard let draft = try? await draft(job, answering: found.first) else { return }
            (job.draftID, job.accountID) = (draft.id, draft.accountID)
            keep(job)
            // Taken up later, or without the mail it answers: the user looks at it before it goes.
            guard !again, !found.isEmpty else { return await leave(job) }
            // The lock screen showed a sender, not where the reply goes: in doubt, the user looks too.
            guard PushMatch.maySend(draft, answering: found, to: job.mail.from) else { return await leave(job, inDoubt: true) }
            do { try await engine.sendRevision(draftID: draft.id, revision: draft.revision) } catch { return await leave(job) }
            try? await markRead(found)
        }
        await follow(job)
    }

    /// The reply as a draft that holds its text; a mail to the sender when the original is not here.
    private func draft(_ job: Job, answering ref: Core.MessageRef?) async throws -> Core.Draft {
        var draft: Core.Draft
        if let ref {
            draft = try await engine.newDraft(accountID: ref.accountID, mode: "reply", sourceMessageID: ref.id)
        } else {
            let own = model.accounts.first { $0.email.caseInsensitiveCompare(job.mail.account) == .orderedSame }
            guard let account = own ?? model.accounts.first(where: \.isDefault) ?? model.accounts.first else { throw EngineError.closed }
            draft = try await engine.newDraft(accountID: account.id, mode: "new", sourceMessageID: 0)
            draft.to = job.mail.from.isEmpty ? [] : [job.mail.from]
            draft.subject = job.mail.subject.isEmpty ? "" : "Re: " + PushedMail.bareSubject(job.mail.subject)
        }
        // The engine's body is an empty paragraph, the signature and the quote.
        let rest = draft.html.hasPrefix("<p></p>") ? String(draft.html.dropFirst(7)) : draft.html
        draft.html = Self.html(job.text) + rest
        do { return try await engine.saveDraft(d: draft) } catch {
            try? await engine.deleteDraft(id: draft.id)
            throw error
        }
    }

    static func html(_ text: String) -> String {
        let safe = text.replacing("&", with: "&amp;").replacing("<", with: "&lt;").replacing(">", with: "&gt;")
        return "<p>" + safe.split(separator: "\n", omittingEmptySubsequences: false).joined(separator: "<br>") + "</p>"
    }

    /// Waits until the mail has left: the outbox holds it 10 s for "undo send",
    /// then the engine sends it. Out of time, the warning stays, and so does the
    /// job: the engine sends the mail the next time the app runs.
    private func follow(_ job: Job) async {
        var job = job
        let end = Date.now + 45
        while !Task.isCancelled {
            if let items = try? await engine.listOutbox(accountID: job.accountID) {
                let item = items.first { job.outboxID == nil ? $0.draftID == job.draftID : $0.id == job.outboxID }
                switch item?.state {
                case nil:
                    // Never queued, or taken back on another device; unless the draft is gone: then it went out.
                    if let id = job.draftID, (try? await engine.getDraft(id: id)) != nil { await leave(job) } else { finish(job) }
                    return
                case "queued", "sending":
                    if job.outboxID == nil { job.outboxID = item?.id; keep(job) }
                case "failed":
                    // Refused for good: back among the drafts.
                    if let id = item?.id, (try? await engine.resolveOutbox(id: id, action: "edit")) != nil { return await leave(job) }
                    finish(job)
                    return await tell("Réponse refusée", "Le serveur a refusé votre réponse\(who(job)). Elle est dans la boîte d'envoi.")
                case "send_uncertain":
                    finish(job)
                    return await tell("Réponse peut-être envoyée", "La connexion a été coupée pendant l'envoi de votre réponse\(who(job)). Vérifiez la boîte d'envoi de Godwit.")
                default: return finish(job) // sent: its copy is being filed
                }
            }
            guard timeLeft > 4, Date.now < end else { return BackgroundRefresh.schedule(after: 60) }
            try? await Task.sleep(for: .milliseconds(700))
        }
    }

    // MARK: Telling the user

    /// Whether the user lets a notification say whom or what it is about: a locked screen shows it.
    private var showsContent: Bool { (SharedStore.get(.preferences) ?? SharedPreferences()).showsContent }

    private func who(_ job: Job) -> String { showsContent && !job.mail.sender.isEmpty ? " à \(job.mail.sender)" : "" }

    private func name(_ job: Job) -> String { "reply-" + job.id.uuidString }

    private func warn(_ job: Job) async {
        await tell("Réponse pas encore envoyée", "Votre réponse\(who(job)) attend dans Godwit. Touchez pour la terminer.",
                   id: name(job), job: job.id, after: 60)
    }

    /// The reply stays as a draft, and the user knows it.
    private func leave(_ job: Job, inDoubt: Bool = false) async {
        var job = job
        job.isDraft = true
        keep(job)
        silence(job)
        await tell("Réponse non envoyée", inDoubt
            ? "Votre réponse\(who(job)) est dans les brouillons. Vérifiez le destinataire avant de l'envoyer."
            : "Votre réponse\(who(job)) est dans les brouillons. Touchez pour la relire et l'envoyer.", id: name(job), job: job.id)
    }

    private func finish(_ job: Job) {
        drop(job.id)
        silence(job)
    }

    private func silence(_ job: Job) {
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: [name(job)])
        center.removeDeliveredNotifications(withIdentifiers: [name(job)])
    }

    private func tell(_ title: String, _ body: String, id: String = UUID().uuidString, job: UUID? = nil, after wait: TimeInterval? = nil) async {
        let content = UNMutableNotificationContent()
        (content.title, content.body, content.sound) = (title, body, .default)
        if let job { content.userInfo = [MailNotification.job: job.uuidString] }
        let trigger = wait.map { UNTimeIntervalNotificationTrigger(timeInterval: $0, repeats: false) }
        try? await UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: id, content: content, trigger: trigger))
    }

    // MARK: Time

    /// Seconds until iOS suspends the app; plenty while it is on screen.
    private var timeLeft: TimeInterval { min(UIApplication.shared.backgroundTimeRemaining, 60) }

    private func awake(_ work: () async -> Void) async {
        let awake = Awake()
        await work()
        awake.end()
    }

    // MARK: Disk

    private let file = URL.applicationSupportDirectory.appending(path: "notification-jobs.json")

    private var jobs: [Job] { (try? JSONDecoder().decode([Job].self, from: Data(contentsOf: file))) ?? [] }

    private func keep(_ job: Job) {
        var all = jobs
        if let i = all.firstIndex(where: { $0.id == job.id }) { all[i] = job } else { all.append(job) }
        write(all)
    }

    private func drop(_ id: UUID) { write(jobs.filter { $0.id != id }) }

    private func write(_ all: [Job]) {
        try? FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try? JSONEncoder().encode(all).write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    }
}
