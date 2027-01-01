import CoreSpotlight
import GodwitKit
import SwiftUI

/// A mail in a window of its own. Opened again, from any list, it is the same window.
struct MailWindow: Codable, Hashable, Sendable {
    var thread: Int
    var message: Int?
    /// The list it was opened from: its actions take the mail that this list shows.
    var mailbox = Mailbox.inbox

    static func == (a: Self, b: Self) -> Bool { (a.thread, a.message) == (b.thread, b.message) }
    func hash(into h: inout Hasher) {
        h.combine(thread)
        h.combine(message)
    }
}

/// A draft in a window of its own: one for each. iOS keeps the value, and opens the window again after a restart.
struct DraftWindow: Codable, Hashable, Sendable { var draft: Int }

enum WindowID { static let main = "main", mail = "mail", draft = "draft" }

/// The app's windows, and which main one is in front: a notification, a
/// shortcut or a link leads there. Each window has its own Router, and all
/// share the engine and AppModel.
@MainActor @Observable
final class Windows {
    enum Kind { case main, mail, draft(Int) }

    @MainActor private final class Window {
        let kind: Kind
        let router: Router
        weak var scene: UIWindowScene?
        init(_ kind: Kind, _ router: Router) { (self.kind, self.router) = (kind, router) }
        var isMain: Bool { if case .main = kind { true } else { false } }
    }

    static let shared = Windows()

    /// The one used last at the end.
    private var all: [Window] = []
    /// Where something led before there was a main window: the next one takes it.
    private var waiting = Router()

    /// The main window in front, or the one to come.
    var front: Router { all.last { $0.isMain }?.router ?? waiting }
    /// The window used last, whatever it is for.
    func isFront(_ router: Router) -> Bool { all.last?.router === router }
    /// What the windows show, whichever they are.
    var threads: Set<Int> { Set(all.compactMap(\.router.thread)) }

    private init() {
        on(UIWindow.didBecomeKeyNotification) { $0.used(($1 as? UIWindow)?.windowScene) }
        on(UIScene.didActivateNotification) { $0.used($1 as? UIWindowScene) }
        on(UIScene.didDisconnectNotification) { $0.closed($1 as? UIWindowScene) }
    }

    private func on(_ name: Notification.Name, _ act: @escaping @MainActor (Windows, Any?) -> Void) {
        NotificationCenter.default.addObserver(forName: name, object: nil, queue: nil) { [weak self] note in
            // UIKit posts these on the main thread.
            nonisolated(unsafe) let object = note.object
            MainActor.assumeIsolated { if let self { act(self, object) } }
        }
    }

    // MARK: Coming and going

    /// A new window's Router.
    func open(_ kind: Kind) -> Router {
        let router: Router
        switch kind {
        case .main: (router, waiting) = (waiting, Router())
        case .mail: router = Router(.mail)
        case .draft: router = Router(.draft)
        }
        all.append(Window(kind, router))
        return router
    }

    /// The window of a Router is this scene's.
    func place(_ router: Router, in scene: UIWindowScene) {
        guard let window = all.first(where: { $0.router === router }), window.scene !== scene else { return }
        window.scene = scene
        if case .draft(let id) = window.kind { Self.drafts[scene.session.persistentIdentifier] = id }
    }

    private func used(_ scene: UIWindowScene?) {
        guard let scene, let i = all.firstIndex(where: { $0.scene === scene }), i != all.count - 1 else { return }
        all.append(all.remove(at: i))
        Wit.shared.came(all[all.count - 1].router)
    }

    private func closed(_ scene: UIWindowScene?) {
        guard let scene else { return }
        let gone = all.filter { $0.scene === scene }
        all.removeAll { $0.scene === scene }
        for window in gone {
            // Its sheet goes with it, also when iOS only puts the window aside: nothing of a Router is kept.
            if let session = window.router.writes { Task { await OpenDrafts.shared.leave(session) } }
            guard case .draft(let id) = window.kind else { continue }
            let session = scene.session, awake = Awake()
            Task {
                // Closed by the user, or put aside by iOS, which keeps its session and opens it again.
                try? await Task.sleep(for: .seconds(1))
                let isKept = UIApplication.shared.openSessions.contains(session)
                if !isKept { Self.drafts[session.persistentIdentifier] = nil }
                await OpenDrafts.shared.left(id, forGood: !isKept)
                awake.end()
            }
        }
    }

    // MARK: Asking iOS

    /// Brings a main window to the front. From outside the app iOS chooses one by itself, which can be a draft's.
    func raise(_ router: Router) {
        let app = UIApplication.shared
        guard app.supportsMultipleScenes else { return }
        if let window = all.last(where: { $0.router === router }) {
            guard let scene = window.scene, scene.activationState != .foregroundActive || all.last !== window else { return }
            app.activateSceneSession(for: UISceneSessionActivationRequest(session: scene.session))
            return
        }
        Task {
            // At a start its window is on its way, unless the drafts' alone are open.
            try? await Task.sleep(for: .seconds(1))
            guard !all.isEmpty, !all.contains(where: \.isMain), app.applicationState != .background else { return }
            app.activateSceneSession(for: UISceneSessionActivationRequest(role: .windowApplication))
        }
    }

    /// Closes the window of a Router. isDone: what it was for is done (a mail sent), and iOS shows it so.
    func close(_ router: Router, isDone: Bool = false) {
        guard let window = all.first(where: { $0.router === router }), let session = window.scene?.session else { return }
        // Alone on the screen, it would leave the user on the Home Screen.
        if let main = all.last(where: \.isMain), main.scene?.activationState != .foregroundActive { raise(main.router) }
        let options = UIWindowSceneDestructionRequestOptions()
        options.windowDismissalAnimation = isDone ? .commit : .standard
        UIApplication.shared.requestSceneSessionDestruction(session, options: options)
    }

    /// Whether the window is smaller than the screen: the user works with windows side by side.
    func floats(_ router: Router) -> Bool {
        guard let scene = all.first(where: { $0.router === router })?.scene, let window = scene.keyWindow ?? scene.windows.first else { return false }
        return window.bounds.width * window.bounds.height < scene.screen.bounds.width * scene.screen.bounds.height * 0.98
    }

    /// The drafts of the windows that iOS opens again, by the window's session.
    private static var drafts: [String: Int] {
        get { UserDefaults.standard.dictionary(forKey: "draftWindows") as? [String: Int] ?? [:] }
        set { UserDefaults.standard.set(newValue, forKey: "draftWindows") }
    }

    /// The drafts that have a window to come back to; the windows that are gone are forgotten.
    static func restoredDrafts() -> Set<Int> {
        let open = Set(UIApplication.shared.openSessions.map(\.persistentIdentifier))
        drafts = drafts.filter { open.contains($0.key) }
        return Set(drafts.values)
    }
}

extension Router {
    /// The main window in front: notifications, shortcuts and links have no view to say which.
    static var shared: Router { Windows.shared.front }
}

/// Tells in which scene a view is.
private struct SceneReader: UIViewRepresentable {
    let found: (UIWindowScene) -> Void

    final class Probe: UIView {
        var found: ((UIWindowScene) -> Void)?
        override func didMoveToWindow() {
            super.didMoveToWindow()
            if let scene = window?.windowScene { found?(scene) }
        }
    }

    func makeUIView(context: Context) -> Probe {
        let view = Probe()
        view.isUserInteractionEnabled = false
        view.found = found
        return view
    }
    func updateUIView(_ view: Probe, context: Context) { view.found = found }
}

/// What every window has: its Router, the engine's start, its sheets.
struct WindowRoot<Content: View>: View {
    let kind: Windows.Kind
    var opened: (Router) -> Void = { _ in }
    @ViewBuilder let content: () -> Content
    @Environment(AppModel.self) private var model
    @State private var router: Router?

    var body: some View {
        Group {
            if let router {
                RootView(content: content)
                    .environment(router)
                    .focusedSceneValue(router)
                    .background { SceneReader { Windows.shared.place(router, in: $0) } }
            } else { Color.clear }
        }
        .onAppear {
            guard router == nil else { return }
            let new = Windows.shared.open(kind)
            opened(new)
            router = new
        }
        .onOpenURL { ((isMain ? router : nil) ?? .shared).open($0) }
        // A result of Spotlight, where iOS does not run its entity's « Ouvrir un mail ».
        .onContinueUserActivity(CSSearchableItemActionType) { activity in
            guard let name = activity.userInfo?[CSSearchableItemActivityIdentifier] as? String, let id = MailIndex.id(name) else { return }
            Task { await SystemServices.shared.open(message: id) }
        }
        .task {
            await model.start()
            #if DEBUG
            if isMain { await Demo.run(model, .shared) }
            #endif
        }
    }

    private var isMain: Bool { if case .main = kind { true } else { false } }
}

/// A mail alone in its window, with the reader's own bar.
struct MailWindowView: View {
    let mail: MailWindow
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        WindowRoot(kind: .mail) { router in
            router.mailbox = mail.mailbox
            router.open(.init(thread: mail.thread, message: mail.message))
        } content: { Reading() }
            .environment(\.windowWidth, width)
            .frame(minWidth: 375, minHeight: 400)
    }

    private struct Reading: View {
        @Environment(Router.self) private var router
        @Environment(\.windowWidth) private var width

        var body: some View {
            NavigationStack {
                if let place = router.place { ReaderView(threadID: place.thread, messageID: place.message).id(place) } else { Color.clear }
            }
            .modifier(WitColumn(isWide: width == .regular))
            .overlay(alignment: .bottom) { UndoToast() }
            // Archived or deleted: there is nothing left to read here.
            .onChange(of: router.place == nil) { _, isGone in if isGone { Windows.shared.close(router, isDone: true) } }
        }
    }
}

/// A draft alone in its window.
struct DraftWindowView: View {
    let draft: Int

    var body: some View {
        WindowRoot(kind: .draft(draft)) { Writing(draft: draft) }
            .frame(minWidth: 375, minHeight: 400)
    }

    private struct Writing: View {
        let draft: Int
        /// The same one for as long as the window is there: it has an id of its own.
        @State private var request: ComposeRequest

        init(draft: Int) {
            self.draft = draft
            _request = State(initialValue: ComposeRequest(start: .draft(draft)))
        }
        var body: some View { ComposeView(request: request, isWindow: true).showsFailures() }
    }
}
