import GodwitKit
import SwiftUI

struct StorageSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @State private var total: Int?
    @State private var images: Int?
    @State private var attachments: [Int: Int] = [:]
    @State private var asks = false
    @State private var busy = false
    @State private var failure = ""

    var body: some View {
        Form {
            Section {
                LabeledContent("Courrier et fichiers") { size(total) }
            } footer: { Text("Tout ce que Godwit garde sur cet \(PairingUI.device).") }
            KeptMailSection(failure: $failure)
            Section {
                LabeledContent("Images des messages") { size(images) }
                Picker("Garder les images", selection: draft.binding(\.imageRetentionDays)) {
                    Text("Tant qu'il y a de la place").tag(0)
                    ForEach([7, 14, 30, 90], id: \.self) { Text("\($0) jours").tag($0) }
                }
            }
            Section("Pièces jointes ouvertes") {
                ForEach(model.accounts, id: \.id) { account in
                    LabeledContent { size(attachments[account.id]) } label: { Text(verbatim: account.alias.isEmpty ? account.email : account.alias) }
                }
            }
            Section {
                Button("Vider les images et les pièces jointes", role: .destructive) { asks = true }.disabled(busy)
            } footer: { Text("Elles se téléchargent à nouveau quand vous ouvrez un message. Vos e-mails restent.") }
        }
        .task { await measure() }
        .failureAlert($failure)
        .confirmationDialog("Vider les images et les pièces jointes ?", isPresented: $asks, titleVisibility: .visible) {
            Button("Vider", role: .destructive, action: clear)
        }
    }

    @ViewBuilder private func size(_ bytes: Int?) -> some View {
        if let bytes { Text(Int64(bytes), format: .byteCount(style: .file)) } else { ProgressView() }
    }

    private func measure() async {
        await KeptRange.shared.measure()
        images = try? await model.engine.imageCacheSize()
        for account in model.accounts { attachments[account.id] = try? await model.engine.attachmentCacheUsage(accountID: account.id) }
        total = await Task.detached(priority: .utility) { Self.usage(of: .applicationSupportDirectory.appending(path: "Godwit")) }.value
    }

    private func clear() {
        busy = true
        Task {
            do {
                try await model.engine.clearImageCache()
                for account in model.accounts { try await model.engine.clearAttachmentCache(accountID: account.id) }
            } catch { failure = EngineMessage.text(error) }
            await measure()
            busy = false
        }
    }

    nonisolated static func usage(of folder: URL) -> Int {
        let files = FileManager.default.enumerator(at: folder, includingPropertiesForKeys: [.totalFileAllocatedSizeKey])
        var sum = 0
        while let file = files?.nextObject() as? URL { sum += (try? file.resourceValues(forKeys: [.totalFileAllocatedSizeKey]).totalFileAllocatedSize) ?? 0 }
        return sum
    }
}
