import AuthenticationServices
import GodwitKit
import UIKit

/// A provider's sign-in page over the app. The engine waits for the answer on a
/// loopback port of this device; the app stays in front meanwhile, so iOS does
/// not suspend it, and the page is closed once the engine has what it needs.
@MainActor
final class BrowserSignIn: NSObject, ASWebAuthenticationPresentationContextProviding {
    struct Done { var flow: String; var email: String }
    struct NoWindow: LocalizedError { var errorDescription: String? { "La page de connexion n'a pas pu s'ouvrir. Réessayez." } }

    private let window: ASPresentationAnchor

    init?(_: Void = ()) {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        guard let window = scenes.compactMap(\.keyWindow).first else { return nil }
        self.window = window
    }

    /// The caller gives the flow to AddAccount or Reauthorize within ten minutes.
    /// `publicClient` signs in when this build has no client for the provider.
    static func run(_ engine: Engine, provider: String, email: String, client: Core.OAuthClient = .init(), publicClient: Core.PublicClient? = nil) async throws -> Done {
        guard let page = BrowserSignIn() else { throw NoWindow() }
        var flow: String, address: String
        do {
            (flow, address) = try await engine.beginOAuth(providerID: provider, loginHint: email, client: client)
        } catch let error as EngineError where error.is(ErrorCode.oauthNotConfigured) && publicClient != nil {
            var own = Core.OAuthClient()
            (own.id, own.secret) = (publicClient!.id, publicClient!.secret)
            (flow, address) = try await engine.beginOAuth(providerID: provider, loginHint: email, client: own)
        }
        do {
            return Done(flow: flow, email: try await page.show(address, flow: flow, engine: engine))
        } catch {
            try? await engine.cancelOAuth(flowID: flow)
            throw error
        }
    }

    private func show(_ address: String, flow: String, engine: Engine) async throws -> String {
        guard let url = URL(string: address), url.scheme == "https" else { throw NoWindow() }
        let answer = Task { try await engine.awaitOAuth(flowID: flow) }
        // Nothing comes back by this scheme: the engine's own page ends the sign-in.
        // iOS calls this when the user closes the page, on a thread of its choice.
        let session = ASWebAuthenticationSession(url: url, callback: .customScheme("godwit")) { @Sendable _, _ in answer.cancel() }
        session.presentationContextProvider = self
        guard session.start() else { answer.cancel(); throw NoWindow() }
        // A provider's own app may take over for a moment.
        let app = UIApplication.shared
        var time = UIBackgroundTaskIdentifier.invalid
        time = app.beginBackgroundTask { app.endBackgroundTask(time); time = .invalid }
        defer { session.cancel(); if time != .invalid { app.endBackgroundTask(time) } }
        return try await withTaskCancellationHandler { try await answer.value } onCancel: { answer.cancel() }
    }

    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor { window }
}
