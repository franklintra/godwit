import GodwitKit
import SwiftUI

/// An account typed in by hand: its address, then how it signs in.
@MainActor @Observable
final class AddAccountFlow {
    enum Busy { case detecting, browser, adding }

    var email = ""
    var name = ""
    var secret = ""
    var username = ""
    var receiving = Core.Server()
    var sending = Core.Server()
    var sendUsername = ""
    var sendSecret = ""
    /// The phone keeps recent mail only; older mail loads as a list scrolls.
    var range = Core.SyncRange.months(KeptMail.standard)
    var showsServers = false

    private(set) var provider = AddAccountFlow.other
    private(set) var providers: [Core.Provider] = []
    private(set) var busy: Busy?
    /// The servers are only a guess from the address.
    private(set) var isGuess = false
    private(set) var report: Core.CheckReport?
    var error = ""

    /// A finished sign-in in the browser. A failed check leaves it usable.
    @ObservationIgnored private var flow = ""
    @ObservationIgnored private var work: Task<Void, Never>?

    static let ranges: [Core.SyncRange] = [.months(1), .months(3), .months(6), .months(12), .newest(2000), .init()]
    static let other: Core.Provider = { var p = Core.Provider(); p.id = "other"; p.name = "Autre messagerie"; return p }()

    var isEmailValid: Bool {
        let parts = email.trimmingCharacters(in: .whitespaces).split(separator: "@", omittingEmptySubsequences: false)
        return parts.count == 2 && !parts[0].isEmpty && parts[1].contains(".") && !parts[1].hasPrefix(".") && !parts[1].hasSuffix(".")
            && !email.trimmingCharacters(in: .whitespaces).contains(where: \.isWhitespace)
    }
    /// The provider takes no password at all.
    var needsBrowser: Bool { provider.login == "oauth" }
    /// Gmail also signs in in the browser, with a client Mozilla registered.
    var publicClient: Core.PublicClient? { needsBrowser ? nil : provider.oAuth?.public }
    var secretName: String {
        switch provider.login {
        case "app_password": "Mot de passe d'application"
        case "authorization_code": "Code d'autorisation"
        case "client_password": "Mot de passe du client"
        default: "Mot de passe"
        }
    }
    /// Only the sending server refused: the account can still receive.
    var canReceiveOnly: Bool {
        guard let steps = report?.steps, steps.count == 3 else { return false }
        return steps[0].ok && steps[1].ok && !steps[2].ok && !steps[2].skipped
    }

    func load(_ engine: Engine) async {
        // Lark is Feishu elsewhere: the address decides between them.
        if providers.isEmpty { providers = ((try? await engine.listProviders()) ?? []).filter { $0.id != "lark" } }
    }

    /// Finds the servers of the address, then goes on.
    func detect(_ engine: Engine, then next: @escaping () -> Void) {
        email = email.trimmingCharacters(in: .whitespaces)
        guard isEmailValid else { error = "Saisissez une adresse e-mail complète."; return }
        start(.detecting) { [self] in
            let (found, source) = try await engine.detectProvider(email: email)
            choose(found)
            isGuess = source == .guess
            showsServers = isGuess
            next()
        }
    }

    func choose(_ p: Core.Provider) {
        if p.id != provider.id { secret = "" }
        flow = ""
        provider = p
        report = nil; error = ""; isGuess = false
        username = p.username
        (sendUsername, sendSecret) = ("", "")
        receiving = p.server("imap") ?? .init(port: 993)
        sending = p.server("smtp") ?? .init(port: 465)
        showsServers = !needsBrowser && receiving.host.isEmpty
    }

    func signIn(_ engine: Engine, added: @escaping () -> Void) {
        start(.browser) { [self] in
            let done = try await BrowserSignIn.run(engine, provider: provider.id, email: email, publicClient: publicClient)
            (flow, email) = (done.flow, done.email)
            busy = .adding
            try await add(engine, receiveOnly: false)
            added()
        }
    }

    func add(_ engine: Engine, receiveOnly: Bool = false, added: @escaping () -> Void) {
        start(.adding) { [self] in
            if !receiveOnly { flow = "" } // the password's button; a retry after the browser keeps its sign-in
            try await add(engine, receiveOnly: receiveOnly)
            added()
        }
    }

    func stop() { work?.cancel(); work = nil; busy = nil }

    /// AddAccount checks both servers first, and says which step failed.
    private func add(_ engine: Engine, receiveOnly: Bool) async throws {
        var input = Core.AccountInput()
        input.email = email
        input.name = name.trimmingCharacters(in: .whitespaces)
        input.username = username.trimmingCharacters(in: .whitespaces)
        input.provider = provider.id
        input.sync = range
        input.receiveOnly = receiveOnly
        (input.receiving, input.sending) = (receiving.trimmed, sending.trimmed)
        if flow.isEmpty {
            input.password = provider.login == "password" ? secret : secret.filter { !$0.isWhitespace } // providers show theirs in groups
            input.sendUsername = sendUsername.trimmingCharacters(in: .whitespaces)
            input.sendPassword = sendSecret
        } else {
            input.oAuthFlowID = flow
            if var graph = provider.server("graph") { // Outlook: its IMAP refuses sessions now and then
                graph.protocol = "graph"
                (input.receiving, input.sending) = (graph, graph)
            }
        }
        _ = try await engine.addAccount(in: input)
        (secret, sendSecret, flow) = ("", "", "")
    }

    private func start(_ what: Busy, _ body: @escaping () async throws -> Void) {
        guard busy == nil else { return }
        (busy, error, report) = (what, "", nil)
        work = Task {
            do { try await body() } catch {
                if !Task.isCancelled {
                    report = EngineMessage.checkReport(error)
                    self.error = report == nil ? EngineMessage.text(error) : ""
                    let failed = report?.steps.first { !$0.ok && !$0.skipped }
                    if let failed, failed.kind != .failureAuth, !needsBrowser { showsServers = true }
                }
            }
            if !Task.isCancelled { busy = nil }
        }
    }
}

extension Core.Provider {
    /// How its mail signs in: "password", "app_password", "oauth"…
    var login: String {
        let imap = entries.first { $0.protocol == "imap" }
        return (imap ?? entries.first { $0.protocol == "graph" })?.login ?? "password"
    }

    func server(_ name: String) -> Core.Server? {
        entries.first { $0.protocol == name }.map { .init(host: $0.host, port: $0.port, security: $0.security) }
    }
}

extension Core.Server {
    init(host: String = "", port: Int, security: Core.Security = .tls) {
        self.init()
        (self.host, self.port, self.security) = (host, port, security)
    }

    var trimmed: Core.Server { var s = self; s.host = host.trimmingCharacters(in: .whitespaces); return s }
}

extension Core.SyncRange {
    static func months(_ n: Int) -> Self { var r = Self(); r.months = n; return r }
    static func newest(_ n: Int) -> Self { var r = Self(); r.limit = n; return r }

    var title: String {
        if limit > 0 { return "\(limit.formatted()) plus récents par dossier" }
        return switch months { case 0: "Tout"; case 1: "Le dernier mois"; case 12: "La dernière année"; default: "Les \(months) derniers mois" }
    }
}
