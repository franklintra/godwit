import GodwitKit
import SwiftUI

/// The labels of some mail: a tap puts one on, or takes it off.
struct LabelSheet: View {
    private let targets: [MailTarget]
    private let perform: ((MailOperation) async -> Void)?

    private enum Mark { case none, some, all }
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var marks: [Int: Mark]?

    init(threadIDs: [Int]) { (targets, perform) = (threadIDs.map { MailTarget(threadID: $0) }, nil) }
    init(targets: [MailTarget], perform: @escaping (MailOperation) async -> Void) { (self.targets, self.perform) = (targets, perform) }

    var body: some View {
        NavigationStack {
            Group {
                if model.labels.isEmpty {
                    ContentUnavailableView("Aucune étiquette", systemImage: "tag", description: Text("Créez vos étiquettes dans les réglages."))
                } else if let marks {
                    List(model.labels, id: \.id) { label in row(label, marks[label.id] ?? .none) }.listStyle(.plain)
                } else { ProgressView() }
            }
            .navigationTitle("Étiquettes").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK") { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
        .task { await read() }
    }

    private func row(_ label: Core.Label, _ mark: Mark) -> some View {
        Button {
            let on = mark != .all
            marks?[label.id] = on ? .all : Mark.none
            Task {
                let op = MailOperation.label(label.id, on)
                if let perform { await perform(op) } else { await model.actions.perform(op, on: targets, in: model.actions.mailbox) }
                await read()
            }
        } label: {
            HStack {
                Label { Text(verbatim: label.name).foregroundStyle(Color.primary) } icon: {
                    Image(systemName: SettingsPalette.symbol(label.icon) ?? "folder").foregroundStyle(SettingsPalette.colour(label.color))
                }
                Spacer()
                switch mark {
                case .all: Image(systemName: "checkmark").fontWeight(.semibold).accessibilityHidden(true)
                case .some: Image(systemName: "minus").foregroundStyle(.secondary).accessibilityLabel("Sur une partie")
                case .none: EmptyView()
                }
            }
        }
        .accessibilityAddTraits(mark == .all ? .isSelected : [])
    }

    private func read() async {
        let threads = targets.filter { $0.message == nil }.map(\.threadID), messages = targets.compactMap { $0.message?.id }
        do {
            var applied: [[Core.AppliedLabel]] = []
            if !threads.isEmpty {
                let found = try await model.engine.threadLabels(threadIDs: threads)
                applied += threads.map { found[$0] ?? [] }
            }
            if !messages.isEmpty {
                let found = try await model.engine.messageLabels(ids: messages)
                applied += messages.map { found[$0] ?? [] }
            }
            var marks: [Int: Mark] = [:]
            for label in model.labels {
                let n = applied.count { $0.contains { $0.labelID == label.id } }
                marks[label.id] = n == 0 ? Mark.none : n == applied.count ? .all : .some
            }
            self.marks = marks
        } catch {
            if marks == nil { marks = [:] }
            model.actions.fail(error)
        }
    }
}
