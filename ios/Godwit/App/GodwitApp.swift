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
        .commands { MailCommands(model: model, router: router) }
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
            switch sheet {
            case .compose(let request): ComposeView(request: request)
            case .settings: SettingsView()
            case .addAccount: AddAccountView()
            case .pairing(let link): PairingView(link: link)
            }
        }
    }
}

/// Three columns on the iPad, a stack on the iPhone: NavigationSplitView is both.
struct MailView: View {
    @Environment(Router.self) private var router

    var body: some View {
        @Bindable var router = router
        NavigationSplitView(columnVisibility: $router.columns, preferredCompactColumn: $router.compactColumn) {
            SidebarView()
        } content: {
            ThreadListView(mailbox: router.mailbox).id(router.mailbox)
        } detail: {
            if let thread = router.thread {
                ReaderView(threadID: thread).id(thread)
            } else {
                ContentUnavailableView("Aucun message sélectionné", systemImage: "envelope")
            }
        }
        .overlay(alignment: .bottom) { UndoToast() }
    }
}

/// The hardware keyboard's menu on the iPad.
struct MailCommands: Commands {
    let model: AppModel
    let router: Router

    var body: some Commands {
        CommandGroup(replacing: .newItem) {
            Button("Nouveau message") { router.sheet = .compose(.new()) }.keyboardShortcut("n")
        }
        CommandMenu("Message") {
            Button("Répondre") { router.reply(.reply) }.keyboardShortcut("r")
            Button("Répondre à tous") { router.reply(.replyAll) }.keyboardShortcut("r", modifiers: [.command, .shift])
            Button("Transférer") { router.reply(.forward) }.keyboardShortcut("f", modifiers: [.command, .shift])
            Divider()
            Button("Archiver") { act { await model.actions.archive([$0]) } }.keyboardShortcut("a", modifiers: [.command, .control])
            Button("Supprimer") { act { await model.actions.trash([$0]) } }.keyboardShortcut(.delete)
        }
        CommandGroup(after: .textEditing) {
            Button("Rechercher") { router.searching = true }.keyboardShortcut("f")
        }
    }

    private func act(_ body: @escaping (Int) async -> Void) {
        guard let thread = router.thread else { return }
        router.thread = nil
        Task { await body(thread) }
    }
}
