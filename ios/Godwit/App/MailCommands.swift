import GodwitKit
import SwiftUI

/// The iPad's menu bar and the hardware keyboard: the Mac's commands with the
/// Mac's keys (cmd/godwit/menubar.go). They act on the window in front.
struct MailCommands: Commands {
    /// The Router of the window in front; nil while none has the keyboard.
    @FocusedValue(Router.self) private var focused
    /// The draft whose text has the keyboard.
    @FocusedValue(DraftSession.self) private var draft
    @Environment(\.openWindow) private var openWindow
    @Environment(\.supportsMultipleWindows) private var hasWindows

    private var model: AppModel { .shared }
    private var actions: MailActions { model.actions }
    /// A window that shows mail, with nothing over it.
    private var router: Router? { focused.flatMap { $0.isWriting || $0.isCovered || model.state != .ready ? nil : $0 } }
    /// The one in front whatever has the keyboard, for what leads elsewhere.
    private var main: Router { router.flatMap { $0.isAlone ? nil : $0 } ?? .shared }
    /// The rows chosen, or the mail on screen.
    private var chosen: Router.Chosen { router?.target ?? .init() }
    private var hasMail: Bool { chosen.count > 0 }

    var body: some Commands {
        file
        edit
        view
        mailbox
        message
        go
        format
    }

    // MARK: The system's menus

    @CommandsBuilder private var file: some Commands {
        CommandGroup(replacing: .newItem) {
            Button("Nouveau message", systemImage: "square.and.pencil") {
                main.sheet = .compose(.new())
                if router == nil { Windows.shared.raise(main) }
            }
            .keyboardShortcut("n").disabled(main.isCovered || model.state != .ready)
            if hasWindows {
                Button("Nouvelle fenêtre", systemImage: "macwindow.badge.plus") { openWindow(id: WindowID.main) }
                Button("Ouvrir dans une nouvelle fenêtre", systemImage: "macwindow.on.rectangle") { router?.perform(.window) }
                    .keyboardShortcut("o").disabled(!hasMail || router?.isAlone == true || chosen.count > 1)
            }
        }
        CommandGroup(replacing: .saveItem) {
            Button("Enregistrer…", systemImage: "square.and.arrow.down") { router?.perform(.save) }.keyboardShortcut("s").disabled(router?.thread == nil)
        }
        CommandGroup(replacing: .printItem) {
            Button("Imprimer…", systemImage: "printer") { router?.perform(.print) }.keyboardShortcut("p").disabled(router?.thread == nil)
        }
        CommandGroup(replacing: .appSettings) {
            Button("Réglages…", systemImage: "gear") {
                main.sheet = .settings(account: nil)
                if router == nil { Windows.shared.raise(main) }
            }
            .keyboardShortcut(",").disabled(main.isCovered || model.state != .ready)
        }
    }

    private var edit: some Commands {
        CommandGroup(after: .textEditing) {
            Button("Rechercher dans le courrier", systemImage: "magnifyingglass") { router?.searching = true }.keyboardShortcut("f").disabled(!isMain)
        }
    }

    private var isMain: Bool { router.map { !$0.isAlone } ?? false }

    private var view: some Commands {
        CommandGroup(replacing: .sidebar) {
            let shown = router?.columns == .all
            Button(shown ? "Masquer la barre latérale" : "Afficher la barre latérale", systemImage: "sidebar.left") {
                withAnimation { router?.columns = shown ? .doubleColumn : .all }
            }
            .keyboardShortcut("s", modifiers: [.command, .control]).disabled(!isMain)
        }
    }

    // MARK: The mail's menus

    private var mailbox: some Commands {
        CommandMenu("Boîte") {
            Button("Relever le courrier", systemImage: "arrow.clockwise") { Task { await model.syncAll() } }
                .keyboardShortcut("n", modifiers: [.command, .shift]).disabled(model.state != .ready)
            Divider()
            Button("Tout marquer comme lu", systemImage: "envelope.open") { router?.listCommand = .readAll }.disabled(!isMain || isBin || role == "sent")
            Button("Vider la corbeille…", systemImage: "trash") { router?.listCommand = .empty }.disabled(!isMain || role != "trash")
            Button("Vider les indésirables…", systemImage: "xmark.bin") { router?.listCommand = .empty }.disabled(!isMain || role != "junk")
        }
    }

    private var role: String { router?.mailbox.role(model) ?? "" }
    private var isBin: Bool { ["junk", "trash"].contains(role) }

    private var message: some Commands {
        CommandMenu("Message") {
            let canAnswer = router.map { ($0.thread != nil || $0.archived != nil) && $0.chosen.count < 2 } ?? false
            Button("Répondre", systemImage: "arrowshape.turn.up.left") { router?.reply(.reply) }.keyboardShortcut("r").disabled(!canAnswer)
            Button("Répondre à tous", systemImage: "arrowshape.turn.up.left.2") { router?.reply(.replyAll) }.keyboardShortcut("r", modifiers: [.command, .shift]).disabled(!canAnswer)
            Button("Transférer", systemImage: "arrowshape.turn.up.right") { router?.reply(.forward) }.keyboardShortcut("f", modifiers: [.command, .shift]).disabled(!canAnswer)
            Divider()
            command("Archiver", "archivebox", .archive, unless: isBin || role == "archive" || role == "sent").keyboardShortcut("a", modifiers: [.command, .control])
            command(isBin ? "Supprimer définitivement…" : "Supprimer", "trash", .trash).keyboardShortcut(.delete)
            command("Déplacer dans les indésirables", "xmark.bin", .junk, unless: role == "junk").keyboardShortcut("j", modifiers: [.command, .shift])
            command("Déplacer dans la boîte de réception", "tray", .inbox, unless: role == "inbox")
            Menu("Déplacer vers", systemImage: "folder") { moves }.disabled(!hasMail || chosen.account == nil)
            Divider()
            command("Mettre en attente…", "clock", .snooze, unless: !chosen.canSnooze)
            command("Étiquettes…", "tag", .labels)
            Divider()
            let unread = chosen.hasUnread, plain = chosen.hasPlain
            command(unread ? "Marquer comme lu" : "Marquer comme non lu", unread ? "envelope.open" : "envelope.badge", .read).keyboardShortcut("u", modifiers: [.command, .shift])
            command(plain ? "Suivre" : "Retirer le suivi", plain ? "star" : "star.slash", .star).keyboardShortcut("l", modifiers: [.command, .shift])
        }
    }

    private func command(_ title: String, _ symbol: String, _ command: Router.Command, unless off: Bool = false) -> some View {
        Button(title, systemImage: symbol) { router?.perform(command) }.disabled(!hasMail || off)
    }

    /// The folders of the account of the mail chosen, as the sidebar shows them.
    @ViewBuilder private var moves: some View {
        let tree = FolderTree(model.folders[chosen.account ?? 0] ?? [])
        ForEach(tree.roles.filter(MailDrop.takes), id: \.id) { f in
            Button(f.shownName, systemImage: Mailbox.symbol(role: f.role)) { router?.perform(.moveTo(f)) }.disabled(router?.mailbox == .folder(account: f.accountID, folder: f.id))
        }
        Divider()
        ForEach(tree.flat, id: \.node.id) { item in
            if let f = item.node.folder {
                Button(String(repeating: "    ", count: item.depth) + item.node.name, systemImage: "folder") { router?.perform(.moveTo(f)) }
                    .disabled(router?.mailbox == .folder(account: f.accountID, folder: f.id))
            }
        }
    }

    private var go: some Commands {
        CommandMenu("Aller") {
            Button("Précédent", systemImage: "chevron.backward") { router?.goBack() }.keyboardShortcut("[").disabled(!isMain || router?.canGoBack != true)
            Button("Suivant", systemImage: "chevron.forward") { router?.goForward() }.keyboardShortcut("]").disabled(!isMain || router?.canGoForward != true)
            Divider()
            lead("Boîte de réception", "tray", .inbox).keyboardShortcut("1")
            lead("Suivis", "star", .unified("starred")).keyboardShortcut("2")
            lead("Brouillons", "doc", .unified("drafts")).keyboardShortcut("3")
            Divider()
            Button("Message précédent", systemImage: "chevron.up") { router?.perform(.previous) }.keyboardShortcut(.upArrow).disabled(!isMain)
            Button("Message suivant", systemImage: "chevron.down") { router?.perform(.next) }.keyboardShortcut(.downArrow).disabled(!isMain)
            Divider()
            // ⌘K makes a link where a text is written.
            Button("Rechercher…", systemImage: "magnifyingglass") { router?.searching = true }.keyboardShortcut("k").disabled(!isMain)
        }
    }

    private func lead(_ title: String, _ symbol: String, _ mailbox: Mailbox) -> some View {
        Button(title, systemImage: symbol) { main.show(mailbox) }.disabled(main.isCovered || model.state != .ready)
    }

    // MARK: Writing

    private var format: some Commands {
        CommandGroup(replacing: .textFormatting) {
            Button("Gras", systemImage: "bold") { draft?.styleAsked = .bold }.keyboardShortcut("b").disabled(!canFormat)
            Button("Italique", systemImage: "italic") { draft?.styleAsked = .italic }.keyboardShortcut("i").disabled(!canFormat)
            Button("Souligné", systemImage: "underline") { draft?.styleAsked = .underline }.keyboardShortcut("u").disabled(!canFormat)
            Button("Barré", systemImage: "strikethrough") { draft?.styleAsked = .strikethrough }.disabled(!canFormat)
            Divider()
            Button("Liste à puces", systemImage: "list.bullet") { draft?.styleAsked = .bullets }.disabled(!canFormat)
            Button("Liste numérotée", systemImage: "list.number") { draft?.styleAsked = .numbers }.disabled(!canFormat)
        }
    }

    private var canFormat: Bool { draft.map { !$0.isPlain && !$0.isLocked } ?? false }
}
