import GodwitKit
import SwiftUI

/// The attributes a mail can carry; anything else pasted in goes. A link takes
/// the tint, as the editor does not show one by itself.
struct MailFormat: AttributedTextFormattingDefinition {
    struct Scope: AttributeScope {
        let font: AttributeScopes.SwiftUIAttributes.FontAttribute
        let foregroundColor: AttributeScopes.SwiftUIAttributes.ForegroundColorAttribute
        let underlineStyle: AttributeScopes.SwiftUIAttributes.UnderlineStyleAttribute
        let strikethroughStyle: AttributeScopes.SwiftUIAttributes.StrikethroughStyleAttribute
        let link: AttributeScopes.FoundationAttributes.LinkAttribute
    }

    struct LinkColor: AttributedTextValueConstraint {
        typealias Scope = MailFormat.Scope
        typealias AttributeKey = AttributeScopes.SwiftUIAttributes.ForegroundColorAttribute
        func constrain(_ container: inout Attributes) { container.foregroundColor = container.link == nil ? nil : .accentColor }
    }

    var body: some AttributedTextFormattingDefinition<Scope> { LinkColor() }
}

/// Bold and italic are fonts to the editor.
enum MailFont {
    typealias Underline = AttributeScopes.SwiftUIAttributes.UnderlineStyleAttribute
    typealias Strikethrough = AttributeScopes.SwiftUIAttributes.StrikethroughStyleAttribute

    static func font(bold: Bool, italic: Bool) -> Font? {
        switch (bold, italic) {
        case (false, false): nil
        case (true, false): .body.bold()
        case (false, true): .body.italic()
        case (true, true): .body.bold().italic()
        }
    }

    static func traits(_ font: Font?, _ context: Font.Context?) -> (bold: Bool, italic: Bool) {
        guard let font else { return (false, false) }
        for (b, i) in [(true, false), (false, true), (true, true)] where font == self.font(bold: b, italic: i) { return (b, i) }
        guard let r = context.map(font.resolve) else { return (false, false) }
        return (r.isBold, r.isItalic)
    }
}

extension AttributedString {
    init(_ rich: RichText) {
        self.init()
        for run in rich.runs {
            var part = AttributedString(run.text)
            part.font = MailFont.font(bold: run.bold, italic: run.italic)
            if run.underline { part[MailFont.Underline.self] = .single }
            if run.strikethrough { part[MailFont.Strikethrough.self] = .single }
            if !run.link.isEmpty { part.link = URL(string: run.link) }
            append(part)
        }
    }
}

extension RichText {
    init(_ text: AttributedString, fonts: Font.Context?) {
        self.init(text.runs.map { run in
            let (bold, italic) = MailFont.traits(run.font, fonts)
            return Run(String(text[run.range].characters), bold: bold, italic: italic, underline: run[MailFont.Underline.self] != nil,
                       strikethrough: run[MailFont.Strikethrough.self] != nil, link: run.link?.absoluteString ?? "")
        })
    }
}

/// The text of the mail, and above the keyboard the styles it can have.
struct BodyEditor: View {
    @Bindable var session: DraftSession
    var focus: FocusState<ComposeFocus?>.Binding

    @Environment(\.fontResolutionContext) private var fonts
    @State private var selection = AttributedTextSelection()
    @State private var link: String?
    @State private var linked = AttributedTextSelection()
    @State private var wit: WitWriter?

    var body: some View {
        Group {
            if session.isPlain {
                TextEditor(text: Binding { String(session.text.characters) } set: { session.text = AttributedString($0) })
                    .font(.body.monospaced())
                    .toolbar { if focus.wrappedValue == .body { ToolbarItemGroup(placement: .keyboard) { witButton; Spacer(); hide } } }
            } else {
                TextEditor(text: $session.text, selection: $selection)
                    .attributedTextFormattingDefinition(MailFormat())
                    .onChange(of: session.text) { old, new in follow(old, new) }
                    .toolbar { if focus.wrappedValue == .body { ToolbarItemGroup(placement: .keyboard) { styles } } }
            }
        }
        .focused(focus, equals: .body)
        // The menu bar's Format acts on the text that has the keyboard.
        .focusedValue(session)
        .onChange(of: session.styleAsked) { _, asked in
            guard let asked else { return }
            session.styleAsked = nil
            apply(asked)
        }
        .scrollDisabled(true)
        .scrollContentBackground(.hidden)
        .fixedSize(horizontal: false, vertical: true)
        .frame(minHeight: 160, alignment: .top)
        .accessibilityLabel("Message")
        .sheet(item: $wit) { WitWriteSheet(writer: $0) }
        #if DEBUG
        .onAppear { if let demo = WitDemo.writer { wit = demo(session) } }
        #endif
        .onChange(of: fonts, initial: true) { session.fonts = fonts }
        .alert("Ajouter un lien", isPresented: Binding { link != nil } set: { if !$0 { link = nil } }) {
            TextField("https://", text: Binding { link ?? "" } set: { link = $0 }).keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
            Button("Ajouter") { addLink(link ?? "") }
            if hasLink { Button("Supprimer le lien", role: .destructive) { setLink(nil) } }
            Button("Annuler", role: .cancel) {}
        }
    }

    // MARK: Styles

    /// On the selected text, or on all of it.
    private var witButton: some View {
        Button("Écrire avec Wit", systemImage: "sparkles") { wit = WitWriter(session, selection: session.isPlain ? nil : selected) }
            .labelStyle(.iconOnly)
            // A file that joins the draft meanwhile makes a new revision, and Wit's text is for the one before.
            .disabled(session.isLocked || !session.incoming.isEmpty)
    }

    private var hide: some View { button("Masquer le clavier", "keyboard.chevron.compact.down", on: false) { focus.wrappedValue = nil } }

    @ViewBuilder private var styles: some View {
        witButton
        let typing = selection.typingAttributes(in: session.text)
        let traits = MailFont.traits(typing.font, fonts)
        style("Gras", "bold", on: traits.bold) { $0.font = MailFont.font(bold: !traits.bold, italic: MailFont.traits($0.font, fonts).italic) }
        style("Italique", "italic", on: traits.italic) { $0.font = MailFont.font(bold: MailFont.traits($0.font, fonts).bold, italic: !traits.italic) }
        let underlined = typing[MailFont.Underline.self] != nil
        style("Souligné", "underline", on: underlined) { $0[MailFont.Underline.self] = underlined ? nil : .single }
        let struck = typing[MailFont.Strikethrough.self] != nil
        style("Barré", "strikethrough", on: struck) { $0[MailFont.Strikethrough.self] = struck ? nil : .single }
        // One button for both: nine of 44 points are wider than most iPhones.
        Menu("Listes", systemImage: "list.bullet") {
            Button("Liste à puces", systemImage: "list.bullet") { toggle(.bullet) }
            Button("Liste numérotée", systemImage: "list.number") { toggle(.number) }
        }
        .labelStyle(.iconOnly).foregroundStyle(.primary)
        button("Lien", "link", on: typing.link != nil) {
            linked = selection // the alert takes the focus, and the selection with it
            link = typing.link?.absoluteString ?? ""
        }
        .keyboardShortcut("k")
        Spacer()
        hide
    }

    private func apply(_ style: DraftSession.Style) {
        guard !session.isPlain else { return }
        let typing = selection.typingAttributes(in: session.text), traits = MailFont.traits(typing.font, fonts)
        let (underlined, struck) = (typing[MailFont.Underline.self] != nil, typing[MailFont.Strikethrough.self] != nil)
        switch style {
        case .bullets: toggle(.bullet)
        case .numbers: toggle(.number)
        case .bold, .italic, .underline, .strikethrough:
            session.text.transformAttributes(in: &selection) { a in
                let now = MailFont.traits(a.font, fonts)
                switch style {
                case .bold: a.font = MailFont.font(bold: !traits.bold, italic: now.italic)
                case .italic: a.font = MailFont.font(bold: now.bold, italic: !traits.italic)
                case .underline: a[MailFont.Underline.self] = underlined ? nil : .single
                default: a[MailFont.Strikethrough.self] = struck ? nil : .single
                }
            }
        }
    }

    private func style(_ label: LocalizedStringKey, _ image: String, on: Bool, _ change: @escaping (inout AttributeContainer) -> Void) -> some View {
        button(label, image, on: on) { session.text.transformAttributes(in: &selection) { change(&$0) } }
    }

    private func button(_ label: LocalizedStringKey, _ image: String, on: Bool, _ action: @escaping () -> Void) -> some View {
        Button(label, systemImage: image, action: action)
            .labelStyle(.iconOnly)
            .foregroundStyle(on ? AnyShapeStyle(.tint) : AnyShapeStyle(.primary))
            .accessibilityAddTraits(on ? .isSelected : [])
    }

    private var hasLink: Bool { linked.typingAttributes(in: session.text).link != nil }

    private func addLink(_ typed: String) {
        let s = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        let full = RichTextLink.normalised(s)
        guard let url = full.flatMap({ URL(string: $0) }) else {
            if !s.isEmpty { session.notice = .init(title: "Lien non valide", message: "Écrivez une adresse web ou une adresse e-mail.") }
            return
        }
        setLink(url, text: s)
    }

    private func setLink(_ url: URL?, text: String = "") {
        selection = linked
        if case .insertionPoint = selection.indices(in: session.text), url != nil {
            var part = AttributedString(text)
            part.link = url
            session.text.replaceSelection(&selection, with: part)
        } else {
            session.text.transformAttributes(in: &selection) { $0.link = url }
        }
        focus.wrappedValue = .body
    }

    // MARK: Lists

    private func toggle(_ style: ListEditing.Style) {
        let range = selected
        apply(ListEditing.toggle(style, in: String(session.text.characters), selection: range), caret: range.isEmpty ? range.lowerBound : nil)
    }

    /// The selection in characters, from its first to its last.
    private var selected: Range<Int> {
        let text = session.text.characters
        func offset(_ i: AttributedString.Index) -> Int { text.distance(from: text.startIndex, to: i) }
        return switch selection.indices(in: session.text) {
        case .insertionPoint(let i): offset(i)..<offset(i)
        case .ranges(let r): r.ranges.first.map { offset($0.lowerBound)..<offset(r.ranges.last!.upperBound) } ?? text.count..<text.count
        }
    }

    /// Return and Backspace in a list, and the fonts of what was pasted.
    private func follow(_ old: AttributedString, _ new: AttributedString) {
        let grown = new.characters.count - old.characters.count
        if abs(grown) == 1 {
            var caret: Int?
            if case .insertionPoint(let i) = selection.indices(in: new) { caret = new.characters.distance(from: new.startIndex, to: i) }
            let edits = ListEditing.follow(from: String(old.characters), to: String(new.characters), caret: caret)
            // Until the selection has caught up, the end of what was typed is where the two texts part.
            apply(edits, caret: edits.isEmpty ? nil : caret ?? zip(old.characters, new.characters).prefix { $0 == $1 }.count + 1)
        } else if grown > 1 {
            let foreign = new.runs.filter { run in
                guard let font = run.font else { return false }
                let (b, i) = MailFont.traits(font, fonts)
                return font != MailFont.font(bold: b, italic: i)
            }
            guard !foreign.isEmpty else { return }
            session.text.transform(updating: &selection) { text in
                for run in foreign {
                    let (b, i) = MailFont.traits(run.font, fonts)
                    text[run.range].font = MailFont.font(bold: b, italic: i)
                }
            }
        }
    }

    /// edits come last first, so each range still holds when its turn comes.
    private func apply(_ edits: [ListEditing.Edit], caret: Int?) {
        guard !edits.isEmpty else { return }
        let typing = selection.typingAttributes(in: session.text)
        session.text.transform(updating: &selection) { text in
            for e in edits {
                let start = text.characters.index(text.startIndex, offsetBy: e.range.lowerBound)
                let end = text.characters.index(start, offsetBy: e.range.count)
                text.characters.replaceSubrange(start..<end, with: e.text)
            }
        }
        guard let caret else { return }
        let at = min(ListEditing.moved(caret, by: edits), session.text.characters.count)
        selection = AttributedTextSelection(insertionPoint: session.text.characters.index(session.text.startIndex, offsetBy: at), typingAttributes: typing)
    }
}
