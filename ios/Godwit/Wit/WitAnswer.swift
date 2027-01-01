import GodwitKit
import SwiftUI

/// A question and its answer.
struct WitTurnView: View, Equatable {
    let turn: WitTurn
    let mail: [Int: Core.Cited]
    let session: WitSession
    /// Only the last one can be asked again as it is.
    let isLast: Bool

    nonisolated static func == (a: Self, b: Self) -> Bool { a.turn == b.turn && a.mail == b.mail && a.isLast == b.isLast && a.session === b.session }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            WitQuestion(turn: turn, session: session)
            ForEach(suspects, id: \.messageID) { suspect($0) }
            ForEach(pieces) { piece in
                switch piece.content {
                case .text(let text): WitTextView(text: text, mail: mail)
                case .work(let parts): WitWork(parts: parts, turn: turn, isLast: piece.id == pieces.last { $0.isWork }?.id)
                case .call(let call): WitCallView(call: call, mail: mail, session: session, question: turn.question)
                }
            }
            if turn.isLive { if !isMoving { WitThinking() } } else { ending }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    // MARK: The pieces of an answer

    struct Piece: Identifiable {
        enum Content { case text(WitText), work([WitPart]), call(WitCall) }
        /// The place of its first part: it stays as the answer grows.
        let id: Int
        var content: Content
        var isWork: Bool { if case .work = content { true } else { false } }
    }

    /// Thoughts and calls in a row are one line; a call that the user decides, or
    /// that has something to show, stands by itself.
    private var pieces: [Piece] {
        var out: [Piece] = []
        for (i, part) in turn.parts.enumerated() {
            switch part {
            case .text(let text):
                if !text.blocks.isEmpty { out.append(Piece(id: i, content: .text(text))) }
            case .call(let call) where call.approval != nil || call.cleanupList != nil || call.sorted != nil:
                out.append(Piece(id: i, content: .call(call)))
            case .call, .thought:
                if case .work(let parts)? = out.last?.content { out[out.count - 1].content = .work(parts + [part]) } else { out.append(Piece(id: i, content: .work([part]))) }
            }
        }
        return out
    }

    /// Something of the answer shows that it goes on: words, or a step under way.
    private var isMoving: Bool {
        switch turn.parts.last {
        case .text(let text): text.isOpen && !text.blocks.isEmpty
        case .thought: true
        case .call(let call): call.phase == .running
        case nil: false
        }
    }

    private var suspects: [Core.Cited] { turn.shown.filter(\.suspect) }

    private func suspect(_ c: Core.Cited) -> some View {
        ReaderNotice(icon: "exclamationmark.shield", color: .orange) {
            VStack(alignment: .leading, spacing: 2) {
                Text("Un e-mail donne des ordres à Wit").font(.subheadline.weight(.semibold))
                Text(verbatim: "« \(c.subject.isEmpty ? "Sans objet" : c.subject) », de \(ReaderText.Address(c.from).shown). Wit l'a lu sans les suivre.").font(.footnote).foregroundStyle(.secondary)
            }
        }
    }

    // MARK: Its end

    @ViewBuilder private var ending: some View {
        if turn.isStopped || !turn.failed.isEmpty {
            ReaderNotice(icon: turn.isStopped ? "stop.circle" : "exclamationmark.triangle", color: turn.isStopped ? .secondary : .orange) {
                VStack(alignment: .leading, spacing: 0) {
                    Text(verbatim: turn.isStopped ? "Réponse arrêtée" : WitWords.failure(turn.failed)).font(.subheadline).fixedSize(horizontal: false, vertical: true)
                    if isLast { Button("Réessayer") { session.retry(turn) }.font(.subheadline).frame(minHeight: 44) }
                }
            }
        }
        if turn.waiting.isEmpty, !turn.text.isEmpty { WitAnswerBar(turn: turn, session: session) }
    }
}

/// The question, as a message of the user.
private struct WitQuestion: View {
    let turn: WitTurn
    let session: WitSession

    var body: some View {
        VStack(alignment: .trailing, spacing: 6) {
            ForEach(turn.quoted, id: \.messageID) { WitChip(mail: $0) }
            Text(verbatim: turn.question)
                .padding(.horizontal, 14).padding(.vertical, 9)
                .foregroundStyle(.white)
                .background(.tint, in: .rect(cornerRadius: 20))
                .contextMenu {
                    Button("Copier", systemImage: "doc.on.doc") { UIPasteboard.general.string = turn.question }
                    if turn.canAskAgain || turn.isStopped || !turn.failed.isEmpty { Button("Modifier", systemImage: "pencil") { session.edit(turn) }.disabled(session.talk.isLive) }
                }
                .accessibilityLabel(Text(verbatim: "Vous : \(turn.question)"))
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 48)
    }
}

/// A mail that a question is about. onRemove shows a cross.
struct WitChip: View {
    let mail: Core.Citation
    var onRemove: (() -> Void)?
    private var name: String { mail.subject.isEmpty ? ReaderText.Address(mail.from).shown : mail.subject }

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "envelope").foregroundStyle(.secondary)
            // In a row that scrolls, nothing else would cut a long subject.
            Text(verbatim: WitWords.clip(name, 36)).lineLimit(1).strikethrough(mail.gone)
            if let onRemove {
                Button("Retirer \(name)", systemImage: "xmark.circle.fill", action: onRemove).labelStyle(.iconOnly).foregroundStyle(.secondary)
                    .frame(width: 36, height: 44).contentShape(.rect).padding(.vertical, -6)
            }
        }
        .font(.footnote)
        .padding(.leading, 10).padding(.trailing, onRemove == nil ? 10 : 2).frame(minHeight: 32)
        .background(.fill.tertiary, in: .capsule)
        .accessibilityElement(children: onRemove == nil ? .combine : .contain)
    }
}

/// Before the first word.
private struct WitThinking: View {
    var body: some View {
        HStack(spacing: 8) { ProgressView().controlSize(.small); Text("Wit réfléchit…") }.font(.subheadline).foregroundStyle(.secondary)
    }
}

/// What Wit thought and looked up, as one quiet line that unfolds.
private struct WitWork: View {
    let parts: [WitPart]
    let turn: WitTurn
    /// The last such line of the answer has its time.
    let isLast: Bool
    @State private var isOpen = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button { withAnimation(.snappy) { isOpen.toggle() } } label: {
                HStack(spacing: 8) {
                    if isRunning { ProgressView().controlSize(.small) } else { Image(systemName: hasFailed ? "exclamationmark.circle" : symbol) }
                    Text(verbatim: line).lineLimit(1)
                    Image(systemName: "chevron.right").imageScale(.small).rotationEffect(.degrees(isOpen ? 90 : 0))
                }
                .frame(minHeight: 44).contentShape(.rect)
            }
            .buttonStyle(.plain).padding(.vertical, -6)
            .accessibilityHint(isOpen ? "Cache les étapes" : "Montre les étapes")
            if isOpen { VStack(alignment: .leading, spacing: 10) { ForEach(parts.indices, id: \.self) { step(parts[$0]) } }.padding(.leading, 24) }
        }
        .font(.subheadline).foregroundStyle(.secondary)
    }

    private var calls: [WitCall] { parts.compactMap { if case .call(let c) = $0 { c } else { nil } } }
    private var isRunning: Bool {
        guard turn.isLive, parts.last == turn.parts.last else { return false }
        if case .call(let c)? = parts.last { return c.phase == .running }
        return true
    }
    private var hasFailed: Bool { !calls.isEmpty && calls.allSatisfy { if case .failed = $0.phase { true } else { false } } }
    private var symbol: String { Set(calls.map { WitWords.symbol($0.name) }).count == 1 ? WitWords.symbol(calls[0].name) : calls.isEmpty ? "brain" : "checklist" }

    /// While it goes on, the step under way; then the steps in a word, with the time.
    private var line: String {
        if isRunning {
            if case .call(let c)? = parts.last { return WitWords.line([c], isLive: true) + "…" }
            if case .thought(let t)? = parts.last { let title = WitWords.title(ofThought: t, isLive: true); return title.isEmpty ? "Réflexion…" : title }
        }
        let time = isLast && turn.elapsed > .zero ? " · \(WitWords.duration(turn.elapsed))" : ""
        if calls.isEmpty { return "Réflexion" + time }
        return (Set(calls.map(\.name)).count == 1 ? WitWords.line(calls, isLive: false) : "\(calls.count) étapes") + time
    }

    @ViewBuilder private func step(_ part: WitPart) -> some View {
        switch part {
        case .text: EmptyView()
        case .thought(let text): Text(verbatim: text.trimmingCharacters(in: .whitespacesAndNewlines).replacing("**", with: "")).font(.footnote).textSelection(.enabled)
        case .call(let call):
            VStack(alignment: .leading, spacing: 2) {
                Label(WitWords.line([call], isLive: call.phase == .running), systemImage: WitWords.symbol(call.name))
                if case .failed(let why) = call.phase { Text(verbatim: WitWords.toolFailure(why)).font(.footnote).foregroundStyle(.orange) }
                let found = turn.shown.filter { $0.callIDs.contains(call.id) }
                if !found.isEmpty {
                    Text(verbatim: found.prefix(6).map { ReaderText.Address($0.from).shown }.reduce(into: [String]()) { if !$0.contains($1) { $0.append($1) } }.joined(separator: ", ") + (found.count > 6 ? "…" : ""))
                        .font(.footnote).lineLimit(2)
                }
            }
        }
    }
}

/// Under an answer: copy it, ask again, and the mail it cites.
private struct WitAnswerBar: View {
    let turn: WitTurn
    let session: WitSession
    @State private var copied = false
    @State private var showsMail = false

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 4) {
                icon(copied ? "Copié" : "Copier", copied ? "checkmark" : "doc.on.doc") {
                    UIPasteboard.general.string = turn.text
                    copied = true
                }
                .sensoryFeedback(.success, trigger: copied) { _, now in now }
                .task(id: copied) { if copied { try? await Task.sleep(for: .seconds(2)); copied = false } }
                if turn.canAskAgain { icon("Répondre autrement", "arrow.clockwise") { session.retry(turn) }.disabled(session.talk.isLive) }
                let cited = turn.cited
                if !cited.isEmpty {
                    Button { withAnimation(.snappy) { showsMail.toggle() } } label: {
                        HStack(spacing: 4) {
                            Text(verbatim: cited.count == 1 ? "1 e-mail cité" : "\(cited.count) e-mails cités")
                            Image(systemName: "chevron.down").imageScale(.small).rotationEffect(.degrees(showsMail ? 180 : 0))
                        }
                        .frame(minHeight: 44).contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                }
                Spacer(minLength: 0)
                if turn.masked + turn.warned > 0 { masking }
            }
            .font(.footnote).foregroundStyle(.secondary)
            if showsMail { ForEach(turn.cited, id: \.messageID) { c in HStack(alignment: .top, spacing: 8) { Text(c.n, format: .number).font(.caption.weight(.semibold)).foregroundStyle(.secondary).padding(.top, 14); WitMailCard(mail: c) } } }
        }
    }

    private var masking: some View {
        Menu {
            Text("Des clés, des numéros ou des adresses ont été remplacés avant l'envoi au modèle, puis remis dans la réponse.")
        } label: { Label(ReaderWords.count(turn.masked + turn.warned, "donnée masquée", "données masquées"), systemImage: "eye.slash").frame(minHeight: 44) }
    }

    private func icon(_ title: String, _ symbol: String, _ act: @escaping () -> Void) -> some View {
        Button(title, systemImage: symbol, action: act).labelStyle(.iconOnly).buttonStyle(.plain).frame(width: 40, height: 44).contentShape(.rect)
    }
}
