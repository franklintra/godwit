import GodwitKit
import QuickLook
import SwiftUI
import WebKit

/// A mail that the archive alone has, as the reader shows one. It is read-only:
/// what can be done with it is to answer it and to keep its files.
struct ArchivedMailView: View {
    let hit: Core.ArchiveHit
    @Environment(AppModel.self) private var model
    @State private var reading: ArchivedReading?

    var body: some View {
        Group { if let reading { ArchivedPane(hit: hit, reading: reading) } else { Color.clear } }
            .onAppear { if reading == nil { reading = ArchivedReading(id: hit.id, model: model) } }
    }
}

/// The mail and what was read of it. Nothing of it stays on the device but the
/// files the user opens.
@MainActor @Observable
final class ArchivedReading: ReaderBody {
    let id: Int
    /// Without its HTML, which is in `body`.
    private(set) var mail: Core.ArchivedMail?
    private(set) var files: ReaderFiles?
    private(set) var body: ReaderHTML.Prepared?
    private(set) var revision = 0
    private(set) var allowsImages = false
    private(set) var remoteImages = 0
    private(set) var failedImages: Set<String> = []
    private(set) var trouble: String?
    /// The keys of the user's own addresses.
    private(set) var own: Set<String> = []
    var size: CGSize?
    var lies: [String: String] = [:]

    @ObservationIgnored private(set) lazy var images = ReaderImages(mail: self, engine: model.engine)
    @ObservationIgnored weak var web: WKWebView?
    @ObservationIgnored private var html = ""
    @ObservationIgnored private let model: AppModel

    var text: String { mail?.text ?? "" }
    /// The engine has no such message: the archive puts the inline images in the HTML.
    var messageID: Int? { nil }

    init(id: Int, model: AppModel) { (self.id, self.model) = (id, model) }

    func load() async {
        trouble = nil
        do {
            var read = try await model.engine.getArchivedMail(id: id)
            html = read.html
            read.html = ""
            remoteImages = ReaderHTML.remoteImages(html).count
            // The setting's default is to load them. A trusted sender is one that the mail server vouched for: nobody does here.
            allowsImages = ["", "auto"].contains(model.settings.remoteImages)
            (mail, files) = (read, ReaderFiles(engine: model.engine, archived: read))
            await prepare()
        } catch {
            if !Task.isCancelled { trouble = ArchiveTrouble.text(error) }
        }
    }

    func loadOwn() async { own = await ReaderConversation.ownAddresses(model) }

    /// Shows the remote images, or tries again those that failed.
    func loadImages() async {
        let failed = Array(failedImages)
        if !failed.isEmpty { try? await model.engine.forgetImageFailure(urls: failed) }
        allowsImages = true
        await prepare()
    }

    private func prepare() async {
        let html = html, key = revision + 1, web = allowsImages
        let page = await Task.detached(priority: .userInitiated) { ReaderHTML.prepare(html, key: key, web: web) }.value
        images.reset()
        (body, revision, failedImages, lies) = (page, key, [], [:])
    }

    /// An inline image that the archive did not put in the HTML is not to be had.
    func imageFailed(_ src: String) { if !src.hasPrefix("cid:") { failedImages.insert(src) } }
}

private struct ArchivedPane: View {
    let hit: Core.ArchiveHit
    let reading: ArchivedReading
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @State private var sheet: Sheet?
    /// A mail to write once the details have closed.
    @State private var next: ComposeRequest?
    @State private var doubt: ReaderDoubt?
    @State private var preview: URL?
    @State private var previews: [URL] = []
    @State private var isAnswering = false

    private enum Sheet: Identifiable {
        case details, export([URL], save: Bool)
        var id: String { switch self { case .details: "details"; case .export: "export" } }
    }

    private var sender: String { hit.fromName.isEmpty ? ReaderText.Address(hit.from).shown : hit.fromName }
    /// 0, the default account, when it is no longer here.
    private var account: Int { model.account(address: hit.account)?.id ?? 0 }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                Text(verbatim: hit.subject.isEmpty ? "(Sans objet)" : hit.subject)
                    .font(.title2.bold()).textSelection(.enabled).accessibilityAddTraits(.isHeader)
                    .padding(.horizontal)
                Divider()
                VStack(alignment: .leading, spacing: 12) {
                    header
                    notices
                }
                .padding(.horizontal)
                if let files = reading.files, let mail = reading.mail, !mail.attachments.isEmpty {
                    ReaderAttachments(files: ReaderFiles.infos(mail.attachments), state: files, preview: show, export: export)
                }
                page
            }
            .padding(.top, 8).padding(.bottom, 24)
        }
        // WebKit draws the part of a page in sight, and learns that an outer scroll view moved only when it lays out.
        .onScrollGeometryChange(for: Int.self) { Int($0.contentOffset.y / 100) } action: { _, _ in reading.web?.setNeedsLayout() }
        .navigationTitle("")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar { bar }
        .task { if reading.mail == nil { await reading.load() } }
        .task { await reading.loadOwn() }
        .onDisappear { reading.images.stop() }
        .onChange(of: router.pendingAnswer, initial: true) { answerPending() }
        .onChange(of: reading.mail?.id) { answerPending() }
        .sheet(item: $sheet, onDismiss: closed) { sheet in
            Group {
                switch sheet {
                case .details: details
                case .export(let urls, let save): ReaderExport(urls: urls, save: save).ignoresSafeArea().presentationDetents(save ? [.large] : [.medium, .large])
                }
            }
            .showsFailures()
        }
        .quickLookPreview($preview, in: previews)
        .asksBeforeLink($doubt)
    }

    // MARK: The mail

    private var header: some View {
        HStack(alignment: .top, spacing: 12) {
            ReaderAvatar(name: sender, image: nil)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: sender).font(.headline).lineLimit(2)
                    Spacer(minLength: 4)
                    Text(verbatim: ReaderWords.long(hit.date.date)).font(.footnote).foregroundStyle(.secondary)
                }
                if let mail = reading.mail {
                    Button { sheet = .details } label: {
                        HStack(spacing: 4) {
                            Text(verbatim: recipients(mail)).lineLimit(1)
                            Image(systemName: "chevron.down").imageScale(.small)
                        }
                        .font(.subheadline).foregroundStyle(.secondary)
                        .frame(minHeight: 44, alignment: .top).contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("Affiche les adresses complètes")
                }
            }
        }
    }

    private func recipients(_ mail: Core.ArchivedMail) -> String {
        ReaderText.recipients(to: mail.to, cc: mail.cc, own: reading.own) { address in
            let alias = model.account(address: address.address)?.alias ?? ""
            return alias.isEmpty ? "moi" : alias
        }
    }

    @ViewBuilder private var notices: some View {
        ReaderNotice(icon: "archivebox", color: .secondary) {
            Text("Ce message vient de votre archive. Il n'est pas sur cet \(PairingUI.device).").font(.subheadline)
        }
        if reading.body != nil, reading.remoteImages > 0, !reading.allowsImages {
            images(ReaderWords.count(reading.remoteImages, "image non chargée", "images non chargées"), "photo", "Charger les images")
        } else if !reading.failedImages.isEmpty {
            images(ReaderWords.count(reading.failedImages.count, "image n'a pas pu être chargée", "images n'ont pas pu être chargées"), "photo.badge.exclamationmark", "Réessayer")
        }
    }

    private func images(_ text: String, _ icon: String, _ button: LocalizedStringKey) -> some View {
        ReaderNotice(icon: icon, color: .secondary) {
            VStack(alignment: .leading, spacing: 0) {
                Text(verbatim: text).font(.subheadline)
                Button(button) { Task { await reading.loadImages() } }.font(.subheadline).frame(minHeight: 44)
            }
        }
    }

    @ViewBuilder private var page: some View {
        if let body = reading.body {
            ReaderBodyView(mail: reading, content: body, open: open)
        } else if let trouble = reading.trouble {
            ReaderNotice(icon: "exclamationmark.triangle", color: .orange) {
                VStack(alignment: .leading, spacing: 0) {
                    Text(verbatim: trouble).font(.subheadline)
                    Button("Réessayer") { Task { await reading.load() } }.font(.subheadline).frame(minHeight: 44)
                }
            }
            .padding(.horizontal)
        } else {
            ProgressView("Lecture dans l'archive…").frame(maxWidth: .infinity, minHeight: 120)
        }
    }

    private var details: some View {
        NavigationStack {
            List {
                ReaderAddresses(title: "De", headers: [hit.from], name: hit.fromName, write: write)
                ReaderAddresses(title: "À", headers: reading.mail?.to ?? [], write: write)
                ReaderAddresses(title: "Cc", headers: reading.mail?.cc ?? [], write: write)
                Section {
                    LabeledContent("Date") { Text(verbatim: ReaderWords.full(hit.date.date)) }
                    if !hit.account.isEmpty { LabeledContent("Compte") { Text(verbatim: hit.account) } }
                }
            }
            .navigationTitle("Détails")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { sheet = nil } } }
        }
        .presentationDetents([.medium, .large])
    }

    // MARK: Bar

    @ToolbarContentBuilder private var bar: some ToolbarContent {
        // Where the reader has them, without what files or marks mail.
        let place: ToolbarItemPlacement = width == .compact ? .bottomBar : .topBarTrailing
        if width == .compact { ToolbarSpacer(.flexible, placement: .bottomBar) }
        ToolbarItemGroup(placement: place) {
            Menu("Répondre", systemImage: "arrowshape.turn.up.left") {
                Button("Répondre", systemImage: "arrowshape.turn.up.left") { answer(.reply) }
                if let mail = reading.mail, ReaderText.replyAllDiffers(from: mail.from, replyTo: "", to: mail.to, cc: mail.cc, own: reading.own) {
                    Button("Répondre à tous", systemImage: "arrowshape.turn.up.left.2") { answer(.replyAll) }
                }
                Button("Transférer", systemImage: "arrowshape.turn.up.right") { answer(.forward) }
            }
            .disabled(reading.mail == nil || isAnswering)
            Button("Nouveau message", systemImage: "square.and.pencil") { router.sheet = .compose(.new(accountID: account)) }
        }
    }

    // MARK: Actions

    private func answerPending() {
        guard let how = router.pendingAnswer, reading.mail != nil else { return }
        router.pendingAnswer = nil
        answer(how)
    }

    private func answer(_ how: Router.Answer) {
        guard !isAnswering else { return }
        isAnswering = true
        let mode = switch how { case .reply: "reply"; case .replyAll: "reply_all"; case .forward: "forward" }
        Task {
            defer { isAnswering = false }
            do {
                // A forward takes the files along: it can last.
                let draft = try await model.engine.answerArchived(id: hit.id, mode: mode)
                var request = ComposeRequest(start: .draft(draft.id))
                request.isFresh = true
                router.sheet = .compose(request)
            } catch { fail(error) }
        }
    }

    private func write(_ header: String) {
        next = .new(accountID: account)
        next?.to = [header]
        sheet = nil
    }

    private func closed() {
        if let next { router.sheet = .compose(next) }
        next = nil
    }

    private func open(_ url: URL) {
        switch url.scheme?.lowercased() {
        case "mailto": router.sheet = .compose(.init(start: .mailto(url)))
        case "http", "https":
            if let shown = reading.lies[url.absoluteString] { doubt = ReaderDoubt(url: url, shown: shown) } else { UIApplication.shared.open(url) }
        // As the reader: only iOS makes these.
        case "tel", "x-apple-data-detectors": UIApplication.shared.open(url)
        default: break
        }
    }

    private func show(_ file: Core.AttachmentInfo) {
        fetch([file]) { urls in
            previews = urls
            preview = urls.first
        }
    }

    private func export(_ list: [Core.AttachmentInfo], _ save: Bool) { fetch(list) { sheet = .export($0, save: save) } }

    private func fetch(_ list: [Core.AttachmentInfo], then: @escaping ([URL]) -> Void) {
        guard let files = reading.files else { return }
        Task {
            do { then(try await files.copies(of: list)) } catch { fail(error) }
        }
    }

    private func fail(_ error: any Error) {
        let text = ArchiveTrouble.text(error)
        if !text.isEmpty { model.actions.failure = text }
    }
}
