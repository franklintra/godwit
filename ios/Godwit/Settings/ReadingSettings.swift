import GodwitKit
import SwiftUI

struct ReadingSettings: View {
    @Environment(SettingsDraft.self) private var draft

    var body: some View {
        Form {
            Section("Liste") {
                Picker("Première ligne", selection: draft.binding(\.listRowOrder, or: "sender")) {
                    Text("Expéditeur").tag("sender")
                    Text("Objet").tag("subject")
                }
                Picker("Étiquettes", selection: draft.binding(\.labelDisplay, or: "both")) {
                    Text("Icône et nom").tag("both")
                    Text("Icône").tag("icon")
                    Text("Nom").tag("text")
                }
                Toggle("Regrouper par conversation", isOn: draft.binding(\.threadView))
            }
            Section {
                Toggle("Réduire les longues conversations", isOn: draft.binding(\.threadCollapse))
                if draft.value.threadCollapse {
                    Stepper("\(draft.value.threadCollapseThreshold) messages toujours visibles", value: draft.binding(\.threadCollapseThreshold), in: 2...100)
                }
                Toggle("Replier le texte cité", isOn: draft.binding(\.collapseQuotes))
            } header: { Text("Conversation") } footer: { Text("Les messages récents et ce que l'expéditeur a écrit restent visibles. Le reste s'ouvre d'un geste.") }
            Section {
                Picker("Charger les images", selection: draft.binding(\.remoteImages, or: "auto")) {
                    Text("Automatiquement").tag("auto")
                    Text("Expéditeurs de confiance").tag("trusted")
                    Text("Sur demande").tag("ask")
                }
            } header: { Text("Images distantes") } footer: { Text("Les images des indésirables ne se chargent jamais seules.") }
            Section {
                Picker("Message dans une autre langue", selection: draft.binding(\.translateMode, or: "offer")) {
                    Text("Proposer de traduire").tag("offer")
                    Text("Traduire à l'ouverture").tag("auto")
                    Text("Ne rien faire").tag("off")
                }
                Picker("Traduire en", selection: draft.binding(\.translateTo, or: draft.value.readingLanguage.isEmpty ? "fr" : draft.value.readingLanguage)) {
                    ForEach(WitLanguages.byName, id: \.self) { Text(verbatim: WitLanguages.name($0).localizedCapitalized).tag($0) }
                }
                NavigationLink { ReadLanguages() } label: {
                    LabeledContent("Langues que je lis") { Text(verbatim: draft.value.noTranslate.map { WitLanguages.name($0) }.joined(separator: ", ")).lineLimit(1) }
                }
            } header: { Text("Traduction") } footer: {
                Text(draft.value.translateMode == "auto" ? "Le texte de chaque message dans une autre langue part vers le modèle de Wit dès que vous l'ouvrez."
                    : "La langue est reconnue sur l'appareil. Le texte part vers le modèle de Wit seulement quand vous touchez « Traduire ».")
            }
        }
    }
}

/// The languages whose mail is left as it is.
private struct ReadLanguages: View {
    @Environment(SettingsDraft.self) private var draft

    var body: some View {
        List {
            Section {
                // One added from a mail can be outside the usual ones.
                ForEach(WitLanguages.byName + draft.value.noTranslate.filter { !WitLanguages.all.contains($0) }, id: \.self) { tag in
                    let isOn = draft.value.noTranslate.contains(tag), isTarget = tag == draft.value.translateTo
                    Button { draft.change { st in if isOn { st.noTranslate.removeAll { $0 == tag } } else { st.noTranslate.append(tag) } } } label: {
                        HStack {
                            Text(verbatim: WitLanguages.name(tag).localizedCapitalized).foregroundStyle(Color.primary)
                            Spacer()
                            if isOn || isTarget { Image(systemName: "checkmark").foregroundStyle(isTarget ? AnyShapeStyle(.secondary) : AnyShapeStyle(.tint)) }
                        }
                        .contentShape(.rect)
                    }
                    .disabled(isTarget)
                    .accessibilityAddTraits(isOn || isTarget ? .isSelected : [])
                }
            } footer: { Text("Godwit ne propose pas de traduire un message dans ces langues.") }
        }
        .navigationTitle("Langues que je lis").navigationBarTitleDisplayMode(.inline)
    }
}

struct ComposeSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @Environment(\.supportsMultipleWindows) private var hasWindows
    @AppStorage(DraftWindow.always) private var inWindow = false
    @State private var signatures: [Core.Signature] = []
    @State private var opened: Opened?
    @State private var failure = ""

    private struct Opened: Identifiable { let signature: Core.Signature; var id: Int { signature.id } }

    var body: some View {
        Form {
            Section {
                ForEach(signatures, id: \.id) { signature in
                    Button { opened = .init(signature: signature) } label: {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: signature.name).foregroundStyle(Color.primary)
                            let text = SignatureText.plain(signature.html).replacingOccurrences(of: "\n", with: " · ")
                            if !text.isEmpty { Text(verbatim: text).font(.footnote).foregroundStyle(.secondary).lineLimit(1) }
                        }
                    }
                }
                Button("Nouvelle signature", systemImage: "plus", action: create)
            } header: { Text("Signatures") } footer: { Text("Le réglage de chaque compte choisit sa signature.") }
            Section {
                Toggle("Ligne « -- » avant la signature", isOn: draft.binding(\.signatureDelimiter))
            } footer: { Text("Certaines apps reconnaissent cette ligne et replient la signature.") }
            Section {
                Picker("Format", selection: draft.binding(\.composeFormat, or: "html")) {
                    Text("Texte enrichi").tag("html")
                    Text("Texte brut").tag("plain")
                }
                Toggle("Répondre dans le format reçu", isOn: draft.binding(\.replyInKind))
            } header: { Text("Nouveaux messages") }
            if hasWindows {
                Section {
                    Toggle("Toujours écrire dans une nouvelle fenêtre", isOn: $inWindow)
                } footer: { Text("Sinon, seulement quand Godwit ne remplit pas l'écran.") }
            }
        }
        .task { await load() }
        .failureAlert($failure)
        .sheet(item: $opened, onDismiss: { Task { await load() } }) { SignatureEditor(signature: $0.signature) }
    }

    private func load() async {
        do { signatures = try await model.engine.listSignatures() } catch { failure = EngineMessage.text(error) }
    }

    private func create() {
        Task {
            do { opened = .init(signature: try await model.engine.createSignature(name: "Nouvelle signature")) } catch { failure = EngineMessage.text(error) }
        }
    }
}

private struct SignatureEditor: View {
    let signature: Core.Signature
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var name: String
    @State private var text: String
    /// Made with formatting on the Mac: this editor has none, so it leaves it alone.
    @State private var isFormatted: Bool
    @State private var asksRemoval = false
    @State private var busy = false
    @State private var failure = ""

    init(signature: Core.Signature) {
        self.signature = signature
        _name = State(initialValue: signature.name)
        _text = State(initialValue: SignatureText.plain(signature.html))
        _isFormatted = State(initialValue: SignatureText.isFormatted(signature.html))
    }

    var body: some View {
        NavigationStack {
            Form {
                Section("Nom") { TextField("Nom", text: $name) }
                Section {
                    if isFormatted {
                        Text(verbatim: text.isEmpty ? "Image seule" : text).foregroundStyle(.secondary)
                        Button("La remplacer par du texte") { isFormatted = false }
                    } else {
                        TextField("Votre texte", text: $text, axis: .vertical).lineLimit(4...12)
                    }
                } header: { Text("Contenu") } footer: {
                    if isFormatted { Text("Cette signature a une mise en forme. Modifiez-la sur votre Mac pour la garder.") }
                }
                Section { Button("Supprimer la signature", role: .destructive) { asksRemoval = true } } footer: { Text(users) }
            }
            .disabled(busy)
            .navigationTitle("Signature").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button("Enregistrer", action: save).disabled(name.trimmingCharacters(in: .whitespaces).isEmpty) }
            }
            .confirmationDialog("Supprimer « \(signature.name) » ?", isPresented: $asksRemoval, titleVisibility: .visible) {
                Button("Supprimer", role: .destructive) { run { try await model.engine.deleteSignature(id: signature.id) } }
            }
            .failureAlert($failure)
        }
    }

    private var users: String {
        let names = signature.accounts.compactMap { model.account($0)?.email }
        return names.isEmpty ? "Aucun compte ne l'utilise." : "Utilisée par \(names.joined(separator: ", "))."
    }

    private func save() {
        var patch = Core.SignaturePatch()
        if name != signature.name { patch.name = name }
        // Text with no mark is a plain signature: the engine escapes it.
        if !isFormatted, text != SignatureText.plain(signature.html) || SignatureText.isFormatted(signature.html) { patch.html = text }
        run { _ = try await model.engine.updateSignature(id: signature.id, p: patch) }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body(); dismiss() } catch { failure = EngineMessage.text(error) }
            busy = false
        }
    }
}
