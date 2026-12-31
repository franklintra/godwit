import GodwitKit
import SwiftUI

/// Where the user's archive answers: it normally comes with the Mac's QR code.
struct ArchiveSettings: View {
    @Environment(AppModel.self) private var model
    @State private var saved: Core.ArchiveServer?
    @State private var address = ""
    @State private var key = ""
    @State private var busy = false
    @State private var works = false
    @State private var asksForget = false
    @State private var failure = ""

    var body: some View {
        Form {
            if let saved {
                if saved.keySet { known(saved) } else { new }
            } else {
                Section { ProgressView() }
            }
        }
        .disabled(busy)
        .task { await load() }
        .failureAlert($failure)
        .confirmationDialog("Oublier l'archive ?", isPresented: $asksForget, titleVisibility: .visible) {
            Button("Oublier l'archive", role: .destructive) { run { try await set(Core.ArchiveServer()) } }
        } message: { Text("Cet \(PairingUI.device) ne pourra plus y chercher. Vos mails restent dans l'archive.") }
    }

    @ViewBuilder private func known(_ saved: Core.ArchiveServer) -> some View {
        Section {
            LabeledContent("Adresse") { Text(verbatim: saved.url).textSelection(.enabled) }
            LabeledContent("Clé") { Text("Dans le trousseau") }
        } footer: { Text("Dans une recherche, « Chercher dans l'archive » trouve aussi vos mails anciens. Rien n'est envoyé avant que vous touchiez ce bouton.") }
        Section {
            Button { run { try await test(saved) } } label: {
                HStack {
                    Text("Tester")
                    Spacer()
                    if busy { ProgressView() } else if works {
                        Label("L'archive répond", systemImage: "checkmark.circle.fill").foregroundStyle(.green)
                    }
                }
            }
            Button("Oublier l'archive", role: .destructive) { asksForget = true }
        }
    }

    private var new: some View {
        Section {
            LabeledContent("Adresse") {
                TextField("Adresse", text: $address, prompt: Text(verbatim: "https://")).multilineTextAlignment(.trailing)
                    .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
            }
            SecureField("Clé", text: $key).textInputAutocapitalization(.never).autocorrectionDisabled()
            Button { add() } label: {
                HStack {
                    Text("Tester et enregistrer")
                    if busy { Spacer(); ProgressView() }
                }
            }
            .disabled(address.isEmpty || key.isEmpty)
        } footer: {
            Text("L'archive garde tous vos mails sur votre serveur. Elle se règle toute seule avec le code de votre Mac. Sinon, donnez ici son adresse et sa clé.")
        }
    }

    private func load() async {
        do { saved = try await model.engine.getArchiveServer() } catch { (saved, failure) = (Core.ArchiveServer(), ArchiveTrouble.text(error)) }
    }

    private func add() {
        guard let url = ArchiveAddress.clean(address) else {
            failure = "L'adresse doit commencer par https://."
            return
        }
        var server = Core.ArchiveServer()
        (server.url, server.key) = (url, key.trimmingCharacters(in: .whitespacesAndNewlines))
        run {
            try await set(server)
            (address, key, works) = ("", "", true)
        }
    }

    /// The engine checks an archive as it saves it. Without a key it keeps the one it has.
    private func test(_ saved: Core.ArchiveServer) async throws {
        works = false
        var server = Core.ArchiveServer()
        server.url = saved.url
        try await model.engine.setArchiveServer(a: server)
        works = true
        AccessibilityNotification.Announcement("L'archive répond").post()
    }

    private func set(_ server: Core.ArchiveServer) async throws {
        works = false
        try await model.engine.setArchiveServer(a: server)
        saved = try await model.engine.getArchiveServer()
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body() } catch { failure = ArchiveTrouble.text(error) }
            busy = false
        }
    }
}
