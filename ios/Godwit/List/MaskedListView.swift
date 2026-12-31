import GodwitKit
import SwiftUI

/// The addresses that hide the user's own, by the site each was given to
/// (ADR 0073): SimpleLogin's, and Apple's as far as their mail names them.
struct MaskedListView: View {
    private enum Filter: String, CaseIterable, Identifiable {
        case all = "Toutes", never = "Jamais servies", many = "Plusieurs expéditeurs", off = "Coupées"
        var id: Self { self }
        func keeps(_ a: Core.MaskedAddress) -> Bool {
            switch self {
            case .all: true
            case .never: a.messages == 0
            case .many: a.senders.count > 1
            case .off: !a.enabled
            }
        }
    }

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @State private var sites: [Core.MaskedSite]?
    @State private var problem: String?
    /// Addresses can be made: SimpleLogin is set up.
    @State private var canCreate = false
    @State private var query = ""
    @State private var filter = Filter.all
    @State private var creating = false
    @State private var newSite = ""
    @State private var refresher = Refresher()

    var body: some View {
        NavigationStack {
            let shown = shown
            List(shown, id: \.key) { site in
                NavigationLink(value: site.key) { row(site) }
            }
            .listStyle(.plain)
            .overlay {
                if shown.isEmpty {
                    if let sites {
                        if sites.isEmpty {
                            ContentUnavailableView("Aucune adresse masquée", systemImage: "theatermasks", description: Text("Elles apparaissent ici avec SimpleLogin, ou quand un mail arrive par le relais d'Apple."))
                        } else { ContentUnavailableView("Aucune adresse ne correspond", systemImage: "magnifyingglass") }
                    } else if let problem {
                        ContentUnavailableView("Impossible d'afficher les adresses", systemImage: "exclamationmark.triangle", description: Text(verbatim: problem))
                    } else { ProgressView() }
                }
            }
            .navigationTitle("Adresses masquées")
            .navigationDestination(for: String.self) { key in
                MaskedSiteView(site: sites?.first { $0.key == key }, reload: reload)
            }
            .searchable(text: $query, prompt: "Chercher un site ou une adresse")
            .textInputAutocapitalization(.never).autocorrectionDisabled()
            .refreshable {
                if canCreate { do { _ = try await model.engine.refreshSimpleLogin() } catch { model.actions.fail(error) } }
                await reload()
            }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Menu("Filtrer", systemImage: filter == .all ? "line.3.horizontal.decrease" : "line.3.horizontal.decrease.circle.fill") {
                        Picker("Filtrer", selection: $filter) { ForEach(Filter.allCases) { Text(verbatim: $0.rawValue).tag($0) } }
                    }
                }
                if canCreate {
                    ToolbarItem(placement: .topBarTrailing) { Button("Nouvelle adresse", systemImage: "plus") { (newSite, creating) = ("", true) } }
                }
            }
            .alert("Nouvelle adresse masquée", isPresented: $creating) {
                TextField("Site, par exemple boutique.fr", text: $newSite).textInputAutocapitalization(.never).autocorrectionDisabled().keyboardType(.URL)
                Button("Créer") { create() }.disabled(newSite.trimmingCharacters(in: .whitespaces).isEmpty)
                Button("Annuler", role: .cancel) {}
            } message: { Text("Elle transfère vers votre boîte SimpleLogin par défaut. Elle est copiée dès qu'elle est créée.") }
        }
        .task(id: model.changes) { await reload() }
        .onAppear { model.actions.mailbox = nil }
    }

    private var shown: [Core.MaskedSite] {
        let words = query.trimmingCharacters(in: .whitespaces)
        return (sites ?? []).filter { site in
            site.addresses.contains { a in
                filter.keeps(a) && (words.isEmpty || [site.name, a.address, a.label, a.note].contains { $0.localizedStandardContains(words) })
            }
        }
    }

    private func row(_ site: Core.MaskedSite) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Circle().fill(site.unread > 0 ? AnyShapeStyle(.tint) : AnyShapeStyle(.clear)).frame(width: 10, height: 10)
                .accessibilityLabel("\(site.unread) non lus").accessibilityHidden(site.unread == 0)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline) {
                    Text(verbatim: site.name).font(.headline).lineLimit(1)
                    if !site.addresses.contains(where: \.enabled) { Text("Coupée").font(.caption2).foregroundStyle(.secondary).padding(.horizontal, 6).padding(.vertical, 1).background(.quaternary, in: .capsule) }
                    Spacer(minLength: 4)
                    if !site.last.isZero { Text(verbatim: ListText().time(site.last.date)).font(.subheadline).foregroundStyle(.secondary) }
                }
                Text(verbatim: MaskedSiteView.summary(site)).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
            }
        }
        .accessibilityElement(children: .combine)
    }

    private func reload() async {
        await refresher.run {
            do {
                sites = try await model.engine.maskedSites()
                canCreate = try await model.engine.simpleLogin().enabled
                problem = nil
            } catch { problem = MailActions.explain(error) }
        }
    }

    private func create() {
        let site = newSite.trimmingCharacters(in: .whitespaces)
        Task {
            do {
                var input = Core.MaskedAddressInput()
                input.site = site
                let made = try await model.engine.createMaskedAddress(in: input)
                UIPasteboard.general.string = made.email
                model.actions.show(.init(text: "Adresse créée et copiée"))
            } catch { model.actions.fail(error) }
            await reload()
        }
    }
}

/// A site's addresses, with what can be done with each, over the mail that came to them.
private struct MaskedSiteView: View {
    let site: Core.MaskedSite?
    let reload: () async -> Void

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.openURL) private var openURL
    @State private var mail: [MailRow] = []
    @State private var cursor: String?
    @State private var isPaging = false
    @State private var renaming: Core.MaskedAddress?
    @State private var name = ""
    /// The address whose switch waits for SimpleLogin, and where it goes.
    @State private var switching: [Int: Bool] = [:]
    @State private var refresher = Refresher()

    /// Apple has no way for an app to turn one off (the desktop's appleAliasesURL).
    private static let apple = URL(string: "https://account.apple.com/account/manage/section/privacy")!

    static func summary(_ site: Core.MaskedSite) -> String {
        let mail = count(site.messages)
        return site.addresses.count > 1 ? "\(site.addresses.count) adresses · \(mail)" : mail
    }

    private static func count(_ n: Int) -> String { n == 0 ? "Aucun e-mail" : n == 1 ? "1 e-mail" : "\(n.formatted()) e-mails" }

    var body: some View {
        if let site {
            List {
                ForEach(site.addresses, id: \.address) { address in
                    Section {
                        details(address)
                    } footer: {
                        if address.senders.count > 1 {
                            Text(verbatim: "\(address.senders.count) domaines lui écrivent : \(address.senders.prefix(5).joined(separator: ", ")). Si vous ne l'avez donnée qu'à un site, il l'a peut-être transmise.")
                        }
                    }
                }
                Section("Messages") {
                    ForEach(mail) { row in
                        Button { router.thread = row.target.threadID } label: { MailRowView(row: row).equatable() }
                            .foregroundStyle(Color.primary).disabled(row.target.threadID == 0)
                    }
                    if cursor != "" {
                        ProgressView().frame(maxWidth: .infinity).listRowSeparator(.hidden).task(id: mail.count) { Task { await page(site) } }
                    } else if mail.isEmpty {
                        Text("Aucun e-mail sur cet appareil").foregroundStyle(.secondary)
                    }
                }
            }
            .listStyle(.insetGrouped)
            .navigationTitle(Text(verbatim: site.name)).navigationBarTitleDisplayMode(.inline)
            .onChange(of: model.changes) { Task { await refresher.run { await again(site) } } }
            .alert("Renommer", isPresented: Binding { renaming != nil } set: { if !$0 { renaming = nil } }, presenting: renaming) { address in
                TextField("Nom", text: $name)
                Button("Enregistrer") { rename(address) }
                Button("Annuler", role: .cancel) {}
            } message: { _ in Text("Vous seul voyez ce nom. Vide, l'adresse prend celui du site.") }
        } else {
            ContentUnavailableView("Cette adresse n'existe plus", systemImage: "theatermasks")
        }
    }

    @ViewBuilder private func details(_ address: Core.MaskedAddress) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: address.label).font(.headline)
            Text(verbatim: address.address).font(.subheadline).foregroundStyle(.secondary).textSelection(.enabled)
            Text(verbatim: Self.count(address.messages)).font(.footnote).foregroundStyle(.secondary)
        }
        .accessibilityElement(children: .combine)
        Button("Copier l'adresse", systemImage: "doc.on.doc") {
            UIPasteboard.general.string = address.address
            model.actions.show(.init(text: "Adresse copiée"))
        }
        if address.aliasID == 0 {
            Button("Gérer chez Apple", systemImage: "arrow.up.right.square") { openURL(Self.apple) }
        } else {
            Button("Renommer", systemImage: "pencil") {
                // A label that is not in the note is the site's name, not one the user gave.
                name = address.note.contains(address.label) ? address.label : ""
                renaming = address
            }
            Toggle(isOn: Binding { switching[address.aliasID] ?? address.enabled } set: { turn(address, on: $0) }) {
                Text("Adresse active")
                Text(address.enabled ? "Coupez-la si elle reçoit du spam." : "Ce qui lui est envoyé ne vous parvient plus.")
            }
            .disabled(switching[address.aliasID] != nil)
        }
    }

    private func turn(_ address: Core.MaskedAddress, on: Bool) {
        switching[address.aliasID] = on
        Task {
            do { _ = try await model.engine.toggleSimpleLoginAlias(aliasID: address.aliasID, enabled: on) } catch { model.actions.fail(error) }
            await reload()
            switching[address.aliasID] = nil
        }
    }

    private func rename(_ address: Core.MaskedAddress) {
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        Task {
            do { _ = try await model.engine.renameSimpleLoginAlias(aliasID: address.aliasID, name: name) } catch { model.actions.fail(error) }
            await reload()
        }
    }

    private func page(_ site: Core.MaskedSite) async {
        guard !isPaging, cursor != "" else { return }
        isPaging = true
        defer { isPaging = false }
        do {
            let page = try await model.engine.maskedMail(addresses: site.addresses.map(\.address), cursor: cursor ?? "", limit: 50)
            let have = Set(mail.map(\.id))
            mail += try await MailReader(model).rows(page.items, place: true).filter { !have.contains($0.id) }
            cursor = page.nextCursor
        } catch {
            cursor = "" // the rest stays unread until the page opens again
            model.actions.fail(error)
        }
    }

    /// Reads again as much as was read.
    private func again(_ site: Core.MaskedSite) async {
        guard cursor != nil, !isPaging else { return }
        var rows: [MailRow] = [], next = ""
        do {
            repeat {
                let page = try await model.engine.maskedMail(addresses: site.addresses.map(\.address), cursor: next, limit: 200)
                rows += try await MailReader(model).rows(page.items, place: true)
                next = page.nextCursor
            } while !next.isEmpty && rows.count < mail.count
            guard !isPaging else { return }
            (mail, cursor) = (rows, next)
        } catch {} // what was read stays
    }
}
