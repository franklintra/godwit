import GodwitKit
import SwiftUI

/// One open draft: what the sheet shows and edits, saved as it changes.
/// The calls follow the desktop's (webui/compose.go, web/src/compose).
@MainActor @Observable
final class DraftSession {
    enum Phase: Equatable { case loading, ready, failed(String), gone }

    /// Something to say, with what the user can do about it.
    struct Notice {
        var title: String
        var message: String
        var proceed: (label: String, action: @MainActor () -> Void)?
    }

    enum Sender: Hashable { case account(Int, identity: Int), alias(Int, account: Int), masked(Bool) }

    /// A file on its way into the draft.
    struct Incoming: Identifiable {
        let id = UUID()
        var name: String
        var progress: Progress?
    }

    private(set) var phase = Phase.loading
    /// The draft as last stored. What is edited is in the fields below.
    private(set) var draft = Core.Draft()
    private(set) var saver: DraftSaver?

    var to: [String] = [] { didSet { edited(to != oldValue) } }
    var cc: [String] = [] { didSet { edited(cc != oldValue) } }
    var bcc: [String] = [] { didSet { edited(bcc != oldValue) } }
    var subject = "" { didSet { edited(subject != oldValue) } }
    var text = AttributedString() { didSet { if !filling, text != oldValue { saver?.edited() } } }
    /// The parts of the body around the text; its own text is brought up to date by each save.
    private(set) var body = DraftBody()
    /// What is typed in the recipients rows and is not an address yet.
    var typed: [ComposeFocus: String] = [:]
    var fonts: Font.Context?

    var notice: Notice?
    /// Why the sender is in doubt: nothing is sent until the user settles it.
    private(set) var senderProblem: String?
    private(set) var isSending = false
    private(set) var isChangingSender = false
    private(set) var incoming: [Incoming] = []
    var attachmentProblem: String?
    private(set) var removedQuote: String?

    @ObservationIgnored let engine: Engine
    @ObservationIgnored private let model: AppModel
    @ObservationIgnored private var replyTo = ""
    /// The body as last stored, to tell whether it changed; nil when it must be stored anyway.
    @ObservationIgnored private var storedHTML: String?
    @ObservationIgnored private var openedHTML = ""
    @ObservationIgnored private var filling = false
    @ObservationIgnored private var isNew = false
    @ObservationIgnored private var fieldsTouched = false
    /// Sent, deleted or left: nothing more is stored.
    @ObservationIgnored private var isClosed = false
    @ObservationIgnored private var leftWhileLoading = false

    init(model: AppModel) { (self.model, engine) = (model, model.engine) }

    var recipients: [String] { to + cc + bcc }
    var isPlain: Bool { draft.format == "plain" }
    var isLocked: Bool { isSending || isChangingSender }
    var isHidden: Bool { draft.masked || !draft.simpleLoginAlias.isEmpty }
    var files: [Core.DraftAttachment] { draft.attachments.filter { $0.contentID.isEmpty } }

    // MARK: Opening

    func open(_ request: ComposeRequest) async {
        do {
            let opened: Core.Draft
            switch request.start {
            case .new(let account):
                isNew = true
                opened = try await engine.newDraft(accountID: sender(account), mode: "new", sourceMessageID: 0)
            case .answer(let account, let mode, let message):
                isNew = true
                opened = try await engine.newDraft(accountID: account, mode: mode, sourceMessageID: message)
            case .mailto(let url):
                isNew = true
                opened = try await engine.newMailtoDraft(accountID: sender(0), link: url.absoluteString)
                fieldsTouched = true
            case .draft(let id):
                opened = try await engine.getDraft(id: id)
                if try await engine.listOutbox(accountID: opened.accountID).contains(where: { $0.draftID == id }) {
                    phase = .failed("Ce message est dans la boîte d'envoi. Annulez son envoi pour le modifier.")
                    return
                }
            }
            take(opened)
            openedHTML = body.html
            saver = DraftSaver(revision: opened.revision) { [weak self] revision in
                guard let self else { throw CancellationError() }
                return try await store(revision)
            }
            add(request)
            phase = .ready
            if leftWhileLoading { await leave() } else { for url in request.files { await attach(file: url) } }
        } catch {
            phase = .failed(ComposeError.text(error))
        }
    }

    /// The default account that can send, as the engine chooses it for 0.
    private func sender(_ id: Int) throws -> Int {
        if id != 0 { return id }
        let able = model.accounts.filter { $0.kind != "local_archive" && !$0.receiveOnly }
        guard let account = able.first(where: \.isDefault) ?? able.first else { throw EngineError(message: "Aucun compte ne peut envoyer de message.") }
        return account.id
    }

    private func add(_ request: ComposeRequest) {
        if !request.to.isEmpty { to = request.to.reduce(to) { Addresses.adding($1, to: $0) } }
        if !request.subject.isEmpty { subject = request.subject }
        if !request.text.isEmpty {
            text = AttributedString(request.text) + (text.characters.isEmpty ? AttributedString() : AttributedString("\n\n")) + text
            fieldsTouched = true
        }
    }

    /// Shows d in place of what is here.
    private func take(_ d: Core.Draft) {
        filling = true
        defer { filling = false }
        draft = d
        (to, cc, bcc, subject, replyTo) = (d.to, d.cc, d.bcc, d.subject, d.replyTo)
        body = DraftBody(html: d.html, plain: d.format == "plain")
        text = AttributedString(body.text)
        storedHTML = body.html
        removedQuote = nil
    }

    // MARK: Saving

    private func edited(_ changed: Bool) {
        guard changed, !filling else { return }
        fieldsTouched = true
        saver?.edited()
    }

    private func store(_ revision: Int) async throws -> Int {
        guard revision > 0 else { throw EngineError(message: "no revision") } // 0 would skip the conflict check
        body.text = RichText(text, fonts: fonts)
        let html = body.html
        var d = draft // keeps the header fields and the read receipt, which SaveDraft writes too
        (d.to, d.cc, d.bcc, d.subject, d.replyTo, d.html, d.revision) = (to, cc, bcc, subject, replyTo, html, revision)
        if html == storedHTML, (d.to, d.cc, d.bcc) == (draft.to, draft.cc, draft.bcc), (d.subject, d.replyTo) == (draft.subject, draft.replyTo) { return revision }
        let saved = try await engine.saveDraft(d: d)
        draft = saved
        storedHTML = html
        return saved.revision
    }

    /// The user wrote something since the sheet opened.
    var isTouched: Bool {
        if fieldsTouched || !incoming.isEmpty || typed.values.contains(where: { !$0.isEmpty }) { return true }
        var now = body
        now.text = RichText(text, fonts: fonts)
        return now.html != openedHTML
    }

    /// iOS may end the app at any time once it is in the background.
    func saveInBackground() {
        guard let saver, saver.isDirty else { return }
        let app = UIApplication.shared
        var id = UIBackgroundTaskIdentifier.invalid
        id = app.beginBackgroundTask { app.endBackgroundTask(id) }
        Task {
            await saver.flush()
            app.endBackgroundTask(id)
        }
    }

    /// The draft was changed on another device or by another app: shown, unless something here is not saved.
    func checkElsewhere() async {
        guard phase == .ready, !isClosed, let saver else { return }
        _ = try? await saver.adopt { [self] in
            guard !isClosed, !saver.isDirty, saver.status != .conflict else { return nil }
            do {
                let now = try await engine.getDraft(id: draft.id)
                guard now.revision > saver.revision, !saver.isDirty else { return nil }
                checkMask(now)
                take(now)
                return (now.revision, false)
            } catch let e as EngineError where e.message.hasSuffix("not found") {
                phase = .gone
                isClosed = true
                saver.stop()
                return nil
            }
        }
    }

    /// Ends a conflict: what is here is saved over the other version, or gives way to it.
    func resolve(keepMine: Bool) async {
        do {
            try await saver?.adopt { [self] in
                let now = try await engine.getDraft(id: draft.id)
                checkMask(now)
                if keepMine {
                    adoptSender(now)
                    storedHTML = nil
                } else {
                    take(now)
                }
                return (now.revision, keepMine)
            }
        } catch { show("Le brouillon n'a pas pu être relu", error) }
    }

    /// Leaves the draft: an untouched new one goes, any other is stored, on the
    /// server too where the account keeps drafts there. false: it is not saved.
    @discardableResult
    func leave() async -> Bool {
        guard !isClosed else { return true }
        guard let saver, phase == .ready else { leftWhileLoading = true; return true }
        commitTyped()
        let keep = !isNew || isTouched
        if keep, saver.isDirty, await !saver.flush() { return false }
        isClosed = true
        saver.stop()
        let id = draft.id
        if !keep {
            try? await engine.deleteDraft(id: id)
        } else if (try? await engine.deleteDraftIfEmpty(id: id, revision: saver.revision)) != true {
            try? await engine.flushServerDraft(draftID: id)
        }
        return true
    }

    /// The sheet went without asking (another one took its place). What the user wrote here wins.
    func vanish() async {
        for _ in 0..<3 {
            if saver?.status == .conflict { await resolve(keepMine: true) }
            if await leave() { return }
            try? await Task.sleep(for: .seconds(2))
        }
    }

    func discard() async -> Bool {
        do {
            _ = try await saver?.adopt { [self] in
                try await engine.deleteDraft(id: draft.id)
                return nil
            }
            isClosed = true
            saver?.stop()
            return true
        } catch {
            show("Le brouillon n'a pas été supprimé", error)
            return false
        }
    }

    func removeQuote() {
        guard !body.quote.isEmpty else { return }
        removedQuote = body.quote
        body.quote = ""
        edited(true)
    }

    func restoreQuote() {
        guard let quote = removedQuote else { return }
        body.quote = quote
        removedQuote = nil
        edited(true)
    }

    // MARK: Sender

    func choose(_ sender: Sender) async {
        guard let saver, !isLocked else { return }
        isChangingSender = true
        defer { isChangingSender = false }
        do {
            let done: Bool? = try await saver.run { [self] revision in
                let now = switch sender {
                case .account(let account, let identity): try await engine.setDraftFrom(id: draft.id, accountID: account, identityID: identity, revision: revision)
                case .alias(let alias, let account): try await engine.setDraftFromSimpleLoginAlias(draftID: draft.id, accountID: account, aliasID: alias, revision: revision)
                case .masked(let on): try await engine.setDraftMasked(draftID: draft.id, on: on, revision: revision)
                }
                adoptSender(now)
                return (now.revision, true)
            }
            fieldsTouched = true
            senderProblem = done == nil ? "Le brouillon n'est pas enregistré : l'expéditeur n'a pas changé." : nil
        } catch {
            senderProblem = ComposeError.text(error)
            await rereadSender()
        }
    }

    /// The user looked at the sender shown and keeps it, if it is the one stored.
    func confirmSender() async {
        guard let saver, let now = try? await engine.getDraft(id: draft.id), now.revision == saver.revision, isShown(now) else {
            senderProblem = SenderChanged().localizedDescription
            await rereadSender()
            return
        }
        senderProblem = nil
    }

    /// Whether d is from the sender the sheet shows. The alias of a masked draft
    /// is the engine's to choose, up to the send.
    private func isShown(_ d: Core.Draft) -> Bool {
        if d.masked || draft.masked { return d.masked && draft.masked }
        return d.simpleLoginAlias == draft.simpleLoginAlias && d.appleRelay == draft.appleRelay && Addresses.key(d.from) == Addresses.key(draft.from)
    }

    /// Another version of the draft that no longer hides the address does not leave without a look.
    private func checkMask(_ now: Core.Draft) {
        if isHidden, !now.masked, now.simpleLoginAlias.isEmpty { senderProblem = "L'autre version de ce brouillon ne masque pas votre adresse." }
    }

    /// Shows the sender as it is stored now, whatever was asked for.
    private func rereadSender() async {
        guard let saver, let now = try? await engine.getDraft(id: draft.id), now.revision == saver.revision else { return }
        adoptSender(now)
    }

    /// Takes the sender of d and what the engine changed with it: the
    /// signature, the Reply-To and an identity's address in Cc.
    private func adoptSender(_ d: Core.Draft) {
        filling = true
        defer { filling = false }
        if cc == draft.cc { cc = d.cc }
        if replyTo == draft.replyTo { replyTo = d.replyTo }
        let before = body.html
        body.sign(as: d.html)
        if before == storedHTML { storedHTML = body.html }
        draft = d
    }

    // MARK: Attachments

    func attach(name: String, progress: Progress? = nil, _ load: @MainActor (UUID) async throws -> PickedFile) async {
        let row = Incoming(name: name, progress: progress)
        incoming.append(row)
        defer { incoming.removeAll { $0.id == row.id } }
        attachmentProblem = nil
        do {
            let file = try await load(row.id)
            defer { file.remove() }
            if file.isTooLarge { throw EngineError(code: ErrorCode.tooLarge, message: "too large") }
            guard let saver, !isClosed else { return }
            let added: Bool? = try await saver.run { [self] revision in
                let (attachment, now) = try await engine.addAttachmentAt(draftID: draft.id, revision: revision, srcPath: file.url.path, inline: false)
                draft.attachments.append(attachment)
                return (now, true)
            }
            if added == nil { attachmentProblem = "« \(file.name) » n'est pas joint : le brouillon n'est pas enregistré." }
            fieldsTouched = true
        } catch is CancellationError {
        } catch {
            attachmentProblem = "« \(name) » n'est pas joint. \(ComposeError.text(error))"
        }
    }

    func setProgress(_ progress: Progress, of row: UUID) {
        if let i = incoming.firstIndex(where: { $0.id == row }) { incoming[i].progress = progress }
    }

    /// A file of another app, or one the share extension left.
    func attach(file url: URL) async {
        await attach(name: url.lastPathComponent) { _ in try await PickedFile.copy(of: url) }
    }

    func attach(_ file: PickedFile) async { await attach(name: file.name) { _ in file } }

    func remove(_ attachment: Core.DraftAttachment) async {
        do {
            _ = try await saver?.run { [self] revision in
                let now = try await engine.removeAttachmentAt(draftID: draft.id, attachmentID: attachment.id, revision: revision)
                draft.attachments.removeAll { $0.id == attachment.id }
                return (now, true)
            }
            fieldsTouched = true
        } catch { attachmentProblem = ComposeError.text(error) }
    }

    /// A copy of the attachment under its own name, for Quick Look: the draft's file has no extension.
    func preview(_ attachment: Core.DraftAttachment) async -> URL? {
        guard let file = try? await engine.draftAttachmentFiles(draftID: draft.id, attachmentIDs: [attachment.id]).first else { return nil }
        return try? await PickedFile.copy(of: URL(filePath: file.path), name: file.filename).url
    }

    // MARK: Sending

    /// Makes what is still typed in the rows addresses.
    func commitTyped() {
        for (row, value) in typed where !value.isEmpty { commit(value, in: row) }
        typed = [:]
    }

    func commit(_ value: String, in row: ComposeFocus) {
        typed[row] = ""
        switch row {
        case .to: to = Addresses.adding(value, to: to)
        case .cc: cc = Addresses.adding(value, to: cc)
        case .bcc: bcc = Addresses.adding(value, to: bcc)
        default: break
        }
    }

    /// Sends now, or at a time; true once the draft is in the outbox. digest
    /// goes ahead despite the warnings it stands for.
    func send(at time: Date? = nil, digest: String = "", checked: Bool = false, then sent: @escaping @MainActor () -> Void) async {
        guard phase == .ready, !isLocked, !isClosed, let saver else { return }
        commitTyped()
        if let problem = refusal(time) { notice = problem; return }
        func again(_ digest: String) -> @MainActor () -> Void {
            { [weak self] in Task { await self?.send(at: time, digest: digest, checked: true, then: sent) } }
        }
        if !checked, let question = question(again("")) { notice = question; return }
        isSending = true
        defer { isSending = false }
        do {
            let done: Bool? = try await saver.run { [self] revision in
                try await checkSender(revision)
                if let time {
                    try await engine.sendLater(draftID: draft.id, revision: revision, at: GoTime(time), digest: digest)
                } else if digest.isEmpty {
                    try await engine.sendRevision(draftID: draft.id, revision: revision)
                } else {
                    try await engine.sendAcknowledgedRevision(draftID: draft.id, revision: revision, digest: digest)
                }
                isClosed = true
                return (revision, true)
            }
            guard done == true else {
                sayUnsaved("Rien n'a été envoyé")
                return
            }
            saver.stop()
            sent()
        } catch let e as EngineError where e.code == "send_warnings" {
            let check = (try? e.detail.decode(Core.SendCheck.self)) ?? Core.SendCheck()
            let texts = check.warnings.map { $0.code == "no_response" ? "« \($0.plugin) » n'a pas pu vérifier le message." : $0.message }
            notice = Notice(title: "Vérifier avant d'envoyer", message: texts.joined(separator: "\n"),
                            proceed: check.digest.isEmpty ? nil : ("Envoyer quand même", again(check.digest)))
        } catch {
            if draft.masked, let e = error as? EngineError, e.code.isEmpty {
                notice = Notice(title: "Rien n'a été envoyé", message: "Votre adresse masquée n'a pas pu être préparée, donc le message reste en brouillon. Vérifiez la connexion, puis réessayez.\n\n\(e.message)")
            } else {
                show("Rien n'a été envoyé", error)
            }
            await rereadSender() // the engine may have settled the masked address
        }
    }

    /// What makes a send impossible.
    private func refusal(_ time: Date?) -> Notice? {
        if !incoming.isEmpty { return Notice(title: "Pièces jointes en cours", message: "Attendez la fin de l'ajout, puis envoyez.") }
        if let senderProblem { return Notice(title: "Rien n'a été envoyé", message: "L'expéditeur est à vérifier. \(senderProblem)") }
        if recipients.isEmpty { return Notice(title: "Aucun destinataire", message: "Ajoutez une adresse, puis envoyez.") }
        let bad = recipients.filter { !Addresses.isValid($0) }
        if !bad.isEmpty { return Notice(title: "Adresse à corriger", message: bad.joined(separator: "\n")) }
        if let time, time <= .now { return Notice(title: "Heure passée", message: "Choisissez une heure à venir.") }
        return nil
    }

    /// What the user may have forgotten.
    private func question(_ go: @escaping @MainActor () -> Void) -> Notice? {
        var forgotten: [String] = []
        if subject.allSatisfy(\.isWhitespace) { forgotten.append("Ce message n'a pas d'objet.") }
        if files.isEmpty, SendHints.mentionsAttachment(subject + "\n" + String(text.characters)) { forgotten.append("Vous parlez d'une pièce jointe, mais il n'y en a pas.") }
        return forgotten.isEmpty ? nil : Notice(title: "Envoyer quand même ?", message: forgotten.joined(separator: "\n"), proceed: ("Envoyer", go))
    }

    private struct SenderChanged: LocalizedError {
        var errorDescription: String? { "L'expéditeur enregistré n'est pas celui affiché. Vérifiez la ligne « De »." }
    }

    /// The last look before the mail leaves: the stored draft hides the address
    /// if the sheet says so, and is from the sender shown.
    private func checkSender(_ revision: Int) async throws {
        let now = try await engine.getDraft(id: draft.id)
        guard now.revision == revision else { throw EngineError(code: ErrorCode.staleDraft, message: "stale") }
        guard isShown(now) else {
            senderProblem = SenderChanged().localizedDescription
            throw SenderChanged()
        }
    }

    /// Why the draft could not be saved.
    func sayUnsaved(_ title: String) {
        let why = saver?.status == .conflict ? "Ce brouillon a été modifié ailleurs. Choisissez d'abord une version, en haut du message."
            : saver?.failure.map(ComposeError.text) ?? "Le brouillon n'est pas enregistré. Réessayez."
        notice = Notice(title: title, message: why)
    }

    private func show(_ title: String, _ error: any Error) { notice = Notice(title: title, message: ComposeError.text(error)) }
}
