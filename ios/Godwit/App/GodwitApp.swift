import GodwitKit
import SwiftUI

@main
struct GodwitApp: App {
    @UIApplicationDelegateAdaptor private var delegate: AppDelegate
    @State private var model = AppModel.shared
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup(id: WindowID.main) {
            WindowRoot(kind: .main) { MailView() }
                .environment(model)
                #if DEBUG
                .modifier(DemoStage())
                #endif
        }
        .defaultSize(width: 1180, height: 820)
        // One that is active makes the app active, whichever it is.
        .onChange(of: phase) { _, now in
            model.phaseChanged(now)
            SystemServices.shared.phaseChanged(now)
        }
        .backgroundTask(.appRefresh(BackgroundRefresh.id)) { await BackgroundRefresh.run() }
        .commands { MailCommands() }

        // Links and notifications are for a main window alone.
        WindowGroup("Message", id: WindowID.mail, for: MailWindow.self) { $mail in
            if let mail { MailWindowView(mail: mail).environment(model) }
        }
        .defaultSize(width: 820, height: 900)
        .windowResizability(.contentMinSize)
        .handlesExternalEvents(matching: [])

        WindowGroup("Nouveau message", id: WindowID.draft, for: DraftWindow.self) { $draft in
            if let draft { DraftWindowView(draft: draft.draft).environment(model) }
        }
        .defaultSize(width: 720, height: 760)
        .windowResizability(.contentMinSize)
        .handlesExternalEvents(matching: [])
    }
}

/// What is in every window: the engine's state, then the window's own content,
/// with its sheets.
struct RootView<Content: View>: View {
    @ViewBuilder let content: () -> Content
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        Group {
            switch model.state {
            case .starting: ProgressView("Ouverture du courrier…")
            case .failed(let message):
                ContentUnavailableView("Godwit n'a pas pu s'ouvrir", systemImage: "exclamationmark.triangle", description: Text(message))
            case .ready where model.accounts.isEmpty: OnboardingView()
            case .ready: content()
            }
        }
        // A link can start the app: its sheet waits for the engine.
        .sheet(item: Binding { model.state == .ready ? router.sheet : nil } set: { router.sheet = $0 }) { sheet in
            Group {
                switch sheet {
                case .compose(let request): ComposeView(request: request)
                case .settings(let account, let page): SettingsView(account: account, page: page)
                case .addAccount: AddAccountView()
                case .sharing: SharingView()
                case .pairing(let link): PairingView(link: link)
                case .wit: WitSheet()
                }
            }
            .showsFailures()
        }
        .modifier(DraftWindowOpener())
    }
}

/// Writes mail in a window of its own where the user works with windows side by
/// side, or asked for it. On a full screen a sheet keeps the mail behind it in
/// reach, as in Mail, and its button makes it a window.
private struct DraftWindowOpener: ViewModifier {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.supportsMultipleWindows) private var hasWindows
    @Environment(\.openWindow) private var openWindow

    func body(content: Content) -> some View {
        content.onAppear {
            router.opensWindow = opens
            #if DEBUG
            Demo.openWindow = openWindow
            #endif
        }
    }

    private func opens(_ request: ComposeRequest) -> Bool {
        guard hasWindows, model.state == .ready, !model.accounts.isEmpty,
              UserDefaults.standard.bool(forKey: DraftWindow.always) || Windows.shared.floats(router) else { return false }
        if case .draft(let id) = request.start, !request.isFresh, request.files.isEmpty {
            openWindow(id: WindowID.draft, value: DraftWindow(draft: id))
            return true
        }
        Task {
            // The window needs a draft to be for: it is made first.
            let session = await OpenDrafts.shared.session(for: request, model)
            switch session.phase {
            case .ready:
                OpenDrafts.shared.move(session)
                await OpenDrafts.shared.leave(session)
                openWindow(id: WindowID.draft, value: DraftWindow(draft: session.draft.id))
            case .failed(let why): model.actions.failure = why
            default: break
            }
        }
        return true
    }
}

extension DraftWindow {
    /// Réglages › Rédaction et signatures.
    static let always = "draftWindows.always"
}

/// Three columns on the iPad, a stack on the iPhone: NavigationSplitView is both.
struct MailView: View {
    @Environment(Router.self) private var router
    @Environment(\.horizontalSizeClass) private var width
    @State private var space: CGFloat = 0
    /// Whether the user wants the sidebar where there is room for it.
    @AppStorage("sidebarShown") private var wantsSidebar = true

    /// The sidebar, the list and a mail that can be read side by side.
    private static let wide: CGFloat = 1180
    private var isWide: Bool { space >= Self.wide }
    /// A list is as wide as its window lets it, so that a subject can be read.
    private var listWidth: CGFloat { min(max(space * 0.3, 340), 400) }

    /// Wit's column is open. Not Router.hasWitColumn, which nothing observes.
    private var isBesideWit: Bool { router.showsWit && width == .regular && router.mailbox != .wit }

    /// Says it again once the split view has laid out, which can show other columns than the binding has:
    /// the same value again would change nothing, so another one goes in between, for a turn of the run loop.
    private func settle() async {
        try? await Task.sleep(for: .milliseconds(400))
        guard width == .regular, !isWide else { return }
        let wanted: NavigationSplitViewVisibility = isBesideWit ? .detailOnly : .doubleColumn
        router.columns = wanted == .detailOnly ? .doubleColumn : .all
        try? await Task.sleep(for: .milliseconds(30))
        arrange()
    }

    private func arrange() {
        guard space > 0, width == .regular else { return }
        if isBesideWit { router.columns = isWide ? .doubleColumn : .detailOnly } else { router.columns = isWide && wantsSidebar ? .all : .doubleColumn }
    }

    var body: some View {
        @Bindable var router = router
        NavigationSplitView(columnVisibility: $router.columns, preferredCompactColumn: $router.compactColumn) {
            SidebarView().navigationSplitViewColumnWidth(min: 250, ideal: 290, max: 360)
        } content: {
            ThreadListView(mailbox: router.mailbox).id(router.mailbox)
                .navigationSplitViewColumnWidth(min: 320, ideal: listWidth, max: 480)
        } detail: {
            if router.chosen.count > 1, width == .regular {
                SeveralView()
            } else if let hit = router.archived {
                ArchivedMailView(hit: hit).id(hit.id)
            } else if let thread = router.thread {
                ReaderView(threadID: thread, messageID: router.message).id(router.place)
            } else if router.mailbox == .wit {
                WitPage()
            } else {
                NothingOpen()
            }
        }
        .navigationSplitViewStyle(.balanced)
        .modifier(WitColumn(isWide: width == .regular))
        .environment(\.windowWidth, width)
        .overlay(alignment: .bottom) { UndoToast() }
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { space = $0 }
        // Three columns where they fit; in a narrower window the sidebar comes over the list, when asked.
        // iOS brings back the columns of the last time, which can be of an iPad held the other way.
        .onChange(of: space > 0 ? isWide : nil, initial: true) { arrange() }
        // The split view opens the sidebar by itself as it first lays out, whatever the binding says.
        .task { await settle() }
        // Wit takes its place from the sidebar, then from the list, and never from the mail.
        .onChange(of: isBesideWit) {
            arrange()
            Task { await settle() }
        }
        .onChange(of: router.columns) { _, now in if isWide, !isBesideWit, MailDrag.shared.load == nil { wantsSidebar = now == .all } }
        .onChange(of: [router.mailbox.hashValue, router.thread ?? 0, router.message ?? 0], initial: true) { router.moved() }
    }
}

/// The reader with no mail in it: quiet, as the user is looking at the list.
private struct NothingOpen: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        VStack(spacing: 6) {
            Image(systemName: Mailbox.symbol(role: router.mailbox.role(model))).font(.system(size: 34, weight: .light)).foregroundStyle(.tertiary).padding(.bottom, 4).accessibilityHidden(true)
            Text("Aucun message sélectionné").font(.headline).foregroundStyle(.secondary)
            Text(verbatim: router.mailbox.title(model)).font(.subheadline).foregroundStyle(.tertiary)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .accessibilityElement(children: .combine)
        .toolbar { ToolbarItem(placement: .topBarTrailing) { ComposeButton() } }
    }
}

/// Several mails are chosen in the list: what can be done with all of them.
private struct SeveralView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        let chosen = router.chosen, role = router.mailbox.role(model), isBin = ["junk", "trash"].contains(role)
        VStack(spacing: 20) {
            VStack(spacing: 6) {
                Image(systemName: "envelope.stack").font(.system(size: 44, weight: .light)).foregroundStyle(.tint).padding(.bottom, 4).accessibilityHidden(true)
                Text("\(chosen.count) sélectionnés").font(.title2.bold()).monospacedDigit()
            }
            VStack(spacing: 0) {
                if !isBin, role != "archive", role != "sent" { button("Archiver", "archivebox", .archive) }
                if isBin || role == "archive" { button("Déplacer dans la boîte de réception", "tray", .inbox) }
                button("Déplacer…", "folder", .move)
                button("Étiquettes…", "tag", .labels)
                if chosen.canSnooze { button("Mettre en attente…", "clock", .snooze) }
                button(chosen.hasUnread ? "Marquer comme lus" : "Marquer comme non lus", chosen.hasUnread ? "envelope.open" : "envelope.badge", .read)
                button(chosen.hasPlain ? "Suivre" : "Retirer le suivi", chosen.hasPlain ? "star" : "star.slash", .star)
                button(isBin ? "Supprimer définitivement…" : "Supprimer", "trash", .trash, isLast: true).tint(.red)
            }
            .background(.fill.quaternary, in: .rect(cornerRadius: 20)).clipShape(.rect(cornerRadius: 20))
            .frame(maxWidth: 380)
        }
        .padding(24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .toolbar { ToolbarItem(placement: .topBarTrailing) { ComposeButton() } }
    }

    private func button(_ title: LocalizedStringKey, _ symbol: String, _ command: Router.Command, isLast: Bool = false) -> some View {
        Button { router.perform(command) } label: {
            Label { Text(title) } icon: { Image(systemName: symbol).frame(width: 28) }
                .frame(maxWidth: .infinity, minHeight: 48, alignment: .leading).padding(.horizontal, 16).contentShape(.rect)
        }
        .buttonStyle(.borderless).hoverEffect(.highlight)
        .overlay(alignment: .bottom) { if !isLast { Divider().padding(.leading, 60) } }
    }
}

extension EnvironmentValues {
    /// The window's width. Inside a split view, horizontalSizeClass is the
    /// column's own: compact for the sidebar and the list of an iPad too.
    @Entry var windowWidth: UserInterfaceSizeClass?
}
