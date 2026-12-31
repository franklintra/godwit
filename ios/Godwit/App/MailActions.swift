import GodwitKit
import SwiftUI

/// What the user does to conversations, each with its undo.
@MainActor @Observable
final class MailActions {
    struct Done: Identifiable {
        let id = UUID()
        var text: LocalizedStringKey
        var undo: (() async -> Void)?
        /// How long it shows.
        var seconds = 6.0
    }

    /// The last action, shown by UndoToast until it is replaced or times out.
    private(set) var last: Done?
    var failure: String?

    @ObservationIgnored private unowned let model: AppModel
    private var engine: Engine { model.engine }

    init(model: AppModel) { self.model = model }

    func archive(_ threads: [Int]) async {
        await run {
            let undo = try await self.engine.archiveThreads(threadIDs: threads)
            return Done(text: "Archivé") { try? await self.engine.undoArchiveThreads(u: undo) }
        }
    }

    func trash(_ threads: [Int]) async {
        await run {
            let ids = try await self.messageIDs(threads)
            try await self.engine.delete(ids: ids)
            return Done(text: "Supprimé") { try? await self.engine.moveToRole(ids: ids, role: "inbox") }
        }
    }

    func junk(_ threads: [Int]) async {
        await run {
            let ids = try await self.messageIDs(threads)
            try await self.engine.moveToRole(ids: ids, role: "junk")
            return Done(text: "Déplacé dans les indésirables") { try? await self.engine.moveToRole(ids: ids, role: "inbox") }
        }
    }

    func setRead(_ read: Bool, _ threads: [Int]) async { await flag(#"\Seen"#, read, threads) }
    func setStarred(_ on: Bool, _ threads: [Int]) async { await flag(#"\Flagged"#, on, threads) }

    /// Shows an action done elsewhere (a send with its undo).
    func show(_ done: Done) { last = done }
    func dismiss(_ id: UUID) { if last?.id == id { last = nil } }

    func undo() async {
        guard let done = last else { return }
        last = nil
        await done.undo?()
    }

    private func flag(_ flag: String, _ on: Bool, _ threads: [Int]) async {
        await run {
            let ids = try await self.messageIDs(threads)
            try await self.engine.setFlags(ids: ids, add: on ? [flag] : [], remove: on ? [] : [flag])
            return nil
        }
    }

    private func messageIDs(_ threads: [Int]) async throws -> [Int] {
        var ids: [Int] = []
        for id in threads { ids += try await engine.getThread(id: id).messages.map(\.id) }
        return ids
    }

    private func run(_ body: () async throws -> Done?) async {
        do { if let done = try await body() { last = done } } catch { failure = error.localizedDescription }
    }
}

/// « Archivé · Annuler », for a few seconds.
struct UndoToast: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        if let done = model.actions.last {
            HStack(spacing: 16) {
                Text(done.text)
                if done.undo != nil { Button("Annuler") { Task { await model.actions.undo() } }.fontWeight(.semibold) }
            }
            .padding(.horizontal, 20).padding(.vertical, 12)
            .glassEffect()
            .padding(.bottom, 12)
            .transition(.move(edge: .bottom).combined(with: .opacity))
            .task(id: done.id) {
                try? await Task.sleep(for: .seconds(done.seconds))
                if !Task.isCancelled { model.actions.dismiss(done.id) }
            }
        }
    }
}
