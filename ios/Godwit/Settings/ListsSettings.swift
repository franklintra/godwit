import GodwitKit
import SwiftUI

/// The user's views: their order, their name, and which there are.
struct ViewSettings: View {
    @Environment(AppModel.self) private var model
    @State private var order: [Core.SavedView] = []
    @State private var templates: [Core.ViewTemplate] = []
    @State private var renamed: Core.SavedView?
    @State private var removed: Core.SavedView?
    @State private var asksSender: Core.ViewTemplate?
    @State private var text = ""
    @State private var failure = ""

    var body: some View {
        lists
            .toolbar { EditButton().disabled(order.count < 2) }
            .onChange(of: model.views, initial: true) { order = model.views }
            .task { templates = (try? await model.engine.viewTemplates()) ?? [] }
            .failureAlert($failure)
            .alert("Renommer la vue", isPresented: isSet($renamed), presenting: renamed) { view in
                TextField("Nom", text: $text)
                Button("Renommer") { rename(view) }
                Button("Annuler", role: .cancel) {}
            }
            .background { questions }
    }

    private var questions: some View {
        Color.clear
            .alert("De qui viennent les messages ?", isPresented: isSet($asksSender), presenting: asksSender) { template in
                TextField("Adresse ou domaine", text: $text).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button("Ajouter") { save(template, sender: text.trimmingCharacters(in: .whitespaces)) }
                Button("Annuler", role: .cancel) {}
            }
            .alert("Supprimer cette vue ?", isPresented: isSet($removed), presenting: removed) { view in
                Button("Supprimer", role: .destructive) { run { try await model.engine.deleteView(id: view.id) } }
                Button("Annuler", role: .cancel) {}
            } message: { Text(verbatim: $0.name) }
    }

    private func isSet<T: Sendable>(_ item: Binding<T?>) -> Binding<Bool> {
        Binding { item.wrappedValue != nil } set: { if !$0 { item.wrappedValue = nil } }
    }

    private func rename(_ view: Core.SavedView) {
        var view = view
        view.name = text
        run { _ = try await model.engine.saveView(b: view) }
    }

    private var lists: some View {
        List {
            Section {
                if order.isEmpty { Text("Aucune vue").foregroundStyle(.secondary) }
                ForEach(order, id: \.id) { view in
                    row(view.name, view.icon).contextMenu { actions(view) }.swipeActions { actions(view) }
                }
                .onMove { from, to in
                    order.move(fromOffsets: from, toOffset: to)
                    let ids = order.map(\.id)
                    run { try await model.engine.reorderViews(ids: ids) }
                }
            } footer: { Text("Supprimer une vue ne supprime aucun message. Les conditions d'une vue se modifient sur le Mac.") }
            Section("Ajouter") {
                ForEach(templates, id: \.id) { template in
                    Button { add(template) } label: { row(template.name, template.icon) }
                }
            }
        }
    }

    private func row(_ name: String, _ icon: String) -> some View {
        Label { Text(verbatim: name) } icon: { Image(systemName: SettingsPalette.symbol(icon) ?? "rectangle.stack") }
    }

    @ViewBuilder private func actions(_ view: Core.SavedView) -> some View {
        Button("Supprimer", systemImage: "trash", role: .destructive) { removed = view }
        Button("Renommer", systemImage: "pencil") { text = view.name; renamed = view }
    }

    /// The template for one correspondent leaves the address to fill in.
    private func add(_ template: Core.ViewTemplate) {
        if template.doc.conditions.contains(where: { $0.field == "from" && $0.value.isEmpty }) { text = ""; asksSender = template } else { save(template, sender: "") }
    }

    private func save(_ template: Core.ViewTemplate, sender: String) {
        var view = Core.SavedView()
        (view.name, view.icon, view.doc) = (sender.isEmpty ? template.name : sender, template.icon, template.doc)
        for i in view.doc.conditions.indices where view.doc.conditions[i].field == "from" && view.doc.conditions[i].value.isEmpty { view.doc.conditions[i].value = sender }
        run { _ = try await model.engine.saveView(b: view) }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        Task { do { try await body() } catch { order = model.views; failure = EngineMessage.text(error) } }
    }
}

struct LabelSettings: View {
    @Environment(AppModel.self) private var model
    @State private var order: [Core.Label] = []
    @State private var opened: Opened?
    @State private var failure = ""

    fileprivate struct Opened: Identifiable { let id: Int; var input: Core.LabelInput; var count = 0 }

    var body: some View {
        List {
            Section {
                ForEach(order, id: \.id) { label in
                    Button { opened = .init(id: label.id, input: label.input, count: label.count) } label: {
                        Label {
                            Text(verbatim: label.name).foregroundStyle(Color.primary)
                        } icon: {
                            Image(systemName: SettingsPalette.symbol(label.icon) ?? "tag").foregroundStyle(SettingsPalette.colour(label.color))
                        }
                        .badge(label.count)
                    }
                }
                .onMove { from, to in
                    order.move(fromOffsets: from, toOffset: to)
                    let ids = order.map(\.id)
                    Task { do { try await model.engine.reorderLabels(ids: ids) } catch { order = model.labels; failure = EngineMessage.text(error) } }
                }
                Button("Nouvelle étiquette", systemImage: "plus") {
                    var input = Core.LabelInput()
                    (input.color, input.icon) = ("blue", "folder-3")
                    opened = .init(id: 0, input: input)
                }
            }
        }
        .toolbar { EditButton().disabled(order.count < 2) }
        .onChange(of: model.labels, initial: true) { order = model.labels }
        .failureAlert($failure)
        .sheet(item: $opened) { LabelEditor(id: $0.id, input: $0.input, count: $0.count) }
    }
}

private extension Core.Label {
    /// All of it: an update replaces every field, the description included.
    var input: Core.LabelInput {
        var i = Core.LabelInput()
        (i.name, i.description, i.color, i.icon) = (name, description, color, icon)
        return i
    }
}

private struct LabelEditor: View {
    let id: Int
    @State var input: Core.LabelInput
    let count: Int
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var asksRemoval = false
    @State private var failure = ""

    var body: some View {
        NavigationStack {
            Form {
                Section("Nom") { TextField("Nom", text: $input.name) }
                Section("Couleur") {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 44), spacing: 8)], spacing: 8) {
                        ForEach(SettingsPalette.colours, id: \.self) { name in
                            Button { input.color = name } label: {
                                Circle().fill(SettingsPalette.colour(name)).frame(width: 32, height: 32)
                                    .overlay { if name == input.color { Image(systemName: "checkmark").font(.footnote.bold()).foregroundStyle(.white) } }
                                    .frame(width: 44, height: 44).contentShape(.rect)
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel(SettingsPalette.colourName(name)).accessibilityAddTraits(name == input.color ? .isSelected : [])
                        }
                    }
                }
                Section("Icône") { IconGrid(selected: input.icon, colour: SettingsPalette.colour(input.color)) { input.icon = $0 } }
                if id != 0 { Section { Button("Supprimer l'étiquette", role: .destructive) { asksRemoval = true } } }
            }
            .disabled(busy)
            .navigationTitle(id == 0 ? "Nouvelle étiquette" : "Étiquette").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", systemImage: "xmark", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button("Enregistrer", action: save).disabled(name.isEmpty || name.unicodeScalars.count > 32) }
            }
            .confirmationDialog("Supprimer « \(input.name) » ?", isPresented: $asksRemoval, titleVisibility: .visible) {
                Button("Supprimer l'étiquette", role: .destructive) { run { try await model.engine.deleteLabel(id: id) } }
            } message: { if count > 0 { Text("Elle sera retirée de \(PairingUI.count(count, "message")). Les messages restent.") } }
            .failureAlert($failure)
        }
    }

    private var name: String { input.name.trimmingCharacters(in: .whitespaces) }

    private func save() {
        run { if id == 0 { _ = try await model.engine.createLabel(in: input) } else { _ = try await model.engine.updateLabel(id: id, in: input) } }
    }

    private func run(_ body: @escaping () async throws -> Void) {
        busy = true
        Task {
            do { try await body(); dismiss() } catch { failure = EngineMessage.text(error) }
            busy = false
        }
    }
}
