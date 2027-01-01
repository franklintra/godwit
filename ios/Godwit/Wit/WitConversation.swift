import GodwitKit
import SwiftUI

/// A conversation with its field: in the page, in the sheet over a mail and in
/// the column beside one.
struct WitConversation: View {
    let session: WitSession
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    /// The list follows the answer only while the user is at its end.
    @State private var isAtEnd = true
    @State private var isTouched = false
    /// What grows by itself is followed; what the user unfolds stays where it is.
    @State private var followsUntil = Date.now + 2
    /// The older turns wait behind a button: nobody reads fifty at once.
    @State private var shown = 20

    private struct Extent: Equatable { var height: CGFloat; var window: CGFloat; var left: CGFloat }
    private static let end = "end"

    var body: some View { ScrollViewReader { talk($0) } }

    private func talk(_ proxy: ScrollViewProxy) -> some View {
        ScrollView {
            VStack(spacing: 0) {
                VStack(alignment: .leading, spacing: 28) {
                    let turns = session.talk.turns
                    if turns.count > shown {
                        Button("Afficher les messages précédents") {
                            // They come above: what was first stays in sight.
                            let first = turns.suffix(shown).first?.id
                            shown += 30
                            Task { proxy.scrollTo(first, anchor: .top) }
                        }
                        .frame(maxWidth: .infinity, minHeight: 44)
                    }
                    ForEach(turns.suffix(shown)) { turn in
                        WitTurnView(turn: turn, mail: session.talk.mail, session: session, isLast: turn.id == turns.last?.id).equatable()
                    }
                }
                .padding(.horizontal).padding(.vertical, 16)
                .frame(maxWidth: 760).frame(maxWidth: .infinity)
                Color.clear.frame(height: 1).id(Self.end).accessibilityHidden(true)
            }
        }
        .defaultScrollAnchor(.bottom, for: .initialOffset)
        .scrollDismissesKeyboard(.interactively)
        .onScrollPhaseChange { _, now in isTouched = now == .tracking || now == .interacting || now == .decelerating }
        .onScrollGeometryChange(for: Extent.self) { g in
            Extent(height: g.contentSize.height, window: g.visibleRect.height, left: g.contentSize.height - g.visibleRect.maxY)
        } action: { old, now in
            // The user's finger says where they want to be; growth only follows them there.
            if isTouched { isAtEnd = now.left < 60; return }
            let grows = old.height != now.height && (session.talk.isLive || Date.now < followsUntil)
            if isAtEnd, grows || old.window != now.window { proxy.scrollTo(Self.end, anchor: .bottom) } else if old.height != now.height { isAtEnd = now.left < 60 }
        }
        .onChange(of: session.talk.turns.last?.id) { toEnd(proxy) }
        .overlay { if session.talk.turns.isEmpty { empty } }
        .overlay(alignment: .bottom) {
            if !isAtEnd {
                Button("Aller à la fin", systemImage: "arrow.down") { toEnd(proxy) }
                    .labelStyle(.iconOnly).buttonStyle(.glass).buttonBorderShape(.circle).controlSize(.large).padding(.bottom, 8).transition(.opacity)
            }
        }
        .safeAreaBar(edge: .bottom) { WitField(session: session).frame(maxWidth: 760).padding(.horizontal, 12).padding(.bottom, 8) }
        .environment(\.witMail, WitMailActions(open: open, quote: { session.quote($0) }))
        .witLinks { n in if let c = session.talk.mail[n], !c.gone { open(c.messageID) } }
        .task(id: ObjectIdentifier(session)) { await session.open() }
        .task(id: model.settings.defaultModel) { await Wit.shared.loadChoices() }
        .onChange(of: session.id, initial: true) { if let id = session.id { WitAway.shared.seen(id) } }
        // VoiceOver says an answer once it is whole, not word by word.
        .onChange(of: session.talk.isLive) { _, live in
            followsUntil = .now + 1 // its last line, and what goes under it
            guard !live, let turn = session.talk.turns.last, !turn.isStopped else { return }
            AccessibilityNotification.Announcement(turn.waiting.isEmpty ? turn.failed.isEmpty ? turn.text : WitWords.failure(turn.failed) : "Wit attend votre accord").post()
        }
    }

    private func toEnd(_ proxy: ScrollViewProxy) {
        (isAtEnd, followsUntil) = (true, .now + 1)
        withAnimation(.snappy) { proxy.scrollTo(Self.end, anchor: .bottom) }
    }

    /// On a wide screen the mail opens beside Wit; else in its place.
    private func open(_ message: Int) {
        Task {
            guard let thread = await session.thread(of: message) else { return }
            if case .wit? = router.sheet { router.sheet = nil }
            if router.mailbox == .wit {
                // From the page to the mail, with this conversation in the column.
                if let id = session.id, width != .compact { Wit.shared.open(inPanel: id); router.showsWit = true }
                router.show(.inbox)
            }
            router.open(.init(thread: thread, message: message))
        }
    }

    // MARK: Before the first question

    @ViewBuilder private var empty: some View {
        if let problem = session.problem {
            ContentUnavailableView { Label("Conversation indisponible", systemImage: "exclamationmark.bubble") } description: { Text(verbatim: problem) } actions: { Button("Réessayer") { session.retryOpening() } }
        } else if session.id != nil { ProgressView() } else {
            ScrollView {
                VStack(spacing: 16) {
                    Image(systemName: "sparkles").font(.largeTitle).foregroundStyle(.tint).accessibilityHidden(true)
                    Text("Que cherchez-vous ?").font(.title2.bold()).multilineTextAlignment(.center)
                    VStack(spacing: 10) {
                        ForEach(suggestions, id: \.self) { text in
                            Button { session.ask(text, quoted: session.quoted); session.quoted = [] } label: {
                                Text(verbatim: text).multilineTextAlignment(.leading).frame(maxWidth: .infinity, minHeight: 28, alignment: .leading)
                            }
                            .buttonStyle(.bordered).buttonBorderShape(.roundedRectangle(radius: 16)).foregroundStyle(.primary)
                        }
                    }
                    Text("Wit lit vos e-mails pour répondre. Il demande votre accord avant d'écrire un brouillon, et il n'envoie jamais rien.")
                        .font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
                }
                .padding(24).frame(maxWidth: 480).frame(maxWidth: .infinity)
            }
            .scrollBounceBehavior(.basedOnSize)
            .defaultScrollAnchor(.center, for: .alignment)
        }
    }

    private var suggestions: [String] {
        if !session.quoted.isEmpty { return ["Que dois-je faire ?", "Prépare une réponse", "Retrouve nos derniers échanges"] }
        return ["Qui attend encore ma réponse ?", "Résume mes e-mails non lus d'aujourd'hui", "Trouve mes dernières factures", "Que dois-je payer ce mois-ci ?"]
    }
}

/// Where a question is written. It grows with it; Return sends from a real
/// keyboard, and Shift-Return makes a line.
struct WitField: View {
    @Bindable var session: WitSession
    @State private var quotes = false
    @FocusState private var isFocused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if session.editing != nil {
                HStack {
                    Label("La nouvelle question remplace l'ancienne et la suite.", systemImage: "pencil").font(.footnote).foregroundStyle(.secondary)
                    Spacer(minLength: 4)
                    Button("Annuler") { session.stopEditing() }.font(.footnote.weight(.semibold)).frame(minWidth: 44, minHeight: 44).padding(.vertical, -6)
                }
            }
            if !session.quoted.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) { ForEach(session.quoted, id: \.messageID) { mail in WitChip(mail: mail) { session.unquote(mail) } } }
                }
            }
            TextField("Demander à Wit", text: $session.draft, axis: .vertical)
                .lineLimit(1...7)
                .focused($isFocused)
                .onKeyPress(keys: [.return], phases: .down) { press in
                    if press.modifiers.contains(.shift) { return .ignored }
                    session.send()
                    return .handled
                }
                .accessibilityLabel("Votre question")
            HStack(spacing: 4) {
                plus
                WitModelMenu(session: session)
                Spacer(minLength: 4)
                send
            }
        }
        .padding(.horizontal, 14).padding(.top, 12).padding(.bottom, 6)
        .glassEffect(.regular.interactive(), in: .rect(cornerRadius: 26))
        .sheet(isPresented: $quotes) { WitMailPicker { session.quote($0) } }
        .onChange(of: session.editing?.id) { _, now in if now != nil { isFocused = true } }
    }

    private var plus: some View {
        Menu {
            Button("Citer un e-mail…", systemImage: "envelope") { quotes = true }.disabled(session.quoted.count >= WitSession.maxQuoted)
            let skills = Wit.shared.askable
            if !skills.isEmpty {
                Menu("Compétences", systemImage: "wand.and.stars") {
                    ForEach(skills, id: \.name) { skill in
                        Button(WitSkills.name(skill)) { session.draft = "/\(skill.name) " + session.draft; isFocused = true }
                    }
                }
            }
        } label: { Image(systemName: "plus").font(.body.weight(.medium)).frame(width: 36, height: 44).contentShape(.rect) }
        .accessibilityLabel("Ajouter")
    }

    @ViewBuilder private var send: some View {
        if session.talk.isLive {
            Button("Arrêter", systemImage: "stop.circle.fill") { session.stop() }.modifier(Round()).keyboardShortcut(".", modifiers: .command)
        } else {
            Button("Envoyer", systemImage: "arrow.up.circle.fill") { session.send() }.modifier(Round()).disabled(!session.canSend)
        }
    }

    private struct Round: ViewModifier {
        func body(content: Content) -> some View { content.labelStyle(.iconOnly).font(.title).symbolRenderingMode(.hierarchical).buttonStyle(.plain).foregroundStyle(.tint).frame(width: 44, height: 44).contentShape(.circle) }
    }
}

/// The model that answers, and how long it thinks.
private struct WitModelMenu: View {
    let session: WitSession
    @Environment(Router.self) private var router

    private static let efforts = [("", "Automatique"), ("low", "Rapide"), ("medium", "Moyenne"), ("high", "Approfondie")]

    var body: some View {
        let wit = Wit.shared
        Menu {
            Picker("Modèle", selection: Binding { session.model } set: { session.choose(model: $0) }) {
                Text(verbatim: "Par défaut (\(wit.name(of: "")))").tag("")
                ForEach(wit.models) { Text(verbatim: $0.name).tag($0.id) }
            }
            Picker("Réflexion", systemImage: "brain", selection: Binding { session.effort } set: { session.choose(effort: $0) }) {
                ForEach(Self.efforts, id: \.0) { Text($0.1).tag($0.0) }
            }
            .pickerStyle(.menu)
            Button("Réglages de Wit", systemImage: "gear") { router.sheet = .settings(account: nil, page: .wit) }
        } label: {
            HStack(spacing: 4) {
                Text(verbatim: wit.name(of: session.model)).lineLimit(1)
                Image(systemName: "chevron.up.chevron.down").imageScale(.small)
            }
            .font(.footnote).foregroundStyle(.secondary).frame(minHeight: 44).contentShape(.rect)
        }
        .accessibilityLabel(Text(verbatim: "Modèle : \(wit.name(of: session.model))"))
    }
}

/// A mail to ask about, from a search.
private struct WitMailPicker: View {
    let pick: (Core.Citation) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var text = ""
    @State private var found: [Core.MessageSummary]?

    var body: some View {
        NavigationStack {
            List(found ?? [], id: \.id) { m in
                Button { pick(Core.Citation(m)); dismiss() } label: {
                    VStack(alignment: .leading, spacing: 2) {
                        HStack {
                            Text(verbatim: m.fromName.isEmpty ? ReaderText.Address(m.from).shown : m.fromName).font(.headline).lineLimit(1)
                            Spacer(minLength: 8)
                            Text(verbatim: ReaderWords.short(m.sentAt.date)).font(.subheadline).foregroundStyle(.secondary)
                        }
                        Text(verbatim: m.subject.isEmpty ? "(Sans objet)" : m.subject).font(.subheadline).lineLimit(1)
                    }
                    .contentShape(.rect)
                }
                .buttonStyle(.plain)
            }
            .listStyle(.plain)
            .overlay { if let found { if found.isEmpty { ContentUnavailableView.search(text: text) } } else { ProgressView() } }
            .searchable(text: $text, placement: .navigationBarDrawer(displayMode: .always), prompt: "Rechercher un e-mail")
            .navigationTitle("Citer un e-mail").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } } }
        }
        .task(id: text) {
            try? await Task.sleep(for: .milliseconds(text.isEmpty ? 0 : 250))
            guard !Task.isCancelled else { return }
            var q = Core.SearchQuery()
            q.text = text
            // Nothing typed yet: the newest mail.
            if text.allSatisfy(\.isWhitespace) { q.until = GoTime(.now + 3600) }
            if let v = try? await model.engine.searchWith(q: q, limit: 30), !Task.isCancelled { found = v }
        }
    }
}

/// The skills by the names the user knows.
enum WitSkills {
    private static let known = ["shorter": "Plus court", "longer": "Plus long", "proofread": "Corriger", "tone-formal": "Plus formel", "tone-friendly": "Plus chaleureux",
                                "format": "Mettre en forme", "humanize": "Plus naturel", "translate-draft": "Traduire", "summarize": "Résumer", "translate": "Traduire un message"]
    private static let symbols = ["shorter": "arrow.down.right.and.arrow.up.left", "longer": "arrow.up.left.and.arrow.down.right", "proofread": "checkmark.seal", "tone-formal": "briefcase",
                                  "tone-friendly": "face.smiling", "format": "text.alignleft", "humanize": "person.wave.2", "translate-draft": "translate", "summarize": "text.append", "translate": "translate"]
    static func name(_ s: Core.SkillInfo) -> String { known[s.name] ?? (s.displayName.isEmpty ? s.name : s.displayName) }
    static func symbol(_ s: Core.SkillInfo) -> String { symbols[s.name] ?? "wand.and.stars" }
}
