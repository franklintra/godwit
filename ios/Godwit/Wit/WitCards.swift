import GodwitKit
import SwiftUI

/// A call that the user decides, or that has something to show them.
struct WitCallView: View {
    let call: WitCall
    let mail: [Int: Core.Cited]
    let session: WitSession
    /// What the user had asked, for a rule to ask it again elsewhere.
    let question: String

    var body: some View {
        if let list = call.cleanupList {
            WitCleanupCard(list: list)
        } else if let sorted = call.sorted {
            WitSortedCard(tool: call.name, done: sorted)
        } else if let a = call.approval {
            if a.state == "pending" || a.state == "executing" {
                switch WitCard(a) {
                case .questions(let q): WitQuestionCard(approval: a, form: q, session: session).id(q.round)
                case .rule(let rule): WitRuleCard(approval: a, rule: rule, question: question, session: session)
                case .batch(let items): WitBatchCard(approval: a, items: items, session: session)
                case let card: WitApprovalCard(approval: a, card: card, about: mail[a.mailNumber], session: session)
                }
            } else { WitDecided(approval: a) }
        }
    }
}

/// A card's frame: what Wit wants, the whole of it, then the buttons.
struct WitCardFrame<Content: View, Buttons: View>: View {
    let title: String
    let symbol: String
    @ViewBuilder let content: Content
    @ViewBuilder let buttons: Buttons

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Label(title, systemImage: symbol).font(.headline).accessibilityAddTraits(.isHeader)
            content
            // At the largest text sizes the buttons go under each other.
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 10) { buttons }
                VStack(spacing: 10) { buttons }
            }
            .buttonBorderShape(.capsule).controlSize(.large)
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(.secondarySystemBackground), in: .rect(cornerRadius: 22))
        .overlay { RoundedRectangle(cornerRadius: 22).strokeBorder(.separator, lineWidth: 0.5) }
    }
}

/// « À : … », each on a line of its own.
struct WitFieldRow: View {
    let name: String
    let value: String
    var body: some View {
        if !value.isEmpty {
            VStack(alignment: .leading, spacing: 1) {
                if !name.isEmpty { Text(verbatim: name).font(.footnote).foregroundStyle(.secondary) }
                Text(verbatim: value).font(.subheadline).textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
            }
            .accessibilityElement(children: .combine)
        }
    }
}

/// A call that waits for the user's word.
private struct WitApprovalCard: View {
    let approval: Core.Approval
    let card: WitCard
    /// The mail it is about.
    let about: Core.Cited?
    let session: WitSession
    @State private var isEditing = false
    @State private var subject = ""
    @State private var text = ""

    private var isBusy: Bool { approval.state == "executing" || session.deciding.contains(approval.id) }

    var body: some View {
        WitCardFrame(title: WitWords.wish(approval.tool), symbol: WitWords.symbol(approval.tool)) {
            VStack(alignment: .leading, spacing: 12) {
                if let about { WitMailCard(mail: about) }
                details
                destinations
            }
        } buttons: {
            Button { decide(.refuse) } label: { Text("Refuser").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            Button { accept() } label: {
                ZStack {
                    Text("Autoriser").opacity(isBusy ? 0 : 1)
                    if isBusy { ProgressView() }
                }
                .frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
        }
        .disabled(isBusy)
    }

    private func decide(_ d: WitSession.Decision) { Task { await session.decide(approval, d) } }

    private func accept() {
        if case .draft(let d) = card, isEditing, subject != d.subject || text != d.text { decide(.acceptEdited(WitDraftCard.edited(subject: subject, text: text))) } else { decide(.accept) }
    }

    @ViewBuilder private var details: some View {
        switch card {
        case .draft(let d): draft(d)
        case .edit(let e):
            WitFieldRow(name: "Brouillon", value: e.subject)
            change("Objet", e.newSubject)
            change("À", e.to)
            change("Cc", e.cc)
            if let t = e.text { WitDiffView(diff: WitDiff(old: t.old, new: t.new), new: t.new) }
        case .unsubscribe(let list, let host, let method):
            WitFieldRow(name: "Liste", value: list)
            note(method == "one_click" ? "Godwit envoie la demande à \(host)." : method == "web" ? "La page de \(host) est à ouvrir dans Safari." : "Godwit prépare un message. Rien ne part avant que vous l'envoyiez.")
        case .link(let url):
            WitFieldRow(name: "Adresse", value: url)
            note("Une adresse peut porter des données : lisez-la en entier.")
        case .deadline(let date, let time, let quote):
            WitFieldRow(name: date.isEmpty ? "" : "Répondre avant le", value: date.isEmpty ? "Retirer la date de réponse" : day(date) + (time.isEmpty ? "" : " à \(time)"))
            WitFieldRow(name: "D'après", value: quote.isEmpty ? "" : "« \(quote) »")
        case .deleteDraft(let subject): WitFieldRow(name: "Brouillon", value: subject.isEmpty ? "(Sans objet)" : subject)
        case .skill(let name, let about, let instructions):
            WitFieldRow(name: "Nom", value: name)
            WitFieldRow(name: "Rôle", value: about)
            WitFieldRow(name: "Consignes", value: instructions)
        case .other(let fields):
            ForEach(fields, id: \.self) { WitFieldRow(name: $0.name.prefix(1).uppercased() + $0.name.dropFirst(), value: $0.value) }
        case .batch, .questions, .rule: EmptyView()
        }
        if approval.sessionAllow {
            Button("Autoriser pour cette conversation") { decide(.acceptForConversation) }.font(.subheadline).frame(minHeight: 44)
        }
    }

    // MARK: A draft

    @ViewBuilder private func draft(_ d: WitDraftCard) -> some View {
        WitFieldRow(name: "À", value: d.to.joined(separator: ", "))
        WitFieldRow(name: "Cc", value: d.cc.joined(separator: ", "))
        if isEditing {
            TextField("Objet", text: $subject).textFieldStyle(.roundedBorder)
            TextField("Message", text: $text, axis: .vertical).lineLimit(4...).textFieldStyle(.roundedBorder)
        } else {
            WitFieldRow(name: "Objet", value: d.subject)
            WitFieldRow(name: "Message", value: d.text.isEmpty ? "(Vide)" : d.text)
        }
        ForEach(d.files, id: \.self) { Label("\($0.name.isEmpty ? "Pièce jointe" : $0.name) · \(ReaderWords.size($0.size))", systemImage: "paperclip").font(.subheadline) }
        let more = [d.hasSignature ? "votre signature" : nil, d.hasQuote ? "le message d'origine" : nil].compactMap { $0 }
        note((more.isEmpty ? "" : "Avec \(more.joined(separator: " et ")). ") + "Rien ne part : vous relisez, puis vous envoyez vous-même.")
        Button(isEditing ? "Annuler les changements" : "Modifier le texte", systemImage: isEditing ? "arrow.uturn.backward" : "pencil") {
            (subject, text) = (d.subject, d.text)
            withAnimation(.snappy) { isEditing.toggle() }
        }
        .font(.subheadline).frame(minHeight: 44)
    }

    @ViewBuilder private func change(_ name: String, _ c: WitEditCard.Change?) -> some View {
        if let c {
            VStack(alignment: .leading, spacing: 1) {
                Text(verbatim: name).font(.footnote).foregroundStyle(.secondary)
                if !c.old.isEmpty { Text(verbatim: c.old).strikethrough().foregroundStyle(.secondary).accessibilityLabel(Text(verbatim: "Avant : \(c.old)")) }
                Text(verbatim: c.new.isEmpty ? "(Vide)" : c.new)
            }
            .font(.subheadline)
        }
    }

    // MARK: Where data goes

    /// Every host or address that the call sends something to.
    @ViewBuilder private var destinations: some View {
        if !approval.destinations.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                Text("Envoie des données à").font(.footnote).foregroundStyle(.secondary)
                ForEach(approval.destinations, id: \.self) { Label($0, systemImage: $0.contains("@") ? "envelope" : "globe").font(.subheadline.weight(.semibold)).textSelection(.enabled) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .background(.orange.opacity(0.14), in: .rect(cornerRadius: 14))
        }
    }

    private func note(_ text: String) -> some View { Text(verbatim: text).font(.footnote).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true) }

    private func day(_ s: String) -> String { WitDay.long(s) }
}

/// A day of the engine, YYYY-MM-DD, in words.
enum WitDay {
    static func long(_ s: String) -> String {
        guard let date = try? Date(s, strategy: .iso8601.year().month().day()) else { return s }
        var style = Date.FormatStyle(locale: Locale(identifier: "fr_FR")).weekday(.wide).day().month(.wide)
        style.timeZone = .gmt // the strategy's
        return date.formatted(style)
    }
}

/// One action on several mails, each of which can be left out.
private struct WitBatchCard: View {
    let approval: Core.Approval
    let items: [WitBatchItem]
    let session: WitSession
    @State private var left: Set<Int> = []
    @Environment(\.witMail) private var actions

    private var chosen: Set<Int> { Set(items.map(\.id)).subtracting(left) }
    private var isBusy: Bool { approval.state == "executing" || session.deciding.contains(approval.id) }

    var body: some View {
        WitCardFrame(title: WitWords.wish(approval.tool, count: chosen.count), symbol: WitWords.symbol(approval.tool)) {
            VStack(alignment: .leading, spacing: 0) {
                ForEach(items) { item in
                    HStack(spacing: 12) {
                        let isOn = !left.contains(item.id)
                        Button { if isOn { left.insert(item.id) } else { left.remove(item.id) } } label: {
                            HStack(spacing: 12) {
                                Image(systemName: isOn ? "checkmark.circle.fill" : "circle").foregroundStyle(isOn ? AnyShapeStyle(.tint) : AnyShapeStyle(.secondary)).imageScale(.large)
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(verbatim: ReaderText.Address(item.from).shown).font(.subheadline.weight(.semibold)).lineLimit(1)
                                    Text(verbatim: item.subject.isEmpty ? "(Sans objet)" : item.subject).font(.subheadline).foregroundStyle(.secondary).lineLimit(2)
                                }
                                Spacer(minLength: 0)
                            }
                            .frame(minHeight: 44).contentShape(.rect)
                        }
                        .buttonStyle(.plain)
                        .accessibilityAddTraits(isOn ? .isSelected : [])
                        Button("Ouvrir le message", systemImage: "arrow.up.forward") { actions.open(item.message) }.labelStyle(.iconOnly).frame(width: 44, height: 44)
                    }
                    if item.id != items.last?.id { Divider() }
                }
            }
        } buttons: {
            Button { Task { await session.decide(approval, .refuse) } } label: { Text("Refuser").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            Button { Task { await session.decide(approval, left.isEmpty ? .accept : .acceptEdited(WitBatchItem.keep(chosen, of: approval.args))) } } label: { Text("Autoriser").frame(maxWidth: .infinity) }
                .buttonStyle(.borderedProminent).disabled(chosen.isEmpty)
        }
        .disabled(isBusy)
    }
}

/// What was decided, in a line; a draft that came of it opens from here.
private struct WitDecided: View {
    let approval: Core.Approval
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    private var look: (symbol: String, color: Color, text: String) {
        let what = WitWords.wish(approval.tool)
        return switch approval.state {
        case "done": ("checkmark.circle.fill", .green, what)
        case "failed": ("exclamationmark.triangle.fill", .orange, "\(what) : \(WitWords.toolFailure(approval.error).prefix(1).lowercased() + WitWords.toolFailure(approval.error).dropFirst())")
        case "stale": ("arrow.triangle.2.circlepath", .secondary, "\(what) : le contenu avait changé")
        default: ("xmark.circle.fill", .secondary, "\(what) : refusé")
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if case .questions(let q) = WitCard(approval), approval.state == "done" || approval.state == "rejected" { answers(q) } else {
                Label { Text(verbatim: look.text) } icon: { Image(systemName: look.symbol).foregroundStyle(look.color) }.font(.subheadline).foregroundStyle(.secondary)
            }
            if approval.state == "done", approval.draftID != 0, !approval.draftEdit {
                Button { open() } label: {
                    HStack(spacing: 12) {
                        Image(systemName: "square.and.pencil").font(.title3).foregroundStyle(.tint)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(verbatim: subject).font(.subheadline.weight(.semibold)).lineLimit(2)
                            Text("Brouillon, pas encore envoyé").font(.footnote).foregroundStyle(.secondary)
                        }
                        Spacer(minLength: 4)
                        Text("Ouvrir").font(.subheadline.weight(.semibold)).foregroundStyle(.tint)
                    }
                    .multilineTextAlignment(.leading)
                    .padding(12).frame(minHeight: 44)
                    .background(.fill.quaternary, in: .rect(cornerRadius: 16)).contentShape(.rect(cornerRadius: 16))
                }
                .buttonStyle(.plain)
            }
        }
    }

    private var subject: String {
        let s = approval.args["subject"].text.isEmpty ? approval.args["old_subject"].text : approval.args["subject"].text
        return s.isEmpty ? "(Sans objet)" : s
    }

    private func open() {
        Task {
            do { router.sheet = .compose(.init(start: .draft(try await model.engine.draftForApproval(approvalID: approval.id)))) } catch { model.actions.failure = WitWords.sentence(ErrorCode.draftGone) }
        }
    }

    private func answers(_ q: WitQuestions) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(q.questions.indices, id: \.self) { i in
                let given = q.answers.indices.contains(i) ? q.answers[i].map(WitQuestionCard.shown).joined(separator: ", ") : ""
                WitFieldRow(name: q.questions[i].question, value: approval.state == "done" && !given.isEmpty ? given : "Sans réponse")
            }
        }
        .padding(12).frame(maxWidth: .infinity, alignment: .leading).background(.fill.quaternary, in: .rect(cornerRadius: 16))
    }
}

/// Questions, one at a time: choices, and the user's own words.
struct WitQuestionCard: View {
    let approval: Core.Approval
    let form: WitQuestions
    let session: WitSession
    @State private var at = 0
    @State private var picked: [Int: Set<String>] = [:]
    @State private var words: [Int: String] = [:]

    private var question: WitQuestions.Question? { form.questions.indices.contains(at) ? form.questions[at] : nil }
    private var isLast: Bool { at == form.questions.count - 1 }
    private var isBusy: Bool { approval.state == "executing" || session.deciding.contains(approval.id) }

    var body: some View {
        WitCardFrame(title: form.server.isEmpty ? "Wit vous demande" : "\(form.server) vous demande", symbol: "questionmark.bubble") {
            VStack(alignment: .leading, spacing: 12) {
                if !form.message.isEmpty { Text(verbatim: form.message).font(.subheadline) }
                if form.questions.count > 1 { Text("Question \(at + 1) sur \(form.questions.count)").font(.footnote).foregroundStyle(.secondary) }
                if let question { ask(question) }
                if !form.server.isEmpty { Text("Vos réponses partent vers \(form.server). N'y mettez ni mot de passe ni code.").font(.footnote).foregroundStyle(.secondary) }
            }
        } buttons: {
            if at > 0 { Button { at -= 1 } label: { Text("Retour").frame(maxWidth: .infinity) }.buttonStyle(.bordered) }
            Button { (picked[at], words[at]) = (nil, nil); next() } label: { Text("Passer").frame(maxWidth: .infinity) }.buttonStyle(.bordered).disabled(question?.isRequired == true)
            Button(action: next) { Text(isLast ? "Répondre" : "Suivante").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent).disabled(answer(at).isEmpty)
        }
        .disabled(isBusy)
    }

    @ViewBuilder private func ask(_ q: WitQuestions.Question) -> some View {
        Text(verbatim: q.question).font(.body.weight(.medium)).fixedSize(horizontal: false, vertical: true)
        if !q.about.isEmpty { Text(verbatim: q.about).font(.footnote).foregroundStyle(.secondary) }
        let options = q.kind == "boolean" ? [WitQuestions.Option(label: "true"), WitQuestions.Option(label: "false")] : q.options
        VStack(spacing: 8) {
            ForEach(options, id: \.label) { o in
                let isOn = picked[at]?.contains(o.label) == true
                Button { pick(o.label, q) } label: {
                    HStack(spacing: 10) {
                        Image(systemName: isOn ? "checkmark.circle.fill" : "circle").foregroundStyle(isOn ? AnyShapeStyle(.tint) : AnyShapeStyle(.secondary))
                        VStack(alignment: .leading, spacing: 1) {
                            Text(verbatim: Self.shown(o.label)).font(.subheadline.weight(.medium))
                            if !o.about.isEmpty { Text(verbatim: o.about).font(.footnote).foregroundStyle(.secondary) }
                        }
                        Spacer(minLength: 0)
                        if o.label.hasSuffix(Self.mark) { Text("Conseillé").font(.caption).foregroundStyle(.secondary) }
                    }
                    .multilineTextAlignment(.leading)
                    .padding(.horizontal, 12).padding(.vertical, 8).frame(minHeight: 44)
                    .background(.fill.quaternary, in: .rect(cornerRadius: 14)).contentShape(.rect(cornerRadius: 14))
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(isOn ? .isSelected : [])
            }
        }
        if q.takesWords {
            TextField(options.isEmpty ? "Votre réponse" : "Ou avec vos mots", text: Binding { words[at] ?? "" } set: { words[at] = $0; if !q.takesSeveral, !$0.isEmpty { picked[at] = nil } }, axis: .vertical)
                .keyboardType(q.kind == "number" || q.kind == "integer" ? .numbersAndPunctuation : .default)
                .textFieldStyle(.roundedBorder)
        }
    }

    private func pick(_ label: String, _ q: WitQuestions.Question) {
        var now = picked[at] ?? []
        if now.remove(label) == nil { if !q.takesSeveral { now = []; words[at] = nil }; now.insert(label) }
        picked[at] = now
    }

    /// An option goes as it was written, in the order they are listed.
    private func answer(_ i: Int) -> [String] {
        let q = form.questions[i], own = (words[i] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let labels = q.kind == "boolean" ? ["true", "false"] : q.options.map(\.label)
        return labels.filter { picked[i]?.contains($0) == true } + (own.isEmpty ? [] : [own])
    }

    private func next() {
        if !isLast { at += 1; return }
        Task { await session.decide(approval, .answer(round: form.round, form.questions.indices.map(answer))) }
    }

    /// The engine asks the model to mark the option it advises so.
    private static let mark = "(Recommended)"
    static func shown(_ label: String) -> String {
        if label == "true" { return "Oui" }
        if label == "false" { return "Non" }
        return label.hasSuffix(mark) ? label.dropLast(mark.count).trimmingCharacters(in: .whitespaces) : label
    }
}

/// A rule is the computer's: here Wit can do it once, or the words of it go there.
private struct WitRuleCard: View {
    let approval: Core.Approval
    let rule: WitRule
    let question: String
    let session: WitSession
    @State private var copied = false

    private var isBusy: Bool { session.deciding.contains(approval.id) }
    /// What a forward sends, only the user sends.
    private var canDoOnce: Bool { rule.matches > 0 && rule.forwards.isEmpty }

    var body: some View {
        WitCardFrame(title: rule.name.isEmpty ? "Règle" : "Règle « \(rule.name) »", symbol: "arrow.triangle.branch") {
            VStack(alignment: .leading, spacing: 12) {
                WitFieldRow(name: "Quand", value: rule.account.isEmpty ? rule.trigger : "\(rule.trigger) (\(rule.account))")
                WitFieldRow(name: "Si", value: rule.conditions.joined(separator: "\n"))
                WitFieldRow(name: "Alors", value: rule.actions.joined(separator: "\n"))
                WitFieldRow(name: "E-mails déjà là", value: rule.matches == 0 ? "Aucun ne correspond." : (["\(rule.matches) correspond\(rule.matches > 1 ? "ent" : "")"] + rule.mail.map { "\(ReaderText.Address($0.from).shown) : \($0.subject)" }).joined(separator: "\n"))
                Text(verbatim: "Les règles tournent sur votre Mac, pas sur cet \(PairingUI.device)." + (canDoOnce ? " Ici, Wit peut le faire une fois, sur les e-mails déjà là." : " Copiez celle-ci pour la demander à Wit sur le Mac."))
                    .font(.footnote).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
                Button(copied ? "Copiée" : "Copier pour le Mac", systemImage: copied ? "checkmark" : "doc.on.doc") {
                    UIPasteboard.general.string = "Crée cette règle : \(rule.words)."
                    copied = true
                }
                .font(.subheadline).frame(minHeight: 44)
            }
        } buttons: {
            Button { Task { await session.decide(approval, .refuse) } } label: { Text("Fermer").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            if canDoOnce {
                Button { once() } label: { Text("Le faire une fois").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent)
            }
        }
        .disabled(isBusy)
    }

    /// A question over a proposal closes it (core's claim).
    private func once() { session.ask("Ne crée pas la règle. Fais-le une seule fois, sur les e-mails déjà là : \(rule.conditions.joined(separator: " ")) → \(rule.actions.joined(separator: ", puis ")).") }
}

/// What sorting did at once, with its way back.
private struct WitSortedCard: View {
    let tool: String
    let done: WitCall.Done
    @Environment(AppModel.self) private var model
    @State private var isUndone = false
    @State private var isBusy = false

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: isUndone ? "arrow.uturn.backward.circle.fill" : "checkmark.circle.fill").foregroundStyle(isUndone ? Color.secondary : .green)
            VStack(alignment: .leading, spacing: 1) {
                Text(verbatim: WitWords.sorted(tool, done.count)).font(.subheadline).strikethrough(isUndone)
                if isUndone { Text("Annulé").font(.footnote).foregroundStyle(.secondary) }
                else if !done.until.isEmpty { Text("Définitivement le \(WitDay.long(done.until))").font(.footnote).foregroundStyle(.secondary) }
            }
            Spacer(minLength: 4)
            if isBusy { ProgressView() } else if !isUndone { Button("Annuler") { Task { await undo() } }.font(.subheadline.weight(.semibold)).frame(minHeight: 44) }
        }
        .padding(.horizontal, 14).padding(.vertical, 6).frame(minHeight: 52)
        .background(.fill.quaternary, in: .rect(cornerRadius: 16))
        .task { await look() }
    }

    /// It may have been undone before, here or on the computer.
    private func look() async {
        guard !Wit.shared.isDemo, let first = done.batches.first, let record = try? await model.engine.cleanupRecord(id: first) else { return }
        isUndone = record.undone > 0 && record.undone >= record.messages
    }

    private func undo() async {
        isBusy = true
        defer { isBusy = false }
        do {
            var back = Core.UndoReceipt()
            for batch in done.batches {
                let r = try await model.engine.undoCleanup(id: batch, ids: [])
                (back.restored, back.changed, back.gone) = (back.restored + r.restored, back.changed + r.changed, back.gone + r.gone)
            }
            isUndone = back.restored > 0
            if back.gone > 0 { model.actions.failure = "\(ReaderWords.count(back.gone, "e-mail était déjà supprimé", "e-mails étaient déjà supprimés")) définitivement." }
            else if back.changed > 0 { model.actions.failure = "\(ReaderWords.count(back.changed, "e-mail a changé depuis : il reste", "e-mails ont changé depuis : ils restent")) où il\(back.changed > 1 ? "s sont" : " est")." }
        } catch { model.actions.failure = WitWords.sentence(error) }
    }
}

/// A cleanup list: what is checked is deleted for good, and comes back for a moment.
private struct WitCleanupCard: View {
    let list: Int
    @Environment(AppModel.self) private var model
    @State private var read: Core.CleanupList?
    @State private var checked: Set<Int> = []
    @State private var open: Set<Int> = []
    @State private var end: End?
    @State private var isBusy = false
    @State private var asks = false

    private enum End { case closed, gone(String), deleted(Core.DeleteReceipt, canUndo: Bool), undone(Core.UndoReceipt) }

    var body: some View {
        Group {
            switch end {
            case .closed: line("Rien n'a été supprimé.", "xmark.circle")
            case .gone(let why): line(why, "clock.badge.xmark")
            case .undone(let u): line(ReaderWords.count(u.restored, "e-mail remis en place", "e-mails remis en place") + (u.gone > 0 ? ", \(ReaderWords.count(u.gone, "déjà supprimé", "déjà supprimés"))" : ""), "arrow.uturn.backward.circle")
            case .deleted(let r, let canUndo):
                HStack {
                    line("\(ReaderWords.count(r.messages, "e-mail supprimé", "e-mails supprimés")) (\(ReaderWords.size(r.bytes)))", "checkmark.circle")
                    if canUndo { Button("Annuler") { run { end = .undone(try await model.engine.undoCleanup(id: r.batchID, ids: [])) } }.font(.subheadline.weight(.semibold)).frame(minHeight: 44).disabled(isBusy) }
                }
                .task(id: r.batchID) {
                    try? await Task.sleep(for: .seconds(max(0, r.due.date.timeIntervalSinceNow)))
                    if !Task.isCancelled, case .deleted(let r, true) = end { end = .deleted(r, canUndo: false) }
                }
            case nil: if let read { card(read) } else { ProgressView() }
            }
        }
        .task { await load() }
    }

    private func line(_ text: String, _ symbol: String) -> some View { Label(text, systemImage: symbol).font(.subheadline).foregroundStyle(.secondary) }

    private func load() async {
        guard read == nil, end == nil else { return }
        #if DEBUG
        if let demo = WitDemo.cleanup { return show(demo) }
        #endif
        do { show(try await model.engine.getCleanupList(id: list)) } catch { end = .gone(WitWords.sentence(error)) }
    }

    private func show(_ l: Core.CleanupList) {
        checked = Set(l.groups.flatMap(\.items).filter(\.checked).map(\.id))
        read = l
        if l.batchID != 0 { end = .gone("Cette liste a déjà servi.") } else if l.expires.date < .now { end = .gone(WitWords.sentence(ErrorCode.cleanupExpired) ?? "") } else if l.groups.isEmpty { end = .gone("Ces e-mails ont tous été déplacés ou supprimés depuis.") }
    }

    private func card(_ l: Core.CleanupList) -> some View {
        let items = l.groups.flatMap(\.items).filter { checked.contains($0.id) }, size = ReaderWords.size(items.reduce(0) { $0 + $1.bytes })
        return WitCardFrame(title: "Supprimer des e-mails", symbol: "trash") {
            VStack(alignment: .leading, spacing: 12) {
                if !l.reason.isEmpty { Text(verbatim: l.reason).font(.subheadline) }
                ForEach(["suggested", "maybe", "protected"], id: \.self) { kind in
                    let groups = l.groups.indices.filter { l.groups[$0].kind == kind }
                    if !groups.isEmpty {
                        Text(verbatim: ["suggested": "À supprimer", "maybe": "Peut-être encore utiles"][kind] ?? "Protégés").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                        ForEach(groups, id: \.self) { group(l.groups[$0], $0) }
                    }
                }
                Text("Ce que vous cochez quitte aussi le serveur, pour de bon.").font(.footnote).foregroundStyle(.secondary)
            }
        } buttons: {
            Button { end = .closed } label: { Text("Annuler").frame(maxWidth: .infinity) }.buttonStyle(.bordered)
            Button(role: .destructive) { asks = true } label: { Text(verbatim: "Supprimer \(items.count) (\(size))").frame(maxWidth: .infinity) }.buttonStyle(.borderedProminent).tint(.red).disabled(items.isEmpty)
        }
        .disabled(isBusy)
        .confirmationDialog("Supprimer définitivement ?", isPresented: $asks, titleVisibility: .visible) {
            Button("Supprimer \(ReaderWords.count(items.count, "e-mail", "e-mails"))", role: .destructive) {
                run {
                    let done = try await model.engine.confirmCleanup(id: l.id, ids: items.map(\.id))
                    end = .deleted(done, canUndo: done.due.date > .now)
                }
            }
        }
    }

    @ViewBuilder private func group(_ g: Core.CleanupGroup, _ i: Int) -> some View {
        let ids = Set(g.items.map(\.id)), on = ids.intersection(checked)
        let name = g.kind == "protected" ? WitWords.protection(g.protected) : g.name.isEmpty ? g.sender : g.name
        HStack(spacing: 12) {
            Button { if on == ids { checked.subtract(ids) } else { checked.formUnion(ids) } } label: {
                Image(systemName: on.isEmpty ? "circle" : on == ids ? "checkmark.circle.fill" : "minus.circle.fill").imageScale(.large).foregroundStyle(on.isEmpty ? AnyShapeStyle(.secondary) : AnyShapeStyle(.tint)).frame(width: 32, height: 44)
            }
            .buttonStyle(.plain).accessibilityLabel(Text(verbatim: name)).accessibilityValue(on.isEmpty ? "Non coché" : on == ids ? "Coché" : "Coché en partie")
            Button { withAnimation(.snappy) { if open.remove(i) == nil { open.insert(i) } } } label: {
                HStack {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(verbatim: name).font(.subheadline.weight(.medium)).lineLimit(1)
                        Text(verbatim: "\(ReaderWords.count(g.messages, "e-mail", "e-mails")) · \(ReaderWords.size(g.bytes))").font(.footnote).foregroundStyle(.secondary)
                    }
                    Spacer(minLength: 4)
                    Image(systemName: "chevron.right").imageScale(.small).foregroundStyle(.secondary).rotationEffect(.degrees(open.contains(i) ? 90 : 0))
                }
                .frame(minHeight: 44).contentShape(.rect)
            }
            .buttonStyle(.plain).accessibilityHint("Montre les messages")
        }
        if open.contains(i) {
            ForEach(g.items, id: \.id) { item in
                Toggle(isOn: Binding { checked.contains(item.id) } set: { if $0 { checked.insert(item.id) } else { checked.remove(item.id) } }) {
                    Text(verbatim: item.subject.isEmpty ? "(Sans objet)" : item.subject).font(.footnote).lineLimit(1)
                }
                .padding(.leading, 44)
            }
        }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        isBusy = true
        Task {
            do { try await body() } catch {
                model.actions.failure = WitWords.sentence(error)
                // As it is now says the rest: expired, or confirmed elsewhere.
                read = nil
                await load()
            }
            isBusy = false
        }
    }
}
