import GodwitKit
import SwiftUI

/// An account added by hand, in its own sheet.
struct AddAccountView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss
    @State private var flow = AddAccountFlow()
    @State private var path: [Page] = []
    @FocusState private var typing: Bool

    private enum Page: Hashable { case signIn, notifications }

    var body: some View {
        NavigationStack(path: $path) {
            address
                .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } } }
                .navigationDestination(for: Page.self) { page in
                    switch page {
                    case .signIn: SignInForm(flow: flow, added: added, useCode: useCode)
                    case .notifications: NotificationsOffer { dismiss() }
                    }
                }
        }
        .interactiveDismissDisabled(flow.busy == .adding)
        .task { await flow.load(model.engine) }
        .onDisappear { flow.stop() }
    }

    private var address: some View {
        Form {
            Section {
                TextField("vous@exemple.fr", text: $flow.email)
                    .textContentType(.emailAddress).keyboardType(.emailAddress)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
                    .submitLabel(.continue).focused($typing).onSubmit(next)
                    .accessibilityLabel("Adresse e-mail")
            } header: { Text("Adresse e-mail") } footer: {
                if flow.error.isEmpty { Text("Godwit trouve les réglages de votre fournisseur.") } else { Text(verbatim: flow.error).foregroundStyle(.red) }
            }
            Section {
                Button("Utiliser plutôt le code de mon Mac", systemImage: "qrcode.viewfinder", action: useCode)
            }
        }
        .navigationTitle("Ajouter un compte").navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) {
                if flow.busy == .detecting { ProgressView() } else { Button("Suivant", action: next).disabled(flow.email.isEmpty) }
            }
        }
        .onAppear { typing = true }
    }

    private func next() { flow.detect(model.engine) { path = [.signIn] } }

    private func added() {
        Task { if await NotificationsOffer.isUseful(model) { path.append(.notifications) } else { dismiss() } }
    }

    private func useCode() {
        dismiss()
        router.sheet = .pairing(link: nil)
    }
}

private struct SignInForm: View {
    @Bindable var flow: AddAccountFlow
    let added: () -> Void
    let useCode: () -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL

    var body: some View {
        Form {
            Section {
                HStack(spacing: 12) {
                    AccountMark(name: flow.name, email: flow.email, host: flow.receiving.host)
                    Text(verbatim: flow.email)
                }
                Picker("Fournisseur", selection: Binding { flow.provider.id } set: { id in choose(id) }) {
                    ForEach(choices, id: \.id) { Text(verbatim: $0.name).tag($0.id) }
                }
                TextField("Votre nom, vu par vos destinataires", text: $flow.name).textContentType(.name)
            }
            if let report = flow.report { CheckReportSection(report: report) }
            if !flow.error.isEmpty { Section { Label(flow.error, systemImage: "exclamationmark.triangle.fill").foregroundStyle(.red) } }
            if flow.canReceiveOnly {
                Section {
                    Button("Ajouter en réception seule") { flow.add(model.engine, receiveOnly: true, added: added) }
                } footer: { Text("Ce compte recevra vos e-mails, mais ne pourra pas en envoyer.") }
            }
            if flow.needsBrowser { browser } else { password }
            Section {
                Picker("Courrier à garder ici", selection: $flow.range) {
                    ForEach(AddAccountFlow.ranges, id: \.self) { Text($0.title).tag($0) }
                }
            } footer: { Text("Les e-mails plus anciens restent sur le serveur et se chargent quand vous descendez dans une liste.") }
            if !flow.needsBrowser {
                Section { DisclosureGroup("Avancé", isExpanded: $flow.showsServers) { servers } } footer: {
                    if flow.isGuess { Text("Ces serveurs sont devinés d'après votre adresse. Vérifiez-les auprès de votre fournisseur.") }
                }
            }
            if flow.report != nil || !flow.error.isEmpty {
                Section { Button("Utiliser plutôt le code de mon Mac", systemImage: "qrcode.viewfinder", action: useCode) }
            }
        }
        .disabled(flow.busy != nil)
        .navigationTitle("Connexion").navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(flow.busy == .adding)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) {
                if flow.busy != nil { ProgressView() } else if !flow.needsBrowser {
                    Button("Ajouter") { flow.add(model.engine, added: added) }.disabled(flow.secret.isEmpty || flow.receiving.host.isEmpty || flow.sending.host.isEmpty)
                }
            }
        }
    }

    private var choices: [Core.Provider] {
        let listed = flow.providers + [AddAccountFlow.other]
        // "other" with the domain's name, or Lark: what the address was found to be.
        return listed.contains { $0.id == flow.provider.id } ? listed : [flow.provider] + listed
    }

    private func choose(_ id: String) {
        guard id != flow.provider.id, let p = choices.first(where: { $0.id == id }) else { return }
        flow.choose(p)
    }

    private var browser: some View {
        Section {
            Button("Se connecter avec \(flow.provider.name)", systemImage: "person.badge.key") { flow.signIn(model.engine, added: added) }
        } footer: {
            Text(flow.provider.id == "microsoft365"
                ? "Connectez-vous avec votre compte professionnel ou scolaire. Votre organisation peut demander l'accord d'un administrateur."
                : "La page de votre fournisseur s'ouvre. Godwit ne voit jamais votre mot de passe.")
        }
    }

    @ViewBuilder private var password: some View {
        Section {
            SecureField(flow.secretName, text: $flow.secret).textContentType(.password)
            if let help = URL(string: flow.provider.helpURL), help.scheme == "https" {
                Button("Comment l'obtenir ?", systemImage: "questionmark.circle") { openURL(help) }
            }
        } footer: {
            switch flow.provider.login {
            case "app_password": Text("\(flow.provider.name) demande un mot de passe d'application, et non celui de votre compte. Il reste dans le trousseau de cet \(PairingUI.device).")
            case "authorization_code": Text("\(flow.provider.name) demande un code d'autorisation, et non votre mot de passe.")
            default: Text("Il reste dans le trousseau de cet \(PairingUI.device).")
            }
        }
        if flow.publicClient != nil {
            Section {
                Button("Se connecter dans le navigateur", systemImage: "person.badge.key") { flow.signIn(model.engine, added: added) }
            } footer: {
                Text("À utiliser si vous ne pouvez pas créer de mot de passe d'application. La page de Google affiche « Thunderbird » : Godwit se sert de l'autorisation que Mozilla a publiée pour cette app. Godwit n'est pas affilié à Mozilla.")
            }
        }
    }

    @ViewBuilder private var servers: some View {
        ServerFields(title: "Réception (IMAP)", server: $flow.receiving)
        field("Nom d'utilisateur", "Votre adresse par défaut", $flow.username)
        ServerFields(title: "Envoi (SMTP)", server: $flow.sending)
        field("Nom d'utilisateur SMTP", "Le même que pour la réception", $flow.sendUsername)
        SecureField("Mot de passe SMTP, s'il est différent", text: $flow.sendSecret)
    }

    private func field(_ label: String, _ prompt: String, _ text: Binding<String>) -> some View {
        LabeledContent(label) {
            TextField(prompt, text: text).multilineTextAlignment(.trailing)
                .textInputAutocapitalization(.never).autocorrectionDisabled()
        }
    }
}

private struct ServerFields: View {
    let title: String
    @Binding var server: Core.Server

    var body: some View {
        Text(title).font(.headline)
        LabeledContent("Serveur") {
            TextField("mail.exemple.fr", text: $server.host).multilineTextAlignment(.trailing)
                .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
        }
        LabeledContent("Port") {
            TextField("Port", value: $server.port, format: .number.grouping(.never)).multilineTextAlignment(.trailing).keyboardType(.numberPad)
        }
        Picker("Chiffrement", selection: $server.security) {
            Text("SSL/TLS").tag(Core.Security.tls)
            Text("STARTTLS").tag(Core.Security.startTLS)
        }
    }
}

/// Each step of a connection check, the failed one with its reason.
struct CheckReportSection: View {
    let report: Core.CheckReport

    var body: some View {
        Section("Vérification") {
            ForEach(report.steps, id: \.name) { step in
                Label {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(EngineMessage.name(of: step)).foregroundStyle(step.skipped ? .secondary : .primary)
                        if !step.ok {
                            Text(step.skipped ? "Pas encore vérifié" : "\(EngineMessage.reason(step)). \(EngineMessage.advice(step))".firstUppercased)
                                .font(.footnote).foregroundStyle(.secondary)
                        }
                    }
                } icon: {
                    Image(systemName: step.ok ? "checkmark.circle.fill" : step.skipped ? "circle.dotted" : "xmark.circle.fill")
                        .foregroundStyle(step.ok ? AnyShapeStyle(.green) : step.skipped ? AnyShapeStyle(.secondary) : AnyShapeStyle(.red))
                }
                .accessibilityElement(children: .combine)
            }
            if let failed = report.steps.first(where: { !$0.ok && !$0.skipped }), !failed.detail.isEmpty {
                DisclosureGroup("Détail technique") { Text(verbatim: failed.detail).font(.footnote.monospaced()).textSelection(.enabled) }
            }
        }
    }
}

private extension String {
    var firstUppercased: String { prefix(1).uppercased() + dropFirst() }
}
