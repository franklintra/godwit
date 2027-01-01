import GodwitKit
import SwiftUI

@main
struct GodwitApp: App {
    @UIApplicationDelegateAdaptor private var delegate: AppDelegate
    @State private var model = AppModel.shared
    @State private var router = Router.shared
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(model)
                .environment(router)
                .task {
                    await model.start()
                    #if DEBUG
                    await Demo.run(model, router)
                    #endif
                }
                .onOpenURL { router.open($0) }
        }
        .onChange(of: phase) { _, now in
            model.phaseChanged(now)
            SystemServices.shared.phaseChanged(now)
        }
        .backgroundTask(.appRefresh(BackgroundRefresh.id)) { await BackgroundRefresh.run() }
        .commands { MailCommands(router: router) }
    }
}

struct RootView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        Group {
            switch model.state {
            case .starting: ProgressView("Ouverture du courrier…")
            case .failed(let message):
                ContentUnavailableView("Godwit n'a pas pu s'ouvrir", systemImage: "exclamationmark.triangle", description: Text(message))
            case .ready where model.accounts.isEmpty: OnboardingView()
            case .ready: MailView()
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
    }
}

/// Three columns on the iPad, a stack on the iPhone: NavigationSplitView is both.
struct MailView: View {
    @Environment(Router.self) private var router
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        @Bindable var router = router
        NavigationSplitView(columnVisibility: $router.columns, preferredCompactColumn: $router.compactColumn) {
            SidebarView()
        } content: {
            if router.mailbox == .wit { WitList() } else { ThreadListView(mailbox: router.mailbox).id(router.mailbox) }
        } detail: {
            detail.inspector(isPresented: Binding { router.showsWit && width == .regular && router.mailbox != .wit } set: { if !$0, width == .regular, router.mailbox != .wit { router.showsWit = false } }) {
                WitPanel(isColumn: true).inspectorColumnWidth(min: 320, ideal: 380, max: 520)
            }
        }
        .navigationSplitViewStyle(.balanced)
        .environment(\.windowWidth, width)
        .overlay(alignment: .bottom) { UndoToast() }
    }

    @ViewBuilder private var detail: some View {
        if router.mailbox == .wit, router.thread == nil, router.archived == nil {
            WitPage()
        } else if let hit = router.archived {
            ArchivedMailView(hit: hit).id(hit.id)
        } else if let thread = router.thread {
            ReaderView(threadID: thread, messageID: router.message).id(router.place)
        } else {
            ContentUnavailableView("Aucun message sélectionné", systemImage: "envelope")
        }
    }
}

extension EnvironmentValues {
    /// The window's width. Inside a split view, horizontalSizeClass is the
    /// column's own: compact for the sidebar and the list of an iPad too.
    @Entry var windowWidth: UserInterfaceSizeClass?
}

/// The hardware keyboard's menu on the iPad.
struct MailCommands: Commands {
    let router: Router

    var body: some Commands {
        CommandGroup(replacing: .newItem) {
            MailCommand("Nouveau message", router) { $0.sheet = .compose(.new()) }.keyboardShortcut("n")
            MailCommand("Nouvelle conversation avec Wit", router) { Wit.shared.startConversation($0) }.keyboardShortcut("n", modifiers: [.command, .option])
        }
        CommandMenu("Message") {
            MailCommand("Répondre", router) { $0.reply(.reply) }.keyboardShortcut("r")
            MailCommand("Répondre à tous", router) { $0.reply(.replyAll) }.keyboardShortcut("r", modifiers: [.command, .shift])
            MailCommand("Transférer", router) { $0.reply(.forward) }.keyboardShortcut("f", modifiers: [.command, .shift])
            Divider()
            MailCommand("Archiver", router) { $0.file(.archive) }.keyboardShortcut("a", modifiers: [.command, .control])
            MailCommand("Supprimer", router) { $0.file(.trash) }.keyboardShortcut(.delete)
        }
        CommandGroup(after: .textEditing) {
            MailCommand("Rechercher", router) { $0.searching = true }.keyboardShortcut("f")
        }
    }
}

/// A command on the mail: off while a sheet is over it.
private struct MailCommand: View {
    let title: LocalizedStringKey
    let router: Router
    let act: (Router) -> Void

    init(_ title: LocalizedStringKey, _ router: Router, act: @escaping (Router) -> Void) { (self.title, self.router, self.act) = (title, router, act) }

    var body: some View {
        Button(title) { if !router.isCovered { act(router) } }.disabled(router.isCovered)
    }
}
