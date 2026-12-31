import GodwitKit
import QuickLook
import SafariServices
import SwiftUI
import WebKit

/// A conversation, as Apple Mail shows one: the subject, then each mail, the
/// newest open and in sight.
struct ReaderView: View {
    let threadID: Int
    @Environment(AppModel.self) private var model
    @State private var talk: ReaderConversation?

    var body: some View {
        Group {
            if let talk { ReaderPane(talk: talk, files: ReaderFiles(engine: model.engine)) } else { Color.clear }
        }
        .onAppear { if talk == nil { talk = ReaderConversation(id: threadID, model: model) } }
    }
}

enum ReaderSheet: Identifiable {
    case details(ReaderMail), security(ReaderMail), masked(String), source(ReaderMail), whole(ReaderMail)
    case export([URL], save: Bool)
    case move, labels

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
        }
    }
}

private struct ReaderPane: View {
    let talk: ReaderConversation
    @State var files: ReaderFiles
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.scenePhase) private var phase

    @State private var sheet: ReaderSheet?
    /// A mail to write once the sheet that asked for it has closed.
    @State private var next: ComposeRequest?
    @State private var web: Page?
    @State private var doubt: Doubt?
    @State private var leaving: ReaderMail?
    @State private var purging = false
    @State private var preview: URL?
    @State private var previews: [URL] = []
    /// The mail in sight as the conversation opened, until the user scrolls.
    @State private var followed: Int?
    @State private var moved = false
    @State private var onScreen = false

    private struct Page: Identifiable { let url: URL; var id: URL { url } }
    /// A link to ask about before it opens.
    private struct Doubt { let url: URL; let shown: String? }

    private var actions: ReaderActions {
        ReaderActions(answer: answer, openLink: openLink, show: { sheet = $0 }, preview: show, export: export, unsubscribe: { leaving = $0 })
    }

    var body: some View {
        content
            .navigationTitle("")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { bar }
            .task(id: model.changes) { await talk.load() }
            .task { await talk.loadPeople() }
            .onAppear { onScreen = true }
            .onDisappear { onScreen = false }
            .onChange(of: onScreen && phase == .active, initial: true) { _, now in talk.visible = now }
            .onChange(of: router.pendingAnswer, initial: true) { answerPending() }
            .onChange(of: talk.thread?.id) { answerPending() }
            .onChange(of: model.settings.remoteImages) { talk.reload() }
            .sheet(item: $sheet, onDismiss: { if let next { router.sheet = .compose(next) }; next = nil }) { sheet($0) }
            .fullScreenCover(item: $web) { ReaderSafari(url: $0.url).ignoresSafeArea() }
            .quickLookPreview($preview, in: previews)
            .alert("Ouvrir ce lien ?", isPresented: Binding { doubt != nil } set: { if !$0 { doubt = nil } }, presenting: doubt) { doubt in
                Button("Annuler", role: .cancel) {}
                Button("Copier le lien") { UIPasteboard.general.string = doubt.url.absoluteString }
                Button("Ouvrir", role: .destructive) { web = Page(url: doubt.url) }
            } message: { doubt in
                let host = doubt.url.host(percentEncoded: true) ?? ""
                Text(verbatim: (doubt.shown.map { "Le texte du lien indique \($0), mais il ouvre \(host)." } ?? "L'expéditeur de ce message est suspect. Le lien ouvre \(host).") + "\n\n\(doubt.url.absoluteString.prefix(300))")
            }
            .alert("Se désabonner ?", isPresented: Binding { leaving != nil } set: { if !$0 { leaving = nil } }, presenting: leaving) { mail in
                Button("Annuler", role: .cancel) {}
                Button(mail.unsubscribe.method == "one_click" ? "Se désabonner" : "Continuer") { unsubscribe(mail) }
            } message: { Text(verbatim: unsubscribeText($0.unsubscribe)) }
            .confirmationDialog("Supprimer définitivement ?", isPresented: $purging, titleVisibility: .visible) {
                Button("Supprimer définitivement", role: .destructive) { purge() }
            } message: { Text("Les messages de cette conversation seront supprimés du serveur.") }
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
                        mails
                    }
                    .padding(.bottom, 24)
                }
                .onScrollPhaseChange { _, now in if now == .interacting { moved = true } }
                .onScrollGeometryChange(for: Int.self) { Int($0.contentOffset.y / 100) } action: { _, _ in talk.scrolled() }
                // The newest grows as it is read: it stays at the top until the user scrolls.
                .onChange(of: talk.mails.last?.size, initial: true) {
                    guard !moved, let newest = talk.mails.last?.id else { return }
                    if followed == nil { followed = newest }
                    if followed == newest, talk.mails.count > 1 { proxy.scrollTo(newest, anchor: .top) }
                }
            }
        }
    }

    private var heading: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(verbatim: talk.thread?.subject.isEmpty == false ? talk.thread!.subject : "(Sans objet)")
                .font(.title2.bold()).textSelection(.enabled).accessibilityAddTraits(.isHeader)
            let labels = talk.labels.compactMap { l in model.labels.first { $0.id == l.labelID } }
            if !labels.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) { ForEach(labels, id: \.id) { ReaderLabel(label: $0) } }
                }
                .onTapGesture { sheet = .labels }
                .accessibilityAction(named: "Modifier les étiquettes") { sheet = .labels }
            }
            // A reply one of the user's programs left for this conversation.
            if let draft = talk.thread?.drafts.last {
                ReaderNotice(icon: "square.and.pencil", color: .accentColor) {
                    Text("Un programme a rédigé une réponse.").font(.subheadline)
                    Spacer()
                    Button("Voir") { router.sheet = .compose(.init(start: .draft(draft.id))) }.font(.subheadline)
                }
            }
        }
        .padding(.horizontal).padding(.vertical, 8)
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
        if let at = router.listed.firstIndex(of: talk.id) {
            ToolbarItemGroup(placement: .topBarTrailing) {
                Button("Conversation précédente", systemImage: "chevron.up") { router.thread = router.listed[at - 1] }.disabled(at == 0)
                Button("Conversation suivante", systemImage: "chevron.down") { router.thread = router.listed[at + 1] }.disabled(at + 1 >= router.listed.count)
            }
        }
        ToolbarItem(placement: .topBarTrailing) {
            Menu("Plus d'actions", systemImage: "ellipsis") { menu }.disabled(talk.mails.isEmpty)
        }
        ToolbarItemGroup(placement: place) {
            Group {
                Button("Supprimer", systemImage: "trash") { trash() }
                if talk.isInInbox || inboxable.isEmpty {
                    Button("Archiver", systemImage: "archivebox") { leave { await $0.archive([talk.id]) } }
                } else {
                    Button("Déplacer dans la boîte de réception", systemImage: "tray.and.arrow.down") { toInbox() }
                }
                Button("Déplacer", systemImage: "folder") { sheet = .move }
            }
            .disabled(talk.mails.isEmpty)
        }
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
                let read = !talk.isSeen
                Task { await model.actions.setRead(read, [talk.id]) }
            }
            Button(talk.isStarred ? "Retirer le suivi" : "Suivre", systemImage: talk.isStarred ? "star.slash" : "star") {
                let on = !talk.isStarred
                Task { await model.actions.setStarred(on, [talk.id]) }
            }
            Button("Étiquettes", systemImage: "tag") { sheet = .labels }
        }
        if talk.isInJunk {
            Button("Ce n'est pas indésirable", systemImage: "tray.and.arrow.down") { toInbox() }
        } else {
            Button("Déplacer dans les indésirables", systemImage: "xmark.bin") { leave { await $0.junk([talk.id]) } }
        }
        if let mail = talk.unsubscribable, mail !== talk.target {
            Button("Se désabonner…", systemImage: "envelope.badge.shield.half.filled") { leaving = mail }.disabled(mail.isUnsubscribing)
        }
        if let mail = talk.target { ReaderMailMenu(mail: mail, talk: talk, actions: actions) }
    }

    // MARK: Actions

    /// Goes back to the list, then acts: its undo shows there.
    private func leave(_ act: @escaping (MailActions) async -> Void) {
        let actions = model.actions
        router.thread = nil
        if width == .compact { router.compactColumn = .content }
        Task { await act(actions) }
    }

    private func trash() {
        // Delete in the Trash is for good: it asks.
        if talk.isInTrash { purging = true } else { leave { await $0.trash([talk.id]) } }
    }

    private func purge() {
        let ids = talk.mails.map(\.id), engine = model.engine
        leave { actions in
            do {
                try await engine.deleteForever(ids: ids)
                // The engine waits ten seconds before it tells the server.
                actions.show(.init(text: "Supprimé définitivement") {
                    do { _ = try await engine.undoPurge(ids: ids) } catch { actions.failure = "Trop tard : les messages sont déjà supprimés définitivement." }
                })
            } catch { actions.failure = ReaderWords.sentence(error) }
        }
    }

    /// What the user sent stays in Sent when a conversation moves.
    private var inboxable: [Int] { talk.mails.filter { !talk.isIn("sent", $0) && !talk.isIn("inbox", $0) && !talk.isIn("drafts", $0) }.map(\.id) }

    private func toInbox() {
        let ids = inboxable, engine = model.engine
        leave { actions in
            do {
                try await engine.moveToRole(ids: ids, role: "inbox")
                actions.show(.init(text: "Déplacé dans la boîte de réception"))
            } catch { actions.failure = ReaderWords.sentence(error) }
        }
    }

    private func answer(_ how: Router.Answer) {
        // A forward takes the newest mail; a reply, the one the thread waits an answer to.
        if let mail = how == .forward ? talk.mails.last : talk.replyTarget { answer(how, mail) }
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
            if shown != nil || suspect { doubt = Doubt(url: url, shown: shown) } else { web = Page(url: url) }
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
        case .export(let urls, let save): ReaderExport(urls: urls, save: save).ignoresSafeArea().presentationDetents(save ? [.large] : [.medium, .large])
        case .move: MoveSheet(threadIDs: [talk.id])
        case .labels: LabelSheet(threadIDs: [talk.id])
        }
    }
}

/// A label on the conversation, in its colour.
private struct ReaderLabel: View {
    let label: Core.Label

    // internal/theme LabelNames, on the system's colours.
    private var color: Color {
        switch label.color {
        case "red": .red
        case "orange", "amber": .orange
        case "yellow": .yellow
        case "lime", "green", "emerald": .green
        case "teal": .teal
        case "cyan", "sky": .cyan
        case "blue": .blue
        case "indigo": .indigo
        case "violet": .purple
        case "fuchsia", "pink": .pink
        default: .gray
        }
    }

    var body: some View {
        Text(verbatim: label.name).font(.caption.weight(.medium))
            .padding(.horizontal, 10).padding(.vertical, 5)
            .background(color.opacity(0.18), in: .capsule)
    }
}

/// Safari inside the app.
private struct ReaderSafari: UIViewControllerRepresentable {
    let url: URL
    func makeUIViewController(context: Context) -> SFSafariViewController { SFSafariViewController(url: url) }
    func updateUIViewController(_ controller: SFSafariViewController, context: Context) {}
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
