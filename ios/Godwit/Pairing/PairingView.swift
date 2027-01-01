import GodwitKit
import SwiftUI

/// Sets this device up from another Godwit, by the code scanned or pasted here.
/// `link` is one opened from outside the app: refused.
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
        .task(id: model.transfers) { await flow.follow(model) }
        #if DEBUG
        .onAppear { Demo.scan = { flow.open($0, model: model) } }
        #endif
        // The other device's user may take two minutes: this one must not lock meanwhile.
        .onChange(of: flow.isReceiving) { _, now in UIApplication.shared.isIdleTimerDisabled = now }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            flow.stop()
        }
    }

    private var isDone: Bool { if case .done = flow.step { true } else { false } }

    @ViewBuilder private var content: some View {
        switch flow.step {
        case .scan where link != nil: Color.clear // about to be refused: no camera for it
        case .scan:
            CodeScanner { flow.open($0, model: model) }
        case .receiving where !flow.check.isEmpty:
            VStack(spacing: 20) {
                Text("Autorisez cet \(PairingUI.device) sur l'autre appareil").font(.title2.bold())
                CheckNumber(digits: flow.check)
                Text("L'autre appareil doit afficher le même numéro. S'il est différent, refusez.").foregroundStyle(.secondary)
                ProgressView().padding(.top, 8)
            }
            .multilineTextAlignment(.center).frame(maxWidth: 440).padding(32)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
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
                PairingButton(title: why == .fromOutside ? "Scanner le code" : "Scanner un autre code") { flow.scanAgain() }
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
            Connectez cet \(device) au même réseau Wi-Fi que l'autre appareil.
            Dans Réglages › Apps › Godwit, autorisez l'accès au réseau local.
            Le code ne sert que trois minutes : s'il n'est plus affiché, affichez-en un nouveau.
            """
        case .fromOutside: "Pour votre sécurité, Godwit n'ouvre pas un code venu d'une autre app ou d'une page web. Affichez le code sur votre autre appareil, puis scannez-le ici."
        case .wrongCode: "Il a peut-être expiré, ou déjà servi. Affichez un nouveau code sur l'autre appareil, puis scannez-le."
        case .refused: "Rien n'a été envoyé. Pour réessayer, affichez-y un nouveau code, puis autorisez cet \(device)."
        case .version: "Mettez Godwit à jour sur les deux appareils, puis affichez un nouveau code."
        case .other(let text): text
        }
    }

    private func takeLink() {
        guard link != nil else { return }
        // The router forgets the key at once; the sheet stays, as its id is the same.
        router.sheet = .pairing(link: nil)
        flow.refuse()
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
                    Image(systemName: "macbook.and.iphone").font(.system(size: 44)).foregroundStyle(.tint).accessibilityHidden(true)
                    Text(verbatim: preview.from.isEmpty ? "Appareil sans nom" : preview.from).font(.title2.bold())
                    Text("propose de configurer cet \(PairingUI.device).").foregroundStyle(.secondary)
                }
                .multilineTextAlignment(.center).frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)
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
            if !servers.isEmpty {
                Section {
                    ForEach(servers, id: \.name) { ServerRow(name: $0.name, host: $0.host, note: $0.note) }
                } header: { Text("Autres serveurs") } footer: { Text("Cet \(PairingUI.device) les utilisera dès que vous aurez accepté. Continuez seulement si vous les reconnaissez.") }
            }
            if !preview.lowered.isEmpty {
                Section("Protection réduite") {
                    ForEach(preview.lowered, id: \.self) { setting in
                        Label { Text(weaker(setting)) } icon: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange) }
                    }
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
        if preview.witInstructions { out.append(("text.quote", "Vos instructions pour Wit")) }
        if preview.witSkills > 0 { out.append(("sparkles", PairingUI.count(preview.witSkills, "compétence") + " de Wit")) }
        return out
    }

    private var servers: [(name: String, host: String, note: String)] {
        var out: [(name: String, host: String, note: String)] = []
        if !preview.proxyHost.isEmpty { out.append(("Proxy", preview.proxyHost, "Toutes les connexions passeront par ce serveur.")) }
        if !preview.simpleLoginHost.isEmpty { out.append(("Adresses masquées", preview.simpleLoginHost, "")) }
        if !preview.pushHost.isEmpty { out.append(("Notifications", preview.pushHost, replacing(preview.pushReplaces, by: preview.pushHost))) }
        if !preview.syncHost.isEmpty { out.append(("Compte Godwit", preview.syncHost, joining)) }
        if !preview.archiveHost.isEmpty { out.append(("Archive", preview.archiveHost, replacing(preview.archiveReplaces, by: preview.archiveHost))) }
        if !preview.witHost.isEmpty { out.append(("Wit", preview.witHost, ["Reçoit vos questions et les mails qu'elles concernent, seulement à votre demande.", replacing(preview.witReplaces, by: preview.witHost)].filter { !$0.isEmpty }.joined(separator: " "))) }
        return out
    }

    private var joining: String {
        let device = PairingUI.device
        return switch preview.syncReplaces {
        case "": "Brouillons, étiquettes et réglages seront les mêmes que sur vos autres appareils."
        case preview.syncHost: "Cet \(device) y est déjà. Il le rejoindra à nouveau."
        default: "Cet \(device) quittera le compte de \(preview.syncReplaces)."
        }
    }

    /// What becomes of the server of that kind that this device has.
    private func replacing(_ old: String, by new: String) -> String {
        switch old {
        case "": ""
        case new: "La clé enregistrée sera remplacée."
        default: "Remplace \(old)."
        }
    }

    private func weaker(_ setting: String) -> String {
        switch setting {
        case "SecurityWarnings": "Godwit n'avertira plus des expéditeurs suspects."
        case "RemoteImages": "Les images des messages se chargeront plus souvent sans demander."
        case "Masking": "Wit cachera moins de données personnelles à son modèle."
        case "AIDelete": "Wit pourra supprimer des mails plus facilement."
        default: "Un réglage de sécurité sera moins strict."
        }
    }
}

/// A server this device would use, by its address.
private struct ServerRow: View {
    let name: String
    let host: String
    let note: String

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(name)
            Text(verbatim: host).font(.footnote.monospaced()).foregroundStyle(.secondary)
            if !note.isEmpty { Text(verbatim: note).font(.footnote).foregroundStyle(.secondary) }
        }
        .accessibilityElement(children: .combine)
    }
}

private struct TransferAccountRow: View {
    let account: Core.DeviceTransferAccount
    let chosen: Bool
    let toggle: () -> Void

    var body: some View {
        Button(action: toggle) {
            HStack(spacing: 12) {
                AccountMark(name: account.name, email: account.email, host: account.host)
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: account.email).foregroundStyle(.primary)
                    if account.canBeAdded { Text(verbatim: hosts).font(.footnote).foregroundStyle(.secondary) }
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

    /// Where its mail comes from, then where it is sent from.
    private var hosts: String { account.sendHost.isEmpty ? account.host : "\(account.host), \(account.sendHost)" }

    private var note: String? {
        if account.exists { return "Déjà sur cet \(PairingUI.device)" }
        return switch account.problem {
        case "": nil
        case "loopback": "Ce compte passe par un programme de l'ordinateur. Dans Godwit sur le Mac, indiquez l'adresse que vos autres appareils doivent utiliser, puis affichez un nouveau code."
        case "credentials": "L'autre appareil ne peut pas lire son mot de passe. Reconnectez-y ce compte, ou ajoutez-le ici à la main."
        default: "Ce compte ne peut pas être ajouté depuis l'autre appareil. Ajoutez-le ici à la main."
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
                ForEach(result.failed, id: \.email) { row($0.email, $0.reason, "xmark.circle.fill", .red) }
                if result.syncJoined { row("Compte Godwit", "Rejoint", "checkmark.circle.fill", .green) }
                if !result.syncProblem.isEmpty { row("Compte Godwit", syncProblem, "exclamationmark.circle.fill", .orange) }
            } footer: {
                if !result.failed.isEmpty { Text("Vous pouvez ajouter ces comptes à la main dans Réglages › Comptes.") }
            }
        }
        .navigationTitle("Configuration")
        .safeAreaInset(edge: .bottom) {
            PairingButton(title: "Continuer", action: done).frame(maxWidth: 440).padding(.horizontal, 24).padding(.bottom, 16)
        }
    }

    /// The engine tries a server that it cannot reach again while the code is good.
    private var syncProblem: String {
        result.syncProblem == "unreachable" ? "Le serveur ne répond pas. Activez Tailscale : Godwit réessaie pendant 15 minutes."
            : "Cet \(PairingUI.device) n'a pas pu le rejoindre. Affichez un nouveau code, puis recommencez."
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
