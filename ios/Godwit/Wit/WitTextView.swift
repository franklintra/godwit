import GodwitKit
import SwiftUI

/// An answer's text. Each block is a view of its own, drawn again only when it
/// changes: while an answer comes, that is the last one.
struct WitTextView: View {
    let text: WitText
    /// The mail it can cite, by number.
    var mail: [Int: Core.Cited] = [:]

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(text.blocks) { block in
                WitBlockView(block: block, card: card(block)).equatable()
                    .padding(.top, block.id == 0 ? 0 : gap(before: block))
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func card(_ block: WitBlock) -> Core.Cited? { if case .card(let n) = block.kind { mail[n] } else { nil } }

    /// The items of a list stand closer than paragraphs, and a title is near what it heads.
    private func gap(before block: WitBlock) -> CGFloat {
        let last = text.blocks[block.id - 1]
        switch (last.kind, block.kind) {
        case (.item, .item), (.heading, _): return 6
        case (.card, .card): return 8
        case (_, .heading): return 18
        default: return 12
        }
    }
}

struct WitBlockView: View, Equatable {
    let block: WitBlock
    /// The mail that a card names.
    var card: Core.Cited?

    nonisolated static func == (a: Self, b: Self) -> Bool { a.block == b.block && a.card == b.card }

    var body: some View {
        content.padding(.leading, CGFloat(block.depth) * 20)
    }

    @ViewBuilder private var content: some View {
        switch block.kind {
        case .paragraph: text
        case .heading: text.font(.headline).accessibilityAddTraits(.isHeader)
        case .item(let marker):
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(verbatim: marker).foregroundStyle(.secondary).monospacedDigit().frame(minWidth: 14, alignment: .trailing)
                text
            }
            .accessibilityElement(children: .combine)
        case .quote:
            text.foregroundStyle(.secondary).padding(.leading, 12)
                .overlay(alignment: .leading) { Capsule().fill(.tertiary).frame(width: 3) }
        case .code:
            ScrollView(.horizontal) { Text(verbatim: block.code).font(.callout.monospaced()).padding(12) }
                .background(.fill.quaternary, in: .rect(cornerRadius: 12))
                .contextMenu { Button("Copier", systemImage: "doc.on.doc") { UIPasteboard.general.string = block.code } }
        case .table(let rows): table(rows)
        case .rule: Divider()
        case .card(let n): if let card { WitMailCard(mail: card) } else { Text(verbatim: "[\(n)]").foregroundStyle(.secondary) }
        }
    }

    private var text: some View { Text(Self.inline(block.runs)).fixedSize(horizontal: false, vertical: true) }

    private func table(_ rows: [[[WitRun]]]) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 8) {
                ForEach(rows.indices, id: \.self) { i in
                    GridRow { ForEach(rows[i].indices, id: \.self) { Text(Self.inline(rows[i][$0])).fontWeight(i == 0 ? .semibold : nil) } }
                    if i == 0 { Divider() }
                }
            }
            .font(.callout)
            .padding(12)
        }
        .background(.fill.quaternary, in: .rect(cornerRadius: 12))
    }

    /// A cite is a small number that opens its mail (WitLinks).
    static func inline(_ runs: [WitRun]) -> AttributedString {
        var out = AttributedString()
        for run in runs {
            if let n = run.cite {
                // Joined to the word before it, and a space of its own around the number.
                var cite = AttributedString("\u{2060}\u{2009}\(n)\u{2009}")
                cite.link = WitLinks.url(cite: n)
                cite.font = .caption2.weight(.semibold)
                cite.baselineOffset = 4
                cite.foregroundColor = .secondary
                cite.backgroundColor = Color(.secondarySystemFill)
                out += cite
                continue
            }
            var part = AttributedString(run.text)
            var intent: InlinePresentationIntent = []
            if run.bold { intent.insert(.stronglyEmphasized) }
            if run.italic { intent.insert(.emphasized) }
            if run.code { intent.insert(.code) }
            if run.strikethrough { intent.insert(.strikethrough) }
            if !intent.isEmpty { part.inlinePresentationIntent = intent }
            if !run.link.isEmpty { part.link = URL(string: run.link) }
            out += part
        }
        return out
    }
}

/// What a tap in an answer leads to.
enum WitLinks {
    private static let scheme = "godwit-cite"
    static func url(cite n: Int) -> URL? { URL(string: "\(scheme):\(n)") }
    static func cite(_ url: URL) -> Int? { url.scheme == scheme ? Int(url.absoluteString.dropFirst(scheme.count + 1)) : nil }
}

extension View {
    /// Cites open their mail; an address of the web is shown in full first, as
    /// the model wrote it, maybe with a mail's words.
    func witLinks(mail: @escaping (Int) -> Void) -> some View { modifier(WitLinkOpener(mail: mail)) }
}

private struct WitLinkOpener: ViewModifier {
    let mail: (Int) -> Void
    @Environment(Router.self) private var router
    @State private var asked: URL?

    func body(content: Content) -> some View {
        content
            .environment(\.openURL, OpenURLAction { url in
                if let n = WitLinks.cite(url) { mail(n) } else if url.scheme == "mailto" { router.sheet = .compose(.init(start: .mailto(url))) } else if ["http", "https"].contains(url.scheme) { asked = url }
                return .handled
            })
            .alert("Ouvrir ce lien ?", isPresented: Binding { asked != nil } set: { if !$0 { asked = nil } }, presenting: asked) { url in
                Button("Annuler", role: .cancel) {}
                Button("Copier le lien") { UIPasteboard.general.string = url.absoluteString }
                Button("Ouvrir") { UIApplication.shared.open(url) }
            } message: { Text(verbatim: "Wit a écrit ce lien :\n\n\($0.absoluteString.prefix(400))") }
    }
}

/// A mail Wit speaks of: a tap opens it.
struct WitMailCard: View {
    let mail: Core.Cited
    @Environment(\.witMail) private var actions
    private var sender: String { ReaderText.Address(mail.from).shown }

    var body: some View {
        Button { actions.open(mail.messageID) } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(verbatim: sender).font(.subheadline.weight(.semibold)).lineLimit(1)
                    Spacer(minLength: 4)
                    if !mail.date.isZero { Text(verbatim: ReaderWords.short(mail.date.date)).font(.footnote).foregroundStyle(.secondary) }
                }
                Text(verbatim: mail.subject.isEmpty ? "(Sans objet)" : mail.subject).font(.subheadline).lineLimit(2)
                if mail.gone { Text("Cet e-mail n'est plus là.").font(.footnote).foregroundStyle(.secondary) }
                else if !mail.snippet.isEmpty { Text(verbatim: mail.snippet).font(.footnote).foregroundStyle(.secondary).lineLimit(2) }
            }
            .multilineTextAlignment(.leading)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(12)
            .background(.fill.quaternary, in: .rect(cornerRadius: 16))
            .contentShape(.rect(cornerRadius: 16))
        }
        .buttonStyle(.plain)
        .disabled(mail.gone)
        .contextMenu {
            if !mail.gone {
                Button("Ouvrir", systemImage: "envelope") { actions.open(mail.messageID) }
                Button("Citer dans la question", systemImage: "text.quote") { actions.quote(Core.Citation(mail)) }
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityHint(mail.gone ? "" : "Ouvre le message")
    }
}

/// What a conversation does with a mail it names.
struct WitMailActions {
    var open: @MainActor (Int) -> Void = { _ in }
    var quote: @MainActor (Core.Citation) -> Void = { _ in }
}

extension EnvironmentValues { @Entry var witMail = WitMailActions() }
