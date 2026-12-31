import GodwitKit
import PhotosUI
import SwiftUI

/// One account: who it is, how it syncs, how it signs in.
struct AccountSettings: View {
    let id: Int
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @Environment(\.dismiss) private var dismiss
    /// The account as shown: a change shows at once, before the engine confirms it.
    @State private var account = Core.Account()
    @State private var signatures: [Core.Signature] = []
    @State private var busy = false
    @State private var asksPassword = false
    @State private var asksRemoval = false
    @State private var report: Core.CheckReport?
    @State private var failure = ""

    private var signsInWithBrowser: Bool { account.authType == "oauth" }

    var body: some View {
        Form {
            if account.status == "reauth_required" { reauth }
            Section {
                SavedTextField(title: "Nom d'expéditeur", prompt: "Votre nom", value: account.name) { v in patch { $0.name = v } }
                SavedTextField(title: "Nom du compte", prompt: account.email, value: account.alias) { v in patch { $0.alias = v } }
                NavigationLink { AccountIconPicker(account: account) { patch($0) } } label: {
                    LabeledContent("Icône") { AccountMark(account, size: 28) }
                }
            } footer: { Text("Vos destinataires voient le nom d'expéditeur. Le nom du compte n'est visible que par vous.") }
            Section {
                Picker("Signature", selection: Binding { account.signatureID } set: { v in account.signatureID = v; patch { $0.signatureID = v } }) {
                    Text("Aucune").tag(0)
                    ForEach(signatures, id: \.id) { Text(verbatim: $0.name).tag($0.id) }
                }
                Toggle("Compte d'envoi par défaut", isOn: Binding { account.isDefault } set: { if $0 { account.isDefault = true; patch { $0.isDefault = true } } })
                    .disabled(account.isDefault || account.receiveOnly)
            } footer: { Text("Le compte par défaut sert aux nouveaux messages écrits depuis toutes les boîtes.") }
            sync
            signIn
            if let report { CheckReportSection(report: report) }
            Section {
                Button("Supprimer le compte", role: .destructive) { asksRemoval = true }.disabled(busy)
            } footer: { Text("Efface son courrier, ses brouillons et son mot de passe de cet \(PairingUI.device). Rien n'est supprimé sur le serveur.") }
        }
        .navigationTitle(Text(verbatim: account.alias.isEmpty ? account.email : account.alias)).navigationBarTitleDisplayMode(.inline)
        .onChange(of: model.account(id), initial: true) { if let now = model.account(id) { account = now } }
        .task { signatures = (try? await model.engine.listSignatures()) ?? [] }
        .failureAlert($failure)
        .sheet(isPresented: $asksPassword) { PasswordSheet(account: account) }
        .confirmationDialog("Supprimer \(account.email) ?", isPresented: $asksRemoval, titleVisibility: .visible) {
            Button("Supprimer le compte", role: .destructive, action: remove)
        } message: { Text("Les messages qui attendent d'être envoyés seront perdus.") }
    }

    private var reauth: some View {
        Section {
            Label {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Connexion requise").font(.headline)
                    Text(why).font(.subheadline).foregroundStyle(.secondary)
                }
            } icon: { Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange) }
            signInButton
        }
    }

    private var why: String {
        let reason = switch account.statusDetail {
        case "credentials_missing": "Son mot de passe n'est pas dans le trousseau."
        case "keychain_unavailable": "Le trousseau est indisponible."
        case "token_revoked": "L'autorisation a été retirée."
        case "client_rejected": "Le fournisseur a refusé l'autorisation de Godwit."
        default: account.sendRefused ? "Le serveur d'envoi a refusé la connexion." : "Le serveur a refusé la connexion."
        }
        return reason + " Le courrier déjà reçu reste lisible, et vos envois attendent la reconnexion."
    }

    @ViewBuilder private var signInButton: some View {
        if signsInWithBrowser {
            Button("Se reconnecter dans le navigateur", action: signInAgain).disabled(busy)
        } else {
            Button("Changer le mot de passe") { asksPassword = true }.disabled(busy)
        }
    }

    private var sync: some View {
        Section {
            Picker("Courrier à garder ici", selection: Binding { account.sync } set: { v in account.sync = v; KeptRange.shared.chosen(id); patch { $0.sync = v } }) {
                ForEach(AddAccountFlow.ranges + (AddAccountFlow.ranges.contains(account.sync) ? [] : [account.sync]), id: \.self) { Text($0.title).tag($0) }
            }
            if account.receiving.protocol != "pop3" {
                Toggle("Garder les brouillons sur le serveur", isOn: Binding { account.serverDrafts } set: { v in account.serverDrafts = v; patch { $0.serverDrafts = v } })
            }
            Toggle("Partager les étiquettes avec le serveur", isOn: Binding { account.labelKeywords } set: { v in account.labelKeywords = v; patch { $0.labelKeywords = v } })
            Button("Synchroniser maintenant") {
                Task { do { try await model.engine.syncNow(accountID: id) } catch { failure = EngineMessage.text(error) } }
            }
            .disabled(model.syncing.contains(id))
        } header: { Text("Synchronisation") } footer: {
            Text("Avec ces deux réglages, vos autres appareils voient les mêmes brouillons et les mêmes étiquettes. Réduire la période n'efface rien de ce qui est déjà ici.")
        }
    }

    private var signIn: some View {
        Section("Connexion") {
            LabeledContent("Adresse") { Text(verbatim: account.email).textSelection(.enabled) }
            server(account.receiving, "Réception")
            if account.receiving.protocol == "imap" || account.receiving.protocol == "pop3" { server(account.sending, "Envoi") }
            if account.receiveOnly {
                Button("Revérifier l'envoi", action: recheck).disabled(busy)
            }
            if account.status != "reauth_required" { signInButton }
        }
    }

    private func server(_ s: Core.Server, _ title: String) -> some View {
        LabeledContent(title) { Text(verbatim: "\(s.host):\(s.port)").font(.footnote.monospaced()) }
    }

    // MARK: Changes

    private func patch(_ edit: (inout Core.AccountPatch) -> Void) {
        var p = Core.AccountPatch()
        edit(&p)
        Task {
            do { account = try await model.engine.updateAccount(id: id, p: p) } catch {
                if let now = model.account(id) { account = now }
                failure = EngineMessage.text(error)
            }
        }
    }

    private func signInAgain() {
        run {
            // The engine finds the client the account was added with.
            var client = Core.OAuthClient()
            client.account = id
            let done = try await BrowserSignIn.run(model.engine, provider: account.provider, email: account.email, client: client)
            do { try await model.engine.reauthorize(id: id, flowID: done.flow) } catch {
                try? await model.engine.cancelOAuth(flowID: done.flow)
                throw error
            }
        }
    }

    private func recheck() { run { report = try await model.engine.recheckSending(id: id) } }

    private func remove() {
        run {
            try await model.engine.removeAccount(id: id)
            // The engine numbers accounts once: the mute would stay for nobody.
            if draft.value.notifyNewMailDisabledAccounts[id] != nil { draft.change { $0.notifyNewMailDisabledAccounts[id] = nil } }
            dismiss()
        }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body() } catch { failure = EngineMessage.text(error) }
            busy = false
        }
    }
}

/// A new password, checked with the server before it is kept.
private struct PasswordSheet: View {
    let account: Core.Account
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var secret = ""
    @State private var forSending = false
    @State private var busy = false
    @State private var error = ""
    @State private var report: Core.CheckReport?
    @FocusState private var typing: Bool

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    SecureField("Mot de passe", text: $secret).textContentType(.password).focused($typing).submitLabel(.done).onSubmit(save)
                } header: { Text(verbatim: account.email) } footer: {
                    Text("Gmail, iCloud et Yahoo demandent un mot de passe d'application.")
                }
                // SMTP may have a password of its own; only it was refused then.
                if account.receiving.protocol == "imap" || account.receiving.protocol == "pop3" {
                    Section { Toggle("Seulement pour l'envoi (SMTP)", isOn: $forSending) }
                }
                if let report { CheckReportSection(report: report) }
                if !error.isEmpty { Section { Text(verbatim: error).foregroundStyle(.red) } }
            }
            .disabled(busy)
            .navigationTitle("Mot de passe").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() }.disabled(busy) }
                ToolbarItem(placement: .confirmationAction) { if busy { ProgressView() } else { Button("Enregistrer", action: save).disabled(secret.isEmpty) } }
            }
            .onAppear { typing = true; forSending = account.sendRefused && !account.sendUsername.isEmpty }
        }
        .interactiveDismissDisabled(busy)
        .presentationDetents([.medium, .large])
    }

    private func save() {
        guard !secret.isEmpty, !busy else { return }
        (busy, error, report) = (true, "", nil)
        Task {
            do {
                if forSending { try await model.engine.updateSendPassword(id: account.id, password: secret) } else { try await model.engine.updatePassword(id: account.id, password: secret) }
                dismiss()
            } catch {
                report = EngineMessage.checkReport(error)
                if report == nil { self.error = EngineMessage.text(error) }
            }
            busy = false
        }
    }
}

/// A photo, a provider's mark, a symbol, or what the account shows by itself.
private struct AccountIconPicker: View {
    let account: Core.Account
    let patch: ((inout Core.AccountPatch) -> Void) -> Void
    @State private var photo: PhotosPickerItem?
    @State private var failure = ""
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        Form {
            Section {
                PhotosPicker("Choisir une photo", selection: $photo, matching: .images)
                Button("Revenir à l'icône d'origine") { choose("") }.disabled(account.icon.isEmpty)
            } footer: { Text("Un logo à fond transparent reçoit un fond clair ou sombre, pour rester visible partout.") }
            Section("Messageries") {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 48), spacing: 8)], spacing: 8) {
                    ForEach(AccountBrand.all, id: \.id) { brand in
                        let on = account.icon == "brand:" + brand.id
                        Button { choose("brand:" + brand.id) } label: {
                            BrandMark(id: brand.id).frame(width: 48, height: 48).clipShape(.rect(cornerRadius: 12))
                                .overlay { RoundedRectangle(cornerRadius: 12).strokeBorder(on ? AnyShapeStyle(.tint) : AnyShapeStyle(.quaternary), lineWidth: on ? 3 : 0.5) }
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(Text(verbatim: brand.name)).accessibilityAddTraits(on ? .isSelected : [])
                    }
                }
                .padding(.vertical, 4)
            }
            Section("Symboles") {
                IconGrid(selected: account.icon.hasPrefix("label:") ? String(account.icon.dropFirst(6)) : "", colour: .accentColor) { choose("label:" + $0) }
            }
        }
        .navigationTitle("Icône").navigationBarTitleDisplayMode(.inline)
        .failureAlert($failure)
        .onChange(of: photo) {
            guard let photo else { return }
            Task {
                // A small square: the engine takes 5 MB, an icon needs far less.
                guard let data = try? await photo.loadTransferable(type: Data.self), let image = UIImage(data: data),
                      let icon = image.square(256).pngData() else { failure = "Cette image ne peut pas être lue."; return }
                patch { $0.iconImage = icon }
                dismiss()
            }
        }
    }

    private func choose(_ icon: String) { patch { $0.icon = icon }; dismiss() }
}

private extension UIImage {
    func square(_ side: CGFloat) -> UIImage {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let scale = side / min(size.width, size.height)
        let drawn = CGSize(width: size.width * scale, height: size.height * scale)
        return UIGraphicsImageRenderer(size: .init(width: side, height: side), format: format).image { _ in
            draw(in: CGRect(x: (side - drawn.width) / 2, y: (side - drawn.height) / 2, width: drawn.width, height: drawn.height))
        }
    }
}

/// The engine's icons, to choose one.
struct IconGrid: View {
    let selected: String
    let colour: Color
    let choose: (String) -> Void

    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 48), spacing: 8)], spacing: 8) {
            ForEach(SettingsPalette.icons, id: \.name) { icon in
                Button { choose(icon.name) } label: {
                    Image(systemName: icon.symbol).font(.title3).frame(width: 48, height: 48)
                        .foregroundStyle(icon.name == selected ? AnyShapeStyle(.white) : AnyShapeStyle(.primary))
                        .background(icon.name == selected ? AnyShapeStyle(colour) : AnyShapeStyle(.quaternary), in: .rect(cornerRadius: 12))
                }
                .buttonStyle(.plain)
                .accessibilityLabel(icon.title).accessibilityAddTraits(icon.name == selected ? .isSelected : [])
            }
        }
        .padding(.vertical, 4)
    }
}
