import GodwitKit
import SwiftUI

/// The drafts being written, one session for each: a draft opened a second time,
/// in a window or in a sheet, is the same text, saved once.
@MainActor
final class OpenDrafts {
    static let shared = OpenDrafts()

    private struct Entry { var session: DraftSession; var views = 0; var isMoving = false }
    private var entries: [Int: Entry] = [:]

    /// The session of a sheet or a window that opens; it is given back with `leave`.
    func session(for request: ComposeRequest, _ model: AppModel) async -> DraftSession {
        if case .draft(let id) = request.start {
            if entries[id] == nil { entries[id] = Entry(session: DraftSession(model: model)) }
            entries[id]?.views += 1
            entries[id]?.isMoving = false
            guard let session = entries[id]?.session else { return DraftSession(model: model) }
            await session.open(request)
            // One that did not open is read again the next time.
            if session.phase != .ready { forget(session) }
            return session
        }
        let session = DraftSession(model: model)
        await session.open(request)
        if session.phase == .ready { entries[session.draft.id] = Entry(session: session, views: 1) }
        return session
    }

    /// The draft goes to another window: closing this view does not end it.
    func move(_ session: DraftSession) {
        let id = session.draft.id
        entries[id]?.isMoving = true
        Task {
            // iOS can refuse a window. Nothing of what was written is lost then.
            try? await Task.sleep(for: .seconds(10))
            if entries[id]?.isMoving == true { await end(id) }
        }
    }

    /// A view that showed the draft is gone without the user having ended it.
    func leave(_ session: DraftSession) async {
        let id = session.draft.id
        guard entries[id]?.session === session else { await session.vanish(); return }
        entries[id]?.views -= 1
        if let entry = entries[id], entry.views <= 0, !entry.isMoving { await end(id) }
    }

    /// The window of a draft is gone: for good when the user closed it, else iOS opens it again later.
    func left(_ id: Int, forGood: Bool) async {
        guard let entry = entries[id] else { return }
        if forGood { await leave(entry.session) } else {
            await entry.session.saver?.flush()
            // Its next window reads it again: another device can have changed it by then.
            if entry.views <= 1, entry.session.saver?.isDirty != true { entry.session.rest(); entries[id] = nil }
        }
    }

    private func end(_ id: Int) async {
        guard let entry = entries.removeValue(forKey: id) else { return }
        await entry.session.vanish()
    }

    /// Sent, deleted or stored: the next one to open it reads it from the engine.
    func forget(_ session: DraftSession) { entries = entries.filter { $0.value.session !== session } }
}
