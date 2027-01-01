import CoreImage.CIFilterBuiltins
import GodwitKit
import LocalAuthentication
import SwiftUI

/// The set-up of another device from this one: the code, then the device that
/// scanned it, which gets nothing before the user allows it here.
@MainActor @Observable
final class SharingFlow {
    private(set) var offer: Core.DeviceTransfer?
    private(set) var code: UIImage?
    private(set) var state = Core.DeviceTransferState()
    private(set) var failure: String?
    /// Why the user's answer did not go through, "" for nothing.
    var trouble = ""
    @ObservationIgnored private var reads = 0
    /// The user's answer is on its way.
    private(set) var answers = false

    func start(_ model: AppModel) async {
        (offer, code, state, failure, answers) = (nil, nil, .init(), nil, false)
        do {
            let offer = try await model.engine.startDeviceTransfer(deviceName: UIDevice.current.name)
            guard let code = Self.picture(offer.url) else { throw EngineError(message: "no picture") }
            state = try await model.engine.deviceTransferStatus()
            (self.offer, self.code) = (offer, code)
        } catch let error as EngineError where error.is(ErrorCode.deviceTransferNetwork) {
            failure = "Connectez cet \(PairingUI.device) au Wi-Fi ou à Tailscale, puis réessayez."
        } catch {
            if !Task.isCancelled { failure = "Le code n'a pas pu être créé. Réessayez." }
        }
    }

    func follow(_ model: AppModel) async {
        guard offer != nil else { return }
        reads += 1
        let read = reads
        // An older answer that comes late is not shown.
        guard let now = try? await model.engine.deviceTransferStatus(), read == reads, offer != nil else { return }
        state = now
    }

    /// Face ID, Touch ID or the device's code first: an unlocked phone in
    /// other hands is not enough to take every password.
    func allow(_ model: AppModel) async {
        let check = state.check
        answers = true
        if await Self.isOwner("Envoyer vos comptes et leurs mots de passe à un autre appareil") {
            do { try await model.engine.approveDeviceTransfer(check: check) }
            // That device went away meanwhile: the code is over, and the page says so.
            catch let error as EngineError where error.is(ErrorCode.deviceTransferCode) {}
            catch { trouble = EngineMessage.text(error) }
        }
        await follow(model)
        answers = false
    }

    func refuse(_ model: AppModel) async {
        answers = true
        do { try await model.engine.refuseDeviceTransfer() } catch { trouble = EngineMessage.text(error) }
        await follow(model)
        answers = false
    }

    func stop(_ model: AppModel) {
        (offer, code) = (nil, nil)
        Task { try? await model.engine.stopDeviceTransfer() }
    }

    static func isOwner(_ reason: String) async -> Bool {
        let context = LAContext()
        do { return try await context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) }
        catch { return (error as? LAError)?.code == .passcodeNotSet } // nothing to check
    }

    private static func picture(_ text: String) -> UIImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(text.utf8)
        filter.correctionLevel = "L"
        guard let image = filter.outputImage, let picture = CIContext().createCGImage(image, from: image.extent) else { return nil }
        return UIImage(cgImage: picture)
    }
}

struct SharingView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @State private var flow = SharingFlow()
    @State private var attempt = 0

    var body: some View {
        NavigationStack {
            content
                .navigationTitle("Autre appareil").navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    if flow.state.phase != "taken" {
                        ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } }
                    }
                }
        }
        .interactiveDismissDisabled(["asking", "sending"].contains(flow.state.phase))
        .task(id: attempt) { await flow.start(model) }
        .task(id: model.transfers) { await flow.follow(model) }
        // iOS suspends the engine behind another app, and nobody could reach it.
        .onChange(of: phase) { _, now in if now == .background, flow.state.phase != "taken" { dismiss() } }
        .failureAlert($flow.trouble)
        .onAppear { UIApplication.shared.isIdleTimerDisabled = true }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            flow.stop(model)
        }
        #if DEBUG
        .onChange(of: flow.offer?.url) { _, url in Demo.code = url }
        #endif
    }

    private var who: String { flow.state.device.isEmpty ? flow.state.address : flow.state.device }

    @ViewBuilder private var content: some View {
        if let failure = flow.failure {
            PairingPage(icon: "wifi.exclamationmark", title: "Pas de code", text: failure) { PairingButton(title: "Réessayer") { attempt += 1 } }
        } else if let offer = flow.offer, let code = flow.code {
            switch flow.state.phase {
            case "waiting": waiting(offer, code)
            case "asking": asking
            case "sending": wait("Envoi de vos comptes…")
            case "taken": taken
            default: over
            }
        } else { wait("Création du code…") }
    }

    private func wait(_ text: String) -> some View {
        VStack(spacing: 16) {
            ProgressView().controlSize(.large)
            Text(text).foregroundStyle(.secondary)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func waiting(_ offer: Core.DeviceTransfer, _ code: UIImage) -> some View {
        List {
            Section {
                VStack(spacing: 16) {
                    // Black on white in either appearance: a camera wants a light border.
                    Image(uiImage: code).interpolation(.none).resizable().scaledToFit().padding(16)
                        .frame(maxWidth: 300).background(.white, in: .rect(cornerRadius: 24))
                        .accessibilityLabel("Code QR qui configure un autre appareil")
                    Text("Ouvrez Godwit sur l'autre iPhone ou iPad, et scannez ce code. Les deux appareils doivent être sur le même réseau.")
                        .foregroundStyle(.secondary)
                    Text("Expire dans \(Text(timerInterval: Date.now...max(.now, offer.expiresAt.date), countsDown: true).monospacedDigit())")
                        .font(.footnote).foregroundStyle(.secondary)
                }
                .multilineTextAlignment(.center).frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)
            }
            Section {
                ForEach(offer.accounts, id: \.accountID) { account in
                    HStack(spacing: 12) {
                        AccountMark(name: account.name, email: account.email, host: account.host)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: account.email)
                            if !account.problem.isEmpty {
                                Text(account.problem == "credentials" ? "Non envoyé : reconnectez ce compte ici d'abord." : "Non envoyé : seul cet appareil peut le joindre.")
                                    .font(.footnote).foregroundStyle(.orange)
                            }
                        }
                    }
                    .accessibilityElement(children: .combine)
                }
            } header: { Text("Ce qui est envoyé") } footer: {
                Text("Les mots de passe, les signatures, les étiquettes et les vues partent aussi. L'autre appareil ne reçoit rien tant que vous ne l'avez pas autorisé ici.")
            }
            if GodwitAccount.shared.state.on || !offer.syncProblem.isEmpty {
                Section("Compte Godwit") {
                    if offer.syncProblem.isEmpty { Text("L'autre appareil rejoindra aussi votre compte.") } else {
                        Label { Text("Votre compte ne répond pas. Ce code n'y ajoutera pas l'autre appareil.") } icon: {
                            Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                        }
                    }
                }
            }
        }
    }

    private var asking: some View {
        ScrollView {
            VStack(spacing: 20) {
                Image(systemName: "lock.iphone").font(.system(size: 56)).foregroundStyle(.tint).accessibilityHidden(true)
                Text("« \(who) » demande vos comptes").font(.title2.bold())
                CheckNumber(digits: flow.state.check)
                Text("Comparez ce numéro avec celui de l'autre appareil. N'autorisez que s'ils sont identiques.").foregroundStyle(.secondary)
                if who != flow.state.address { Text(verbatim: flow.state.address).font(.footnote.monospaced()).foregroundStyle(.secondary) }
            }
            .multilineTextAlignment(.center)
            .frame(maxWidth: 440).frame(maxWidth: .infinity).padding(.horizontal, 32).padding(.vertical, 24)
        }
        .defaultScrollAnchor(.center, for: .alignment).scrollBounceBehavior(.basedOnSize)
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 12) {
                PairingButton(title: "Autoriser", busy: flow.answers) { Task { await flow.allow(model) } }
                Button("Refuser", role: .destructive) { Task { await flow.refuse(model) } }.frame(minHeight: 44).disabled(flow.answers)
            }
            .frame(maxWidth: 440).padding(.horizontal, 24).padding(.bottom, 16)
        }
        .sensoryFeedback(.warning, trigger: flow.state.check, condition: { _, now in !now.isEmpty })
    }

    @ViewBuilder private var taken: some View {
        if flow.state.confirmed {
            PairingPage(icon: "checkmark.circle", title: "C'est envoyé", text: "« \(who) » a reçu vos comptes. Terminez la configuration sur cet appareil.") {
                PairingButton(title: "Terminé") { dismiss() }
            }
        } else {
            PairingPage(icon: "exclamationmark.triangle", title: "Pas de confirmation",
                        text: "« \(who) » a pris vos comptes, mais n'a pas confirmé. Si la configuration continue là-bas, tout va bien. Sinon, affichez un nouveau code.") {
                PairingButton(title: "Terminé") { dismiss() }
                Button("Nouveau code") { attempt += 1 }.frame(minHeight: 44)
            }
        }
    }

    private var over: some View {
        PairingPage(icon: "qrcode", title: "Ce code ne marche plus", text: why) { PairingButton(title: "Nouveau code") { attempt += 1 } }
    }

    private var why: String {
        switch flow.state.error {
        case "refused": "Vous avez refusé « \(who) ». Rien n'a été envoyé."
        case "gone": "« \(who) » s'est déconnecté avant la fin et n'a rien reçu."
        case "attempts": "Trop d'appareils ont essayé de s'en servir. Rien n'a été envoyé."
        default: flow.state.phase == "expired" ? "Il a expiré. Rien n'a été envoyé." : "Rien n'a été envoyé."
        }
    }
}
