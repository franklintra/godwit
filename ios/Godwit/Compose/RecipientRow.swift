import GodwitKit
import SwiftUI

/// Where the cursor is in the sheet.
enum ComposeFocus: Hashable { case to, cc, bcc, subject, body }

/// « À : » with its addresses as chips, and the contacts that match what is typed.
struct RecipientRow<Accessory: View>: View {
    let label: LocalizedStringKey
    let row: ComposeFocus
    @Binding var list: [String]
    let session: DraftSession
    var focus: FocusState<ComposeFocus?>.Binding
    /// Tab and Shift-Tab.
    let move: (Int) -> Void
    @ViewBuilder var accessory: Accessory

    @State private var selected: String?
    @State private var found: [Core.ContactCompletion] = []
    @State private var active = 0
    /// Moves to draw the field again, with its invisible start.
    @State private var restored = 0

    private var typed: String { session.typed[row] ?? "" }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .top, spacing: 8) {
                Text(label).foregroundStyle(.secondary).frame(minHeight: 32)
                FlowLayout(spacing: 6) {
                    ForEach(list, id: \.self) { chip($0) }
                    field
                }
                accessory
            }
            .padding(.horizontal).padding(.vertical, 6)
            .frame(minHeight: 44)
            .contentShape(.rect)
            .onTapGesture { focus.wrappedValue = row }
            Divider().padding(.leading)
            if focus.wrappedValue == row { matches }
        }
        .task(id: typed) { await search() }
        .onChange(of: focus.wrappedValue) { old, _ in
            guard old == row, focus.wrappedValue != row else { return }
            selected = nil
            if !typed.isEmpty { session.commit(typed, in: row) }
        }
    }

    // MARK: Chips

    private func chip(_ entry: String) -> some View {
        let valid = Addresses.isValid(entry), chosen = selected == entry
        return Text(verbatim: valid ? Addresses.display(entry) : entry)
            .lineLimit(1)
            .padding(.horizontal, 10).padding(.vertical, 5)
            .foregroundStyle(chosen ? AnyShapeStyle(.white) : valid ? AnyShapeStyle(.tint) : AnyShapeStyle(.red))
            .background(chosen ? AnyShapeStyle(.tint) : valid ? AnyShapeStyle(.tint.opacity(0.12)) : AnyShapeStyle(.red.opacity(0.12)), in: .capsule)
            .contentShape(.rect.inset(by: -6))
            .onTapGesture {
                selected = chosen ? nil : entry
                focus.wrappedValue = row
            }
            .contextMenu {
                Section(valid ? Addresses.key(entry) : entry) {
                    Button("Copier l'adresse", systemImage: "doc.on.doc") { UIPasteboard.general.string = Addresses.key(entry) }
                    Button("Supprimer", systemImage: "trash", role: .destructive) { remove(entry) }
                }
            }
            .accessibilityElement()
            .accessibilityLabel(Text(verbatim: valid ? entry : "\(entry), adresse à corriger"))
            .accessibilityAddTraits(chosen ? [.isButton, .isSelected] : .isButton)
            .accessibilityAction(named: "Supprimer") { remove(entry) }
    }

    private func remove(_ entry: String) {
        list.removeAll { $0 == entry }
        if selected == entry { selected = nil }
    }

    // MARK: Typing

    private var field: some View {
        _ = restored
        return TextField(text: Binding { RecipientTyping.anchor + typed } set: { change(to: $0) }) { Text(label) }
            .focused(focus, equals: row)
            .keyboardType(.emailAddress)
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .submitLabel(.next)
            .frame(minWidth: 90, minHeight: 32)
            .onSubmit(submit)
            .onKeyPress(keys: [.tab], phases: .down) { press in
                if press.modifiers.isEmpty, pick() { return .handled }
                move(press.modifiers.contains(.shift) ? -1 : 1)
                return .handled
            }
            .onKeyPress(.downArrow) { step(1) }
            .onKeyPress(.upArrow) { step(-1) }
            .onKeyPress(.escape) {
                guard !found.isEmpty || selected != nil else { return .ignored }
                (found, selected) = ([], nil)
                return .handled
            }
    }

    private func change(to value: String) {
        switch RecipientTyping.change(to: value, typed: typed) {
        case .backspace:
            // As in Mail: the first one selects, the second one deletes.
            if let selected { remove(selected) } else { selected = list.last }
            restored += 1
        case .text(let text):
            guard text != typed else { return }
            selected = nil
            if Addresses.isComplete(text) || text.last == " " && Addresses.isValid(text) { session.commit(text, in: row) } else { session.typed[row] = text }
        }
    }

    private func submit() {
        if pick() { return }
        if typed.isEmpty { move(1); return }
        session.commit(typed, in: row)
        focus.wrappedValue = row // stays for the next address
    }

    // MARK: Contacts

    private var matches: some View {
        ForEach(Array(found.enumerated()), id: \.element) { i, contact in
            Button { take(contact) } label: {
                VStack(alignment: .leading) {
                    if !contact.name.isEmpty { Text(verbatim: contact.name) }
                    Text(verbatim: contact.address).font(contact.name.isEmpty ? .body : .subheadline).foregroundStyle(contact.name.isEmpty ? .primary : .secondary)
                }
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .padding(.horizontal)
                .background(i == active ? AnyShapeStyle(.fill.quaternary) : AnyShapeStyle(.clear))
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            Divider().padding(.leading)
        }
    }

    private func search() async {
        let query = typed.trimmingCharacters(in: .whitespaces)
        guard !query.isEmpty else { found = []; return }
        try? await Task.sleep(for: .milliseconds(120))
        guard !Task.isCancelled, let all = try? await session.engine.completeContacts(query: query, limit: 8), !Task.isCancelled else { return }
        let taken = Set(list.map(Addresses.key))
        found = all.filter { !taken.contains(Addresses.key($0.address)) }
        active = Addresses.isValid(query) ? -1 : 0 // a whole address is meant as it is typed
    }

    private func step(_ by: Int) -> KeyPress.Result {
        guard !found.isEmpty else { return .ignored }
        active = (max(active, by > 0 ? -1 : 0) + by + found.count) % found.count
        return .handled
    }

    /// Takes the contact that is highlighted, if one is.
    private func pick() -> Bool {
        guard !typed.isEmpty, found.indices.contains(active) else { return false }
        take(found[active])
        return true
    }

    private func take(_ contact: Core.ContactCompletion) {
        found = []
        session.commit(Addresses.entry(name: contact.name, address: contact.address), in: row)
        focus.wrappedValue = row
    }
}

/// Lines of views as wide as they need; the last one takes the rest of its line.
struct FlowLayout: Layout {
    var spacing: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Void) -> CGSize {
        let width = proposal.width ?? 320
        return CGSize(width: width, height: frames(width, subviews).map(\.maxY).max() ?? 0)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Void) {
        for (view, frame) in zip(subviews, frames(bounds.width, subviews)) {
            view.place(at: CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY), proposal: ProposedViewSize(frame.size))
        }
    }

    private func frames(_ width: CGFloat, _ subviews: Subviews) -> [CGRect] {
        var out: [CGRect] = [], x: CGFloat = 0, y: CGFloat = 0, line: CGFloat = 0
        for (i, view) in subviews.enumerated() {
            let isLast = i == subviews.count - 1
            var size = view.sizeThatFits(isLast ? ProposedViewSize(width: 0, height: nil) : ProposedViewSize(width: width, height: nil))
            size.width = min(size.width, width)
            if x > 0, x + size.width > width { (x, y, line) = (0, y + line + spacing, 0) }
            if isLast { size.width = max(size.width, width - x) }
            out.append(CGRect(origin: CGPoint(x: x, y: y), size: size))
            x += size.width + spacing
            line = max(line, size.height)
        }
        return out
    }
}
