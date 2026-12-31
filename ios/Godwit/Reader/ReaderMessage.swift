import GodwitKit
import SwiftUI

/// What a mail on screen asks of the conversation's view.
struct ReaderActions {
    var answer: (Router.Answer, ReaderMail) -> Void
    var openLink: (URL, ReaderMail?) -> Void
    var show: (ReaderSheet) -> Void
    var preview: (Core.AttachmentInfo) -> Void
    var export: ([Core.AttachmentInfo], Bool) -> Void
    var unsubscribe: (ReaderMail) -> Void
}

/// A folded mail: one line.
struct ReaderFolded: View {
    let mail: ReaderMail
    let talk: ReaderConversation

    var body: some View {
        Button { withAnimation(.snappy) { talk.toggle(mail) } } label: {
            HStack(spacing: 12) {
                ReaderAvatar(name: mail.senderName, image: talk.avatar(of: mail))
                VStack(alignment: .leading, spacing: 2) {
                    HStack(alignment: .firstTextBaseline) {
                        Text(verbatim: mail.senderName).font(.headline).lineLimit(1)
                        ReaderBadge(mail: mail)
                        Spacer(minLength: 8)
                        Text(verbatim: ReaderWords.short(mail.summary.sentAt.date)).font(.subheadline).foregroundStyle(.secondary)
                    }
                    Text(verbatim: mail.summary.snippet).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            .padding(.horizontal).padding(.vertical, 10)
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityHint("Affiche le message")
    }
}

/// The verdict on the sender, as an icon by the name.
struct ReaderBadge: View {
    let mail: ReaderMail
    @Environment(AppModel.self) private var model

    var body: some View {
        if let verdict = ReaderVerdict(mail.security, settings: model.settings) {
            Image(systemName: verdict.icon).font(.footnote).foregroundStyle(verdict.color).accessibilityLabel(verdict.title)
        }
    }
}

/// An open mail: its header, what the user should know, its files, its body.
struct ReaderMessage: View {
    let mail: ReaderMail
    let talk: ReaderConversation
    let files: ReaderFiles
    let actions: ReaderActions
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.self) private var environment
    /// The body text style's size at the user's text size.
    @ScaledMetric(relativeTo: .body) private var textSize = 17.0

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 12) {
                header
                notices
            }
            .padding(.horizontal)
            if let attachments = mail.message?.attachments, !attachments.isEmpty {
                ReaderAttachments(files: attachments, state: files, preview: actions.preview, export: actions.export)
            }
            page
            rest.padding(.horizontal)
        }
        .padding(.vertical, 12)
    }

    // MARK: Header

    private var header: some View {
        HStack(alignment: .top, spacing: 12) {
            Button { actions.show(.details(mail)) } label: { ReaderAvatar(name: mail.senderName, image: talk.avatar(of: mail)) }
                .buttonStyle(.plain)
                .accessibilityLabel("Détails de l'expéditeur")
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(verbatim: mail.senderName).font(.headline).lineLimit(2)
                    if ReaderVerdict(mail.security, settings: model.settings) != nil {
                        Button { actions.show(.security(mail)) } label: { ReaderBadge(mail: mail) }.buttonStyle(.plain)
                    }
                    if talk.isBlocked(mail) {
                        Text("Bloqué").font(.caption).padding(.horizontal, 6).padding(.vertical, 2).background(.fill.tertiary, in: .capsule)
                    }
                    Spacer(minLength: 4)
                    Text(verbatim: ReaderWords.long(mail.summary.sentAt.date)).font(.footnote).foregroundStyle(.secondary)
                }
                Button { actions.show(.details(mail)) } label: {
                    HStack(spacing: 4) {
                        Text(verbatim: recipients).lineLimit(1)
                        Image(systemName: "chevron.down").imageScale(.small)
                    }
                    .font(.subheadline).foregroundStyle(.secondary)
                    .frame(minHeight: 28).contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityHint("Affiche les adresses complètes")
                via
            }
            Menu { ReaderMailMenu(mail: mail, talk: talk, actions: actions) } label: {
                Image(systemName: "ellipsis").frame(width: 32, height: 44).contentShape(.rect)
            }
            .tint(.secondary)
            .accessibilityLabel("Actions sur ce message")
        }
        .contentShape(.rect)
        .onTapGesture { if talk.mails.count > 1 { withAnimation(.snappy) { talk.toggle(mail) } } }
    }

    private var recipients: String {
        ReaderText.recipients(to: mail.summary.to, cc: mail.summary.cc, own: talk.own) { address in
            // An account goes by its sidebar name, when it has one.
            let alias = model.accounts.first { $0.email.lowercased() == address.key }?.alias ?? ""
            return alias.isEmpty ? "moi" : alias
        }
    }

    /// The masked address it came through.
    @ViewBuilder private var via: some View {
        if let via = mail.summary.via {
            if via.alias.isEmpty {
                if via.relay == "apple" { Label("via Apple", systemImage: "eyeglasses").font(.footnote).foregroundStyle(.secondary) }
            } else {
                Button { actions.show(.masked(via.alias)) } label: {
                    Label { Text(verbatim: "reçu sur \(via.alias)").lineLimit(1).truncationMode(.middle) } icon: { Image(systemName: "eyeglasses") }
                        .font(.footnote).frame(minHeight: 32).contentShape(.rect)
                }
                .accessibilityHint("Affiche l'adresse masquée")
            }
        }
    }

    // MARK: Notices

    @ViewBuilder private var notices: some View {
        if let verdict = ReaderVerdict(mail.security, settings: model.settings), verdict.warns {
            Button { actions.show(.security(mail)) } label: {
                ReaderNotice(icon: verdict.icon, color: verdict.color) {
                    VStack(alignment: .leading) {
                        Text(verbatim: verdict.title).font(.subheadline.weight(.semibold))
                        Text(verbatim: verdict.detail).font(.footnote).foregroundStyle(.secondary)
                    }
                }
            }
            .buttonStyle(.plain)
        }
        if talk.isIn("drafts", mail) {
            ReaderNotice(icon: "square.and.pencil", color: .accentColor) {
                Text("Brouillon sur le serveur").font(.subheadline)
                Spacer()
                Button("Modifier") { editDraft() }.font(.subheadline)
            }
        }
        ForEach(model.codes.filter { $0.messageID == mail.id }, id: \.self) { ReaderCode(code: $0, openLink: { actions.openLink($0, nil) }) }
        if mail.hasBlockedImages {
            ReaderNotice(icon: "photo", color: .secondary) {
                VStack(alignment: .leading, spacing: 0) {
                    Text(verbatim: ReaderWords.count(mail.message?.remoteImagesBlocked ?? 0, "image non chargée", "images non chargées")).font(.subheadline)
                    ViewThatFits(in: .horizontal) {
                        HStack(spacing: 20) { imageButtons }
                        VStack(alignment: .leading, spacing: 0) { imageButtons }
                    }
                    .font(.subheadline)
                }
                Spacer(minLength: 0)
                if mail.isLoading { ProgressView() }
            }
        } else if !mail.failedImages.isEmpty {
            ReaderNotice(icon: "photo.badge.exclamationmark", color: .secondary) {
                Text(verbatim: ReaderWords.count(mail.failedImages.count, "image n'a pas pu être chargée", "images n'ont pas pu être chargées")).font(.subheadline)
                Spacer()
                Button("Réessayer") { mail.retryImages() }.font(.subheadline)
            }
        }
    }

    @ViewBuilder private var imageButtons: some View {
        Button("Charger les images") { mail.loadImages() }.frame(minHeight: 44)
        // Core never trusts Junk, and « demander » ignores trust.
        if mail.message?.inJunk == false, model.settings.remoteImages != "ask", !mail.sender.address.isEmpty {
            Button("Toujours pour cet expéditeur") { Task { await talk.trust(mail) } }.frame(minHeight: 44)
        }
    }

    private func editDraft() {
        Task {
            do { router.sheet = .compose(.init(start: .draft(try await model.engine.openServerDraft(messageID: mail.id)))) } catch { model.actions.failure = ReaderWords.sentence(error) }
        }
    }

    // MARK: Body

    @ViewBuilder private var page: some View {
        if let body = mail.body {
            ReaderWebView(mail: mail, page: document(body), revision: mail.revision, size: mail.size) { actions.openLink($0, mail) }
                .opacity(mail.size == nil ? 0 : 1)
                .overlay { if mail.size == nil { ProgressView() } }
        } else if let failure = mail.failure {
            ReaderNotice(icon: "exclamationmark.triangle", color: .orange) {
                Text(verbatim: failure).font(.subheadline)
                Spacer()
                Button("Réessayer") { mail.load() }.font(.subheadline)
            }
            .padding(.horizontal)
        } else {
            ProgressView().frame(maxWidth: .infinity, minHeight: 120)
        }
    }

    private func document(_ body: ReaderHTML.Prepared) -> ReaderHTML.Page {
        var p = ReaderHTML.Page()
        p.html = body.html
        p.text = mail.message?.text ?? ""
        p.dark = environment.colorScheme == .dark
        if p.dark {
            // As they are here: iPadOS lightens a window beside another.
            p.night.background = css(.systemBackground)
            p.night.text = css(.label)
            p.night.surface = css(.secondarySystemBackground)
        }
        p.foldsQuotes = model.settings.collapseQuotes
        p.textSize = textSize
        p.css = ReaderScript.css
        return p
    }

    private func css(_ color: UIColor) -> String {
        let c = Color(uiColor: color).resolve(in: environment)
        func hex(_ v: Float) -> String { String(format: "%02x", Int((min(max(v, 0), 1) * 255).rounded())) }
        return "#" + hex(c.red) + hex(c.green) + hex(c.blue)
    }

    @ViewBuilder private var rest: some View {
        switch mail.rest {
        case .none: EmptyView()
        case .loading: HStack { ProgressView(); Text("Chargement de la suite du message…").font(.footnote).foregroundStyle(.secondary) }
        case .failed:
            HStack {
                Text("Ce message n'a pas pu être chargé en entier.").font(.footnote).foregroundStyle(.secondary)
                Button("Réessayer") { mail.loadRest() }.font(.footnote)
            }
        case .tooLong:
            VStack(alignment: .leading, spacing: 0) {
                Text("Ce message est très long : seul le début est affiché.").font(.footnote).foregroundStyle(.secondary)
                Button("Afficher en entier") { actions.show(.whole(mail)) }.font(.footnote).frame(minHeight: 44)
            }
        }
    }
}

/// A line the user should see before the body.
struct ReaderNotice<Content: View>: View {
    let icon: String
    let color: Color
    @ViewBuilder let content: Content

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: icon).foregroundStyle(color).accessibilityHidden(true)
            content
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(.fill.quaternary, in: .rect(cornerRadius: 14))
    }
}

/// The code to sign in with, or the link that does it.
private struct ReaderCode: View {
    let code: Core.SignInCode
    let openLink: (URL) -> Void
    @State private var copied = false

    private var title: String {
        switch code.linkKind {
        case "confirm": "Lien de confirmation"
        case "reset": "Lien de réinitialisation du mot de passe"
        default: "Lien de connexion"
        }
    }

    var body: some View {
        ReaderNotice(icon: "key.fill", color: .accentColor) {
            if code.code.isEmpty {
                Text(verbatim: title).font(.subheadline)
                Spacer()
                if let url = URL(string: code.link) { Button("Ouvrir") { openLink(url) }.buttonStyle(.borderedProminent) }
            } else {
                VStack(alignment: .leading) {
                    Text("Code de connexion").font(.footnote).foregroundStyle(.secondary)
                    Text(verbatim: code.code).font(.title2.monospaced().weight(.semibold)).textSelection(.enabled)
                }
                Spacer()
                Button(copied ? "Copié" : "Copier", systemImage: copied ? "checkmark" : "doc.on.doc") {
                    UIPasteboard.general.string = code.code
                    copied = true
                }
                .buttonStyle(.borderedProminent)
                .sensoryFeedback(.success, trigger: copied)
            }
        }
    }
}

/// What can be done with one mail, from its header and from the bar.
struct ReaderMailMenu: View {
    let mail: ReaderMail
    let talk: ReaderConversation
    let actions: ReaderActions
    @Environment(AppModel.self) private var model

    var body: some View {
        if talk.canReply(to: mail) {
            Section {
                Button("Répondre", systemImage: "arrowshape.turn.up.left") { actions.answer(.reply, mail) }
                if talk.replyAllDiffers(mail) { Button("Répondre à tous", systemImage: "arrowshape.turn.up.left.2") { actions.answer(.replyAll, mail) } }
                Button("Transférer", systemImage: "arrowshape.turn.up.right") { actions.answer(.forward, mail) }
            }
        }
        Section {
            if !mail.unsubscribe.method.isEmpty {
                Button("Se désabonner…", systemImage: "envelope.badge.shield.half.filled") { actions.unsubscribe(mail) }.disabled(mail.isUnsubscribing)
            }
            if talk.isBlocked(mail) {
                Button("Débloquer l'expéditeur", systemImage: "person.crop.circle.badge.checkmark") { block(false) }
            } else {
                Button("Bloquer l'expéditeur", systemImage: "hand.raised", role: .destructive) { block(true) }
            }
            Button("Évaluation de sécurité…", systemImage: "checkmark.shield") { actions.show(.security(mail)) }
        }
        Section {
            Button("Imprimer", systemImage: "printer") { Task { await ReaderPaper.print(mail) } }.disabled(mail.body == nil)
            Button("Partager en PDF", systemImage: "doc.richtext") { pdf() }.disabled(mail.body == nil)
            Button("Afficher la source", systemImage: "chevron.left.forwardslash.chevron.right") { actions.show(.source(mail)) }
        }
    }

    private func pdf() {
        Task {
            do { actions.show(.export([try await ReaderPaper.pdf(mail)], save: false)) } catch { model.actions.failure = "Le PDF n'a pas pu être créé. Réessayez." }
        }
    }

    private func block(_ on: Bool) {
        let from = mail.summary.from, engine = model.engine, actions = model.actions, talk = talk
        Task {
            do {
                if on { try await engine.blockSender(from: from) } else { try await engine.unblockSender(addr: from) }
                await talk.loadBlocked()
                actions.show(.init(text: on ? "Expéditeur bloqué" : "Expéditeur débloqué") {
                    if on { try? await engine.unblockSender(addr: from) } else { try? await engine.blockSender(from: from) }
                    await talk.loadBlocked()
                })
            } catch { actions.failure = ReaderWords.sentence(error) }
        }
    }
}
