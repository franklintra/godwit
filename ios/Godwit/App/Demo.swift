#if DEBUG
import Foundation
import GodwitKit
import SwiftUI

/// The simulator's run on the build machine (Tools/run-simulator.sh). With
/// GODWIT_DEMO naming the accounts file of core/internal/testmail/demo, it adds
/// those accounts, opens the screen GODWIT_SCREEN names and prints a line for
/// the script. Debug builds only.
@MainActor
enum Demo {
    /// What the list on screen hands over: its search, and the times of « Mettre en attente » for its first row.
    static var list: (search: MailSearch, snooze: () -> Void)?

    /// Opens « Ajouter au calendrier » of the invitation on screen.
    static var invitation: (() -> Void)?

    /// Chooses the first rows of the list on screen, and opens a window.
    static var choose: ((Int) -> Void)?
    static var openWindow: OpenWindowAction?

    /// The iPad's own screens are drawn as on its side: no simulator turns when it is asked to (DemoStage).
    static var isWide: Bool { ProcessInfo.processInfo.environment["GODWIT_SCREEN"]?.hasPrefix("pad-") == true && UIDevice.current.userInterfaceIdiom == .pad }

    /// The code that SharingView shows, and what PairingView's camera would read.
    static var code: String?
    static var scan: ((SetupLink) -> Void)?

    /// A Godwit account as the screens show it: no server of one runs beside the simulator.
    static var account: Core.SyncAccount?
    static var devices: [Core.SyncDevice] = []
    private static let prepared = ["Réservation du gîte", "Mes remarques sur le compte rendu"]

    /// Drafts of this app that pass for Hermes's: an interface cannot write one in a program's name.
    static func signed(_ drafts: [Core.Draft]) -> [Core.Draft] {
        guard account != nil else { return drafts }
        return drafts.map { d in
            guard prepared.contains(d.subject) else { return d }
            var d = d
            (d.fromProgram, d.program) = (true, "Hermes")
            return d
        }
    }

    private static func join(_ model: AppModel) async throws -> [Core.Draft] {
        UserDefaults.standard.set(false, forKey: GodwitAccount.announces) // iOS would ask over the picture
        func device(_ name: String, _ kind: String, _ seen: Double, this: Bool = false, program: String = "") -> Core.SyncDevice {
            var d = Core.SyncDevice()
            (d.id, d.name, d.kind, d.lastSeen, d.this, d.program) = (name, name, kind, GoTime(.now - seen), this, program)
            return d
        }
        let phone = PairingUI.device
        devices = [device(phone, phone.lowercased(), 0, this: true), device("MacBook Pro", "mac", 30), device(phone == "iPad" ? "iPhone" : "iPad", phone == "iPad" ? "iphone" : "ipad", 26 * 3600),
                   device("Hermes", "program", 20, program: "Hermes")]
        var (on, other) = (Core.SyncAccount(), Core.SyncMailAccount())
        (other.email, other.name) = ("alice@association.example", "Alice Martin")
        (on.on, on.url, on.deviceName, on.lastSync, on.toConnect) = (true, "https://godwit.demo.example", phone, GoTime(.now), [other])
        account = on
        let accounts = model.accounts.map(\.id)
        var drafts = try await GodwitAccount.drafts(model.engine, accounts: accounts)
        let texts = ["<p>Bonjour,</p><p>Nous serons quatre, du vendredi 15 au dimanche 17. Pouvez-vous nous garder le gîte, et nous dire à quelle heure arriver ?</p><p>Merci d'avance,<br>Alice</p>",
                     "<p>Bonjour Hugo,</p><p>Merci pour le compte rendu. Deux points à corriger : la date de livraison est le 22, et le budget ne compte pas encore la formation.</p><p>Alice</p>"]
        for (i, subject) in prepared.enumerated() where !drafts.contains(where: { $0.subject == subject }) {
            var draft = try await model.engine.newDraft(accountID: accounts[i % accounts.count], mode: "new", sourceMessageID: 0)
            (draft.to, draft.subject, draft.html) = ([i == 0 ? "Gîte des Falaises <reservation@gite.example>" : "Hugo Bernard <hugo@projet.example>"], subject, texts[i])
            _ = try await model.engine.saveDraft(d: draft)
        }
        drafts = try await GodwitAccount.drafts(model.engine, accounts: accounts)
        await GodwitAccount.shared.refresh()
        return PreparedDrafts.of(drafts)
    }

    static func run(_ model: AppModel, _ router: Router) async {
        let env = ProcessInfo.processInfo.environment
        guard let path = env["GODWIT_DEMO"] else { return }
        do {
            guard model.state == .ready else { return say("failed: \(model.state)") }
            struct Servers: Decodable { var accounts: [Core.AccountInput]; var archive: Core.ArchiveServer; var wit: Core.WitServer }
            let servers = try JSONDecoder().decode(Servers.self, from: Data(contentsOf: URL(filePath: path)))
            let inputs = servers.accounts
            try await model.engine.setArchiveServer(a: servers.archive)
            try await model.engine.setWitServer(w: servers.wit) // its questions and answers: core/internal/testmail/demo/wit.go
            let have = Set(try await model.engine.listAccounts().map(\.email))
            for input in inputs where !have.contains(input.email) { _ = try await model.engine.addAccount(in: input) }
            var inbox = Core.View()
            inbox.unified = "inbox"
            var threads: [Core.ThreadSummary] = []
            for _ in 0..<60 {
                threads = try await model.engine.listThreads(v: inbox, cursor: "", limit: 100).items
                if threads.count > 40, model.accounts.count == inputs.count { break }
                try await Task.sleep(for: .milliseconds(500))
            }
            guard threads.count > 40 else { return say("failed: \(threads.count) threads") }
            if env["GODWIT_LOOK"] == "wide", let scene = UIApplication.shared.connectedScenes.first as? UIWindowScene {
                scene.requestGeometryUpdate(.iOS(interfaceOrientations: .landscapeRight))
            }
            let engine = model.engine
            let trip = threads.first { $0.subject.contains("Normandie") }?.id
            switch env["GODWIT_SCREEN"] ?? "inbox" {
            case "inbox":
                // One that comes back at once shows its mark. The picture is good without it too.
                if let id = threads.first(where: { $0.subject.contains("ralentir") })?.id, (try? await engine.snooze(threadIDs: [id], until: GoTime(.now + 2))) != nil {
                    try? await wait("the return") { try await engine.listThreads(v: inbox, cursor: "", limit: 1).items.first?.returned.isZero == false }
                }
            case "sidebar": router.compactColumn = .sidebar
            case "account":
                _ = try await join(model)
                router.sheet = .settings(account: nil, page: .godwit)
            case "prepared":
                _ = try await join(model)
                router.mailbox = .unified("drafts")
            case "hermes":
                let drafts = try await join(model)
                guard let draft = drafts.last else { return say("failed: no draft") }
                router.mailbox = .unified("drafts")
                router.sheet = .compose(.init(start: .draft(draft.id)))
            case "accounts", "connect": // connect: with an account of another device at the end
                if env["GODWIT_SCREEN"] == "connect" { _ = try await join(model) }
                (router.columns, router.compactColumn) = (.all, .sidebar)
                try await Task.sleep(for: .seconds(2))
                // The cards are under the mailboxes of all accounts.
                if let list = lists().min(by: { $0.convert($0.bounds, to: nil).minX < $1.convert($1.bounds, to: nil).minX }) {
                    let inset = list.adjustedContentInset
                    list.contentOffset.y = max(-inset.top, list.contentSize.height + inset.bottom - list.bounds.height)
                }
            case "thread": router.thread = trip
            case "foreign": router.thread = threads.first { $0.subject.contains("Edinburgh") }?.id
            case "bill": router.thread = threads.first { $0.subject.contains("facture") }?.id
            case "invitation", "invited", "calendar":
                guard let id = threads.first(where: { $0.subject.contains("Point maquette") })?.id else { throw EngineError(message: "no invitation") }
                router.thread = id
                try await wait("the card") { invitation != nil }
                if env["GODWIT_SCREEN"] == "calendar" { invitation?() }
                if env["GODWIT_SCREEN"] == "invited", let mail = try await engine.getThread(id: id).messages.first {
                    _ = try await engine.answerInvitation(messageID: mail.id, answer: "accepted", note: "", organizer: "")
                }
            case "reply":
                router.thread = trip
                try await Task.sleep(for: .seconds(2))
                router.reply(.reply)
            case "compose": router.sheet = .compose(.new())
            case "pad-mail": router.thread = trip
            case "pad-several":
                try await wait("the list") { choose != nil }
                choose?(3)
            case "pad-window":
                guard let trip else { return say("failed: no conversation") }
                try await wait("the window") { openWindow != nil }
                openWindow?(id: WindowID.mail, value: MailWindow(thread: trip))
            case "pad-compose":
                try await wait("the window") { openWindow != nil }
                var request = ComposeRequest.new()
                (request.to, request.subject) = (["Camille Moreau <camille@example.com>", "Hugo Bernard <hugo@example.com>"], "Week-end en Normandie")
                request.text = "Bonjour à tous les deux,\n\nLa maison est réservée du vendredi soir au dimanche. Je passe prendre les clés à 18 h, et je m'occupe du dîner.\n\nPensez aux bottes, ils annoncent de la pluie."
                let session = await OpenDrafts.shared.session(for: request, model)
                OpenDrafts.shared.move(session)
                await OpenDrafts.shared.leave(session)
                openWindow?(id: WindowID.draft, value: DraftWindow(draft: session.draft.id))
            case "settings": router.sheet = .settings(account: nil)
            case "swipes": router.sheet = .settings(account: nil, page: .swipes)
            case "storage": router.sheet = .settings(account: nil, page: .storage)
            case "share": router.sheet = .sharing
            case "allow": // this engine asks itself, by the machine's own network
                router.sheet = .sharing
                try await wait("the code") { code != nil }
                let url = code ?? ""
                Task { _ = try? await engine.receiveDeviceTransfer(url: url, deviceName: "iPad") }
                try await wait("the question") { try await engine.deviceTransferStatus().phase == "asking" }
            case "allowed":
                let offer = try await engine.startDeviceTransfer(deviceName: "iPhone")
                router.sheet = .pairing(link: nil)
                try await wait("the scanner") { scan != nil }
                if let link = SetupLink(offer.url) { scan?(link) }
                try await wait("the number") { try await !engine.deviceTransferStatus().receivingCheck.isEmpty }
            case "masked": router.mailbox = .masked
            case "snooze":
                try await wait("the list") { list != nil }
                list?.snooze()
            case "snoozed":
                if try await engine.snoozed().isEmpty, let id = threads.first(where: { $0.subject.contains("Compte rendu") })?.id,
                   let morning = try await engine.snoozeTimes(zone: TimeZone.current.identifier, lang: "fr").first(where: { $0.kind == "tomorrow" }) {
                    _ = try await engine.snooze(threadIDs: [id], until: morning.at)
                }
                router.mailbox = .snoozed
                try await wait("the mail that waits") { !Snoozes.shared.waiting.isEmpty }
            case let screen where screen.hasPrefix("wit"):
                WitDemo.start(screen, router)
                guard screen == "wit-panel" || screen == "wit-summary", let trip else { break }
                router.thread = trip
                try await Task.sleep(for: .seconds(2))
                if screen == "wit-panel" { WitDemo.showPanel(router, wide: UIDevice.current.userInterfaceIdiom == .pad) } else {
                    WitDemo.summarise(trip, try await engine.getThread(id: trip).messages.map(\.id))
                }
            case "search": router.searching = true
            case "filters":
                let search = try await search(router) {
                    $0.scope = .everywhere
                    $0.filters.unread = true
                    $0.filters.sender = SearchPerson(name: "Service Exemple", address: "info@service.example")
                }
                try await wait("the filtered mail") { !search.mail.isEmpty && !search.isSearching }
                // Rows under the chips: they must not show through.
                try await Task.sleep(for: .seconds(1))
                lists().last?.contentOffset.y += 60
            case "archive", "archived":
                let search = try await search(router) { $0.start("toiture", scope: .everywhere) }
                try await wait("the archive's button") { search.hasArchive && search.answered != nil && !search.isSearching }
                search.askArchive(model)
                try await wait("the archive's hits") { search.archive.phase == .done && !search.archive.hits.isEmpty }
                if env["GODWIT_SCREEN"] == "archived" { router.open(archived: search.archive.hits.first { $0.hasAttachments } ?? search.archive.hits[0]) }
            default: break
            }
            try await Task.sleep(for: .seconds(3))
            say("ready threads=\(threads.count) accounts=\(model.accounts.count)")
        } catch { say("failed: \(error)") }
    }

    /// Starts a search, and puts the keyboard away from what it found.
    private static func search(_ router: Router, _ set: (MailSearch) -> Void) async throws -> MailSearch {
        try await wait("the list") { list != nil }
        guard let search = list?.search else { throw EngineError(message: "no list") }
        router.searching = true
        try await Task.sleep(for: .seconds(1))
        set(search)
        UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
        return search
    }

    /// Waits up to 10 seconds.
    private static func wait(_ what: String, _ ready: () async throws -> Bool) async throws {
        for _ in 0..<40 {
            if try await ready() { return }
            try await Task.sleep(for: .milliseconds(250))
        }
        throw EngineError(message: "\(what) did not come")
    }

    /// The lists on screen, the one on top last.
    private static func lists() -> [UICollectionView] {
        func all(_ view: UIView) -> [UICollectionView] { view.subviews.flatMap { v in (v as? UICollectionView).map { [$0] } ?? all(v) } }
        return UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.flatMap(all)
    }

    private static func say(_ what: String) {
        print("GODWIT demo \(what)")
        fflush(stdout)
    }
}

/// Draws an upright iPad's window as one on its side, smaller.
struct DemoStage: ViewModifier {
    func body(content: Content) -> some View {
        if Demo.isWide {
            GeometryReader { space in
                let scale = space.size.width / 1366
                content.frame(width: 1366, height: space.size.width < space.size.height ? 1024 : space.size.height / scale)
                    .scaleEffect(scale, anchor: .topLeading)
            }
        } else { content }
    }
}
#endif
