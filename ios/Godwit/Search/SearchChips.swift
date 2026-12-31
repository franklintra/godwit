import GodwitKit
import SwiftUI

/// The search's filters, in a row that scrolls sideways. One that is on is
/// filled and says its value; a tap changes it or takes it off.
struct SearchChips: View {
    let search: MailSearch
    let mailbox: Mailbox
    @Environment(AppModel.self) private var model
    @State private var sheet: Pick?

    private enum Pick: Identifiable { case person, dates; var id: Self { self } }

    var body: some View {
        @Bindable var search = search
        HStack(spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    toggle("Non lus", "envelope.badge", $search.filters.unread)
                    toggle("Suivis", "star", $search.filters.starred)
                    toggle("Pièces jointes", "paperclip", $search.filters.attachments)
                    person
                    if model.accounts.count > 1 { account }
                    dates
                    if !model.labels.isEmpty { label }
                }
                .padding(.horizontal)
            }
            if search.filters.isOn {
                // Beside the row, not in it: the chips stay where they are.
                Button("Effacer") { search.filters = SearchFilters() }
                    .font(.subheadline).padding(.horizontal, 12).frame(minHeight: 44)
                    .accessibilityLabel("Effacer les filtres")
            }
        }
        .accessibilityElement(children: .contain).accessibilityLabel("Filtres")
        .sheet(item: $sheet) { pick in
            switch pick {
            case .person: SearchPersonPicker { search.filters.sender = $0 }
            case .dates: SearchDates(period: search.filters.period) { search.filters.period = $0 }
            }
        }
    }

    private func toggle(_ title: String, _ symbol: String, _ isOn: Binding<Bool>) -> some View {
        Button { isOn.wrappedValue.toggle() } label: { SearchChip(title: title, symbol: symbol, isOn: isOn.wrappedValue) }
            .buttonStyle(.plain)
            .accessibilityAddTraits(isOn.wrappedValue ? .isSelected : [])
    }

    @ViewBuilder private var person: some View {
        if let sender = search.filters.sender {
            Menu {
                Button("Choisir une autre personne…", systemImage: "person.crop.circle") { sheet = .person }
                Button("Retirer ce filtre", systemImage: "xmark", role: .destructive) { search.filters.sender = nil }
            } label: { SearchChip(title: "De : \(sender.shown)", symbol: "person", isOn: true, opens: true) }
                .accessibilityLabel("De").accessibilityValue(Text(verbatim: sender.shown))
        } else {
            Button { sheet = .person } label: { SearchChip(title: "De…", symbol: "person") }
                .buttonStyle(.plain)
                .accessibilityLabel("De").accessibilityHint("Choisit une personne")
        }
    }

    private var account: some View {
        let chosen = model.account(search.filters.account)
        return Menu {
            Picker("Compte", selection: Binding { search.filters.account } set: { search.choose(account: $0, in: mailbox) }) {
                Text("Tous les comptes").tag(0)
                ForEach(model.accounts, id: \.id) { Text(verbatim: $0.shownName).tag($0.id) }
            }
        } label: { SearchChip(title: chosen?.shownName ?? "Compte", symbol: "tray", isOn: search.filters.account != 0, opens: true) }
            .accessibilityLabel("Compte").accessibilityValue(Text(verbatim: chosen?.shownName ?? "Tous"))
    }

    private var dates: some View {
        let period = search.filters.period
        return Menu {
            Picker("Date", selection: Binding { period } set: { search.filters.period = $0 }) {
                Text("Toutes les dates").tag(SearchPeriod?.none)
                ForEach(SearchPeriod.presets, id: \.self) { Text(verbatim: $0.title()).tag(Optional($0)) }
            }
            Button("Choisir des dates…", systemImage: "calendar") { sheet = .dates }
        } label: { SearchChip(title: period?.title() ?? "Date", symbol: "calendar", isOn: period != nil, opens: true) }
            .accessibilityLabel("Date").accessibilityValue(Text(verbatim: period?.title() ?? "Toutes"))
    }

    private var label: some View {
        let chosen = model.labels.first { $0.id == search.filters.label }
        return Menu {
            Picker("Étiquette", selection: Binding { search.filters.label } set: { search.filters.label = $0 }) {
                Text("Toutes les étiquettes").tag(0)
                ForEach(model.labels, id: \.id) { Text(verbatim: $0.name).tag($0.id) }
            }
        } label: { SearchChip(title: chosen?.name ?? "Étiquette", symbol: "tag", isOn: search.filters.label != 0, opens: true) }
            .accessibilityLabel("Étiquette").accessibilityValue(Text(verbatim: chosen?.name ?? "Toutes"))
    }
}

private struct SearchChip: View {
    let title: String
    let symbol: String
    var isOn = false
    /// It opens a menu.
    var opens = false
    /// A long name must not push the other chips out of reach.
    @ScaledMetric(relativeTo: .subheadline) private var widest = 240

    var body: some View {
        HStack(spacing: 5) {
            Image(systemName: symbol).imageScale(.small).symbolVariant(isOn ? .fill : .none)
            Text(verbatim: title).lineLimit(1).truncationMode(.middle)
            if opens { Image(systemName: "chevron.down").imageScale(.small).font(.caption) }
        }
        .font(.subheadline.weight(isOn ? .semibold : .regular))
        .foregroundStyle(isOn ? Color.white : Color.primary)
        .frame(maxWidth: widest)
        .padding(.horizontal, 12).padding(.vertical, 7)
        .background(isOn ? AnyShapeStyle(.tint) : AnyShapeStyle(.fill.tertiary), in: .capsule)
        .frame(minHeight: 44)
        .contentShape(.rect)
    }
}

/// Whose mail to show: a contact, an address, or a part of a name.
private struct SearchPersonPicker: View {
    let choose: (SearchPerson) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var text = ""
    @State private var typing = true
    @State private var people: [SearchPerson] = []

    private var words: String { text.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        NavigationStack {
            List {
                if !words.isEmpty {
                    // An address is searched whole; the engine finds anything else in the names and addresses.
                    if words.wholeMatch(of: #/[^\s@]+@[^\s@]+\.[^\s@]+/#) != nil {
                        row("Adresse « \(words) »", "at", SearchPerson(name: "", address: words))
                    } else {
                        row("Nom contenant « \(words) »", "text.magnifyingglass", SearchPerson(name: words, address: ""))
                    }
                }
                Section(words.isEmpty ? "Vos correspondants" : "Contacts") {
                    ForEach(people) { person in
                        Button { take(person) } label: {
                            Label {
                                VStack(alignment: .leading) {
                                    Text(verbatim: person.shown).foregroundStyle(Color.primary)
                                    if !person.name.isEmpty { Text(verbatim: person.address).font(.footnote).foregroundStyle(.secondary) }
                                }
                            } icon: { Image(systemName: "person.crop.circle") }
                        }
                    }
                }
            }
            .navigationTitle("De").navigationBarTitleDisplayMode(.inline)
            .searchable(text: $text, isPresented: $typing, placement: .navigationBarDrawer(displayMode: .always), prompt: "Nom ou adresse")
            .textInputAutocapitalization(.never).autocorrectionDisabled()
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } } }
            .task(id: words) { await find() }
        }
    }

    private func row(_ title: String, _ symbol: String, _ person: SearchPerson) -> some View {
        Button { take(person) } label: { Label { Text(verbatim: title).foregroundStyle(Color.primary) } icon: { Image(systemName: symbol) } }
    }

    private func take(_ person: SearchPerson) {
        choose(person)
        dismiss()
    }

    private func find() async {
        let words = words
        if !people.isEmpty { try? await Task.sleep(for: .milliseconds(150)) }
        if Task.isCancelled { return }
        do {
            let found: [SearchPerson]
            if words.isEmpty {
                // Without words, those who sent the most mail (core's Find).
                var q = Core.FindQuery()
                (q.kind, q.limit) = ("contact", 30)
                found = try await model.engine.find(q: q).contacts.items.map { SearchPerson(name: $0.name, address: $0.address) }
            } else {
                found = try await model.engine.completeContacts(query: words, limit: 30).map { SearchPerson(name: $0.name, address: $0.address) }
            }
            if Task.isCancelled { return }
            var seen = Set<String>()
            people = found.filter { !$0.address.isEmpty && seen.insert($0.id).inserted }
        } catch {
            // The typed name still works as a filter.
            if !Task.isCancelled { people = [] }
        }
    }
}

/// A period of the user's choice, both days included.
private struct SearchDates: View {
    let choose: (SearchPeriod) -> Void
    @State private var from: Date
    @State private var to: Date
    @Environment(\.dismiss) private var dismiss

    init(period: SearchPeriod?, choose: @escaping (SearchPeriod) -> Void) {
        self.choose = choose
        let now = Date.now, range = period?.range(now: now, calendar: .current)
        _from = State(initialValue: range?.since ?? Calendar.current.date(byAdding: .month, value: -1, to: now) ?? now)
        // The range's end is the day after.
        _to = State(initialValue: range?.until.flatMap { Calendar.current.date(byAdding: .day, value: -1, to: $0) } ?? now)
    }

    var body: some View {
        NavigationStack {
            Form {
                DatePicker("Du", selection: $from, in: ...Date.now, displayedComponents: .date)
                DatePicker("Au", selection: $to, in: ...Date.now, displayedComponents: .date)
            }
            .environment(\.locale, ListText.french)
            .navigationTitle("Date").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Appliquer", systemImage: "checkmark") {
                        choose(.days(from, to))
                        dismiss()
                    }
                }
            }
        }
        .presentationDetents([.medium, .large])
    }
}
