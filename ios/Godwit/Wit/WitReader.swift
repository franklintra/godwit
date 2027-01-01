import GodwitKit
import SwiftUI

/// Wit's button in the reader: a tap opens the conversation about the mail; a
/// long press has what Wit can do with the mail in its place.
struct WitReaderButton: View {
    let talk: ReaderConversation
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width

    var body: some View {
        Group {
            if Wit.shared.isReady { Menu { WitReaderActions(talk: talk) } label: { label } primaryAction: { open() } } else { Button(action: open) { label } }
        }
        .disabled(talk.mails.isEmpty)
    }

    private var label: some View { Label("Demander à Wit", systemImage: "sparkles") }

    private func open() {
        if router.showsWit, width == .regular { router.showsWit = false } else { Wit.shared.openPanel(router, wide: width == .regular) }
    }
}

/// « Résumer », « Traduire » and « Proposer des réponses »: nothing of it runs without this tap.
struct WitReaderActions: View {
    let talk: ReaderConversation

    var body: some View {
        if Wit.shared.isReady, let mail = talk.focus {
            let wit = talk.wit, languages = WitLanguages.choices
            Section("Wit") {
                Button("Résumer", systemImage: "text.append") { wit.summarise(talk.summarised) }
                if wit.texts(of: mail.id) != nil { Button("Afficher l'original", systemImage: "translate") { wit.showOriginal(mail.id) } }
                Menu("Traduire", systemImage: "translate") {
                    ForEach(languages, id: \.self) { tag in
                        Button(WitLanguages.name(tag).localizedCapitalized) { wit.translate(mail.id, to: tag) }
                        if tag == languages.first { Divider() }
                    }
                }
                if let target = talk.replyTarget, talk.canReply(to: target), !talk.isOwn {
                    Button("Proposer des réponses", systemImage: "arrowshape.turn.up.left.2") { wit.suggest(to: target.id) }
                }
            }
        }
    }
}

extension ReaderConversation {
    /// The mails a summary is of: those that the reader's actions are for, the oldest first.
    var summarised: [Int] { acted.map(\.id) }
}

extension View {
    /// Tells Wit what the reader shows, and does what the user lets it do as mail opens.
    func witReads(_ talk: ReaderConversation) -> some View { modifier(WitReads(talk: talk)) }
}

private struct WitReads: ViewModifier {
    let talk: ReaderConversation
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    func body(content: Content) -> some View {
        content
            .onChange(of: talk.focus?.id, initial: true) { Wit.shared.reads(talk.focus.map { .init(thread: talk.id, mail: Core.Citation($0.summary)) }, router) }
            .onDisappear { if router.reads?.thread == talk.id { Wit.shared.reads(nil, router) } }
            .task(id: talk.summarised) {
                guard Wit.shared.isReady, !talk.acted.isEmpty, !talk.isOwn else { return }
                if model.settings.summaryMode == "open" || model.settings.summaryMode == "arrive" { talk.wit.summarise(talk.summarised, isAsked: false) }
                if model.settings.quickReplies, let target = talk.replyTarget, talk.canReply(to: target) { talk.wit.suggest(to: target.id, isAsked: false) }
            }
    }
}

/// The summary under the subject.
struct WitSummary: View {
    let talk: ReaderConversation
    /// Shows a mail of the conversation.
    let reveal: (Int) -> Void
    private var wit: WitReading { talk.wit }

    var body: some View {
        if wit.summaryPhase != .none, !wit.hidesSummary {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 6) {
                    Label("Résumé de Wit", systemImage: "sparkles").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                    if wit.summaryPhase == .running { ProgressView().controlSize(.mini) }
                    Spacer(minLength: 4)
                    Button("Masquer le résumé", systemImage: "xmark") { withAnimation(.snappy) { wit.hidesSummary = true } }
                        .labelStyle(.iconOnly).font(.footnote.weight(.semibold)).foregroundStyle(.secondary).buttonStyle(.plain).frame(width: 44, height: 44, alignment: .trailing).contentShape(.rect).padding(.vertical, -8)
                }
                content
                if wit.summaryPhase == .done, wit.summarised != talk.summarised {
                    Button("Un message est arrivé depuis : actualiser", systemImage: "arrow.clockwise") { wit.summarise(talk.summarised) }.font(.footnote).frame(minHeight: 44)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.leading, 14).padding(.trailing, 8).padding(.vertical, 10)
            .background(.fill.quaternary, in: .rect(cornerRadius: 18))
            .contextMenu { if wit.summaryPhase == .done { Button("Copier le résumé", systemImage: "doc.on.doc") { UIPasteboard.general.string = wit.summary.plain } } }
            .witLinks { n in if talk.mails.indices.contains(n - 1) { reveal(talk.mails[n - 1].id) } }
        }
    }

    @ViewBuilder private var content: some View {
        if case .failed(let why) = wit.summaryPhase {
            Text(verbatim: why).font(.subheadline)
            Button("Réessayer") { wit.summarise(talk.summarised) }.font(.subheadline).frame(minHeight: 44)
        } else if let digest = wit.digest {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(digest.steps.indices, id: \.self) { i in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(verbatim: "•").foregroundStyle(.secondary)
                        Text(WitBlockView.inline(digest.steps[i])).fixedSize(horizontal: false, vertical: true)
                    }
                }
                if !digest.todo.isEmpty {
                    Label { Text(WitBlockView.inline(digest.todo)).fontWeight(.medium).fixedSize(horizontal: false, vertical: true) } icon: { Image(systemName: "checklist").foregroundStyle(.tint) }
                        .accessibilityLabel(Text(verbatim: "À faire : \(digest.todo.map(\.text).joined())"))
                }
            }
            .font(.subheadline)
        // A conversation's comes in the engine's own form: it shows once it is whole.
        } else if wit.summarised.count > 1, wit.summaryPhase == .running {
            Text("Lecture de \(wit.summarised.count) messages…").font(.subheadline).foregroundStyle(.secondary)
        } else { WitTextView(text: wit.summary).font(.subheadline) }
    }
}

/// Above a body that shows in another language, is about to, or is in one that the user does not read.
struct WitTranslationLine: View {
    let mail: ReaderMail
    let wit: WitReading
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width

    /// What the language and its offer depend on. The rest of a long mail can tell what its start did not.
    private struct Asked: Hashable { var body: Int; var mode, to, reading, ui: String; var read: [String] }
    private var asked: Asked {
        let st = model.settings
        return .init(body: mail.revision, mode: st.translateMode, to: st.translateTo, reading: st.readingLanguage, ui: st.uiLanguage, read: st.noTranslate)
    }

    var body: some View {
        // The task stays while the line has nothing to show.
        VStack(spacing: 0) { line }
            .task(id: asked) { if asked.body > 0 { await wit.identify(mail.id) } }
    }

    @ViewBuilder private var line: some View {
        if let t = wit.translations[mail.id] {
            let name = WitLanguages.name(t.language)
            ReaderNotice(icon: "translate", color: .secondary) {
                switch t.phase {
                case .running, .none:
                    Text(verbatim: "Traduction en \(name)…").font(.subheadline)
                    Spacer(minLength: 4)
                    ProgressView()
                case .failed(let why):
                    VStack(alignment: .leading, spacing: 0) {
                        Text(verbatim: why).font(.subheadline)
                        HStack(spacing: 20) { Button("Réessayer") { wit.translate(mail.id, to: t.language) }; Button("Fermer") { wit.showOriginal(mail.id) } }.font(.subheadline).frame(minHeight: 44)
                    }
                case .done where t.texts.isEmpty:
                    Text(verbatim: "Ce message est déjà en \(name).").font(.subheadline)
                case .done:
                    Text(verbatim: t.isShown ? "Traduit en \(name) par Wit" : "Message d'origine").font(.subheadline)
                    Spacer(minLength: 4)
                    Button(t.isShown ? "Original" : "Traduction") { if t.isShown { wit.showOriginal(mail.id) } else { wit.showTranslation(mail.id) } }.font(.subheadline)
                        .contextMenu { Button("Traduire à nouveau", systemImage: "arrow.clockwise") { wit.translate(mail.id, to: t.language, again: true) } }
                }
            }
        } else if let language = wit.muted[mail.id] {
            ReaderNotice(icon: "translate", color: .secondary) {
                Text(verbatim: "Godwit ne le proposera plus pour \(WitLanguages.the(language)).").font(.subheadline)
                Spacer(minLength: 4)
                Button("Annuler") { mute(false) }.font(.subheadline)
            }
        } else if let found = wit.offer(for: mail.id) {
            ReaderNotice(icon: "translate", color: .accentColor) {
                VStack(alignment: .leading, spacing: 0) {
                    Text(verbatim: "Ce message est en \(WitLanguages.name(found.lang)).").font(.subheadline)
                    Button("Traduire en \(WitLanguages.name(found.to))") { translate(found.to) }.font(.subheadline.weight(.semibold)).frame(minHeight: 44).padding(.bottom, -10)
                }
                Spacer(minLength: 4)
                Menu("Autres choix", systemImage: "ellipsis") {
                    Menu("Traduire dans une autre langue", systemImage: "translate") {
                        ForEach(WitLanguages.choices.filter { $0 != found.to && $0 != found.lang }, id: \.self) { tag in Button(WitLanguages.name(tag).localizedCapitalized) { translate(tag) } }
                    }
                    Button("Ne plus proposer pour \(WitLanguages.the(found.lang))", systemImage: "bell.slash") { mute(true) }
                }
                .labelStyle(.iconOnly).foregroundStyle(.secondary).frame(width: 44, height: 44).contentShape(.rect).padding(-10)
            }
        }
    }

    /// Without a model there is nothing to translate with: Wit's panel says how to get one.
    private func translate(_ language: String) {
        if Wit.shared.isReady { wit.translate(mail.id, to: language) } else { Wit.shared.openPanel(router, wide: width == .regular) }
    }

    private func mute(_ on: Bool) {
        Task { do { try await wit.mute(mail.id, on) } catch { model.actions.failure = EngineMessage.text(error) } }
    }
}

/// Replies to choose from, under the conversation: one opens as a draft.
struct WitReplies: View {
    let talk: ReaderConversation
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    private var wit: WitReading { talk.wit }

    var body: some View {
        if wit.repliesPhase != .none {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label("Réponses proposées", systemImage: "sparkles").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                    Spacer(minLength: 4)
                    Button("Masquer les réponses", systemImage: "xmark") { withAnimation(.snappy) { wit.hideReplies() } }
                        .labelStyle(.iconOnly).font(.footnote.weight(.semibold)).foregroundStyle(.secondary).buttonStyle(.plain).frame(width: 44, height: 44, alignment: .trailing).contentShape(.rect).padding(.vertical, -8)
                }
                switch wit.repliesPhase {
                case .running: HStack(spacing: 8) { ProgressView(); Text("Wit lit la conversation…").font(.subheadline).foregroundStyle(.secondary) }
                case .failed(let why): Text(verbatim: why).font(.subheadline)
                default:
                    ForEach(wit.replies, id: \.self) { reply in
                        Button { open(reply) } label: {
                            VStack(alignment: .leading, spacing: 2) {
                                if !reply.label.isEmpty { Text(verbatim: reply.label).font(.subheadline.weight(.semibold)) }
                                Text(verbatim: reply.preview).font(.subheadline).foregroundStyle(.secondary).lineLimit(3)
                            }
                            .multilineTextAlignment(.leading)
                            .frame(maxWidth: .infinity, minHeight: 28, alignment: .leading).padding(12)
                            .background(.fill.quaternary, in: .rect(cornerRadius: 16)).contentShape(.rect(cornerRadius: 16))
                        }
                        .buttonStyle(.plain)
                        .accessibilityHint("Ouvre un brouillon avec ce texte")
                    }
                }
            }
            .padding(.horizontal).padding(.top, 16)
        }
    }

    private func open(_ reply: Core.QuickReply) {
        guard let mail = wit.answered else { return }
        Task {
            do {
                var request = ComposeRequest(start: .draft(try await model.engine.draftFromQuickReply(messageID: mail, r: reply).id))
                request.isFresh = true
                router.sheet = .compose(request)
            } catch { model.actions.failure = WitWords.sentence(error) }
        }
    }
}
