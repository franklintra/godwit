import CryptoKit
import GodwitKit
import SwiftUI
import UserNotifications

/// This device's place at the relay, the user's server that pushes new mail
/// (docs/ios.md, "Notifications"). The relay gets the push token, a key only
/// this device has, and the accounts to watch.
@MainActor @Observable
final class PushRegistration {
    static let shared = PushRegistration()
    enum State { case off, denied, on, failed(String) }
    private(set) var state: State

    /// What a registration depends on in the app: a change registers again.
    struct Wish: Equatable, Sendable {
        var isReady: Bool
        var accounts: [String]

        @MainActor init(_ model: AppModel) {
            isReady = model.state == .ready
            let muted = model.settings.notifyNewMailDisabledAccounts
            accounts = Set(model.accounts.filter { $0.kind != "local_archive" && !$0.email.isEmpty && muted[$0.id] != true }
                .map { $0.email.lowercased() }).sorted()
        }
    }

    /// The registration the relay has, to know when it is out of date and to undo it.
    private struct Registration: Codable {
        var token: String
        var relay: URL
        var digest: String
        var date: Date
    }

    private struct Failure: LocalizedError {
        var errorDescription: String?
        init(_ text: String) { errorDescription = text }
    }

    @ObservationIgnored private var token: String?
    @ObservationIgnored private var waiting: [CheckedContinuation<String, any Error>] = []
    @ObservationIgnored private var last: Task<Void, Never>?
    private let defaults = UserDefaults.standard
    private static let http: URLSession = {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.timeoutIntervalForRequest = 15
        return URLSession(configuration: configuration)
    }()

    private init() {
        let defaults = UserDefaults.standard
        state = defaults.bool(forKey: "push.wanted") && defaults.data(forKey: "push.registration") != nil ? .on : .off
    }

    private var isWanted: Bool {
        get { defaults.bool(forKey: "push.wanted") }
        set { defaults.set(newValue, forKey: "push.wanted") }
    }

    private var saved: Registration? {
        get { defaults.data(forKey: "push.registration").flatMap { try? JSONDecoder().decode(Registration.self, from: $0) } }
        set { defaults.set(newValue.flatMap { try? JSONEncoder().encode($0) }, forKey: "push.registration") }
    }

    /// Asks the user the first time, then registers. `state` says how it went.
    func enable(model: AppModel) async {
        isWanted = true
        do {
            guard try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge, .sound]) else {
                state = .denied
                return
            }
        } catch {
            state = .failed("iOS n'a pas pu demander l'autorisation. Réessayez.")
            return
        }
        await refresh(model: model)
    }

    /// Apple stops at once; the relay is told now, or when it can be reached.
    func disable(model: AppModel) async {
        isWanted = false
        UIApplication.shared.unregisterForRemoteNotifications()
        token = nil
        state = .off
        await refresh(model: model)
    }

    /// Brings the relay up to date, if something changed since the last time.
    func refresh(model: AppModel) async {
        // One after the other, so that the last wish wins.
        let task = Task { [last] in
            await last?.value
            await update(model)
        }
        last = task
        await task.value
    }

    private func update(_ model: AppModel) async {
        await model.start()
        guard model.state == .ready else { return }
        guard isWanted else {
            if let saved { try? await forget(saved, model) }
            return
        }
        switch await Self.authorization() {
        case .notDetermined: state = .off; return
        case .denied: state = .denied; return
        default: break
        }
        do {
            try await register(model)
            if isWanted { state = .on }
        } catch {
            if isWanted { state = .failed(Self.explain(error)) }
        }
    }

    private nonisolated static func authorization() async -> UNAuthorizationStatus {
        await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
    }

    // MARK: The relay

    private struct Body: Encodable {
        var environment: String
        var key: String
        var name: String
        var accounts: [String]
    }

    private func register(_ model: AppModel) async throws {
        let relay = try await relay(model)
        let token = try await currentToken()
        let body = Body(
            environment: Bundle.main.object(forInfoDictionaryKey: "GodwitAPNsEnvironment") as? String ?? "development",
            key: try deviceKey().base64EncodedString(), name: UIDevice.current.name, accounts: Wish(model).accounts)
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        let data = try encoder.encode(body)
        let digest = SHA256.hash(data: data + Data((token + relay.url.absoluteString + relay.key).utf8)).map { String(format: "%02x", $0) }.joined()
        let old = saved
        // Once a day all the same: the relay may have lost its list.
        if let old, old.digest == digest, old.date > .now - 24 * 3600 { return }
        try await call("PUT", token, relay, data)
        saved = Registration(token: token, relay: relay.url, digest: digest, date: .now)
        if let old, old.token != token, old.relay == relay.url { try? await call("DELETE", old.token, relay) }
    }

    private func forget(_ registration: Registration, _ model: AppModel) async throws {
        guard let relay = try? await relay(model), relay.url == registration.relay else { saved = nil; return }
        try await call("DELETE", registration.token, relay)
        saved = nil
    }

    private func relay(_ model: AppModel) async throws -> (url: URL, key: String) {
        let relay = try await model.engine.pushRelay()
        guard let url = URL(string: relay.url), url.scheme == "https", !relay.key.isEmpty else {
            throw Failure("Cet appareil ne connaît pas votre serveur de notifications. Configurez-le avec le code de votre ordinateur.")
        }
        return (url, relay.key)
    }

    private func call(_ method: String, _ token: String, _ relay: (url: URL, key: String), _ body: Data? = nil) async throws {
        var request = URLRequest(url: relay.url.appending(path: "v1/devices/\(token)"))
        request.httpMethod = method
        request.httpBody = body
        request.setValue("Bearer \(relay.key)", forHTTPHeaderField: "Authorization")
        if body != nil { request.setValue("application/json", forHTTPHeaderField: "Content-Type") }
        let (_, answer) = try await Self.http.data(for: request)
        switch (answer as? HTTPURLResponse)?.statusCode ?? 0 {
        case 200..<300: return
        case 401, 403: throw Failure("Votre serveur de notifications a refusé cet appareil. Configurez-le à nouveau avec le code de votre ordinateur.")
        case let code: throw Failure("Votre serveur de notifications a répondu par une erreur (\(code)). Réessayez plus tard.")
        }
    }

    private static func explain(_ error: any Error) -> String {
        switch error {
        case let failure as Failure: failure.errorDescription ?? ""
        case is URLError: "Votre serveur de notifications ne répond pas. Vérifiez la connexion et Tailscale."
        default: "Les notifications n'ont pas pu être activées. Réessayez."
        }
    }

    /// 32 random bytes, made once. The notification extension reads them in the shared store.
    private func deviceKey() throws -> Data {
        if let key: Data = SharedStore.get(.pushKey), key.count == 32 { return key }
        let key = SymmetricKey(size: .bits256).withUnsafeBytes { Data($0) }
        guard SharedStore.set(key, .pushKey), SharedStore.get(.pushKey) == key else {
            throw Failure("La clé des notifications n'a pas pu être enregistrée sur cet appareil. Déverrouillez-le, puis réessayez.")
        }
        return key
    }

    // MARK: Apple's token

    /// Apple can change it at any launch, so each launch asks for it once.
    private func currentToken() async throws -> String {
        if let token { return token }
        UIApplication.shared.registerForRemoteNotifications()
        let limit = Task {
            try await Task.sleep(for: .seconds(20))
            answer(.failure(Failure("Apple n'a pas répondu. Vérifiez la connexion, puis réessayez.")))
        }
        defer { limit.cancel() }
        return try await withCheckedThrowingContinuation { waiting.append($0) }
    }

    func took(token data: Data) {
        let new = data.map { String(format: "%02x", $0) }.joined()
        let changed = token != nil && token != new
        token = new
        answer(.success(new))
        if changed { Task { await refresh(model: .shared) } }
    }

    func refused(_ error: any Error) {
        answer(.failure(Failure("Apple a refusé d'inscrire cet appareil. Réessayez plus tard.")))
    }

    private func answer(_ result: Result<String, any Error>) {
        let all = waiting
        waiting = []
        all.forEach { $0.resume(with: result) }
    }
}
