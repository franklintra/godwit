import GodwitKit
import SwiftUI

/// Mail's « Boîtes » : every account's mail together, the views, the labels,
/// then a card for each account, which opens on its folders.
struct SidebarView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @State private var counts = SidebarCounts()
    @FocusState private var isFocused: Bool
    @AppStorage("sidebarOpen") private var folds = Folds()

    var body: some View {
        List(selection: choice) {
            trouble
            Section { line(.wit, "Wit", "sparkles", 0) }
            unified
            views
            labels
            ForEach(model.accounts.topLevel, id: \.id) { account in
                let open = isOpen("account:\(account.id)", default: model.accounts.count <= 3), children = model.accounts.children(of: account.id)
                Section {
                    card(account, open, under: children)
                    if open.wrappedValue {
                        folders(account, depth: 1)
                        ForEach(children, id: \.id) { child in
                            let open = isOpen("account:\(child.id)", default: false)
                            card(child, open, depth: 1)
                            if open.wrappedValue { folders(child, depth: 2) }
                        }
                    }
                }
                .listSectionSpacing(.compact)
            }
            // Those of the user's other devices: their passwords come by the code, never by the Godwit account.
            ForEach(GodwitAccount.shared.state.toConnect, id: \.email) { account in
                Section { ToConnectRow(account: account).selectionDisabled() }.listSectionSpacing(.compact)
            }
        }
        .listStyle(.sidebar)
        .focused($isFocused)
        // The arrows cross to the list and back, as on the Mac.
        .onKeyPress(.rightArrow) {
            guard width == .regular else { return .ignored }
            router.focusNext = .list
            return .handled
        }
        .onChange(of: router.focusNext) { _, next in
            guard next == .sidebar else { return }
            (router.focusNext, isFocused) = (nil, true)
        }
        .navigationTitle("Boîtes")
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) { Button("Réglages", systemImage: "gear") { router.sheet = .settings(account: nil) } }
            ToolbarItem(placement: .bottomBar) { SyncLine() }.sharedBackgroundVisibility(.hidden)
            if width == .compact {
                ToolbarSpacer(.flexible, placement: .bottomBar)
                ToolbarItem(placement: .bottomBar) { Button("Nouveau message", systemImage: "square.and.pencil") { router.sheet = .compose(.new()) } }
            }
        }
        .refreshable { await model.syncAll() }
        .task(id: [model.changes, model.draftChanges, model.accounts.count]) { await counts.read(model) }
    }

    /// On the iPhone nothing stays chosen: the list opens over this one, and
    /// a tap on the same mailbox must open it again.
    private var choice: Binding<Mailbox?> {
        Binding { width == .compact ? nil : router.mailbox } set: { mailbox in
            guard let mailbox else { return }
            if mailbox == .wit { return Wit.shared.openPage(router) }
            router.mailbox = mailbox
            router.compactColumn = .content
        }
    }

    private func isOpen(_ key: String, default open: Bool) -> Binding<Bool> {
        Binding { folds.open[key] ?? open } set: { folds.open[key] = $0 }
    }

    // MARK: Sections

    /// The accounts that wait for the user, first: their mail does not come any more.
    @ViewBuilder private var trouble: some View {
        let broken = model.accounts.compactMap { a in if case .broken(let why) = model.sync.health(a) { (account: a, why: why) } else { nil } }
        // Several accounts with one trouble (Tailscale is off) are one line.
        let groups = Dictionary(grouping: broken, by: \.why).sorted { $0.key < $1.key }
        if !groups.isEmpty {
            Section {
                ForEach(groups, id: \.key) { why, items in
                    Button { router.sheet = .settings(account: items.count == 1 ? items[0].account.id : nil) } label: {
                        Label {
                            VStack(alignment: .leading, spacing: 1) {
                                Text(verbatim: items.map(\.account.shownName).joined(separator: ", ")).foregroundStyle(Color.primary).lineLimit(1)
                                Text(verbatim: why).font(.footnote).foregroundStyle(.red)
                            }
                        } icon: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red) }
                    }
                    .accessibilityHint(items.count == 1 ? "Ouvre les réglages du compte" : "Ouvre les réglages")
                }
            }
        }
    }

    private var unified: some View {
        let folders = Array(model.folders.values.joined()), several = model.accounts.count > 1
        return Section {
            let inboxes = folders.filter { $0.role == "inbox" }
            line(.inbox, several ? "Toutes les boîtes" : "Boîte de réception", "tray.2", inboxes.reduce(0) { $0 + $1.unread + $1.mailboxUnread })
            if several {
                ForEach(model.accounts.topLevel, id: \.id) { account in
                    inbox(account, inboxes, depth: 0)
                    ForEach(model.accounts.children(of: account.id), id: \.id) { inbox($0, inboxes, depth: 1) }
                }
            }
            line(.unified("starred"), "Suivis", "star", 0)
            line(.snoozed, "En attente", Mailbox.symbol(role: "snoozed"), Snoozes.shared.waiting.count)
            line(.unified("drafts"), "Tous les brouillons", "doc", counts.drafts)
            ForEach(GodwitAccount.shared.prepared, id: \.program) { line(.prepared(by: $0.program), "Préparés par \($0.program)", "pencil.and.scribble", $0.count) }
            if counts.outbox > 0 { line(.outbox, "Boîte d'envoi", "tray.and.arrow.up", counts.outbox) }
            if counts.hasMasked { line(.masked, "Adresses masquées", "theatermasks", counts.masked) }
            if several {
                ForEach(["sent", "archive", "junk", "trash"], id: \.self) { role in
                    if folders.contains(where: { $0.role == role }) { line(.unified(role), Mailbox.unified(role).title(model), Mailbox.symbol(role: role), 0) }
                }
            }
        }
    }

    @ViewBuilder private func inbox(_ account: Core.Account, _ inboxes: [Core.Folder], depth: CGFloat) -> some View {
        if account.kind != "local_archive", let folder = inboxes.first(where: { $0.accountID == account.id }) {
            Label { Text(verbatim: account.shownName).lineLimit(1) } icon: { AccountMark(account, size: 24) }
                .padding(.leading, 12 + depth * 16)
                .takesMail(.folder(account: account.id, folder: folder.id))
                .badge(folder.unread)
                .tag(Mailbox.folder(account: account.id, folder: folder.id))
        }
    }

    @ViewBuilder private var views: some View {
        if !model.views.isEmpty {
            Section("Vues", isExpanded: isOpen("views", default: true)) {
                ForEach(model.views, id: \.id) { line(.view($0.id), $0.name, SettingsPalette.symbol($0.icon) ?? "folder", $0.unread) }
            }
        }
    }

    /// The labels that are on some mail, as on the desktop.
    @ViewBuilder private var labels: some View {
        let used = model.labels.filter { $0.count > 0 }
        if !used.isEmpty {
            let open = isOpen("labels", default: true)
            Section(isExpanded: open) {
                ForEach(used, id: \.id) { line(.label($0.id), $0.name, SettingsPalette.symbol($0.icon) ?? "folder", $0.unread).listItemTint(SettingsPalette.colour($0.color)) }
            } header: {
                Text("Étiquettes").takesMail(nil, spring: ("labels", open))
            }
        }
    }

    // MARK: An account

    /// The account's own row, and under it what its connection has to say. Closed,
    /// it counts the unread mail of what it hides.
    @ViewBuilder private func card(_ account: Core.Account, _ open: Binding<Bool>, under children: [Core.Account] = [], depth: CGFloat = 0) -> some View {
        let hidden = open.wrappedValue ? 0 : ([account] + children).reduce(0) { $0 + FolderTree(model.folders[$1.id] ?? []).unread }
        let health = model.sync.health(account)
        AccountRow(account: account, unread: hidden, progress: health == .fine ? firstSync(account) : nil, isOpen: open)
            .padding(.leading, depth * Self.step)
            .takesMail(nil, spring: ("account:\(account.id)", open))
            .selectionDisabled()
            .contextMenu {
                if account.kind != "local_archive" {
                    Button("Synchroniser", systemImage: "arrow.clockwise") { Task { await model.syncNow([account.id]) } }.disabled(model.syncing.contains(account.id))
                }
                Button("Réglages du compte", systemImage: "gear") { router.sheet = .settings(account: account.id) }
            }
        switch health {
        case .fine: EmptyView()
        case .retrying(let why): trouble(account, why, .orange, depth)
        case .broken(let why): trouble(account, why, .red, depth)
        }
    }

    private func trouble(_ account: Core.Account, _ why: String, _ colour: Color, _ depth: CGFloat) -> some View {
        Button { router.sheet = .settings(account: account.id) } label: {
            Label {
                Text(verbatim: why).font(.subheadline).foregroundStyle(Color.primary).fixedSize(horizontal: false, vertical: true)
            } icon: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(colour) }
                .frame(maxWidth: .infinity, alignment: .leading).contentShape(.rect)
        }
        .buttonStyle(.plain)
        .padding(.leading, depth * Self.step)
        .selectionDisabled()
        .accessibilityLabel(Text(verbatim: "\(account.shownName) : \(why)")).accessibilityHint("Ouvre les réglages du compte")
    }

    /// How far the account's first sync is; nil once it had one, or while none runs.
    private func firstSync(_ account: Core.Account) -> Core.Progress? {
        guard model.sync.isFirstSync(account), model.syncing.contains(account.id) || model.sync.progress[account.id] != nil else { return nil }
        return model.sync.progress[account.id] ?? Core.Progress()
    }

    /// How far a level goes in.
    private static let step: CGFloat = 16

    @ViewBuilder private func folders(_ account: Core.Account, depth: CGFloat) -> some View {
        let tree = FolderTree(model.folders[account.id] ?? []), drafts = tree.roles.contains { $0.role == "drafts" }
        ForEach(tree.roles, id: \.id) { f in
            switch f.role {
            // Gmail's Starred is the account's starred mail, wherever it is.
            case "flagged": line(.unified("starred:\(account.id)"), f.shownName, "star", 0, depth: depth)
            case "junk", "trash", "sent", "drafts": line(.folder(account: account.id, folder: f.id), f.shownName, Mailbox.symbol(role: f.role), 0, depth: depth)
            default: line(.folder(account: account.id, folder: f.id), f.shownName, Mailbox.symbol(role: f.role), f.unread, depth: depth)
            }
        }
        // A server without a drafts folder: they are on this device.
        if !drafts, account.kind != "local_archive" { line(.unified("drafts:\(account.id)"), "Brouillons", "doc", 0, depth: depth) }
        ForEach(tree.own) { FolderBranch(node: $0, account: account.id, inset: depth * Self.step, isOpen: { isOpen("folder:\($0)", default: true) }) }
    }

    private func line(_ mailbox: Mailbox, _ title: String, _ symbol: String, _ count: Int, depth: CGFloat = 0) -> some View {
        Label { Text(verbatim: title).lineLimit(1) } icon: { Image(systemName: symbol) }
            .padding(.leading, depth * Self.step)
            .takesMail(mailbox, title)
            .badge(count)
            .tag(mailbox)
    }
}

/// An account as a row of its card: its mark, its name, its unread mail. A tap
/// opens its folders in place.
private struct AccountRow: View {
    let account: Core.Account
    let unread: Int
    /// Set while its mail comes for the first time.
    let progress: Core.Progress?
    @Binding var isOpen: Bool
    @ScaledMetric(relativeTo: .body) private var mark = 30

    var body: some View {
        Button { withAnimation(.snappy) { isOpen.toggle() } } label: {
            HStack(spacing: 12) {
                AccountMark(account, size: mark)
                VStack(alignment: .leading, spacing: 4) {
                    Text(verbatim: account.shownName).font(.body.weight(.semibold)).foregroundStyle(Color.primary).lineLimit(1)
                    if let progress {
                        Text(verbatim: words(progress)).font(.footnote).foregroundStyle(.secondary).monospacedDigit()
                        if progress.foldersTotal > 0 {
                            ProgressView(value: Double(min(progress.foldersDone, progress.foldersTotal)), total: Double(progress.foldersTotal)).accessibilityHidden(true)
                        }
                    }
                }
                Spacer(minLength: 4)
                if progress != nil, progress?.foldersTotal == 0 { ProgressView().controlSize(.small) }
                if unread > 0 { Text(unread, format: .number).foregroundStyle(.secondary).monospacedDigit().accessibilityLabel("\(unread) non lus") }
                Image(systemName: "chevron.right").font(.footnote.weight(.semibold)).foregroundStyle(.secondary)
                    .rotationEffect(.degrees(isOpen ? 90 : 0)).accessibilityHidden(true)
            }
            .frame(minHeight: 36).contentShape(.rect)
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .accessibilityElement(children: .combine)
        .accessibilityValue(isOpen ? "Ouvert" : "Fermé")
        .accessibilityHint(isOpen ? "Cache ses dossiers" : "Montre ses dossiers")
    }

    private func words(_ p: Core.Progress) -> String {
        p.messages > 0 ? "Premier chargement : \(p.messages.formatted()) messages" : "Premier chargement…"
    }
}

/// A folder and those under it; closed, it counts their unread mail with its own.
private struct FolderBranch: View {
    let node: FolderNode
    let account: Int
    let inset: CGFloat
    let isOpen: (String) -> Binding<Bool>

    var body: some View {
        if node.children.isEmpty { label(node.folder?.unread ?? 0, nil) } else {
            let open = isOpen(node.id)
            DisclosureGroup(isExpanded: open) {
                ForEach(node.children) { FolderBranch(node: $0, account: account, inset: inset, isOpen: isOpen) }
            } label: { label(open.wrappedValue ? node.folder?.unread ?? 0 : node.unread, open) }
        }
    }

    @ViewBuilder private func label(_ unread: Int, _ open: Binding<Bool>?) -> some View {
        let label = Label { Text(verbatim: node.name).lineLimit(1) } icon: { Image(systemName: "folder") }.padding(.leading, inset)
            .takesMail(node.folder.map { .folder(account: account, folder: $0.id) }, node.name, spring: open.map { ("folder:\(node.id)", $0) })
            .badge(unread)
        // A parent that the server only names in its children's paths opens nothing.
        if let folder = node.folder { label.tag(Mailbox.folder(account: account, folder: folder.id)) } else { label.selectionDisabled() }
    }
}

/// The open sections, by name; one that is not there is as it comes.
private struct Folds: RawRepresentable {
    var open: [String: Bool] = [:]
    init() {}
    init?(rawValue: String) {
        guard let v = try? JSONDecoder().decode([String: Bool].self, from: Data(rawValue.utf8)) else { return nil }
        open = v
    }
    var rawValue: String { (try? JSONEncoder().encode(open)).map { String(decoding: $0, as: UTF8.self) } ?? "{}" }
}

/// What the sidebar counts and the model does not.
@MainActor @Observable
private final class SidebarCounts {
    private(set) var drafts = 0
    private(set) var outbox = 0
    private(set) var masked = 0
    private(set) var hasMasked = false
    @ObservationIgnored private let refresher = Refresher()

    func read(_ model: AppModel) async {
        await refresher.run { await self.readOnce(model) }
    }

    private func readOnce(_ model: AppModel) async {
        let engine = model.engine
        let accounts = model.accounts.filter { $0.kind != "local_archive" }.map(\.id)
        if let v = try? await engine.draftCounts() { drafts = accounts.reduce(0) { $0 + (v[$1] ?? 0) } }
        var waiting = 0
        for id in accounts { waiting += (try? await engine.listOutbox(accountID: id).count) ?? 0 }
        outbox = waiting
        if let sites = try? await engine.maskedSites() {
            masked = sites.reduce(0) { $0 + $1.unread }
            hasMasked = !sites.isEmpty
        }
        // SimpleLogin without an address yet: its page is where the first one is made.
        if !hasMasked, let state = try? await engine.simpleLogin() { hasMasked = state.enabled }
    }
}

/// « Mis à jour à 10:42 », the sync under way, or what is wrong.
private struct SyncLine: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        TimelineView(.everyMinute) { time in
            Text(verbatim: text(time.date)).font(.caption).foregroundStyle(.secondary).lineLimit(1).fixedSize()
        }
    }

    private func text(_ now: Date) -> String {
        if !model.syncing.isEmpty {
            let received = model.sync.progress.values.reduce(0) { $0 + $1.messages }
            return received > 0 ? "\(received.formatted()) messages reçus…" : "Synchronisation…"
        }
        // Every account fails and is tried again: the network, most often.
        let offline = !model.accounts.isEmpty && model.accounts.allSatisfy { if case .retrying = model.sync.health($0) { true } else { false } }
        guard let last = model.accounts.compactMap({ model.sync.synced[$0.id] }).max() else { return offline ? "Hors ligne" : "" }
        if offline { return "Hors ligne · \(moment(last, now))" }
        return now.timeIntervalSince(last) < 60 ? "Mis à jour à l'instant" : "Mis à jour \(moment(last, now))"
    }

    private func moment(_ date: Date, _ now: Date) -> String {
        let time = ListText(now: now).time(date)
        if Calendar.current.isDate(date, inSameDayAs: now) { return "à \(time)" }
        return time.contains("/") ? "le \(time)" : time
    }
}
