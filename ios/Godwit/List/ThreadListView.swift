import GodwitKit
import SwiftUI

/// The middle column: the mail of a mailbox, the drafts, the outbox or the masked addresses.
struct ThreadListView: View {
    let mailbox: Mailbox
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        content
            .onChange(of: isGone, initial: true) { if isGone { router.mailbox = .inbox } }
            // The keyboard's menu and the shortcut search the mail: these lists hold none.
            .onChange(of: router.searching) {
                guard router.searching, !hasMail else { return }
                router.mailbox = .inbox
                router.searching = true
            }
            // No row is chosen in these lists: next and previous go by what they show, and the rest is for mail.
            .onChange(of: router.listCommand) { _, command in
                guard let command, !hasMail else { return }
                router.listCommand = nil
                let by = command == .next ? 1 : command == .previous ? -1 : 0
                guard by != 0, let place = router.place, let at = router.listed.firstIndex(of: place), router.listed.indices.contains(at + by) else { return }
                router.open(router.listed[at + by])
            }
    }

    private var hasMail: Bool {
        switch mailbox {
        case .masked, .unified("outbox"), .unified("snoozed"), .unified("wit"): false
        case .unified(let role) where role.hasPrefix("drafts"): false
        default: mailbox.role(model) != "drafts"
        }
    }

    /// A view, a label, a folder or an account that was removed meanwhile.
    private var isGone: Bool {
        switch mailbox {
        case .view(let id): !model.views.contains { $0.id == id }
        case .label(let id): !model.labels.contains { $0.id == id }
        case .folder(let account, let id): model.account(account) == nil || model.folders[account].map { !$0.contains { $0.id == id } } ?? false
        case .unified, .masked: false
        }
    }

    @ViewBuilder private var content: some View {
        switch mailbox {
        case .unified("outbox"): OutboxListView()
        case .unified("snoozed"): SnoozedListView()
        case .unified("wit"): WitList()
        case .masked: MaskedListView()
        case .unified("drafts"): DraftListView(mailbox: mailbox, account: nil)
        case .unified(let role) where role.hasPrefix(Mailbox.byProgram): DraftListView(mailbox: mailbox, account: nil, program: String(role.dropFirst(Mailbox.byProgram.count)))
        // An account whose server has no drafts folder keeps them here all the same.
        case .unified(let role) where role.hasPrefix("drafts:"): DraftListView(mailbox: mailbox, account: Int(role.dropFirst(7)))
        case .folder(let account, _) where mailbox.role(model) == "drafts": DraftListView(mailbox: mailbox, account: account)
        default: MailListView(mailbox: mailbox)
        }
    }
}

/// The rows of a mailbox and all that is done to them.
struct MailListView: View {
    let mailbox: Mailbox

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @Environment(\.scenePhase) private var phase
    @Environment(\.supportsMultipleWindows) private var hasWindows
    @Environment(\.openWindow) private var openWindow
    @State private var list: MailList
    @State private var search = MailSearch()
    @AppStorage("recentSearches") private var recents = RecentSearches()
    @State private var selection: Set<MailRowID> = []
    /// The arrows' place in it.
    @State private var cursor = ListSelection<MailRowID>()
    @State private var editing = EditMode.inactive
    @State private var sheet: Sheet?
    /// The row whose « Plus » is open.
    @State private var more: MailRow?
    /// Rows to delete for good, once confirmed.
    @State private var purging: [MailRow] = []
    /// The trash or the junk is to be emptied, once confirmed.
    @State private var isEmptying = false
    /// The row whose conversation another part of the app has just closed.
    @State private var closed: MailRowID?
    @FocusState private var focused: Bool
    @AppStorage(SwipeChoices.key) private var swipes = SwipeChoices()

    private enum Sheet: Identifiable {
        case move([MailRow]), labels([MailRow]), snooze([MailRow])
        var id: String { switch self { case .move: "move"; case .labels: "labels"; case .snooze: "snooze" } }
        var rows: [MailRow] { switch self { case .move(let rows), .labels(let rows), .snooze(let rows): rows } }
    }

    init(mailbox: Mailbox) {
        self.mailbox = mailbox
        _list = State(initialValue: MailList(mailbox: mailbox))
    }

    private var isSearching: Bool { router.searching && search.isOn }
    /// Where the rows on screen are, for the actions; nil for a search.
    private var place: Mailbox? { isSearching ? nil : mailbox }
    private var role: String { isSearching ? "" : mailbox.role(model) }

    /// Only mail of the inbox can wait; a view, a label or a search can hold some.
    private var canSnooze: Bool { !["archive", "junk", "trash", "sent"].contains(role) }
    /// The rows come from several accounts: each says from which.
    private var mixesAccounts: Bool {
        if model.accounts.count < 2 { return false }
        return switch mailbox { case .folder: isSearching; case .unified(let role): isSearching || !role.contains(":"); default: true }
    }

    /// The rows shown: those an action is taking away are already gone.
    private func shown(_ rows: [MailRow]) -> [MailRow] {
        let leaving = model.actions.leaving
        return leaving.isEmpty ? rows : rows.filter { leaving[$0.id] == nil }
    }
    private var visible: [MailRow] {
        isSearching ? search.mail : shown(list.groups.isEmpty ? list.rows : list.groups.flatMap(\.rows))
    }
    private var chosen: [MailRow] { visible.filter { selection.contains($0.id) } }
    /// Several rows are chosen: with the circles of « Sélectionner », or on the iPad with ⌘, Shift and the pointer alone.
    private var hasSeveral: Bool { selection.count > 1 }

    /// What the menu bar says and offers for the rows chosen.
    private var told: Router.Chosen {
        let rows = chosen, accounts = Set(rows.map(\.target.accountID))
        return .init(
            count: rows.count, hasUnread: rows.contains { $0.unread > 0 }, hasPlain: rows.contains { $0.starred == 0 },
            account: accounts.count == 1 ? accounts.first.flatMap { $0 == 0 ? nil : $0 } : nil, canSnooze: canSnooze)
    }

    var body: some View {
        @Bindable var router = router
        @Bindable var search = search
        ScrollViewReader { scroll in
            content(scroll)
        }
        .overlay {
            if isSearching {
                SearchResults(search: search, mailbox: mailbox, selection: $selection, openFile: open(file:), remember: remember) { row($0) }.background(.background)
            } else if router.searching, !editing.isEditing, !recents.items.isEmpty {
                RecentSearchList(recents: $recents) { search.start($0.words, $0.person, scope: search.scope) }.background(.background)
            }
        }
        // A bar, not an inset: the rows that scroll under the chips fade, as under the title.
        .safeAreaBar(edge: .top, spacing: 0) {
            VStack(spacing: 0) {
                if router.searching { SearchChips(search: search, mailbox: mailbox) }
                CodeBanner()
            }
        }
        .environment(\.showsAccount, mixesAccounts)
        .environment(\.editMode, $editing)
        .navigationTitle(Text(verbatim: editing.isEditing && !selection.isEmpty || hasSeveral ? "\(selection.count) sélectionnés" : mailbox.title(model)))
        .navigationSubtitle(Text(verbatim: subtitle))
        .toolbar { toolbar }
        .navigationBarBackButtonHidden(editing.isEditing)
        .searchable(text: $search.text, tokens: $search.people, isPresented: $router.searching, prompt: "Rechercher") { person in
            Text(verbatim: person.shown)
        }
        .onSubmit(of: .search, remember)
        .searchScopes($search.scope, activation: .onSearchPresentation) {
            Text("Cette boîte").tag(MailSearch.Scope.mailbox)
            Text("Partout").tag(MailSearch.Scope.everywhere)
        }
        .textInputAutocapitalization(.never).autocorrectionDisabled()
        .refreshable { await sync() }
        .task(id: model.changes) { await list.refresh(model) }
        .task(id: search.request(model.changes)) { await search.run(search.request(model.changes), in: mailbox, model) }
        .task(id: router.searching && router.sheet == nil) { if router.searching, router.sheet == nil { await search.findArchive(model) } }
        .task { await newDays() }
        .onChange(of: phase) { if phase == .active { Task { await list.refresh(model) } } }
        .onChange(of: model.sync.synced) { list.synced() }
        .onChange(of: router.searching) { _, on in if !on { search.clear(); follow(router.place) } }
        .onChange(of: router.pendingSearch, initial: true) { _, words in
            guard let words else { return }
            router.pendingSearch = nil
            search.start(words, scope: .everywhere)
            router.searching = true
        }
        .onChange(of: visible.compactMap(\.opens), initial: true) { _, now in router.listed = now }
        .onChange(of: selection) { _, now in if !editing.isEditing { open(now) } }
        .onChange(of: told, initial: true) { _, now in router.chosen = now }
        .onChange(of: editing.isEditing) { selection = []; follow(router.place) }
        .onChange(of: router.place) { _, now in follow(now) }
        .onChange(of: model.actions.leaving) { _, leaving in
            // The reader or a menu took the open conversation away: the next one opens.
            if let closed, leaving[closed] != nil, width == .regular, !editing.isEditing { openNext(after: [closed]) }
        }
        .onChange(of: router.compactColumn) { _, column in
            // Back on the iPhone: nothing is open, and the row can be tapped again.
            if width == .compact, column != .detail { selection = editing.isEditing ? selection : []; router.thread = nil }
        }
        .sheet(item: Binding { sheet.flatMap { anchor($0.rows) == nil ? $0 : nil } } set: { sheet = $0 }) { choice($0) }
        .modifier(MoreDialog(row: Binding { anchor([more].compactMap(\.self)) == nil ? more : nil } set: { more = $0 }, buttons: moreButtons))
        .modifier(PurgeDialog(rows: Binding { anchor(purging) == nil ? purging : [] } set: { purging = $0 }) { act(.purge, $0) })
        .confirmationDialog(role == "junk" ? "Vider les indésirables ?" : "Vider la corbeille ?", isPresented: $isEmptying, titleVisibility: .visible) {
            Button("Vider", role: .destructive) { Task { await model.actions.empty(mailbox) } }
            Button("Annuler", role: .cancel) {}
        } message: { Text("Les messages de cette boîte gardés sur cet \(PairingUI.device) seront aussi supprimés du serveur.") }
    }

    /// The row that a choice or a question is about shows it beside itself on the
    /// iPad. nil where it is a sheet: on the iPhone, and for several rows.
    private func anchor(_ rows: [MailRow]) -> MailRowID? { width == .regular && rows.count == 1 ? rows[0].id : nil }

    private func choice(_ sheet: Sheet) -> some View {
        Group {
            switch sheet {
            case .move(let rows): MoveSheet(targets: rows.map(\.target), from: place) { act($0, rows) }
            case .labels(let rows): LabelSheet(targets: rows.map(\.target)) { await perform($0, rows) }
            case .snooze(let rows):
                let waits = rows.count == 1 ? rows.first.flatMap { Snoozes.shared.until($0.target.threadID) } : nil
                SnoozeSheet(until: waits) { act(.snooze($0), rows) }
            }
        }
        .showsFailures()
    }

    @ViewBuilder private func moreButtons(_ row: MailRow) -> some View {
        Button(row.starred > 0 ? "Retirer le suivi" : "Suivre") { act(.star(row.starred == 0), [row]) }
        if canSnooze { Button("Mettre en attente…") { sheet = .snooze([row]) } }
        Button("Déplacer…") { sheet = .move([row]) }
        Button("Étiquettes…") { sheet = .labels([row]) }
        if role != "junk" { Button("Déplacer dans les indésirables") { act(.junk, [row]) } }
        Button("Annuler", role: .cancel) {}
    }

    /// The questions about one row, by the row.
    @ViewBuilder private func asking(_ row: MailRow, _ content: some View) -> some View {
        if width == .regular {
            content
                .popover(isPresented: Binding { sheet.map { anchor($0.rows) == row.id } ?? false } set: { if !$0 { sheet = nil } }) { if let sheet { choice(sheet) } }
                .modifier(MoreDialog(row: Binding { more?.id == row.id ? more : nil } set: { more = $0 }, buttons: moreButtons))
                .modifier(PurgeDialog(rows: Binding { anchor(purging) == row.id ? purging : [] } set: { purging = $0 }) { act(.purge, $0) })
        } else { content }
    }

    // MARK: The list

    private func content(_ scroll: ScrollViewProxy) -> some View {
        List(selection: $selection) {
            if list.groups.isEmpty {
                ForEach(shown(list.rows)) { row($0) }
            } else {
                ForEach(list.groups) { group in
                    let rows = shown(group.rows), gone = group.rows.count - rows.count
                    if group.total > gone {
                        Section {
                            ForEach(rows) { row($0) }
                            if !group.cursor.isEmpty {
                                spinner.task(id: group.rows.count) { Task { await list.loadMore(group: group.id) } }
                            }
                        } header: {
                            HStack {
                                Text(verbatim: group.name)
                                Spacer()
                                Text(group.total - gone, format: .number).foregroundStyle(.secondary)
                            }
                        }
                    }
                }
            }
            if !list.rows.isEmpty { foot }
        }
        .listStyle(.plain)
        .overlay { if visible.isEmpty, !isSearching { empty } }
        .focused($focused)
        .focusEffectDisabled() // the chosen row's shape says where the keyboard is
        .onKeyPress(keys: [.upArrow, .downArrow], phases: [.down, .repeat]) { press in
            guard press.modifiers.isDisjoint(with: [.command, .option, .control]) else { return .ignored }
            return step(press.key == .downArrow ? 1 : -1, extending: press.modifiers.contains(.shift), scroll)
        }
        .onKeyPress(phases: .down) { key($0) }
        .onChange(of: router.listCommand) { _, command in
            guard let command else { return }
            router.listCommand = nil
            perform(command, scroll)
        }
        .onChange(of: router.focusNext) { _, next in
            guard next == .list else { return }
            (router.focusNext, focused) = (nil, true)
        }
        // A hidden sidebar comes out for mail that is held against its edge.
        .overlay(alignment: .leading) {
            if MailDrag.shared.load != nil, router.columns != .all, width == .regular {
                Color.clear.takesMail(nil, spring: ("sidebar", Binding { router.columns == .all } set: { router.columns = $0 ? .all : .doubleColumn }))
                    .frame(width: 28)
            }
        }
        .onAppear {
            if width == .regular { focused = true }
            #if DEBUG
            Demo.list = (search, { sheet = .snooze(Array(visible.prefix(1))) })
            Demo.choose = { selection = Set(visible.prefix($0).map(\.id)) }
            #endif
        }
    }

    private func row(_ row: MailRow) -> some View {
        let right = swipes.buttons(left: false, role: role), left = swipes.buttons(left: true, role: role)
        return asking(row, MailRowView(row: row).equatable())
            .rowFrame(isSelected: selection.contains(row.id))
            .dragsMail({ acted(row) }, from: place) { act($0, $1) }
            .tag(row.id)
            .onAppear { if row.id == list.pagingRow { Task { await list.loadMore() } } }
            .swipeActions(edge: .leading, allowsFullSwipe: right.full) { ForEach(right.buttons, id: \.self) { swipe($0, row) } }
            .swipeActions(edge: .trailing, allowsFullSwipe: left.full) {
                ForEach(left.buttons, id: \.self) { swipe($0, row) }
                Button("Plus", systemImage: "ellipsis") { more = row }.tint(.gray)
            }
            .contextMenu { menu(row) } preview: { MailPreview(row: row).environment(model) }
    }

    /// On one of several chosen rows, a menu or a drag is for all of them.
    private func acted(_ row: MailRow) -> [MailRow] { hasSeveral && selection.contains(row.id) ? chosen : [row] }

    private func openInWindow(_ row: MailRow) {
        if let place = row.opens { openWindow(id: WindowID.mail, value: MailWindow(thread: place.thread, message: place.message, mailbox: mailbox)) }
    }

    private func swipe(_ button: SwipeButton, _ row: MailRow) -> some View {
        let unread = row.unread > 0, starred = row.starred > 0
        return Button(button.title(isUnread: unread, isStarred: starred), systemImage: button.symbol(isUnread: unread, isStarred: starred)) {
            switch button {
            case .read: act(.read(unread), [row])
            case .archive: act(.archive, [row])
            case .inbox: act(.inbox, [row])
            case .trash: act(.trash, [row])
            case .purge: purging = [row]
            case .snooze: sheet = .snooze([row])
            case .star: act(.star(!starred), [row])
            case .move: sheet = .move([row])
            case .junk: act(.junk, [row])
            }
        }
        .tint(button.colour)
    }

    @ViewBuilder private func menu(_ row: MailRow) -> some View {
        let rows = acted(row)
        let unread = rows.contains { $0.unread > 0 }, plain = rows.contains { $0.starred == 0 }
        if rows.count == 1, role != "trash", role != "junk" {
            Button("Répondre", systemImage: "arrowshape.turn.up.left") { answer("reply", row) }
            Button("Répondre à tous", systemImage: "arrowshape.turn.up.left.2") { answer("reply_all", row) }
            Button("Transférer", systemImage: "arrowshape.turn.up.right") { answer("forward", row) }
            Divider()
        }
        if hasWindows, rows.count == 1, row.opens != nil {
            Button("Ouvrir dans une nouvelle fenêtre", systemImage: "macwindow.badge.plus") { openInWindow(row) }
            Divider()
        }
        Button(unread ? "Marquer comme lu" : "Marquer comme non lu", systemImage: unread ? "envelope.open" : "envelope.badge") { act(.read(unread), rows) }
        Button(plain ? "Suivre" : "Retirer le suivi", systemImage: plain ? "star" : "star.slash") { act(.star(plain), rows) }
        Button("Étiquettes…", systemImage: "tag") { sheet = .labels(rows) }
        Button("Déplacer…", systemImage: "folder") { sheet = .move(rows) }
        if canSnooze { Button("Mettre en attente…", systemImage: "clock") { sheet = .snooze(rows) } }
        Divider()
        if ["archive", "junk", "trash"].contains(role) {
            Button("Déplacer dans la boîte de réception", systemImage: "tray") { act(.inbox, rows) }
        } else if role != "sent" {
            Button("Archiver", systemImage: "archivebox") { act(.archive, rows) }
        }
        if role != "junk" { Button("Déplacer dans les indésirables", systemImage: "xmark.bin") { act(.junk, rows) } }
        Button(role == "trash" || role == "junk" ? "Supprimer définitivement" : "Supprimer", systemImage: "trash", role: .destructive) { remove(rows) }
    }

    private var spinner: some View {
        ProgressView().frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
    }

    /// Under the last row: the next page, then the server's older mail.
    @ViewBuilder private var foot: some View {
        if !list.isComplete {
            // Its own task: this one is cancelled as soon as a row comes in.
            spinner.task(id: list.rows.count) { Task { await list.loadMore() } }
        } else if list.goesOn {
            switch list.older {
            case .idle, .loading:
                VStack(spacing: 4) {
                    ProgressView()
                    Text("Chargement des messages plus anciens…").font(.footnote).foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
                .task(id: list.older) { Task { await list.loadOlder() } }
            case .failed(let why):
                VStack(spacing: 6) {
                    Text(verbatim: why).font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
                    Button("Réessayer") { Task { await list.loadOlder(retry: true) } }.buttonStyle(.bordered)
                }
                .frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
            case .done, .waiting: EmptyView()
            }
        } else { OnlyHere() }
    }

    @ViewBuilder private var empty: some View {
        if let first = firstSync {
            ContentUnavailableView {
                ProgressView().controlSize(.large)
            } description: {
                VStack(spacing: 4) {
                    Text("Premier chargement du courrier")
                    if first.messages > 0 { Text("\(first.messages) messages reçus") }
                    if first.foldersTotal > 0 { Text("Dossier \(min(first.foldersDone + 1, first.foldersTotal)) sur \(first.foldersTotal)") }
                }
            }
        } else if !list.isLoaded {
            ProgressView()
        } else if let problem = list.problem {
            ContentUnavailableView {
                Label("Impossible d'afficher cette boîte", systemImage: "exclamationmark.triangle")
            } description: { Text(verbatim: problem) } actions: {
                Button("Réessayer") { Task { await list.refresh(model, everything: true) } }
            }
        } else if !list.isComplete {
            // All that was read has left: there is more after it.
            ProgressView().task(id: list.rows.count) { Task { await list.loadMore() } }
        } else if case .folder = mailbox, list.older == .idle || list.older == .loading {
            // Nothing here from the days this device keeps: the server may have older mail.
            ProgressView().task(id: list.older) { Task { await list.loadOlder() } }
        } else {
            ContentUnavailableView {
                Label("Aucun message", systemImage: Mailbox.symbol(role: role))
            } description: {
                if case .failed(let why) = list.older { Text(verbatim: why) }
                else if case .view = mailbox { Text("Aucune conversation ne correspond à cette vue.") }
            } actions: {
                if case .failed = list.older { Button("Réessayer") { Task { await list.loadOlder(retry: true) } } }
            }
            // An empty inbox of every account says so at once, and asks the servers meanwhile.
            .task(id: list.older) { if list.goesOn { Task { await list.loadOlder() } } }
        }
    }

    /// How far the first sync of the mailbox's accounts is, all together; nil when none is under way.
    private var firstSync: Core.Progress? {
        let accounts = switch mailbox {
        case .folder(let account, _): model.accounts.filter { $0.id == account }
        default: model.accounts
        }
        let syncing = accounts.filter { model.sync.isFirstSync($0) && (model.syncing.contains($0.id) || model.sync.progress[$0.id] != nil) }
        guard !syncing.isEmpty else { return nil }
        return syncing.compactMap { model.sync.progress[$0.id] }.reduce(into: Core.Progress()) {
            $0.messages += $1.messages
            $0.foldersDone += $1.foldersDone
            $0.foldersTotal += $1.foldersTotal
        }
    }

    // MARK: The bars

    private var subtitle: String {
        let unread: Int = switch mailbox {
        case .unified("inbox"): model.folders.values.joined().filter { $0.role == "inbox" }.reduce(0) { $0 + $1.unread + $1.mailboxUnread }
        case .folder(let account, let id): ["sent", "junk", "trash"].contains(role) ? 0 : model.folders[account]?.first { $0.id == id }?.unread ?? 0
        case .view(let id): model.views.first { $0.id == id }?.unread ?? 0
        case .label(let id): model.labels.first { $0.id == id }?.unread ?? 0
        default: 0
        }
        return unread == 0 ? "" : unread == 1 ? "1 non lu" : "\(unread.formatted()) non lus"
    }

    @ToolbarContentBuilder private var toolbar: some ToolbarContent {
        if editing.isEditing {
            ToolbarItem(placement: .topBarLeading) {
                let all = selection.count >= visible.count
                Button(all ? "Tout désélectionner" : "Tout sélectionner") { selection = all ? [] : Set(visible.map(\.id)) }
            }
            ToolbarItem(placement: .topBarTrailing) { Button("OK") { withAnimation { editing = .inactive } } }
            ToolbarItemGroup(placement: .bottomBar) { batch }
        } else {
            ToolbarItem(placement: .topBarTrailing) {
                Menu("Plus", systemImage: "ellipsis") {
                    Button("Sélectionner", systemImage: "checkmark.circle") { withAnimation { editing = .active } }.disabled(visible.isEmpty)
                    if !isSearching, !["sent", "junk", "trash"].contains(role) {
                        Button("Tout marquer comme lu", systemImage: "envelope.open") { readAll() }
                    }
                }
            }
            if width == .compact {
                DefaultToolbarItem(kind: .search, placement: .bottomBar)
                ToolbarSpacer(.fixed, placement: .bottomBar)
                // On the iPad it is at the end of the reader's bar, once.
                ToolbarItem(placement: .bottomBar) { ComposeButton() }
            }
        }
    }

    @ViewBuilder private var batch: some View {
        let rows = chosen, unread = rows.contains { $0.unread > 0 }, plain = rows.contains { $0.starred == 0 }
        Menu("Marquer", systemImage: "envelope.open") {
            Button(unread ? "Marquer comme lu" : "Marquer comme non lu", systemImage: unread ? "envelope.open" : "envelope.badge") { act(.read(unread), rows) }
            Button(plain ? "Suivre" : "Retirer le suivi", systemImage: plain ? "star" : "star.slash") { act(.star(plain), rows) }
            Button("Étiquettes…", systemImage: "tag") { sheet = .labels(rows) }
            if canSnooze { Button("Mettre en attente…", systemImage: "clock") { sheet = .snooze(rows) } }
            if role != "junk" { Button("Déplacer dans les indésirables", systemImage: "xmark.bin") { act(.junk, rows) } }
        }
        .disabled(rows.isEmpty)
        Spacer()
        Button("Déplacer", systemImage: "folder") { sheet = .move(rows) }.disabled(rows.isEmpty)
        Spacer()
        if ["archive", "junk", "trash"].contains(role) {
            Button("Déplacer dans la boîte de réception", systemImage: "tray") { act(.inbox, rows) }.disabled(rows.isEmpty)
        } else if role != "sent" {
            Button("Archiver", systemImage: "archivebox") { act(.archive, rows) }.disabled(rows.isEmpty)
        }
        Spacer()
        Button("Supprimer", systemImage: "trash") { remove(rows) }.disabled(rows.isEmpty)
    }

    // MARK: Opening

    private func open(_ now: Set<MailRowID>) {
        guard now.count == 1, let place = visible.first(where: { now.contains($0.id) })?.opens else { return }
        if router.place != place || width == .compact {
            remember()
            router.open(place)
        }
    }

    private func remember() { if isSearching { recents.add(words: search.words, person: search.filters.sender) } }

    /// Another part of the app opened or closed a conversation: the list shows which.
    private func follow(_ place: Router.Place?) {
        if place == nil, router.archived == nil, width == .compact, router.compactColumn == .detail { router.compactColumn = .content }
        guard !editing.isEditing else { return }
        closed = place == nil && router.archived == nil && selection.count == 1 ? selection.first : nil
        guard let place else { selection = []; return }
        // Its own row only: that of the whole conversation would open more than what is on screen.
        if !chosen.contains(where: { $0.opens == place }) { selection = visible.first { $0.opens == place }.map { [$0.id] } ?? [] }
    }

    private func open(file: Core.FoundAttachment) {
        remember()
        Task {
            do {
                let thread = try await model.engine.getMessageText(id: file.messageID).threadID
                if thread != 0 { router.open(.init(thread: thread, message: file.messageID)) }
            } catch { model.actions.fail(error) }
        }
    }

    private func step(_ by: Int, extending: Bool = false, _ scroll: ScrollViewProxy) -> KeyPress.Result {
        let rows = visible
        guard !editing.isEditing, !rows.isEmpty else { return .ignored }
        selection = cursor.move(by: by, extending: extending, in: rows.map(\.id), chosen: selection)
        if let row = cursor.cursor { scroll.scrollTo(row) }
        return .handled
    }

    // MARK: The keyboard

    /// The Mac's single keys (app/mail_list.go): a menu cannot show them.
    private func key(_ press: KeyPress) -> KeyPress.Result {
        if press.key == "a", press.modifiers == .command, width == .regular {
            selection = Set(visible.map(\.id))
            return .handled
        }
        guard press.modifiers.isSubset(of: [.shift, .numericPad]), !editing.isEditing else { return .ignored }
        switch press.key {
        case .space: router.perform(.page(!press.modifiers.contains(.shift)))
        case .escape: return escape()
        case .leftArrow where width == .regular:
            withAnimation { router.columns = .all }
            router.focusNext = .sidebar
        case .delete, .deleteForward: router.perform(.trash)
        default:
            switch press.characters.lowercased() {
            case "e": router.perform(.archive)
            case "u": router.perform(.read)
            case "s": router.perform(.star)
            case "#": router.perform(.trash)
            default: return .ignored
            }
        }
        return .handled
    }

    /// One thing at a time: the rows chosen with the first, then the search, then the open mail.
    private func escape() -> KeyPress.Result {
        if hasSeveral { selection = chosen.first { $0.opens == router.place }.map { [$0.id] } ?? [] }
        else if router.searching { router.searching = false }
        else if router.thread != nil || router.archived != nil { router.thread = nil }
        else { return .ignored }
        return .handled
    }

    /// What the menu bar, a key or the panel of several asks of the rows chosen.
    private func perform(_ command: Router.Command, _ scroll: ScrollViewProxy) {
        let rows = chosen
        switch command {
        case .next: _ = step(1, scroll)
        case .previous: _ = step(-1, scroll)
        case .readAll: readAll()
        case .empty: if ["trash", "junk"].contains(role) { isEmptying = true }
        case .archive: if !["archive", "junk", "trash", "sent"].contains(role) { act(.archive, rows) }
        case .trash: remove(rows)
        case .junk: if role != "junk" { act(.junk, rows) }
        case .inbox: if role != "inbox" { act(.inbox, rows) }
        case .snooze: if canSnooze { show(.snooze(rows)) }
        case .move: show(.move(rows))
        case .labels: show(.labels(rows))
        case .moveTo(let folder): act(.move(folder), rows)
        case .read: act(.read(rows.contains { $0.unread > 0 }), rows)
        case .star: act(.star(rows.contains { $0.starred == 0 }), rows)
        case .window: if let row = rows.first, hasWindows { openInWindow(row) }
        case .save, .print, .page: break // the reader's
        }
    }

    private func show(_ next: Sheet) { if !chosen.isEmpty { sheet = next } }

    private func answer(_ mode: String, _ row: MailRow) {
        Task {
            do {
                var message = row.target.message?.id ?? 0
                if message == 0 {
                    // The desktop's draftSource: a reply answers the engine's target, a forward takes the newest.
                    let thread = try await model.engine.getThread(id: row.target.threadID)
                    message = mode == "forward" || thread.replyTarget == 0 ? thread.messages.last?.id ?? 0 : thread.replyTarget
                }
                if message != 0 { router.sheet = .compose(.init(start: .answer(accountID: row.target.accountID, mode: mode, messageID: message))) }
            } catch { model.actions.fail(error) }
        }
    }

    // MARK: Acting

    private func remove(_ rows: [MailRow]) {
        guard !rows.isEmpty else { return }
        if role == "trash" || role == "junk" { purging = rows } else { act(.trash, rows) }
    }

    private func act(_ op: MailOperation, _ rows: [MailRow]) {
        guard !rows.isEmpty else { return }
        let leaves = model.actions.leaves(op, place)
        // Of several, those that stay are no longer chosen with those that leave.
        if leaves, hasSeveral, !editing.isEditing {
            selection.subtract(rows.map(\.id))
            if selection.isEmpty, !rows.contains(where: { $0.opens == router.place }) { follow(router.place) }
        }
        advance(past: rows, op)
        Task { await perform(op, rows) }
        if editing.isEditing { withAnimation { editing = .inactive } }
    }

    private func perform(_ op: MailOperation, _ rows: [MailRow]) async {
        list.patch(op, Set(rows.map(\.id)), model)
        // What was shown at once is not what the engine did: read it all again.
        if await !model.actions.perform(op, on: rows.map(\.target), in: place) { await list.refresh(model, everything: true) }
    }

    /// On the iPad, the next conversation opens when the open one leaves the list, as in Mail.
    private func advance(past rows: [MailRow], _ op: MailOperation) {
        guard !editing.isEditing, let open = router.place, rows.contains(where: { $0.opens == open }), model.actions.leaves(op, place) else { return }
        if width != .regular || !openNext(after: Set(rows.map(\.id))) { router.thread = nil }
    }

    /// Opens the row after these, else the one before; false when there is none.
    @discardableResult
    private func openNext(after gone: Set<MailRowID>) -> Bool {
        closed = nil
        let all = isSearching ? search.mail : list.groups.isEmpty ? list.rows : list.groups.flatMap(\.rows)
        let leaving = model.actions.leaving
        func stays(_ row: MailRow) -> Bool { !gone.contains(row.id) && leaving[row.id] == nil }
        guard let at = all.lastIndex(where: { gone.contains($0.id) }),
              let next = all[(at + 1)...].first(where: stays) ?? all[..<at].last(where: stays) else { return false }
        selection = [next.id]
        return true
    }

    private func readAll() {
        Task {
            do {
                switch mailbox {
                case .view(let id): _ = try await model.engine.markViewRead(id: id)
                default: for view in list.views { _ = try await model.engine.markAllAsRead(v: view) }
                }
            } catch { model.actions.fail(error) }
        }
    }

    // MARK: Time

    private func sync() async {
        if case .folder(let account, _) = mailbox { await model.syncNow([account]) } else { await model.syncAll() }
    }

    /// « hier » and « lundi » are other days after midnight.
    private func newDays() async {
        for await _ in NotificationCenter.default.notifications(named: .NSCalendarDayChanged).map({ _ in () }) {
            await list.refresh(model, everything: true)
        }
    }
}

/// What « Plus » offers for a row.
private struct MoreDialog<Buttons: View>: ViewModifier {
    @Binding var row: MailRow?
    @ViewBuilder let buttons: (MailRow) -> Buttons

    func body(content: Content) -> some View {
        content.confirmationDialog(
            Text(verbatim: row?.subject ?? ""), isPresented: Binding { row != nil } set: { if !$0 { row = nil } }, titleVisibility: .visible, presenting: row, actions: buttons)
    }
}

/// A delete for good asks first.
private struct PurgeDialog: ViewModifier {
    @Binding var rows: [MailRow]
    let purge: ([MailRow]) -> Void

    func body(content: Content) -> some View {
        content.confirmationDialog("Supprimer définitivement ?", isPresented: Binding { !rows.isEmpty } set: { if !$0 { rows = [] } }, titleVisibility: .visible) {
            Button("Supprimer définitivement", role: .destructive) { purge(rows) }
            Button("Annuler", role: .cancel) {}
        } message: { Text("Les messages choisis seront aussi supprimés du serveur.") }
    }
}

/// « Nouveau message », from the account of the folder on screen.
struct ComposeButton: View {
    @Environment(Router.self) private var router
    var body: some View { Button("Nouveau message", systemImage: "square.and.pencil") { router.sheet = .compose(.new(accountID: router.writer)) } }
}

/// Under the last row of a list that no server continues.
struct OnlyHere: View {
    var body: some View {
        Text("Seuls les messages gardés sur cet appareil s'affichent ici.")
            .font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
            .frame(maxWidth: .infinity).listRowSeparator(.hidden).selectionDisabled()
    }
}

/// The start of a conversation's newest message, over its row.
private struct MailPreview: View {
    let row: MailRow
    @Environment(AppModel.self) private var model
    @State private var text: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline) {
                Text(verbatim: row.who).font(.headline).lineLimit(2)
                Spacer()
                Text(verbatim: row.time).font(.subheadline).foregroundStyle(.secondary)
            }
            Text(verbatim: row.subject).font(.title3.weight(.semibold)).lineLimit(3)
            Divider()
            Text(verbatim: text ?? row.snippet).font(.body).frame(maxWidth: .infinity, alignment: .leading)
            Spacer(minLength: 0)
        }
        .padding(20)
        .frame(idealWidth: 420, maxWidth: 480, minHeight: 260, idealHeight: 480, maxHeight: 560, alignment: .top)
        .task {
            var id = row.target.message?.id
            if id == nil { id = try? await model.engine.getThread(id: row.target.threadID).messages.last?.id }
            guard let id, let message = try? await model.engine.getMessageText(id: id) else { return }
            let start = message.text.trimmingCharacters(in: .whitespacesAndNewlines).prefix(1500)
            if !start.isEmpty { text = String(start) }
        }
    }
}
