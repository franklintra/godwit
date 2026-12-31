import GodwitKit
import SwiftUI

/// Mail's « Boîtes » : every account's mail together, the views, the labels,
/// then each account with its folders.
struct SidebarView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.horizontalSizeClass) private var width
    @State private var counts = SidebarCounts()
    @AppStorage("sidebarOpen") private var folds = Folds()

    var body: some View {
        List(selection: choice) {
            trouble
            unified
            views
            labels
            ForEach(model.accounts.topLevel, id: \.id) { account in
                Section(isExpanded: isOpen("account:\(account.id)", default: model.accounts.count <= 3)) {
                    folders(account)
                    ForEach(model.accounts.children(of: account.id), id: \.id) { child in
                        DisclosureGroup(isExpanded: isOpen("account:\(child.id)", default: false)) { folders(child) } label: { heading(child) }
                    }
                } header: { heading(account) }
            }
        }
        .listStyle(.sidebar)
        .navigationTitle("Boîtes")
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) { Button("Réglages", systemImage: "gear") { router.sheet = .settings } }
            ToolbarItem(placement: .bottomBar) { SyncLine() }.sharedBackgroundVisibility(.hidden)
            ToolbarSpacer(.flexible, placement: .bottomBar)
            ToolbarItem(placement: .bottomBar) { Button("Nouveau message", systemImage: "square.and.pencil") { router.sheet = .compose(.new()) } }
        }
        .refreshable { await model.syncAll() }
        .task(id: [model.changes, model.draftChanges, model.accounts.count]) { await counts.read(model) }
    }

    /// On the iPhone nothing stays chosen: the list opens over this one, and
    /// a tap on the same mailbox must open it again.
    private var choice: Binding<Mailbox?> {
        Binding { width == .compact ? nil : router.mailbox } set: { mailbox in
            guard let mailbox else { return }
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
        if !broken.isEmpty {
            Section {
                ForEach(broken, id: \.account.id) { item in
                    Button { router.sheet = .settings } label: {
                        Label {
                            VStack(alignment: .leading, spacing: 1) {
                                Text(verbatim: item.account.shownName).foregroundStyle(Color.primary).lineLimit(1)
                                Text(verbatim: item.why).font(.footnote).foregroundStyle(.red)
                            }
                        } icon: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red) }
                    }
                    .accessibilityHint("Ouvre les réglages")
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
            line(.unified("drafts"), "Tous les brouillons", "doc", counts.drafts)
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
            Label { Text(verbatim: account.shownName).lineLimit(1) } icon: { SidebarAccountMark(account: account, size: 24) }
                .padding(.leading, 12 + depth * 16)
                .badge(folder.unread)
                .tag(Mailbox.folder(account: account.id, folder: folder.id))
        }
    }

    @ViewBuilder private var views: some View {
        if !model.views.isEmpty {
            Section("Vues", isExpanded: isOpen("views", default: true)) {
                ForEach(model.views, id: \.id) { line(.view($0.id), $0.name, MailSymbol.of($0.icon), $0.unread) }
            }
        }
    }

    /// The labels that are on some mail, as on the desktop.
    @ViewBuilder private var labels: some View {
        let used = model.labels.filter { $0.count > 0 }
        if !used.isEmpty {
            Section("Étiquettes", isExpanded: isOpen("labels", default: true)) {
                ForEach(used, id: \.id) { line(.label($0.id), $0.name, MailSymbol.of($0.icon), $0.unread).listItemTint(MailColor.of($0.color)) }
            }
        }
    }

    // MARK: An account

    private func heading(_ account: Core.Account) -> some View {
        HStack(spacing: 8) {
            SidebarAccountMark(account: account, size: 22)
            Text(verbatim: account.shownName).lineLimit(1)
            switch model.sync.health(account) {
            case .fine: EmptyView()
            case .retrying(let why): Image(systemName: "exclamationmark.circle").foregroundStyle(.orange).accessibilityLabel(Text(verbatim: why))
            case .broken(let why):
                Button { router.sheet = .settings } label: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red).frame(minWidth: 44, minHeight: 32) }
                    .buttonStyle(.plain).accessibilityLabel(Text(verbatim: why)).accessibilityHint("Ouvre les réglages")
            }
        }
    }

    @ViewBuilder private func folders(_ account: Core.Account) -> some View {
        let tree = FolderTree(model.folders[account.id] ?? []), drafts = tree.roles.contains { $0.role == "drafts" }
        // With several accounts, the inboxes are all at the top already.
        ForEach(tree.roles.filter { $0.role != "inbox" || model.accounts.count == 1 || account.kind == "local_archive" }, id: \.id) { f in
            switch f.role {
            // Gmail's Starred is the account's starred mail, wherever it is.
            case "flagged": line(.unified("starred:\(account.id)"), f.shownName, "star", 0)
            case "junk", "trash", "sent", "drafts": line(.folder(account: account.id, folder: f.id), f.shownName, Mailbox.symbol(role: f.role), 0)
            default: line(.folder(account: account.id, folder: f.id), f.shownName, Mailbox.symbol(role: f.role), f.unread)
            }
        }
        // A server without a drafts folder: they are on this device.
        if !drafts, account.kind != "local_archive" { line(.unified("drafts:\(account.id)"), "Brouillons", "doc", 0) }
        ForEach(tree.own) { FolderBranch(node: $0, account: account.id, isOpen: { isOpen("folder:\($0)", default: true) }) }
    }

    private func line(_ mailbox: Mailbox, _ title: String, _ symbol: String, _ count: Int) -> some View {
        Label { Text(verbatim: title).lineLimit(1) } icon: { Image(systemName: symbol) }
            .badge(count)
            .tag(mailbox)
    }
}

/// A folder and those under it; closed, it counts their unread mail with its own.
private struct FolderBranch: View {
    let node: FolderNode
    let account: Int
    let isOpen: (String) -> Binding<Bool>

    var body: some View {
        if node.children.isEmpty { label(node.folder?.unread ?? 0) } else {
            let open = isOpen(node.id)
            DisclosureGroup(isExpanded: open) {
                ForEach(node.children) { FolderBranch(node: $0, account: account, isOpen: isOpen) }
            } label: { label(open.wrappedValue ? node.folder?.unread ?? 0 : node.unread) }
        }
    }

    @ViewBuilder private func label(_ unread: Int) -> some View {
        let label = Label { Text(verbatim: node.name).lineLimit(1) } icon: { Image(systemName: "folder") }.badge(unread)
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

/// An account's picture: the user's own (AccountIcon), the symbol they chose, or its first letter.
struct SidebarAccountMark: View {
    let account: Core.Account
    let size: CGFloat
    @Environment(AppModel.self) private var model
    @State private var image: UIImage?

    var body: some View {
        Group {
            if let image { Image(uiImage: image).resizable().scaledToFill() } else {
                ZStack {
                    Rectangle().fill(color.gradient)
                    if account.icon.hasPrefix("label:") { Image(systemName: MailSymbol.of(String(account.icon.dropFirst(6)))).font(.system(size: size * 0.5, weight: .medium)) }
                    else if account.kind == "local_archive" { Image(systemName: "archivebox").font(.system(size: size * 0.5, weight: .medium)) }
                    else { Text(verbatim: account.email.first.map { String($0).uppercased() } ?? "@").font(.system(size: size * 0.55, weight: .semibold, design: .rounded)) }
                }
                .foregroundStyle(.white)
            }
        }
        .frame(width: size, height: size).clipShape(.rect(cornerRadius: size * 0.25))
        .accessibilityHidden(true)
        .task(id: account.icon) {
            guard account.icon.hasPrefix("image:") else { image = nil; return }
            // UIImage does not read an SVG: the letter stands in for it.
            image = (try? await model.engine.accountIcon(id: account.id)).flatMap { UIImage(data: $0.data)?.preparingThumbnail(of: CGSize(width: 96, height: 96)) }
        }
    }

    /// The same colour from one launch to the next.
    private var color: Color {
        let colors: [Color] = [.blue, .indigo, .purple, .pink, .red, .orange, .green, .teal]
        return colors[account.email.lowercased().utf8.reduce(0) { ($0 &* 31 &+ Int($1)) & 0xffff } % colors.count]
    }
}
