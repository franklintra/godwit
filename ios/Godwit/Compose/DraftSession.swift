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

    /// Why what is written here cannot be stored in the draft any more.
    enum Clash { case changed, sending, gone }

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
    /// Wit has the text, or waits for a word on what it made of it: nothing is typed meanwhile.
    var isWithWit = false
    /// The stored revision that Wit's last change made, for its undo.
    private var witRevision: Int?
    /// The program that wrote in this draft is Wit, and the user took each change themselves.
    private(set) var isWitsOnly = false
    private(set) var isTakingBack = false
    /// What the saver's conflict is about.
    private(set) var clash = Clash.changed
    private(set) var incoming: [Incoming] = []
    var attachmentProblem: String?
    private(set) var removedQuote: String?
    /// What the menu bar's Format asks of the text; its editor does it and clears it.
    enum Style { case bold, italic, underline, strikethrough, bullets, numbers }
    var styleAsked: Style?
    /// What the sheet says above the mail: files of a share that were lost.
    var warning = ""
    /// Sent, deleted or stored for good: every view of it closes.
    private(set) var hasEnded = false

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
    @ObservationIgnored private var opening: Task<Void, Never>?
    /// The sheet went without asking: nobody sees what goes wrong from here on.
    @ObservationIgnored private var hasVanished = false
    /// The files that could not join the draft since.
    @ObservationIgnored private var missing: [String] = []

    init(model: AppModel) { (self.model, engine) = (model, model.engine) }

    var recipients: [String] { to + cc + bcc }
    var isPlain: Bool { draft.format == "plain" }
    /// Another device of the user's sends it: it is read-only here (ADR 0078).
    var isHeld: Bool { !draft.sendingFrom.isEmpty }
    var isLocked: Bool { isSending || isChangingSender || isWithWit || isTakingBack || isHeld }
    var isHidden: Bool { draft.masked || !draft.simpleLoginAlias.isEmpty }
    var files: [Core.DraftAttachment] { draft.attachments.filter { $0.contentID.isEmpty } }

    // MARK: Opening

    /// A second call waits for the first. Not cancelled with its view.
    func open(_ request: ComposeRequest) async {
        let task = opening ?? Task { await start(request) }
        opening = task
        await task.value
    }

    private func start(_ request: ComposeRequest) async {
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
                opened = try await read(id)
                // Its window came back after a restart, and nobody had written in it.
                isNew = request.isFresh || Self.untouched[String(id)] == opened.revision
                if try await engine.listOutbox(accountID: opened.accountID).contains(where: { $0.draftID == id }) {
                    phase = .failed("Ce message est dans la boîte d'envoi. Annulez son envoi pour le modifier.")
                    return
                }
            }
            if isNew, !fieldsTouched { Self.untouched[String(opened.id)] = opened.revision }
            take(opened)
            openedHTML = body.html
            saver = DraftSaver(revision: opened.revision) { [weak self] revision in
                guard let self else { throw CancellationError() }
                return try await store(revision)
            }
            add(request)
            warning = request.warning
            phase = .ready
            for url in request.files { await attach(file: url) }
            if leftWhileLoading { await vanish() }
        } catch {
            phase = .failed(ComposeError.text(error))
        }
    }

    /// The new drafts nobody wrote in, each with the revision it was made at:
    /// iOS often ends the app while their sheet is open, and they would stay.
    private static var untouched: [String: Int] {
        get { UserDefaults.standard.dictionary(forKey: "untouchedDrafts") as? [String: Int] ?? [:] }
        set { UserDefaults.standard.set(newValue, forKey: "untouchedDrafts") }
    }

    /// Removes those an earlier run of the app left, but for those whose window comes back. Before any sheet opens.
    static func sweep(_ engine: Engine, keeping: Set<Int>) async {
        let (left, kept) = (untouched.filter { !keeping.contains(Int($0.key) ?? 0) }, untouched.filter { keeping.contains(Int($0.key) ?? 0) })
        guard !left.isEmpty else { return }
        for (id, revision) in left {
            guard let id = Int(id), let now = try? await engine.getDraft(id: id) else { continue }
            if now.revision == revision { try? await engine.deleteDraft(id: id) } else { _ = try? await engine.deleteDraftIfEmpty(id: id, revision: now.revision) }
        }
        untouched = kept
    }

    /// The draft as the engine has it now.
    private func read(_ id: Int) async throws -> Core.Draft {
        let now = try await engine.getDraft(id: id)
        #if DEBUG
        return Demo.signed([now])[0]
        #else
        return now
        #endif
    }

    /// Nothing more is stored.
    private func close() {
        rest()
        hasEnded = true
        Self.untouched[String(draft.id)] = nil
        OpenDrafts.shared.forget(self)
    }

    /// Its window is put aside by iOS: the next one reads the draft again.
    func rest() {
        isClosed = true
        saver?.stop()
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
        (draft, clash) = (d, .changed)
        (to, cc, bcc, subject, replyTo) = (d.to, d.cc, d.bcc, d.subject, d.replyTo)
        body = DraftBody(html: d.html, plain: d.format == "plain")
        text = AttributedString(body.text)
        storedHTML = body.html
        removedQuote = nil
    }

    /// Adds words under the text. A link is one in the mail too.
    func write(_ words: String) {
        guard phase == .ready, !isLocked, !words.isEmpty else { return }
        var part = AttributedString(words)
        if !isPlain, let url = URL(string: words), ["http", "https"].contains(url.scheme?.lowercased()) { part.link = url }
        text += (text.characters.isEmpty || text.characters.last?.isNewline == true ? AttributedString() : AttributedString("\n")) + part
        fieldsTouched = true
    }

    // MARK: Saving

    private func edited(_ changed: Bool) {
        guard changed, !filling else { return }
        fieldsTouched = true
        saver?.edited()
    }

    private func store(_ revision: Int) async throws -> Int {
        guard revision > 0 else { throw EngineError(message: "no revision") } // 0 would skip the conflict check
        let d = written(over: draft.id, revision)
        if d.html == storedHTML, (d.to, d.cc, d.bcc) == (draft.to, draft.cc, draft.bcc), (d.subject, d.replyTo) == (draft.subject, draft.replyTo) { return revision }
        do {
            let saved = try await engine.saveDraft(d: d)
            draft = saved
            storedHTML = d.html
            return saved.revision
        } catch let e as EngineError {
            // Sent or deleted on another device while the user wrote: a conflict too, or the text would have nowhere to go.
            clash = e.is(ErrorCode.draftElsewhere) ? .sending : Self.isGone(e) ? .gone : .changed
            throw clash == .changed ? e : EngineError(code: ErrorCode.staleDraft, message: "stale")
        }
    }

    private static func isGone(_ e: EngineError) -> Bool { e.message.hasSuffix("not found") }

    /// The draft as it is here, to store in draft id over that revision.
    private func written(over id: Int, _ revision: Int) -> Core.Draft {
        body.text = RichText(text, fonts: fonts)
        var d = draft // keeps the header fields and the read receipt, which SaveDraft writes too
        (d.id, d.to, d.cc, d.bcc, d.subject, d.replyTo, d.html, d.revision) = (id, to, cc, bcc, subject, replyTo, body.html, revision)
        return d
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
                let now = try await read(draft.id)
                // Taken back or let go: no word of it changed.
                if now.revision == saver.revision, now.sendingFrom != draft.sendingFrom || now.sendingStarted != draft.sendingStarted { draft = now }
                guard now.revision > saver.revision, !saver.isDirty else { return nil }
                checkMask(now)
                let touched = isTouched
                take(now)
                if !touched { openedHTML = body.html } // another's words are nothing the user would save
                return (now.revision, false)
            } catch let e as EngineError where Self.isGone(e) {
                phase = .gone
                close()
                return nil
            }
        }
    }

    /// Ends a conflict: what is here is saved over the other version, or gives way to it.
    func resolve(keepMine: Bool) async {
        do {
            try await saver?.adopt { [self] in
                let now = try await read(draft.id)
                checkMask(now)
                if keepMine {
                    adoptSender(now)
                    storedHTML = nil
                } else {
                    take(now)
                }
                return (now.revision, keepMine)
            }
        } catch let e as EngineError where Self.isGone(e) {
            guard keepMine else { phase = .gone; close(); return }
            clash = .gone // which offers to keep the text apart
        } catch { show("Le brouillon n'a pas pu être relu", error) }
    }

    /// Ends a conflict with a draft that another device sends, or that is gone: what is here goes on as a draft of its own.
    func keepApart() async {
        guard await keepBoth() else {
            if phase == .ready { notice = Notice(title: "Le texte n'a pas été gardé", message: "Réessayez, ou copiez-le dans un nouveau message.") }
            return
        }
        if !missing.isEmpty { attachmentProblem = "Les pièces jointes n'ont pas suivi : \(missing.formatted(.list(type: .and)))." }
        missing = []
    }

    /// Stops the device that sends the draft, so that it goes on here. The user is asked first when it may have left.
    func takeBack(sure: Bool = false) async {
        guard isHeld, !isTakingBack else { return }
        let device = draft.sendingFrom
        if draft.sendingStarted, !sure {
            notice = Notice(title: "Reprendre ici ?", message: "« \(device) » l'a peut-être déjà envoyé. Si vous l'envoyez aussi d'ici, il peut arriver deux fois.",
                            proceed: ("Reprendre", { [weak self] in Task { await self?.takeBack(sure: true) } }))
            return
        }
        isTakingBack = true
        defer { isTakingBack = false }
        do { try await engine.takeDraftBack(draftID: draft.id) } catch let e as EngineError where e.is(ErrorCode.staleDraft) {
            await checkElsewhere()
            if isHeld { notice = Notice(title: "L'envoi a avancé entre-temps", message: "« \(device) » a commencé l'envoi, ou a changé ce brouillon. Vérifiez, puis réessayez.") }
            return
        } catch { return show("Le brouillon n'a pas été repris", error) }
        await checkElsewhere()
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
        close()
        let id = draft.id
        if !keep {
            try? await engine.deleteDraft(id: id)
        } else if (try? await engine.deleteDraftIfEmpty(id: id, revision: saver.revision)) != true {
            try? await engine.flushServerDraft(draftID: id)
        }
        return true
    }

    /// The sheet went without asking (another one took its place): nothing the
    /// user wrote or added goes with it, and what could not be kept is said.
    func vanish() async {
        hasVanished = true
        guard phase == .ready, !isClosed else { await leave(); return }
        let app = UIApplication.shared
        var time = UIBackgroundTaskIdentifier.invalid
        time = app.beginBackgroundTask { app.endBackgroundTask(time) }
        defer { app.endBackgroundTask(time) }
        var double: Clash?
        for _ in 0..<3 {
            let why = clash
            if await keepBoth() { double = why }
            await filesArrive()
            if await leave() {
                var news: [String] = []
                switch double {
                case .changed: news.append("Il y a deux versions de \(title) dans les brouillons, car ce message a aussi été modifié ailleurs.")
                case .sending, .gone: news.append("Vos derniers changements dans \(title) sont dans un nouveau brouillon, car un autre appareil l'a envoyé ou supprimé.")
                case nil: break
                }
                if !missing.isEmpty { news.append("Il manque une pièce jointe à \(title) : \(missing.formatted(.list(type: .and))).") }
                if !news.isEmpty { tell(news.joined(separator: " ")) }
                return
            }
            try? await Task.sleep(for: .seconds(2))
        }
        tell("Vos derniers changements dans \(title) n'ont pas pu être enregistrés.")
    }

    private var title: String { subject.allSatisfy(\.isWhitespace) ? "votre brouillon" : "« \(subject) »" }

    /// Several files come one after the other: a short pause between two is not the end.
    private func filesArrive() async {
        var quiet = incoming.isEmpty ? 2 : 0
        while quiet < 2 {
            try? await Task.sleep(for: .milliseconds(250))
            quiet = incoming.isEmpty ? quiet + 1 : 0
        }
    }

    /// Ends a conflict nobody is there to settle: the other version stays as it
    /// is, and what was written here becomes a draft of its own. Whether it did.
    private func keepBoth() async -> Bool {
        guard let saver, saver.status == .conflict else { return false }
        commitTyped()
        fieldsTouched = true // someone wrote in the other version: it never goes as an empty draft
        guard saver.isDirty else { await resolve(keepMine: false); return false }
        return (try? await saver.adopt { [self] in
            let copy = try await duplicate()
            Self.untouched[String(draft.id)] = nil
            (draft, clash) = (copy, .changed)
            storedHTML = body.html
            return (copy.revision, false)
        }) ?? false
    }

    /// What is here as a new draft, with its files and its sender: a copy that
    /// would show an address this one hides is not made.
    private func duplicate() async throws -> Core.Draft {
        let answer = draft.sourceMessageID == 0 ? nil : try? await engine.newDraft(accountID: draft.accountID, mode: draft.mode, sourceMessageID: draft.sourceMessageID)
        var copy = if let answer { answer } else { try await engine.newDraft(accountID: draft.accountID, mode: "new", sourceMessageID: 0) }
        let id = copy.id
        var lost: [String] = []
        // A draft that is gone took its files along.
        let isThere = clash != .gone
        do {
            if !isShown(copy) {
                if draft.masked {
                    copy = try await engine.setDraftMasked(draftID: id, on: true, revision: copy.revision)
                } else if !draft.simpleLoginAlias.isEmpty {
                    let alias = try await engine.listSimpleLoginAliases(accountID: 0).first { $0.email.lowercased() == draft.simpleLoginAlias }
                    copy = try await engine.setDraftFromSimpleLoginAlias(draftID: id, accountID: draft.accountID, aliasID: alias?.id ?? 0, revision: copy.revision)
                } else {
                    copy = try await engine.setDraftFrom(id: id, accountID: draft.accountID, identityID: draft.identityID, revision: copy.revision)
                }
            }
            guard isShown(copy), copy.openPGP == draft.openPGP else { throw SenderChanged() }
            // A forward starts with the original's files; the draft may have others by now.
            for file in copy.attachments where file.contentID.isEmpty { try await engine.removeAttachment(draftID: id, attachmentID: file.id) }
            let stored = isThere ? try await engine.draftAttachmentFiles(draftID: draft.id, attachmentIDs: draft.attachments.map(\.id)) : []
            for file in draft.attachments {
                guard let source = stored.first(where: { $0.id == file.id }),
                      let picked = try? await PickedFile.copy(of: URL(filePath: source.path), name: file.filename) else { lost.append(file.filename); continue }
                defer { picked.remove() }
                // An image of the body keeps its Content-ID: the engine makes it from the content.
                _ = try await engine.addAttachment(draftID: id, srcPath: picked.url.path, inline: !file.contentID.isEmpty)
            }
            let saved = try await engine.saveDraft(d: written(over: id, try await engine.getDraft(id: id).revision))
            missing += lost
            return saved
        } catch {
            try? await engine.deleteDraft(id: id)
            throw error
        }
    }

    /// Says what became of a draft whose sheet is gone, with a way back to it:
    /// once no sheet hides the toast, and after the « Annuler » of a send.
    private func tell(_ text: String) {
        let (actions, engine, id) = (model.actions, engine, draft.id)
        Task {
            await actions.untilFree()
            let isThere = (try? await engine.getDraft(id: id)) != nil
            actions.show(.init(text: "\(text)", undo: isThere ? { Router.shared.sheet = .compose(ComposeRequest(start: .draft(id))) } : nil, seconds: 10, button: "Ouvrir"))
        }
    }

    func discard() async -> Bool {
        do {
            _ = try await saver?.adopt { [self] in
                try await engine.deleteDraft(id: draft.id)
                return nil
            }
            close()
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

    // MARK: Wit

    /// Runs op on the draft as stored, with all that was typed in it; nil when it could not be stored.
    func atStored<T: Sendable>(_ op: @escaping @MainActor (Int) async throws -> T) async throws -> T? {
        guard let saver, !isClosed else { return nil }
        return try await saver.run { revision in (revision, try await op(revision)) }
    }

    /// Runs op, by which the engine writes Wit's text, then shows the draft as
    /// it is stored; false when it changed elsewhere, and nothing was written.
    func changeWithWit(_ op: @escaping @MainActor () async throws -> Void) async throws -> Bool {
        guard let saver, !isClosed else { return false }
        let wasOwn = !draft.fromProgram
        let now: Int? = try await saver.run { [self] _ in
            try await op()
            let now = try await engine.getDraft(id: draft.id)
            take(now)
            fieldsTouched = true
            return (now.revision, now.revision)
        }
        if now != nil { (witRevision, isWitsOnly) = (now, isWitsOnly || wasOwn) }
        return now != nil
    }

    /// Nothing was typed since Wit's change: the engine takes it back whole, or not at all.
    var canUndoWit: Bool { witRevision != nil && saver?.revision == witRevision && saver?.status == .saved && !isLocked }

    @discardableResult
    func undoWit() async -> Bool {
        guard canUndoWit else { return false }
        do {
            let isDone = try await changeWithWit { [self] in try await engine.undoLastAssist(draftID: draft.id) }
            witRevision = nil
            return isDone
        } catch {
            show("Le texte d'avant n'est pas revenu", error)
            return false
        }
    }

    func forgetWitUndo() { witRevision = nil }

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
            if added == nil {
                attachmentProblem = "« \(file.name) » n'est pas joint : le brouillon n'est pas enregistré."
                if hasVanished { missing.append(file.name) }
            }
            fieldsTouched = true
        } catch is CancellationError {
        } catch {
            attachmentProblem = "« \(name) » n'est pas joint. \(ComposeError.text(error))"
            if hasVanished { missing.append(name) }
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
                } else if digest.isEmpty, draft.fromProgram {
                    // The user read what a program wrote, and says yes to this very revision (ADR 0043).
                    try await engine.approveDraft(draftID: draft.id, revision: revision)
                } else if digest.isEmpty {
                    try await engine.sendRevision(draftID: draft.id, revision: revision)
                } else {
                    try await engine.sendAcknowledgedRevision(draftID: draft.id, revision: revision, digest: digest)
                }
                close()
                return (revision, true)
            }
            guard done == true else {
                sayUnsaved("Rien n'a été envoyé")
                return
            }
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
        let why = saver?.status == .conflict ? "Ce brouillon a changé ailleurs. Choisissez d'abord quoi garder, en haut du message."
            : saver?.failure.map(ComposeError.text) ?? "Le brouillon n'est pas enregistré. Réessayez."
        notice = Notice(title: title, message: why)
    }

    private func show(_ title: String, _ error: any Error) { notice = Notice(title: title, message: ComposeError.text(error)) }
}
