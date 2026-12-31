import GodwitKit
import SwiftUI

/// The engine's settings while the user changes them: shown at once, saved one
/// after the other, as the engine takes the whole object each time.
@MainActor @Observable
final class SettingsDraft {
    private(set) var value: Core.Settings
    var failure = ""

    @ObservationIgnored private let model: AppModel
    @ObservationIgnored private var saving: Task<Void, Never>?
    @ObservationIgnored private var waits = false

    init(_ model: AppModel) { self.model = model; value = model.settings }

    /// A change made elsewhere; one in flight here comes first.
    func follow(_ settings: Core.Settings) { if saving == nil { value = settings } }

    func change(_ edit: (inout Core.Settings) -> Void) {
        edit(&value)
        waits = true
        guard saving == nil else { return }
        saving = Task {
            while waits {
                waits = false
                do { try await model.save(value) } catch {
                    waits = false
                    value = model.settings
                    failure = EngineMessage.text(error)
                }
            }
            saving = nil
        }
    }

    /// Once every change is with the engine.
    func saved() async { await saving?.value }

    func binding<T: Sendable>(_ key: WritableKeyPath<Core.Settings, T> & Sendable) -> Binding<T> {
        Binding { self.value[keyPath: key] } set: { new in self.change { $0[keyPath: key] = new } }
    }

    /// A choice whose "" means the engine's default.
    func binding(_ key: WritableKeyPath<Core.Settings, String> & Sendable, or standard: String) -> Binding<String> {
        Binding { self.value[keyPath: key].isEmpty ? standard : self.value[keyPath: key] } set: { new in self.change { $0[keyPath: key] = new } }
    }
}

extension View {
    /// An error said once, in an alert.
    func failureAlert(_ failure: Binding<String>) -> some View {
        alert("Impossible de terminer", isPresented: Binding { !failure.wrappedValue.isEmpty } set: { if !$0 { failure.wrappedValue = "" } }) {
            Button("OK", role: .cancel) {}
        } message: { Text(verbatim: failure.wrappedValue) }
    }
}

/// A text the user edits in place: saved when they leave it, not at each letter.
struct SavedTextField: View {
    let title: String
    var prompt = ""
    let value: String
    let save: (String) -> Void
    @State private var text = ""
    @FocusState private var typing: Bool

    var body: some View {
        LabeledContent(title) {
            TextField(prompt.isEmpty ? title : prompt, text: $text)
                .multilineTextAlignment(.trailing).focused($typing).submitLabel(.done).onSubmit(commit)
        }
        .onChange(of: value, initial: true) { if !typing { text = value } }
        .onChange(of: typing) { if !typing { commit() } }
        .onDisappear(perform: commit)
    }

    private func commit() {
        let new = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if new != value { save(new) }
    }
}
