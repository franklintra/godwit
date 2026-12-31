import GodwitKit
import SwiftUI

struct AboutSettings: View {
    private func info(_ key: String) -> String? { (Bundle.main.object(forInfoDictionaryKey: key) as? String).flatMap { $0.isEmpty ? nil : $0 } }

    var body: some View {
        Form {
            Section {
                LabeledContent("Version", value: [info("CFBundleShortVersionString"), info("CFBundleVersion").map { "(\($0))" }].compactMap(\.self).joined(separator: " "))
                // The build writes it (project.yml).
                if let commit = info("GodwitCommit") { LabeledContent("Commit") { Text(verbatim: String(commit.prefix(12))).monospaced().textSelection(.enabled) } }
            }
            Section {
                Link("Licence Apache 2.0", destination: URL(string: "https://github.com/godwit-email/godwit/blob/main/LICENSE")!)
                Link("Code source de Godwit", destination: URL(string: "https://github.com/godwit-email/godwit")!)
            } footer: { Text("Godwit est un logiciel libre.") }
            Section {
                NavigationLink("Journal") { LogView() }
            } footer: { Text("Pour signaler un problème.") }
        }
    }
}

/// The text exactly as it would be shared.
private struct LogView: View {
    @Environment(AppModel.self) private var model
    @State private var text: String?
    @State private var failure = ""

    var body: some View {
        ScrollView {
            Text(verbatim: text ?? "").font(.caption.monospaced()).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading).padding()
        }
        .overlay { if text == nil { ProgressView() } else if text?.isEmpty == true { ContentUnavailableView("Le journal est vide", systemImage: "doc.text") } }
        .safeAreaInset(edge: .top) {
            Text("Sans mots de passe, adresses ni serveurs. Relisez-le avant de le partager.").font(.footnote).foregroundStyle(.secondary).padding(.horizontal)
        }
        .navigationTitle("Journal").navigationBarTitleDisplayMode(.inline)
        .toolbar { if let text, !text.isEmpty { ShareLink(item: text) } }
        .task {
            do { text = LogText.masked(try await model.engine.recentLog(), home: NSHomeDirectory()) } catch { text = ""; failure = EngineMessage.text(error) }
        }
        .failureAlert($failure)
    }
}
