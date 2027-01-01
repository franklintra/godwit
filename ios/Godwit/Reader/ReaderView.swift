import GodwitKit
import QuickLook
import SwiftUI
import WebKit

/// A conversation, as Apple Mail shows one: the subject, then each mail, the
/// newest open and in sight.
struct ReaderView: View {
    let threadID: Int
    /// The one message of it that the list's row was.
    var messageID: Int?
    @Environment(AppModel.self) private var model
    @State private var talk: ReaderConversation?

    var body: some View {
        Group {
            if let talk { ReaderPane(talk: talk, files: ReaderFiles(engine: model.engine)) } else { Color.clear }
        }
        .onAppear { if talk == nil { talk = ReaderConversation(id: threadID, messageID: messageID, model: model) } }
    }
}

enum ReaderSheet: Identifiable {
    case details(ReaderMail), security(ReaderMail), masked(String), source(ReaderMail), whole(ReaderMail)
    case export([URL], save: Bool)
    case move, labels, snooze

    var id: String {
        switch self {
        case .details(let m): "details-\(m.id)"
        case .security(let m): "security-\(m.id)"
        case .masked(let a): "masked-\(a)"
        case .source(let m): "source-\(m.id)"
        case .whole(let m): "whole-\(m.id)"
        case .export: "export"
        case .move: "move"
        case .labels: "labels"
        case .snooze: "snooze"
        }
    }
}

private struct ReaderPane: View {
    let talk: ReaderConversation
    @State var files: ReaderFiles
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @Environment(\.scenePhase) private var phase

    @State private var sheet: ReaderSheet?
    /// An iPad's column with no room for every button: those that answer the mail stay, and the others go to the menu.
    @State private var isNarrow = false
    /// A mail to write once the sheet that asked for it has closed.
    @State private var next: ComposeRequest?
    /// A move or a snooze to do once its sheet has closed: the reader then goes away.
    @State private var move: MailOperation?
    @State private var doubt: ReaderDoubt?
    @State private var leaving: ReaderMail?
    @State private var purging = false
    @State private var preview: URL?
    @State private var previews: [URL] = []
    /// The mail in sight as the conversation opened, until the user scrolls.
    @State private var followed: Int?
    @State private var moved = false
    @State private var onScreen = false
    /// Where the conversation is scrolled to, for Space.
    @State private var scroll = ScrollPosition()
    @State private var seen = Seen()
    @FocusState private var hasKeys: Bool
    @Environment(\.supportsMultipleWindows) private var hasWindows
    @Environment(\.openWindow) private var openWindow

    private struct Sight: Equatable { var top: CGFloat = 0, height: CGFloat = 0, content: CGFloat = 0 }
    /// Not observed: it moves with each frame of a scroll, and nothing is drawn from it.
    private final class Seen { var now = Sight() }

    private var actions: ReaderActions {
        ReaderActions(answer: answer, openLink: openLink, show: { sheet = $0 }, preview: show, export: export, unsubscribe: { leaving = $0 })
    }

    var body: some View {
        content
            .navigationTitle("")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { bar }
            .onGeometryChange(for: Bool.self) { $0.size.width < 560 } action: { isNarrow = $0 && width == .regular }
            .task(id: [model.changes, model.draftChanges]) { await talk.load() }
            .task { await talk.loadPeople() }
            .witReads(talk)
            .onAppear { onScreen = true }
            .onDisappear { onScreen = false }
            .onChange(of: onScreen && phase == .active, initial: true) { _, now in talk.visible = now }
            .onChange(of: router.pendingAnswer, initial: true) { answerPending() }
            .onChange(of: router.pendingFiling, initial: true) { filePending() }
            .onChange(of: talk.thread?.id) {
                answerPending()
                filePending()
                commandPending()
            }
            .onChange(of: model.settings.remoteImages) { talk.reload() }
            .onChange(of: router.readerCommand, initial: true) { commandPending() }
            .onChange(of: told, initial: true) { _, now in router.reading = now }
            .onDisappear { router.reading = .init() }
            .sheet(item: Binding { sheet.flatMap { popsOver($0) ? nil : $0 } } set: { sheet = $0 }, onDismiss: closed) { sheet($0).showsFailures() }
            .quickLookPreview($preview, in: previews)
            .asksBeforeLink($doubt)
            .alert("Se désabonner ?", isPresented: Binding { leaving != nil } set: { if !$0 { leaving = nil } }, presenting: leaving) { mail in
                Button("Annuler", role: .cancel) {}
                Button(mail.unsubscribe.method == "one_click" ? "Se désabonner" : "Continuer") { unsubscribe(mail) }
            } message: { Text(verbatim: unsubscribeText($0.unsubscribe)) }
            .confirmationDialog("Supprimer définitivement ?", isPresented: $purging, titleVisibility: .visible) {
                Button("Supprimer définitivement", role: .destructive) { act(.purge) }
            } message: {
                Text(talk.acted.count > 1 ? "Les messages de cette conversation qui sont ici seront aussi supprimés du serveur." : "Le message sera aussi supprimé du serveur.")
            }
    }

    // MARK: The conversation

    @ViewBuilder private var content: some View {
        if talk.thread == nil {
            if let failure = talk.failure {
                ContentUnavailableView {
                    Label("Conversation indisponible", systemImage: "envelope.badge.shield.half.filled")
                } description: { Text(verbatim: failure) } actions: { Button("Réessayer") { Task { await talk.load() } } }
            } else { ProgressView() }
        } else if talk.mails.isEmpty {
            ContentUnavailableView("Cette conversation n'existe plus", systemImage: "envelope.open")
        } else {
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        heading
                        WitSummary(talk: talk) { id in
                            if !talk.open.contains(id), let mail = talk.mails.first(where: { $0.id == id }) { talk.toggle(mail) }
                            withAnimation { proxy.scrollTo(id, anchor: .top) }
                        }
                        .padding(.horizontal).padding(.bottom, 12)
                        .id(WitReading.Place.summary)
                        mails
                        WitReplies(talk: talk).id(WitReading.Place.replies)
                    }
                    .padding(.bottom, 24)
                }
                // Beside a list, the mail needs more air than on an iPhone.
                .safeAreaPadding(.horizontal, width == .regular ? 8 : 0)
                .scrollPosition($scroll)
                .onScrollGeometryChange(for: Sight.self) {
                    .init(top: $0.contentOffset.y + $0.contentInsets.top, height: $0.containerSize.height - $0.contentInsets.top - $0.contentInsets.bottom, content: $0.contentSize.height)
                } action: { _, now in seen.now = now }
                // Alone in its window, the mail has the keyboard; beside a list, the list has it.
                .focusable(router.isAlone).focused($hasKeys).focusEffectDisabled()
                .onAppear { if router.isAlone { hasKeys = true } }
                .onKeyPress(phases: .down) { key($0) }
                .onScrollPhaseChange { _, now in if now == .interacting { moved = true } }
                .onScrollGeometryChange(for: Int.self) { Int($0.contentOffset.y / 100) } action: { _, _ in talk.scrolled() }
                .onChange(of: talk.wit.goal) { _, goal in
                    guard let goal else { return }
                    (talk.wit.goal, moved) = (nil, true)
                    withAnimation { proxy.scrollTo(goal, anchor: goal == .summary ? .top : .bottom) }
                }
                // The open mail grows as it is read: it stays at the top until the user scrolls.
                .onChange(of: talk.focus?.size, initial: true) {
                    guard !moved, let first = talk.focus?.id else { return }
                    if followed == nil { followed = first }
                    if followed == first, talk.mails.count > 1 { proxy.scrollTo(first, anchor: .top) }
                }
            }
        }
    }

    /// The mail's, or Wit's translation of it with the mail's.
    private var subject: String {
        if let mail = talk.focus, talk.wit.texts(of: mail.id) != nil, let translated = talk.wit.translations[mail.id]?.subject, !translated.isEmpty { return translated }
        return talk.thread?.subject.isEmpty == false ? talk.thread!.subject : "(Sans objet)"
    }

    private var heading: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: subject)
                .font(.title2.bold()).textSelection(.enabled).accessibilityAddTraits(.isHeader)
            let labels = talk.labels.compactMap { l in model.labels.first { $0.id == l.labelID } }
            if !labels.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) { ForEach(labels, id: \.id) { MailLabelChip(label: .init($0)) } }.font(.caption)
                }
                .onTapGesture { sheet = .labels }
                .accessibilityAction(named: "Modifier les étiquettes") { sheet = .labels }
            }
            // A reply one of the user's programs left for this conversation.
            if let draft = talk.thread?.drafts.last {
                ReaderNotice(icon: "pencil.and.scribble", color: .accentColor) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(verbatim: prepared(draft)).font(.subheadline.weight(.medium))
                        let words = ListText.preview(html: draft.html, limit: 120)
                        if !words.isEmpty { Text(verbatim: words).font(.subheadline).foregroundStyle(.secondary).lineLimit(2) }
                    }
                    Spacer(minLength: 8)
                    Button("Voir") { router.sheet = .compose(.init(start: .draft(draft.id))) }.font(.subheadline)
                }
            }
        }
        .padding(.horizontal).padding(.vertical, 8)
    }

    private func prepared(_ draft: Core.Draft) -> String {
        guard draft.sendingFrom.isEmpty else { return HeldDraft.words(draft) }
        return "\(draft.program.isEmpty ? "Un programme" : draft.program) a préparé \(draft.mode == "forward" ? "un transfert" : "une réponse")"
    }

    @ViewBuilder private var mails: some View {
        // The mails of the history that nobody opened wait behind one line.
        let hidden = talk.history.filter { !talk.open.contains($0.id) && !talk.kept.contains($0.id) }
        let hides = hidden.count > 1
        ForEach(talk.mails) { mail in
            if hides, hidden.contains(where: { $0 === mail }) {
                if hidden.first === mail {
                    Divider()
                    Button { withAnimation(.snappy) { talk.showsHistory = true } } label: {
                        Label("\(hidden.count) e-mails plus anciens", systemImage: "chevron.down")
                            .font(.subheadline).frame(maxWidth: .infinity, minHeight: 44).contentShape(.rect)
                    }
                }
            } else {
                VStack(spacing: 0) {
                    Divider()
                    if talk.open.contains(mail.id) {
                        ReaderMessage(mail: mail, talk: talk, files: files, actions: actions)
                    } else {
                        ReaderFolded(mail: mail, talk: talk)
                    }
                }
                .id(mail.id)
            }
        }
    }

    // MARK: Bars

    @ToolbarContentBuilder private var bar: some ToolbarContent {
        // As Apple Mail: the actions are at the bottom of an iPhone, at the top of an iPad.
        let place: ToolbarItemPlacement = width == .compact ? .bottomBar : .topBarTrailing
        let listed = router.listed
        if !isNarrow, let at = listed.firstIndex(of: .init(thread: talk.id, message: talk.messageID)) {
            ToolbarItemGroup(placement: .topBarTrailing) {
                Button("Message précédent", systemImage: "chevron.up") { router.open(listed[at - 1]) }.disabled(at == 0)
                Button("Message suivant", systemImage: "chevron.down") { router.open(listed[at + 1]) }.disabled(at + 1 >= listed.count)
            }
        }
        ToolbarItem(placement: .topBarTrailing) {
            Menu("Plus d'actions", systemImage: "ellipsis") { menu }.disabled(talk.mails.isEmpty)
                .popover(isPresented: isNarrow ? popover(.labels, .snooze, .move) : popover(.labels, .snooze)) { inPopover }
        }
        ToolbarItemGroup(placement: place) {
            Group {
                Button("Supprimer", systemImage: "trash") { trash() }
                // Out of the archive, the junk and the trash, as the rows of these lists.
                if isAway {
                    Button("Remettre dans la boîte de réception", systemImage: "tray.and.arrow.down") { bringBack() }
                } else if ["archive", "junk", "trash"].contains(role) || role.isEmpty && !talk.isInInbox && !talk.isOwn {
                    Button("Déplacer dans la boîte de réception", systemImage: "tray.and.arrow.down") { act(.inbox) }
                } else if !talk.isOwn {
                    Button("Archiver", systemImage: "archivebox") { act(.archive) }
                }
                if !isNarrow {
                    Button("Déplacer", systemImage: "folder") { sheet = .move }
                        .popover(isPresented: popover(.move)) { inPopover }
                }
            }
            .disabled(talk.acted.isEmpty)
        }
        if width == .compact { ToolbarSpacer(.flexible, placement: .bottomBar) }
        ToolbarItem(placement: place) { WitReaderButton(talk: talk) }
        if width == .compact { ToolbarSpacer(.flexible, placement: .bottomBar) }
        ToolbarItemGroup(placement: place) {
            Menu("Répondre", systemImage: "arrowshape.turn.up.left") {
                Button("Répondre", systemImage: "arrowshape.turn.up.left") { answer(.reply) }
                if let target = talk.replyTarget, talk.replyAllDiffers(target) {
                    Button("Répondre à tous", systemImage: "arrowshape.turn.up.left.2") { answer(.replyAll) }
                }
                Button("Transférer", systemImage: "arrowshape.turn.up.right") { answer(.forward) }
            }
            .disabled(talk.replyTarget.map { !talk.canReply(to: $0) } ?? true)
            Button("Nouveau message", systemImage: "square.and.pencil") {
                router.sheet = .compose(.new(accountID: talk.mails.last.map(talk.account) ?? 0))
            }
        }
    }

    @ViewBuilder private var menu: some View {
        ControlGroup {
            Button(talk.isSeen ? "Non lu" : "Lu", systemImage: talk.isSeen ? "envelope.badge" : "envelope.open") {
                act(.read(!talk.isSeen))
            }
            Button(talk.isStarred ? "Retirer le suivi" : "Suivre", systemImage: talk.isStarred ? "star.slash" : "star") {
                act(.star(!talk.isStarred))
            }
            Button("Étiquettes", systemImage: "tag") { sheet = .labels }
        }
        WitReaderActions(talk: talk)
        if isNarrow { Button("Déplacer…", systemImage: "folder") { sheet = .move }.disabled(talk.acted.isEmpty) }
        if isAway {
            Button("Changer l'heure…", systemImage: "clock") { sheet = .snooze }
        } else if talk.isInInbox {
            Button("Mettre en attente…", systemImage: "clock") { sheet = .snooze }
            if waits != nil { Button("Faire revenir les messages en attente", systemImage: "tray.and.arrow.down") { bringBack() } }
        }
        if role == "junk" || role.isEmpty && talk.isInJunk {
            Button("Ce n'est pas indésirable", systemImage: "tray.and.arrow.down") { act(.inbox) }
        } else {
            Button("Déplacer dans les indésirables", systemImage: "xmark.bin") { act(.junk) }
        }
        if let mail = talk.unsubscribable, mail !== talk.target {
            Button("Se désabonner…", systemImage: "envelope.badge.shield.half.filled") { leaving = mail }.disabled(mail.isUnsubscribing)
        }
        if hasWindows, !router.isAlone { Button("Ouvrir dans une nouvelle fenêtre", systemImage: "macwindow.badge.plus") { openInWindow() } }
        if let mail = talk.target { ReaderMailMenu(mail: mail, talk: talk, actions: actions) }
    }

    private func openInWindow() { openWindow(id: WindowID.mail, value: MailWindow(thread: talk.id, message: talk.messageID, mailbox: router.mailbox)) }

    // MARK: Popovers

    /// On the iPad, a short choice is beside its button.
    private func popsOver(_ sheet: ReaderSheet) -> Bool {
        switch sheet {
        case .move, .labels, .snooze: width == .regular
        default: false
        }
    }

    private func popover(_ kinds: ReaderSheet...) -> Binding<Bool> {
        Binding { sheet.map { now in popsOver(now) && kinds.contains { $0.id == now.id } } ?? false } set: { if !$0 { sheet = nil } }
    }

    @ViewBuilder private var inPopover: some View {
        if let sheet { self.sheet(sheet).showsFailures().onDisappear(perform: closed) }
    }

    // MARK: The keyboard

    /// What the menu bar says and offers for the mail on screen.
    private var told: Router.Chosen {
        guard !talk.acted.isEmpty else { return .init() }
        let account = talk.acted.last.map(talk.account) ?? 0
        return .init(count: 1, hasUnread: !talk.isSeen, hasPlain: !talk.isStarred, account: account == 0 ? nil : account, canSnooze: isAway || talk.isInInbox)
    }

    /// The list's single keys, where there is no list (app/reader.go).
    private func key(_ press: KeyPress) -> KeyPress.Result {
        guard router.isAlone, press.modifiers.isSubset(of: [.shift, .numericPad]) else { return .ignored }
        let command: Router.Command? = switch press.key {
        case .space: .page(!press.modifiers.contains(.shift))
        case .delete, .deleteForward: .trash
        default:
            switch press.characters.lowercased() {
            case "e": .archive
            case "u": .read
            case "s": .star
            case "#": .trash
            default: nil
            }
        }
        guard let command else { return .ignored }
        router.perform(command)
        return .handled
    }

    private func commandPending() {
        guard let command = router.readerCommand, talk.thread != nil else { return }
        router.readerCommand = nil
        guard !talk.acted.isEmpty else { return }
        switch command {
        case .archive: if !isAway, !talk.isOwn { act(.archive) }
        case .trash: trash()
        case .junk: if !talk.isInJunk { act(.junk) }
        case .inbox: if isAway { bringBack() } else { act(.inbox) }
        case .snooze: if isAway || talk.isInInbox { sheet = .snooze }
        case .move: sheet = .move
        case .labels: sheet = .labels
        case .moveTo(let folder): act(.move(folder))
        case .read: act(.read(!talk.isSeen))
        case .star: act(.star(!talk.isStarred))
        case .save: save()
        case .print: if let mail = talk.target, mail.body != nil { Task { await ReaderPaper.print(mail) } }
        case .page(let down): page(down)
        case .window: if hasWindows { openInWindow() }
        case .next, .previous, .readAll, .empty: break // the list's
        }
    }

    /// The mail as it came, to a place that the user picks.
    private func save() {
        guard let mail = talk.target else { return }
        let target = MailTarget(threadID: talk.id, message: mail.summary), engine = model.engine
        Task {
            do { sheet = .export([try await MailExport.file([target], engine)], save: true) } catch is CancellationError {} catch { model.actions.failure = ReaderWords.sentence(error) }
        }
    }

    /// Scrolls by a page, a little less so that the eye finds its line; past the end, the next mail opens.
    private func page(_ down: Bool) {
        let sight = seen.now, most = max(0, sight.content - sight.height)
        if down, sight.top >= most - 2 {
            if !router.isAlone { router.perform(.next) }
            return
        }
        moved = true
        withAnimation(.snappy) { scroll.scrollTo(y: min(max(sight.top + (down ? 0.9 : -0.9) * sight.height, 0), most)) }
    }

    // MARK: Actions

    /// Until when the conversation waits, when it does.
    private var waits: Date? { Snoozes.shared.until(talk.id) }
    /// What shows is the mail that waits. In the inbox, a newer mail of the same conversation is filed as any other.
    private var isAway: Bool { waits != nil && (router.mailbox == .snoozed || !talk.isInInbox) }
    private func bringBack() { Task { await model.actions.unsnooze([talk.id]) } }

    /// The role of the mailbox on screen, when it shows this mail: "" from a
    /// search or a notification, whose mail can be anywhere.
    private var role: String {
        let role = router.mailbox.role(model)
        return talk.acted.contains { talk.isIn(role, $0) } ? role : ""
    }

    /// Does op to what the reader shows. When that takes it out of the list, the
    /// reader goes back there first: the undo shows there.
    private func act(_ op: MailOperation) {
        let actions = model.actions, targets = talk.targets, mailbox = router.mailbox
        let closes = switch op {
        case .read, .star, .label: false
        case .move, .snooze: actions.leaves(op, mailbox)
        case .archive, .trash, .junk, .inbox, .purge: true
        }
        if closes {
            router.thread = nil
            if width == .compact { router.compactColumn = .content }
        }
        Task { await actions.perform(op, on: targets, in: mailbox, wherever: true) }
    }

    private func trash() {
        // As in the lists, a delete in the trash or the junk is for good: it asks.
        if role == "trash" || role == "junk" || talk.isInTrash { purging = true } else { act(.trash) }
    }

    private func filePending() {
        guard let how = router.pendingFiling, talk.thread != nil else { return }
        router.pendingFiling = nil
        guard !talk.acted.isEmpty else { return }
        switch how {
        case .archive: act(.archive)
        case .trash: trash()
        }
    }

    /// What a sheet leaves to do once it has closed.
    private func closed() {
        if let next { router.sheet = .compose(next) }
        if let move { act(move) }
        (next, move) = (nil, nil)
    }

    private func answer(_ how: Router.Answer) {
        // A forward takes the newest mail; a reply, the one the thread waits an answer to.
        if let mail = how == .forward ? talk.focus : talk.replyTarget { answer(how, mail) }
    }

    private func answer(_ how: Router.Answer, _ mail: ReaderMail) {
        let mode = switch how { case .reply: "reply"; case .replyAll: "reply_all"; case .forward: "forward" }
        router.sheet = .compose(.init(start: .answer(accountID: talk.account(of: mail), mode: mode, messageID: mail.id)))
    }

    private func answerPending() {
        guard let how = router.pendingAnswer, talk.thread != nil else { return }
        router.pendingAnswer = nil
        if let target = talk.replyTarget, talk.canReply(to: target) { answer(how) }
    }

    private func openLink(_ url: URL, _ mail: ReaderMail?) {
        switch url.scheme?.lowercased() {
        case "mailto": router.sheet = .compose(.init(start: .mailto(url)))
        case "http", "https":
            let shown = mail?.lies[url.absoluteString]
            let suspect = mail.flatMap { ReaderVerdict($0.security, settings: model.settings)?.warns } ?? false
            if shown != nil || suspect { doubt = ReaderDoubt(url: url, shown: shown) } else { UIApplication.shared.open(url) }
        // Only iOS makes these, of a number, a date or an address in the text: the engine leaves no such link in a mail.
        case "tel", "x-apple-data-detectors": UIApplication.shared.open(url)
        default: break
        }
    }

    // MARK: Files

    private func show(_ file: Core.AttachmentInfo) {
        fetch([file]) { urls in
            previews = urls
            preview = urls.first
        }
    }

    private func export(_ list: [Core.AttachmentInfo], _ save: Bool) { fetch(list) { sheet = .export($0, save: save) } }

    private func fetch(_ list: [Core.AttachmentInfo], then: @escaping ([URL]) -> Void) {
        Task {
            do { then(try await files.copies(of: list)) } catch is CancellationError {} catch { model.actions.failure = ReaderWords.sentence(error) }
        }
    }

    // MARK: Unsubscribe

    private func unsubscribeText(_ u: Core.Unsubscribe) -> String {
        let list = u.list.isEmpty ? "" : "\n\nListe de diffusion : \(u.list)"
        return switch u.method {
        case "one_click": "Godwit enverra une demande de désabonnement à \(u.host).\(list)"
        case "web": "La page de désabonnement de \(u.host) va s'ouvrir.\(list)"
        default: "Godwit prépare un message de désabonnement pour \(u.host). Rien ne part avant que vous l'envoyiez.\(list)"
        }
    }

    private func unsubscribe(_ mail: ReaderMail) {
        let u = mail.unsubscribe
        if u.method == "web" {
            if let url = URL(string: u.url) { openLink(url, nil) }
            return
        }
        mail.isUnsubscribing = true
        Task {
            defer { mail.isUnsubscribing = false }
            do {
                let result = try await model.engine.unsubscribe(messageID: mail.id)
                if result.draftID != 0 { router.sheet = .compose(.init(start: .draft(result.draftID))) }
                else if result.failure.isEmpty { model.actions.show(.init(text: "Demande envoyée à \(result.host)")) }
                else { model.actions.failure = ReaderWords.unsubscribeFailure(result) }
            } catch { model.actions.failure = ReaderWords.sentence(error) }
        }
    }

    // MARK: Sheets

    @ViewBuilder private func sheet(_ sheet: ReaderSheet) -> some View {
        switch sheet {
        case .details(let mail): ReaderDetails(mail: mail, talk: talk) { next = $0; self.sheet = nil }
        case .security(let mail): ReaderSecurity(mail: mail)
        case .masked(let address): ReaderMasked(address: address)
        case .source(let mail): ReaderSource(mail: mail)
        case .whole(let mail): ReaderWhole(mail: mail)
        case .export(let urls, let save): ReaderExport(urls: urls, save: save).ignoresSafeArea().presentationDetents(save || width == .regular ? [.large] : [.medium, .large])
        case .move: MoveSheet(targets: talk.targets, from: router.mailbox) { move = $0 }
        case .snooze: SnoozeSheet(until: isAway ? waits : nil) { move = .snooze($0) }
        case .labels:
            let targets = talk.targets
            LabelSheet(targets: targets) { await model.actions.perform($0, on: targets, in: router.mailbox) }
        }
    }
}

/// The original mail, as it came.
private struct ReaderSource: View {
    let mail: ReaderMail
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var text: String?
    @State private var file: URL?
    @State private var cut = false
    @State private var failure: String?

    var body: some View {
        NavigationStack {
            Group {
                if let text { ReaderPlainText(text: cut ? text + "\n\n[…]" : text).ignoresSafeArea(edges: .bottom) }
                else if let failure { ContentUnavailableView("Source indisponible", systemImage: "doc.questionmark", description: Text(verbatim: failure)) }
                else { ProgressView("Téléchargement du message…") }
            }
            .navigationTitle("Source")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if let file { ToolbarItem(placement: .topBarLeading) { ShareLink(item: file) } }
                ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { dismiss() } }
            }
        }
        .task { await load() }
    }

    private func load() async {
        do {
            let path = try await model.engine.rawMessageFile(messageID: mail.id)
            let subject = mail.summary.subject, id = mail.id
            let (url, head, more) = try await Task.detached {
                // The engine's file is the caller's: it moves, under the subject's name.
                let dir = URL.temporaryDirectory.appending(path: "eml/\(id)")
                try? FileManager.default.removeItem(at: dir)
                try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
                let to = dir.appending(path: ReaderText.fileName(subject, fallback: "Message") + ".eml")
                try FileManager.default.moveItem(at: URL(filePath: path), to: to)
                let data = try Data(contentsOf: to, options: .mappedIfSafe)
                // Attachments make a source of megabytes that nobody reads on a phone: the file has them.
                let limit = 512 << 10
                return (to, String(decoding: data.prefix(limit), as: UTF8.self), data.count > limit)
            }.value
            (file, text, cut) = (url, head, more)
        } catch is CancellationError {} catch { failure = ReaderWords.sentence(error) }
    }
}

/// Long monospaced text, which Text lays out too slowly.
private struct ReaderPlainText: UIViewRepresentable {
    let text: String
    func makeUIView(context: Context) -> UITextView {
        let view = UITextView()
        view.isEditable = false
        view.alwaysBounceVertical = true
        view.font = UIFontMetrics(forTextStyle: .footnote).scaledFont(for: .monospacedSystemFont(ofSize: 12, weight: .regular))
        view.adjustsFontForContentSizeCategory = true
        view.textContainerInset = UIEdgeInsets(top: 12, left: 12, bottom: 24, right: 12)
        return view
    }
    func updateUIView(_ view: UITextView, context: Context) { if view.text != text { view.text = text } }
}

/// A body too long for the conversation, alone in a page that scrolls. It has no
/// remote images (core's FullBodyFile).
private struct ReaderWhole: View {
    let mail: ReaderMail
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var scheme
    @State private var html: String?
    @State private var failure: String?

    var body: some View {
        NavigationStack {
            Group {
                if let html { ReaderWholePage(html: html, dark: scheme == .dark).ignoresSafeArea(edges: .bottom) }
                else if let failure { ContentUnavailableView("Message indisponible", systemImage: "envelope.badge.shield.half.filled", description: Text(verbatim: failure)) }
                else { ProgressView("Téléchargement du message…") }
            }
            .navigationTitle("Message entier")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { dismiss() } } }
        }
        .task {
            do {
                let path = try await model.engine.fullBodyFile(messageID: mail.id)
                html = try await Task.detached {
                    defer { try? FileManager.default.removeItem(atPath: path) }
                    return String(decoding: try Data(contentsOf: URL(filePath: path)), as: UTF8.self)
                }.value
            } catch is CancellationError {} catch { failure = ReaderWords.sentence(error) }
        }
    }
}

private struct ReaderWholePage: UIViewRepresentable {
    let html: String
    let dark: Bool

    func makeCoordinator() -> Guard { Guard() }

    func makeUIView(context: Context) -> WKWebView {
        let view = WKWebView(frame: .zero, configuration: ReaderWebView.configuration(images: nil))
        view.navigationDelegate = context.coordinator
        view.allowsLinkPreview = false
        view.isOpaque = false
        view.backgroundColor = .systemBackground
        return view
    }

    func updateUIView(_ view: WKWebView, context: Context) {
        guard context.coordinator.dark != dark else { return }
        context.coordinator.dark = dark
        var page = ReaderHTML.Page()
        page.html = html
        page.dark = dark
        page.css = ReaderScript.css
        view.loadHTMLString(ReaderHTML.document(page), baseURL: nil)
    }

    /// Nothing navigates here either.
    @MainActor
    final class Guard: NSObject, WKNavigationDelegate {
        var dark: Bool?
        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
            decisionHandler(action.request.url?.absoluteString == "about:blank" ? .allow : .cancel)
        }
    }
}
