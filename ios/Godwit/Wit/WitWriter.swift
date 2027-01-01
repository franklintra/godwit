import GodwitKit
import SwiftUI

/// Wit at work on one draft. What is typed is stored first, the text is locked
/// while Wit has it, and nothing changes before the user accepts.
@MainActor @Observable
final class WitWriter: Identifiable {
    enum Phase {
        case idle
        case writing
        case proposal(WitProposal)
        /// Another call of the run waits for the user.
        case asks(WitCall)
        /// Wit answered in words, and changed nothing.
        case said(String)
        case failed(String)
        case applied
    }

    let draft: DraftSession
    /// The characters of the text it is for; nil for all of it.
    let selection: Range<Int>?
    let selected: String
    private(set) var talk = WitSession()
    private(set) var failure: String?
    private(set) var isApplied = false
    private(set) var isBusy = false
    /// What was asked last, to ask it again.
    @ObservationIgnored private var last: (@MainActor () async -> Void)?
    private var engine: Engine { draft.engine }

    init(_ draft: DraftSession, selection: Range<Int>? = nil) {
        (self.draft, self.selection) = (draft, selection.flatMap { $0.isEmpty ? nil : $0 })
        let all = Array(String(draft.text.characters))
        selected = self.selection.map { String(all[$0.clamped(to: 0..<all.count)]) } ?? ""
    }

    var hasText: Bool { draft.text.characters.contains { !$0.isWhitespace } }

    var phase: Phase {
        if let failure { return .failed(failure) }
        if isApplied { return .applied }
        guard let turn = talk.talk.turns.last else { return .idle }
        if turn.isLive { return .writing }
        if let edit = turn.calls.compactMap(\.approval).last(where: \.draftEdit) {
            if edit.state == "pending", let p = WitProposal(edit) { return .proposal(p) }
            if edit.summary == "no_change" { return .said(turn.text.isEmpty ? "Wit ne voit rien à changer." : turn.text) }
            return .idle
        }
        if let call = turn.calls.first(where: { $0.phase == .waiting }) { return .asks(call) }
        if !turn.failed.isEmpty { return .failed(WitWords.failure(turn.failed)) }
        return turn.text.isEmpty ? .idle : .said(turn.text)
    }

    // MARK: Asking

    /// Writes or changes the draft as said.
    func write(_ wish: String) {
        start(wish) { [self] revision in
            if let bytes = try bytes(revision) { return try await engine.startRewrite(draftID: draft.draft.id, selection: bytes, instruction: wish) }
            return try await engine.startAssist(draftID: draft.draft.id, input: wish)
        }
    }

    func run(_ skill: Core.SkillInfo, language: String = "") {
        // A skill that takes no selection is said in words.
        if selection != nil, !skill.on.contains("selection") { return write(language.isEmpty ? skill.description : "Traduis en \(WitLanguages.name(language)).") }
        var command = Core.Command()
        (command.skill, command.lang) = (skill.name, language)
        start(WitSkills.name(skill), command: command, ownConversation: false) { [self] revision in
            var options = Core.SkillOptions()
            (options.targetLanguage, options.selection) = (language, try bytes(revision))
            return try await engine.startSkill(draftID: draft.draft.id, skill: skill.name, options: options)
        }
    }

    /// RewriteSelection makes a conversation of its own; the rest is in the draft's.
    private func start(_ question: String, command: Core.Command? = nil, ownConversation: Bool? = nil, _ begin: @escaping @MainActor (Int) async throws -> Engine.WitEvents) {
        let job: @MainActor () async -> Void = { [self] in
            (failure, isApplied) = (nil, false)
            draft.isWithWit = true
            do {
                if ownConversation ?? (selection != nil) { talk = WitSession() } else {
                    let id = try await engine.assistConversation(draftID: draft.draft.id, create: true)
                    if talk.id != id { talk = WitSession(id: id) }
                }
                talk.onSignal = { [weak self] in self?.ended($0) }
                try await talk.work(question, command: command) { [self] in try await draft.atStored(begin) }
            } catch let e as Unselectable { failure = e.text } catch {
                failure = draft.saver?.status == .conflict ? "Ce brouillon a été modifié ailleurs. Choisissez d'abord une version." : WitWords.sentence(error)
            }
            if failure != nil { draft.isWithWit = false }
        }
        last = job
        Task { await job() }
    }

    func retry() { if let last { Task { await last() } } else { reset() } }
    func reset() { (failure, isApplied, talk) = (nil, false, WitSession()) }

    private struct Unselectable: Error { let text = "Cette partie ne peut pas être changée seule. Sélectionnez un peu plus de texte, ou rien." }

    /// The selection in the draft's HTML as stored, which the engine reads too.
    private func bytes(_ revision: Int) throws -> Core.Selection? {
        guard let selection else { return nil }
        guard let found = WitSelection.bytes(of: selection, in: String(draft.text.characters), editable: DraftBody.editable(of: draft.draft.html)) else { throw Unselectable() }
        var out = Core.Selection()
        (out.revision, out.start, out.end) = (revision, found.lowerBound, found.upperBound)
        return out
    }

    /// The run is over, or waits. The first text of an empty draft is in it already.
    private func ended(_ signal: WitTalk.Signal) {
        guard let edit = talk.talk.turns.last?.calls.compactMap(\.approval).last(where: \.draftEdit) else {
            // After a question to the user, the same run goes on to write: the text stays its own.
            if case .ended = signal { draft.isWithWit = false }
            return
        }
        guard edit.state == "done", edit.summary != "no_change" else { if edit.state != "pending" { draft.isWithWit = false }; return }
        Task { await change {} }
    }

    // MARK: Deciding

    func accept(_ p: WitProposal) { Task { await change { [self] in try await engine.resolveApproval(id: p.approval.id, accept: true) } } }

    /// Runs op, which writes the stored draft, and shows what came of it.
    private func change(_ op: @escaping @MainActor () async throws -> Void) async {
        guard !isBusy else { return }
        isBusy = true
        defer { isBusy = false; draft.isWithWit = false }
        do {
            if try await draft.changeWithWit(op) { isApplied = true } else { failure = "Ce brouillon a été modifié ailleurs. Choisissez d'abord une version." }
        } catch { failure = WitWords.sentence(error) }
        await talk.settle()
    }

    /// The proposal goes, and the text stays as it is. wish: what to do instead.
    func refuse(_ p: WitProposal, wish: String = "") {
        Task {
            isBusy = true
            await talk.decide(p.approval, .refuse)
            isBusy = false
            draft.isWithWit = false
            if wish.isEmpty { reset() } else { write(wish) }
        }
    }

    func stop() { talk.stop() }

    /// The sheet went: a run stops, and what waits is refused. The text is free
    /// once that is so, for the run may have written an empty draft by then.
    func leave() {
        if case .writing = phase { talk.stop() }
        guard draft.isWithWit else { return }
        Task { [self] in
            for _ in 0..<100 where talk.talk.isLive || isBusy { try? await Task.sleep(for: .milliseconds(200)) }
            if case .proposal(let p) = phase { await talk.decide(p.approval, .refuse) }
            draft.isWithWit = false
        }
    }

    #if DEBUG
    func show(_ talk: WitSession) { self.talk = talk }
    #endif
}

/// Wit over the keyboard, as Apple's writing tools: say what to change, or choose.
struct WitWriteSheet: View {
    let writer: WitWriter
    @Environment(\.dismiss) private var dismiss
    @State private var wish = ""
    @State private var adjusts = false
    @FocusState private var isFocused: Bool

    var body: some View {
        NavigationStack {
            Group {
                if !Wit.shared.isReady { WitSetup() } else { ScrollView { content.padding().frame(maxWidth: 640).frame(maxWidth: .infinity) }.safeAreaBar(edge: .bottom) { buttons } }
            }
            .navigationTitle(writer.selection == nil ? "Wit" : "Texte sélectionné")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Fermer", systemImage: "xmark", role: .close) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
        .showsFailures()
        .task { await Wit.shared.loadChoices() }
        .onDisappear { writer.leave() }
    }

    @ViewBuilder private var content: some View {
        switch writer.phase {
        case .idle: choices
        case .writing:
            VStack(spacing: 16) { ProgressView(); Text("Wit écrit…").foregroundStyle(.secondary) }.frame(maxWidth: .infinity, minHeight: 160)
        case .proposal(let p):
            VStack(alignment: .leading, spacing: 12) {
                if let subject = p.subject { WitFieldRow(name: p.oldSubject.isEmpty ? "Objet" : "Objet, au lieu de « \(p.oldSubject) »", value: subject) }
                WitDiffView(diff: p.diff, new: p.new)
                if adjusts { field("Que faut-il changer ?") { writer.refuse(p, wish: $0); adjusts = false } }
            }
        case .asks(let call): WitCallView(call: call, mail: writer.talk.talk.mail, session: writer.talk, question: "")
        case .said(let text): WitTextView(text: WitText(text))
        case .failed(let why): ReaderNotice(icon: "exclamationmark.triangle", color: .orange) { Text(verbatim: why).font(.subheadline) }
        case .applied:
            ContentUnavailableView { Label("C'est fait", systemImage: "checkmark.circle") } description: { Text("Relisez votre message avant de l'envoyer.") }
        }
    }

    private var buttons: some View {
        // At the largest text sizes they go under each other, as on a card.
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) { choice }
            VStack(spacing: 10) { choice }
        }
        .buttonBorderShape(.capsule).controlSize(.large).lineLimit(1).minimumScaleFactor(0.8)
        .disabled(writer.isBusy)
        .padding(.horizontal).padding(.bottom, 8).frame(maxWidth: 640)
    }

    @ViewBuilder private var choice: some View {
        switch writer.phase {
        case .idle: EmptyView()
        case .writing: Button { writer.stop() } label: { Text("Arrêter").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
        case .proposal(let p):
            Button { writer.refuse(p) } label: { Text("Refuser").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            if !adjusts { Button { (wish, adjusts) = ("", true); isFocused = true } label: { Text("Ajuster").frame(maxWidth: .infinity) }.buttonStyle(.bordered) }
            Button { writer.accept(p) } label: { Text(writer.hasText ? "Remplacer" : "Insérer").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent)
        case .asks: EmptyView()
        case .said: Button { writer.reset() } label: { Text("Autre demande").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent)
        case .failed:
            Button { writer.reset() } label: { Text("Retour").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            Button { writer.retry() } label: { Text("Réessayer").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent)
        case .applied:
            Button { Task { if await writer.draft.undoWit() { writer.reset() } } } label: { Text("Annuler").frame(maxWidth: .infinity) }.buttonStyle(.bordered).disabled(!writer.draft.canUndoWit)
            Button { dismiss() } label: { Text("Terminé").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent)
        }
    }

    // MARK: What to ask

    private var choices: some View {
        VStack(alignment: .leading, spacing: 18) {
            if !writer.selected.isEmpty {
                Text(verbatim: writer.selected).font(.subheadline).foregroundStyle(.secondary).lineLimit(3).padding(.leading, 12)
                    .overlay(alignment: .leading) { Capsule().fill(.tint).frame(width: 3) }
            }
            field(writer.hasText ? "Dites ce qu'il faut changer" : "Dites ce que vous voulez écrire") { writer.write($0) }
            if writer.hasText {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 10)], spacing: 10) {
                    ForEach(Wit.shared.writing.filter { writer.selection == nil || $0.on.contains("selection") || $0.name == "translate-draft" }, id: \.name) { skill in
                        if skill.name == "translate-draft" {
                            Menu { ForEach(WitLanguages.choices, id: \.self) { tag in Button(WitLanguages.name(tag).localizedCapitalized) { writer.run(skill, language: tag) } } } label: { label(skill) }
                        } else { Button { writer.run(skill) } label: { label(skill) } }
                    }
                }
                .buttonStyle(.bordered).buttonBorderShape(.roundedRectangle(radius: 14)).foregroundStyle(.primary)
            }
            Text("Wit lit ce brouillon, le message auquel il répond et vos derniers échanges. Il n'envoie rien.").font(.footnote).foregroundStyle(.secondary)
        }
    }

    private func label(_ skill: Core.SkillInfo) -> some View {
        Label(WitSkills.name(skill), systemImage: WitSkills.symbol(skill)).frame(maxWidth: .infinity, minHeight: 32, alignment: .leading)
    }

    private func field(_ prompt: String, _ send: @escaping (String) -> Void) -> some View {
        HStack(alignment: .bottom, spacing: 4) {
            TextField(prompt, text: $wish, axis: .vertical).lineLimit(1...6).focused($isFocused).padding(.vertical, 11)
                .onKeyPress(keys: [.return], phases: .down) { press in
                    if press.modifiers.contains(.shift) { return .ignored }
                    go(send)
                    return .handled
                }
            Button("Envoyer", systemImage: "arrow.up.circle.fill") { go(send) }
                .labelStyle(.iconOnly).font(.title).symbolRenderingMode(.hierarchical).buttonStyle(.plain).foregroundStyle(.tint).frame(width: 44, height: 44)
                .disabled(wish.allSatisfy(\.isWhitespace))
        }
        .padding(.leading, 14).padding(.trailing, 2)
        .background(.fill.tertiary, in: .rect(cornerRadius: 22))
    }

    private func go(_ send: (String) -> Void) {
        let text = wish.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        wish = ""
        isFocused = false
        send(text)
    }
}

/// What changes in a text: gone words struck through, new ones in colour. When
/// nearly all is new, the new text alone.
struct WitDiffView: View {
    let diff: WitDiff
    let new: String

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if diff.isRewrite { Text("Nouveau texte").font(.footnote).foregroundStyle(.secondary) }
            Text(diff.isRewrite ? AttributedString(new.isEmpty ? "(Vide)" : new) : words).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
                .accessibilityLabel(Text(verbatim: new))
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var words: AttributedString {
        diff.runs.reduce(into: AttributedString()) { out, run in
            var part = AttributedString(run.text)
            switch run.kind {
            case .same: break
            case .removed: (part.foregroundColor, part.strikethroughStyle) = (.secondary, .single)
            case .added: (part.foregroundColor, part.backgroundColor) = (.primary, Color.green.opacity(0.22))
            }
            out += part
        }
    }
}

/// Above the text, until something is typed: what Wit did goes back.
struct WitUndoLine: View {
    let session: DraftSession
    var body: some View {
        if session.canUndoWit {
            HStack(spacing: 8) {
                Label("Texte changé avec Wit", systemImage: "sparkles").foregroundStyle(.secondary)
                Spacer(minLength: 4)
                Button("Annuler") { Task { await session.undoWit() } }.fontWeight(.semibold).frame(minHeight: 44)
                Button("Masquer", systemImage: "xmark") { session.forgetWitUndo() }.labelStyle(.iconOnly).foregroundStyle(.secondary).frame(width: 44, height: 44)
            }
            .font(.subheadline)
            .padding(.leading)
        }
    }
}
