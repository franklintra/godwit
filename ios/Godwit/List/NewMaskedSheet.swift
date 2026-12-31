import GodwitKit
import SwiftUI

/// A new masked address for a site (the desktop's newMaskedForm): how it
/// starts, which follows the site until it is typed over, its domain, and the
/// mailbox it forwards to. It is copied once it is made.
struct NewMaskedSheet: View {
    /// Called once the address exists.
    let made: () async -> Void

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var site = ""
    @State private var prefix = ""
    /// The start the engine gives the site: prefix follows it while they are the same.
    @State private var auto = ""
    @State private var suffixes: [Core.SimpleLoginSuffix] = []
    /// The signed suffix chosen, "" until SimpleLogin told what there is.
    @State private var suffix = ""
    @State private var mailboxes: [Core.SimpleLoginMailbox] = []
    @State private var mailbox = 0
    @State private var isReading = true
    @State private var isCreating = false
    @State private var problem = ""
    /// The domain chosen last: a suffix's word changes each time they are asked for.
    @AppStorage("maskedDomain") private var domain = ""
    @FocusState private var typesSite: Bool

    private var name: String { site.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Site, par exemple boutique.fr", text: $site).focused($typesSite).keyboardType(.URL).submitLabel(.done).onSubmit(create)
                }
                Section {
                    LabeledContent("Début") {
                        TextField("Début de l'adresse", text: $prefix).multilineTextAlignment(.trailing).keyboardType(.emailAddress).submitLabel(.done).onSubmit(create)
                    }
                    if suffixes.isEmpty {
                        LabeledContent("Domaine") {
                            if isReading { ProgressView() } else { Button("Réessayer") {
                                problem = ""
                                Task { await readSuffixes() }
                            } }
                        }
                    } else {
                        Picker("Domaine", selection: Binding { suffix } set: { choose($0) }) {
                            ForEach(suffixes, id: \.signedSuffix) { Text(verbatim: $0.suffix).tag($0.signedSuffix) }
                        }
                    }
                } header: { Text("Adresse") } footer: {
                    if !problem.isEmpty { Text(verbatim: problem).foregroundStyle(.red) }
                    else if let end = suffixes.first(where: { $0.signedSuffix == suffix })?.suffix, !prefix.isEmpty { Text(verbatim: prefix + end) }
                }
                if mailboxes.count > 1 {
                    Section {
                        Picker("Transfère vers", selection: $mailbox) { ForEach(mailboxes, id: \.id) { Text(verbatim: $0.email).tag($0.id) } }
                    }
                }
            }
            .textInputAutocapitalization(.never).autocorrectionDisabled()
            .disabled(isCreating)
            .navigationTitle("Nouvelle adresse masquée").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    if isCreating { ProgressView() } else { Button("Créer", action: create).disabled(name.isEmpty || suffix.isEmpty) }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .interactiveDismissDisabled(isCreating)
        .onAppear { typesSite = true }
        .task(id: site) { await follow() }
        .task {
            // The default one comes first.
            mailboxes = ((try? await model.engine.simpleLogin().mailboxes) ?? []).filter(\.verified)
            mailbox = mailboxes.first?.id ?? 0
        }
        .task { await readSuffixes() }
    }

    private func follow() async {
        guard let new = try? await model.engine.maskedPrefix(site: site), !Task.isCancelled else { return }
        if prefix == auto { prefix = new }
        auto = new
    }

    private func choose(_ signed: String) {
        suffix = signed
        if let chosen = suffixes.first(where: { $0.signedSuffix == signed }) { domain = Self.domain(chosen) }
    }

    /// ".word@domain" or "@domain".
    private static func domain(_ s: Core.SimpleLoginSuffix) -> String { s.suffix.split(separator: "@").last.map(String.init) ?? "" }

    /// Asks SimpleLogin what an address can end with, and keeps the domain
    /// chosen before: else the first that is not the user's own, which would
    /// say whose address it is.
    private func readSuffixes() async {
        isReading = true
        defer { isReading = false }
        do {
            let read = try await model.engine.simpleLoginAliasOptions(hostname: "").suffixes
            suffixes = read
            suffix = (read.first { Self.domain($0) == domain } ?? read.first { !$0.custom } ?? read.first)?.signedSuffix ?? ""
        } catch {
            (suffixes, suffix) = ([], "")
            let why = EngineMessage.text(error)
            if !why.isEmpty { problem = why }
        }
    }

    private func create() {
        guard !name.isEmpty, !suffix.isEmpty, !isCreating else { return }
        var input = Core.MaskedAddressInput()
        // A start that follows the site is the engine's to work out: the last letters may not have come back yet.
        (input.site, input.prefix, input.signedSuffix, input.mailboxID) = (name, prefix == auto ? "" : prefix, suffix, mailbox)
        isCreating = true
        problem = ""
        Task {
            defer { isCreating = false }
            do {
                UIPasteboard.general.string = try await model.engine.createMaskedAddress(in: input).email
                model.actions.show(.init(text: "Adresse créée et copiée"))
                dismiss()
                await made()
            } catch {
                problem = EngineMessage.text(error)
                await readSuffixes() // a signed suffix lasts some minutes: the next try has a new one
            }
        }
    }
}
