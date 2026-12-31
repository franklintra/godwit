import GodwitKit
import SwiftUI

/// Sets this device up from another Godwit. `link` is one opened from outside the app.
struct PairingView: View {
    let link: URL?

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss
    @State private var flow = PairingFlow()
    @State private var asksForNotifications = false

    var body: some View {
        NavigationStack {
            content
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    if !flow.isApplying, !isDone {
                        ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } }
                    }
                }
        }
        .interactiveDismissDisabled(flow.isApplying)
        .task(id: link) { takeLink() }
        .onDisappear { flow.stop() }
    }

    private var isDone: Bool { if case .done = flow.step { true } else { false } }

    @ViewBuilder private var content: some View {
        switch flow.step {
        case .scan:
            CodeScanner { flow.open($0, fromOutside: false, model: model) }
        case .receiving:
            VStack(spacing: 16) {
                ProgressView().controlSize(.large)
                Text("Connexion à l'autre appareil…").foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case .preview(let preview), .applying(let preview):
            TransferPreview(preview: preview, flow: flow)
        case .done(let result):
            if asksForNotifications {
                NotificationsOffer { dismiss() }
            } else {
                TransferResult(result: result) { Task { await finish() } }
            }
        case .failed(let why):
            failure(why)
        }
    }

    private func failure(_ why: TransferFailure) -> some View {
        PairingPage(icon: why.icon, title: why.title, text: advice(why)) {
            if flow.canRetry {
                PairingButton(title: "Réessayer") { flow.receive(model) }
                Button("Scanner un autre code") { flow.scanAgain() }.frame(minHeight: 44)
            } else {
                PairingButton(title: "Scanner un autre code") { flow.scanAgain() }
            }
            if why == .unreachable {
                Button("Ouvrir les réglages de l'\(PairingUI.device)") { PairingUI.openSystemSettings() }.frame(minHeight: 44)
            }
        }
    }

    private func advice(_ why: TransferFailure) -> String {
        let device = PairingUI.device
        return switch why {
        case .unreachable:
            """
            Connectez cet \(device) au même réseau Wi-Fi que le Mac.
            Dans Réglages › Apps › Godwit, autorisez l'accès au réseau local.
            Le code ne sert que trois minutes : s'il n'est plus affiché, affichez-en un nouveau.
            """
        case .expired: "Affichez un nouveau code sur l'autre appareil, puis scannez-le."
        case .wrongCode: "Il a peut-être déjà servi. Affichez un nouveau code sur l'autre appareil, puis scannez-le."
        case .version: "Mettez Godwit à jour sur les deux appareils, puis affichez un nouveau code."
        case .other(let text): text
        }
    }

    private func takeLink() {
        guard let link else { return }
        // The router forgets the key at once; the sheet stays, as its id is the same.
        router.sheet = .pairing(link: nil)
        guard let setup = SetupLink(link.absoluteString) else { flow.refuse(); return }
        flow.open(setup, fromOutside: true, model: model)
    }

    /// Notifications need the user's relay: without one there is nothing to offer.
    private func finish() async {
        if await NotificationsOffer.isUseful(model) { asksForNotifications = true } else { dismiss() }
    }
}

/// What the other device offers. Nothing is added before the button.
private struct TransferPreview: View {
    let preview: Core.DeviceTransferPreview
    @Bindable var flow: PairingFlow
    @Environment(AppModel.self) private var model

    var body: some View {
        List {
            Section {
                VStack(spacing: 8) {
                    Image(systemName: "laptopcomputer.and.iphone").font(.system(size: 44)).foregroundStyle(.tint).accessibilityHidden(true)
                    Text(verbatim: preview.from.isEmpty ? "Appareil sans nom" : preview.from).font(.title2.bold())
                    Text("propose de configurer cet \(PairingUI.device).").foregroundStyle(.secondary)
                }
                .multilineTextAlignment(.center).frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)
            }
            if flow.fromOutside {
                Section {
                    Label {
                        Text("Ce code vient d'une autre app ou d'une page web. Continuez seulement si vous reconnaissez cet appareil et ces comptes.")
                    } icon: {
                        Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                    }
                }
            }
            Section("Comptes") {
                if preview.accounts.isEmpty { Text("Aucun compte").foregroundStyle(.secondary) }
                ForEach(preview.accounts, id: \.email) { account in
                    TransferAccountRow(account: account, chosen: flow.chosen.contains(account.email)) {
                        if !flow.chosen.insert(account.email).inserted { flow.chosen.remove(account.email) }
                    }
                }
            }
            if !extras.isEmpty {
                Section("Avec les comptes") {
                    ForEach(extras, id: \.text) { Label($0.text, systemImage: $0.icon) }
                }
            }
        }
        .disabled(flow.isApplying)
        .navigationTitle("Configuration")
        .safeAreaInset(edge: .bottom) {
            PairingButton(title: action, busy: flow.isApplying) { flow.apply(model) }
                .frame(maxWidth: 440).padding(.horizontal, 24).padding(.bottom, 16)
        }
    }

    private var action: String {
        flow.chosen.isEmpty ? "Reprendre les réglages" : "Ajouter \(PairingUI.count(flow.chosen.count, "compte"))"
    }

    private var extras: [(icon: String, text: String)] {
        var out: [(icon: String, text: String)] = []
        if preview.signatures > 0 { out.append(("signature", PairingUI.count(preview.signatures, "signature"))) }
        if preview.views > 0 { out.append(("rectangle.stack", PairingUI.count(preview.views, "vue"))) }
        if preview.labels > 0 { out.append(("tag", PairingUI.count(preview.labels, "étiquette"))) }
        if preview.simpleLogin { out.append(("theatermasks", "Adresses masquées de SimpleLogin")) }
        if preview.push { out.append(("bell.badge", "Notifications")) }
        return out
    }
}

private struct TransferAccountRow: View {
    let account: Core.DeviceTransferAccount
    let chosen: Bool
    let toggle: () -> Void

    var body: some View {
        Button(action: toggle) {
            HStack(spacing: 12) {
                AccountMark(name: account.name, email: account.email)
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: account.email).foregroundStyle(.primary)
                    if let note { Text(note).font(.footnote).foregroundStyle(account.problem.isEmpty ? Color.secondary : .orange) }
                }
                Spacer(minLength: 0)
                if account.canBeAdded {
                    Image(systemName: chosen ? "checkmark.circle.fill" : "circle").font(.title3)
                        .foregroundStyle(chosen ? AnyShapeStyle(.tint) : AnyShapeStyle(.tertiary))
                }
            }
            .frame(minHeight: 44).contentShape(.rect)
        }
        .buttonStyle(.plain)
        .disabled(!account.canBeAdded)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(chosen ? .isSelected : [])
    }

    private var note: String? {
        if account.exists { return "Déjà sur cet \(PairingUI.device)" }
        return switch account.problem {
        case "": nil
        case "loopback": "Ce compte passe par un programme du Mac. Dans Godwit sur le Mac, indiquez l'adresse que vos autres appareils doivent utiliser, puis affichez un nouveau code."
        case "credentials": "Le Mac ne peut pas lire son mot de passe. Reconnectez ce compte sur le Mac, ou ajoutez-le ici à la main."
        default: "Ce compte ne peut pas être ajouté depuis le Mac. Ajoutez-le ici à la main."
        }
    }
}

private struct TransferResult: View {
    let result: Core.DeviceTransferResult
    let done: () -> Void

    var body: some View {
        List {
            Section {
                VStack(spacing: 8) {
                    Image(systemName: result.failed.isEmpty ? "checkmark.circle.fill" : "exclamationmark.circle.fill")
                        .font(.system(size: 44)).foregroundStyle(result.failed.isEmpty ? .green : .orange).accessibilityHidden(true)
                    Text(result.failed.isEmpty ? "Votre \(PairingUI.device) est prêt" : "Certains comptes manquent").font(.title2.bold())
                    if !result.added.isEmpty { Text("Le courrier récent arrive.").foregroundStyle(.secondary) }
                }
                .multilineTextAlignment(.center).frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)
            }
            Section {
                ForEach(result.added, id: \.id) { row($0.email, "Ajouté", "checkmark.circle.fill", .green) }
                ForEach(result.skipped, id: \.self) { row($0, "Déjà sur cet \(PairingUI.device)", "checkmark.circle", .secondary) }
                ForEach(result.failed, id: \.email) { row($0.email, EngineMessage.plain($0.error), "xmark.circle.fill", .red) }
            } footer: {
                if !result.failed.isEmpty { Text("Vous pouvez ajouter ces comptes à la main dans Réglages › Comptes.") }
            }
        }
        .navigationTitle("Configuration")
        .safeAreaInset(edge: .bottom) {
            PairingButton(title: "Continuer", action: done).frame(maxWidth: 440).padding(.horizontal, 24).padding(.bottom, 16)
        }
    }

    private func row(_ email: String, _ text: String, _ icon: String, _ colour: Color) -> some View {
        Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: email)
                Text(verbatim: text).font(.footnote).foregroundStyle(.secondary)
            }
        } icon: { Image(systemName: icon).foregroundStyle(colour) }
        .accessibilityElement(children: .combine)
    }
}
