import Foundation
import Observation

/// Saves a draft while it is edited: a second after the last edit, one call at a
/// time, each with the revision the one before gave. Every other change of the
/// draft goes through the same queue (run), so none overlaps a save.
@MainActor @Observable
public final class DraftSaver {
    public enum Status: Hashable, Sendable { case saved, saving, unsaved, conflict }

    public private(set) var status = Status.saved
    /// The stored revision, as far as this app knows.
    public private(set) var revision: Int
    /// Why the last save failed; nil once one succeeds.
    public private(set) var failure: (any Error)?
    /// An edit is not saved yet.
    public var isDirty: Bool { edits != saved }

    @ObservationIgnored private var edits = 0
    @ObservationIgnored private var saved = 0
    @ObservationIgnored private var timer: Task<Void, Never>?
    @ObservationIgnored private var tail: Task<Void, Never>?
    @ObservationIgnored private var stopped = false
    @ObservationIgnored private let delay: Duration
    @ObservationIgnored private let save: @MainActor (Int) async throws -> Int

    /// save stores the draft as it is when called, over the revision it is given, and returns the new one.
    public init(revision: Int, delay: Duration = .seconds(1), save: @escaping @MainActor (Int) async throws -> Int) {
        (self.revision, self.delay, self.save) = (revision, delay, save)
    }

    /// The draft was edited.
    public func edited() {
        edits += 1
        if status == .saved { status = .unsaved }
        schedule(delay)
    }

    /// Saves what is not saved; false when it could not.
    @discardableResult public func flush() async -> Bool {
        (try? await enqueue { await self.saveAll() }) ?? false
    }

    /// Saves, then changes the stored draft from its revision on; op returns the
    /// new one. nil when the draft was not saved or changed elsewhere: op did
    /// nothing, and status says why.
    public func run<T: Sendable>(_ op: @escaping @MainActor (Int) async throws -> (revision: Int, value: T)) async throws -> T? {
        try await enqueue {
            guard await self.saveAll() else { return nil }
            do {
                let done = try await op(self.revision)
                self.revision = done.revision
                return done.value
            } catch let e as EngineError where e.is(ErrorCode.staleDraft) {
                self.status = .conflict
                return nil
            }
        }
    }

    /// Takes the draft as stored now. op reads it, and returns its revision and
    /// whether the edits made here are saved over it; nil changes nothing.
    @discardableResult
    public func adopt(_ op: @escaping @MainActor () async throws -> (revision: Int, keepMine: Bool)?) async throws -> Bool {
        try await enqueue {
            guard let latest = try await op() else { return false }
            self.timer?.cancel()
            self.revision = latest.revision
            if latest.keepMine { self.edits += 1 } else { self.saved = self.edits }
            self.status = latest.keepMine ? .unsaved : .saved
            self.failure = nil
            return latest.keepMine ? await self.saveAll() : true
        }
    }

    /// No save starts by itself any more: the draft was sent or deleted.
    public func stop() {
        stopped = true
        timer?.cancel()
    }

    private func schedule(_ after: Duration) {
        timer?.cancel()
        guard !stopped, status != .conflict else { return }
        timer = Task { [weak self] in
            try? await Task.sleep(for: after)
            guard !Task.isCancelled, let self else { return }
            await self.flush()
        }
    }

    private func saveAll() async -> Bool {
        while isDirty, status != .conflict { guard await saveOnce() else { return false } }
        return status != .conflict
    }

    private func saveOnce() async -> Bool {
        let taken = edits
        status = .saving
        do {
            revision = try await save(revision)
            saved = taken
            failure = nil
            status = isDirty ? .unsaved : .saved
            return true
        } catch let e as EngineError where e.is(ErrorCode.staleDraft) {
            status = .conflict
        } catch {
            failure = error
            status = .unsaved
            schedule(delay * 5)
        }
        return false
    }

    /// Runs body after all that was asked before it. A caller that goes away does not stop it.
    private func enqueue<R: Sendable>(_ body: @escaping @MainActor () async throws -> R) async throws -> R {
        let before = tail
        let task = Task { @MainActor in
            await before?.value
            return try await body()
        }
        tail = Task { _ = try? await task.value }
        return try await task.value
    }
}
