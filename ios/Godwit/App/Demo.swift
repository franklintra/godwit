#if DEBUG
import Foundation
import GodwitKit
import UIKit

/// The simulator's run on the build machine (Tools/run-simulator.sh). With
/// GODWIT_DEMO naming the accounts file of core/internal/testmail/demo, it adds
/// those accounts, opens the screen GODWIT_SCREEN names and prints a line for
/// the script. Debug builds only.
@MainActor
enum Demo {
    static func run(_ model: AppModel, _ router: Router) async {
        let env = ProcessInfo.processInfo.environment
        guard let path = env["GODWIT_DEMO"] else { return }
        do {
            guard model.state == .ready else { return say("failed: \(model.state)") }
            struct Servers: Decodable { var accounts: [Core.AccountInput]; var archive: Core.ArchiveServer }
            let servers = try JSONDecoder().decode(Servers.self, from: Data(contentsOf: URL(filePath: path)))
            let inputs = servers.accounts
            try await model.engine.setArchiveServer(a: servers.archive)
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
            let trip = threads.first { $0.subject.contains("Normandie") }?.id
            switch env["GODWIT_SCREEN"] ?? "inbox" {
            case "sidebar": router.compactColumn = .sidebar
            case "thread": router.thread = trip
            case "bill": router.thread = threads.first { $0.subject.contains("facture") }?.id
            case "reply":
                router.thread = trip
                try await Task.sleep(for: .seconds(2))
                router.reply(.reply)
            case "compose": router.sheet = .compose(.new())
            case "settings": router.sheet = .settings(account: nil)
            case "masked": router.mailbox = .masked
            case "snoozed": router.mailbox = .snoozed
            case "search": router.searching = true
            default: break
            }
            try await Task.sleep(for: .seconds(3))
            say("ready threads=\(threads.count) accounts=\(model.accounts.count)")
        } catch { say("failed: \(error)") }
    }

    private static func say(_ what: String) {
        print("GODWIT demo \(what)")
        fflush(stdout)
    }
}
#endif
