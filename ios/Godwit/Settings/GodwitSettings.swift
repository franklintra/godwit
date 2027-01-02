import GodwitKit
import SwiftUI

/// The Godwit account (ADR 0078): how it goes, the user's devices, and the ways in and out.
struct GodwitSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @State private var devices: [Core.SyncDevice] = []
    @State private var busy = false
    @State private var leaving = false
    @State private var removing: Core.SyncDevice?
    @State private var failure = ""
    private var account: GodwitAccount { .shared }

    var body: some View {
        Form {
            if !account.isLoaded { Section { ProgressView() } } else if account.state.on { member } else { JoinForm(failure: $failure) }
        }
        // No event says when the server last answered.
        .task {
            while !Task.isCancelled {
                await account.readState()
                try? await Task.sleep(for: .seconds(15))
            }
        }
        .task(id: [account.changes, account.state.on ? 1 : 0]) { await readDevices() }
        .failureAlert($failure)
        .confirmationDialog("Quitter le compte Godwit ?", isPresented: $leaving, titleVisibility: .visible) {
            Button("Quitter le compte", role: .destructive) { run { try await model.engine.leaveSyncAccount() } }
        } message: { Text("Cet \(PairingUI.device) garde tout ce qu'il a, mais ne suit plus vos autres appareils.") }
        .removesDevice($removing, failure: $failure)
    }

    @ViewBuilder private var member: some View {
        Section {
            TimelineView(.periodic(from: .now, by: 20)) { time in AccountState(words: .init(account.state, now: time.date)) }
            Button { run { try await model.engine.syncAccountNow() } } label: {
                HStack {
                    Text("Synchroniser maintenant")
                    if busy { Spacer(); ProgressView() }
                }
            }
            .disabled(busy)
        } footer: {
            Text("Vos brouillons, signatures, étiquettes, vues et réglages sont les mêmes sur tous vos appareils. Ils passent par votre serveur, chiffrés. Vos mots de passe n'y vont jamais.")
        }
        if !account.state.toConnect.isEmpty {
            Section {
                ForEach(account.state.toConnect, id: \.email) { ToConnectRow(account: $0) }
            } header: { Text("À connecter") } footer: {
                Text("Vos autres appareils ont ces comptes de messagerie. Scannez le code d'un de ces appareils pour les recevoir avec leur mot de passe.")
            }
        }
        Section("Appareils") {
            if devices.isEmpty { ProgressView() }
            ForEach(devices, id: \.id) { device in
                NavigationLink { DevicePage(device: device) } label: { DeviceRow(device: device) }
                    .swipeActions(allowsFullSwipe: false) { if !device.this { Button("Retirer") { removing = device }.tint(.red) } }
            }
        }
        Section {
            Button("Ajouter un iPhone ou un iPad", systemImage: "qrcode") { router.sheet = .sharing }
            NavigationLink { InvitePage() } label: { Label("Ajouter un ordinateur ou un programme", systemImage: "key") }
        }
        Section {
            LabeledContent("Serveur") { Text(verbatim: URLComponents(string: account.state.url)?.host ?? account.state.url).textSelection(.enabled) }
            Button("Quitter le compte", role: .destructive) { leaving = true }.disabled(busy)
        }
    }

    private func readDevices() async {
        guard account.state.on else { devices = []; return }
        #if DEBUG
        if !Demo.devices.isEmpty { devices = Demo.devices; return }
        #endif
        // Out of reach, the engine gives them as it last knew them; the state above says what is wrong.
        if let now = try? await model.engine.listSyncDevices(), now != devices { withAnimation(devices.isEmpty ? nil : .default) { devices = now } }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body() } catch { failure = EngineMessage.text(error) }
            await account.readState()
            busy = false
        }
    }
}

/// How the account goes, in a line and what to do about it.
private struct AccountState: View {
    let words: GodwitAccountWords

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Image(systemName: symbol).font(.title3).foregroundStyle(colour).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: words.title).font(.headline)
                if !words.detail.isEmpty { Text(verbatim: words.detail).font(.subheadline).foregroundStyle(.secondary) }
            }
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
    }

    private var symbol: String {
        switch words.tone {
        case .fine: "checkmark.circle.fill"
        case .busy: "arrow.triangle.2.circlepath"
        case .trouble: "exclamationmark.triangle.fill"
        }
    }

    private var colour: Color {
        switch words.tone {
        case .fine: .green
        case .busy: .accentColor
        case .trouble: .orange
        }
    }
}

private struct DeviceRow: View {
    let device: Core.SyncDevice

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: GodwitAccountWords.symbol(kind: device.kind)).font(.title3).foregroundStyle(.tint).frame(width: 32).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: device.name)
                Text(verbatim: about).font(.footnote).foregroundStyle(.secondary)
            }
        }
        .frame(minHeight: 36)
        .accessibilityElement(children: .combine)
    }

    private var about: String {
        if device.this { return "Cet \(PairingUI.device)" }
        return device.program.isEmpty ? "Vu \(ListText.ago(device.lastSeen.date))" : "Programme, vu \(ListText.ago(device.lastSeen.date))"
    }
}

/// A device of the account, as in the system's settings: what it is, and the way to remove it.
private struct DevicePage: View {
    let device: Core.SyncDevice
    @State private var removing: Core.SyncDevice?
    @State private var failure = ""
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        Form {
            Section {
                LabeledContent("Type", value: GodwitAccountWords.name(kind: device.kind))
                LabeledContent("Vu", value: device.this ? "Cet \(PairingUI.device)" : ListText.ago(device.lastSeen.date))
            } footer: {
                if !device.program.isEmpty { Text("« \(device.name) » voit vos brouillons, vos signatures et le nom de vos comptes. Il prépare des brouillons, que vous seul pouvez envoyer.") }
            }
            if !device.this {
                Section { Button("Retirer du compte", role: .destructive) { removing = device } }
            }
        }
        .removesDevice($removing, failure: $failure) { dismiss() }
        .navigationTitle(Text(verbatim: device.name)).navigationBarTitleDisplayMode(.inline)
        .failureAlert($failure)
    }
}

/// Asks, then takes a device out of the account.
private struct RemovesDevice: ViewModifier {
    @Binding var device: Core.SyncDevice?
    @Binding var failure: String
    let done: () -> Void
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content.confirmationDialog(
            Text(verbatim: "Retirer « \(device?.name ?? "") » ?"), isPresented: Binding { device != nil } set: { if !$0 { device = nil } }, titleVisibility: .visible, presenting: device
        ) { device in
            Button("Retirer", role: .destructive) {
                Task {
                    do {
                        try await model.engine.removeSyncDevice(id: device.id)
                        done()
                    } catch { failure = EngineMessage.text(error) }
                }
            }
        } message: { device in
            Text(device.program.isEmpty
                ? "Il ne suit plus vos autres appareils, mais garde ce qu'il a déjà. Si vous l'avez perdu, changez aussi les mots de passe de vos comptes de messagerie."
                : "Il ne voit plus vos brouillons et n'en prépare plus. Ceux qu'il a écrits restent.")
        }
    }
}

private extension View {
    func removesDevice(_ device: Binding<Core.SyncDevice?>, failure: Binding<String>, done: @escaping () -> Void = {}) -> some View {
        modifier(RemovesDevice(device: device, failure: failure, done: done))
    }
}

/// A device in no account: the code of another one, or an address and a key by hand.
private struct JoinForm: View {
    @Binding var failure: String
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @State private var byHand = false
    @State private var address = ""
    @State private var key = ""
    @State private var busy = false
    private var state: Core.SyncAccount { GodwitAccount.shared.state }

    var body: some View {
        if !state.problem.isEmpty { Section { AccountState(words: .init(state)) } }
        Section {
            Button("Scanner le code d'un autre appareil", systemImage: "qrcode.viewfinder") { router.sheet = .pairing(link: nil) }
        } footer: {
            Text("Gardez les mêmes brouillons, signatures, étiquettes, vues et réglages sur tous vos appareils. Le code est dans Godwit sur votre Mac : Réglages › iPhone et iPad.")
        }
        Section {
            DisclosureGroup("Saisir une adresse et une clé", isExpanded: $byHand) {
                LabeledContent("Adresse") {
                    TextField("Adresse", text: $address, prompt: Text(verbatim: "https://")).multilineTextAlignment(.trailing)
                        .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                }
                SecureField("Clé", text: $key).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button(action: join) {
                    HStack {
                        Text("Rejoindre le compte")
                        if busy { Spacer(); ProgressView() }
                    }
                }
                .disabled(busy || address.isEmpty || key.isEmpty)
            }
        } footer: { if byHand { Text("Un appareil du compte crée la clé. Elle sert une fois, pendant 15 minutes.") } }
        .onAppear { if address.isEmpty { address = state.url } }
    }

    private func join() {
        busy = true
        Task {
            // Who made the key reads what this device shares: an unlocked phone in other hands is not enough.
            guard await SharingFlow.isOwner("Partager vos brouillons et vos réglages avec d'autres appareils") else { busy = false; return }
            do {
                _ = try await model.engine.joinSyncAccount(
                    url: address.trimmingCharacters(in: .whitespacesAndNewlines), key: key.trimmingCharacters(in: .whitespacesAndNewlines), deviceName: UIDevice.current.name)
                key = ""
            } catch { failure = EngineMessage.text(error) }
            await GodwitAccount.shared.readState()
            busy = false
        }
    }
}

/// A key for a device that reads no code: a computer, or a program's own Godwit.
private struct InvitePage: View {
    @Environment(AppModel.self) private var model
    @State private var invite: Core.SyncInvite?
    @State private var busy = false
    @State private var failure = ""

    var body: some View {
        Form {
            Section {
                Button("Créer une clé pour un ordinateur", systemImage: "desktopcomputer") { make(program: false) }
                Button("Créer une clé pour un programme", systemImage: GodwitAccountWords.symbol(kind: "program")) { make(program: true) }
            } footer: {
                Text("Un programme, comme Hermes, voit vos brouillons, vos signatures et le nom de vos comptes. Il prépare des brouillons que vous envoyez vous-même.")
            }
            .disabled(busy)
            if busy { Section { ProgressView() } }
            if let invite {
                Section {
                    secret("Adresse", invite.url, invite)
                    secret("Clé", invite.key, invite)
                } footer: {
                    Text("Cette clé sert une fois, jusqu'à \(invite.expiresAt.date.formatted(date: .omitted, time: .shortened)). Qui l'a peut lire le compte : ne la donnez qu'à votre appareil.")
                }
            }
        }
        .navigationTitle("Ordinateur ou programme").navigationBarTitleDisplayMode(.inline)
        .failureAlert($failure)
        // Over: nothing that no longer works stays on screen.
        .task(id: invite) {
            guard let invite else { return }
            try? await Task.sleep(for: .seconds(max(0, invite.expiresAt.date.timeIntervalSinceNow)))
            if !Task.isCancelled { self.invite = nil }
        }
    }

    private func secret(_ name: String, _ value: String, _ invite: Core.SyncInvite) -> some View {
        HStack {
            VStack(alignment: .leading, spacing: 2) {
                Text(name).font(.footnote).foregroundStyle(.secondary)
                Text(verbatim: value).font(.callout.monospaced()).lineLimit(1).truncationMode(.middle).privacySensitive()
            }
            Spacer(minLength: 8)
            // It reaches the user's Mac by the shared pasteboard, and leaves it with the key's end.
            Button("Copier \(name)", systemImage: "doc.on.doc") {
                UIPasteboard.general.setItems([["public.utf8-plain-text": value]], options: [.expirationDate: invite.expiresAt.date])
                AccessibilityNotification.Announcement("Copié").post()
            }
            .labelStyle(.iconOnly).buttonStyle(.borderless).frame(minWidth: 44, minHeight: 44)
        }
    }

    /// A key opens the account: an unlocked phone in other hands is not enough to make one.
    private func make(program: Bool) {
        busy = true
        Task {
            if await SharingFlow.isOwner("Créer une clé qui ouvre votre compte Godwit") {
                do { invite = try await model.engine.inviteSyncDevice(program: program) } catch { failure = EngineMessage.text(error) }
            }
            busy = false
        }
    }
}

/// A mail account of the user's other devices that this one cannot open. Their
/// set-up code brings its password, so a tap leads to the scanner.
struct ToConnectRow: View {
    let account: Core.SyncMailAccount
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router

    var body: some View {
        Button { router.sheet = .pairing(link: nil) } label: {
            HStack(spacing: 12) {
                AccountMark(name: account.name, email: account.email).opacity(0.6)
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: account.email).foregroundStyle(Color.primary).lineLimit(1).truncationMode(.middle)
                    Text("À connecter").font(.footnote).foregroundStyle(.orange)
                }
                Spacer(minLength: 4)
                Image(systemName: "qrcode.viewfinder").foregroundStyle(.tint).accessibilityHidden(true)
            }
            .frame(minHeight: 36).contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityHint("Ouvre le lecteur de code pour recevoir ce compte d'un autre appareil")
        .swipeActions(allowsFullSwipe: false) { hide }
        .contextMenu { hide }
    }

    private var hide: some View {
        Button("Ne plus proposer", systemImage: "eye.slash") {
            Task {
                do { try await model.engine.forgetSyncMailAccount(email: account.email) } catch { model.actions.failure = EngineMessage.text(error) }
            }
        }
    }
}
