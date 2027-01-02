import GodwitKit
import SwiftUI
import UniformTypeIdentifiers

extension UTType {
    /// Mail dragged inside the app: what it is stays in MailDrag, no other app sees it (Info.plist declares the type).
    static let godwitMail = UTType(exportedAs: "org.tranie.godwit.mail")
    static let eml = UTType(filenameExtension: "eml") ?? .emailMessage
}

/// Mail on its way from a list: to a mailbox of the sidebar, or to another app.
@MainActor @Observable
final class MailDrag {
    static let shared = MailDrag()

    struct Load {
        let id = UUID()
        var targets: [MailTarget]
        /// Where the rows are, nil for a search's.
        var mailbox: Mailbox?
        /// Does it as the list they come from does: the next mail opens, the rows leave at once.
        var act: (MailOperation) -> Void
    }

    private(set) var load: Load?
    /// Closes what opened under the drag.
    @ObservationIgnored private var sprung: [String: () -> Void] = [:]

    /// What a drag of these rows carries: for the app, what they are; for another, a mail as the file it
    /// is, several in a zip, and their text.
    func begin(_ rows: [MailRow], from mailbox: Mailbox?, act: @escaping (MailOperation) -> Void) -> NSItemProvider {
        end()
        let new = Load(targets: rows.map(\.target), mailbox: mailbox, act: act)
        load = new
        let (engine, targets, id) = (AppModel.shared.engine, new.targets, new.id)
        let provider = Provider { Task { @MainActor in MailDrag.shared.end(id) } }
        provider.suggestedName = rows.count == 1 ? ReaderText.fileName(rows[0].subject, fallback: "Message") : "\(rows.count) messages"
        // iOS calls these on a queue of its own.
        provider.registerFileRepresentation(for: rows.count == 1 ? .eml : .zip) { @Sendable done in
            nonisolated(unsafe) let done = done
            return MailExport.run { file, error in done(file, false, error) } _: { try await MailExport.file(targets, engine) }
        }
        provider.registerDataRepresentation(for: .utf8PlainText, visibility: .all) { @Sendable done in
            nonisolated(unsafe) let done = done
            return MailExport.run { data, error in done(data, error) } _: { Data(try await MailExport.text(targets, engine).utf8) }
        }
        // Last: a mail being written in this app takes the first that it can, and this one is empty.
        provider.registerDataRepresentation(for: .godwitMail, visibility: .ownProcess) { @Sendable done in
            done(Data(), nil)
            return nil
        }
        return provider
    }

    /// The system keeps the provider for as long as the drag lasts, and says nothing of its end.
    private final class Provider: NSItemProvider, @unchecked Sendable {
        private let ended: @Sendable () -> Void
        init(ended: @escaping @Sendable () -> Void) {
            self.ended = ended
            super.init()
        }
        deinit { ended() }
    }

    private func end(_ id: UUID) { if load?.id == id { end() } }
    private func end() {
        load = nil
        let close = sprung.values
        sprung = [:]
        withAnimation(.snappy) { close.forEach { $0() } }
    }

    /// Opens something while the drag is over it, and closes it with the drag.
    func spring(_ key: String, _ isOpen: Binding<Bool>) {
        guard load != nil, !isOpen.wrappedValue else { return }
        withAnimation(.snappy) { isOpen.wrappedValue = true }
        sprung[key] = { isOpen.wrappedValue = false }
    }

    /// The mail was dropped here.
    func drop(_ op: MailOperation, as act: (() -> Void)? = nil) {
        if let act { act() } else { load?.act(op) }
        end()
    }
}

/// Mail as other apps take it.
enum MailExport {
    /// Runs body for an item provider, and stops it when the other app gives up.
    static func run<T: Sendable>(_ done: @escaping @Sendable (T?, (any Error)?) -> Void, _ body: @escaping @Sendable () async throws -> T) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        let task = Task {
            do {
                let value = try await body()
                progress.completedUnitCount = 1
                done(value, nil)
            } catch { done(nil, error) }
        }
        progress.cancellationHandler = { task.cancel() }
        return progress
    }

    /// The message of each row: its own, or the newest of its conversation.
    private static func messages(_ targets: [MailTarget], _ engine: Engine) async throws -> [Core.MessageSummary] {
        var out: [Core.MessageSummary] = []
        for target in targets {
            if let message = target.message { out.append(message) } else if let last = try await engine.getThread(id: target.threadID).messages.last { out.append(last) }
        }
        return out
    }

    /// The mail as it came, a .eml; several in one zip, each under its subject.
    static func file(_ targets: [MailTarget], _ engine: Engine) async throws -> URL {
        let folder = URL.temporaryDirectory.appending(path: "drag/\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let messages = try await messages(targets, engine)
        let place = messages.count > 1 ? folder.appending(path: "\(messages.count) messages", directoryHint: .isDirectory) : folder
        try FileManager.default.createDirectory(at: place, withIntermediateDirectories: true)
        var files: [URL] = []
        for message in messages {
            let path = try await engine.rawMessageFile(messageID: message.id)
            let name = ReaderText.fileName(message.subject, fallback: "Message")
            var to = place.appending(path: name + ".eml"), n = 1
            while FileManager.default.fileExists(atPath: to.path) {
                n += 1
                to = place.appending(path: "\(name) \(n).eml")
            }
            // The engine's file is the caller's.
            try FileManager.default.moveItem(at: URL(filePath: path), to: to)
            files.append(to)
        }
        guard let first = files.first else { throw CocoaError(.fileNoSuchFile) }
        return files.count == 1 ? first : try zip(place)
    }

    /// The system zips a folder that is read for a transfer.
    private static func zip(_ folder: URL) throws -> URL {
        let to = folder.appendingPathExtension("zip")
        var failure: NSError?
        var result = Result<Void, any Error>.failure(CocoaError(.fileWriteUnknown))
        NSFileCoordinator().coordinate(readingItemAt: folder, options: .forUploading, error: &failure) { url in
            result = Result { try FileManager.default.copyItem(at: url, to: to) }
        }
        if let failure { throw failure }
        try result.get()
        try? FileManager.default.removeItem(at: folder)
        return to
    }

    static func text(_ targets: [MailTarget], _ engine: Engine) async throws -> String {
        var parts: [String] = []
        for message in try await messages(targets, engine) {
            let read = try await engine.getMessageText(id: message.id)
            parts.append("""
                De : \(read.from)
                À : \(read.to.joined(separator: ", "))
                Date : \(read.sentAt.date.formatted(Date.FormatStyle(date: .long, time: .shortened, locale: ListText.french)))
                Objet : \(read.subject)

                \(read.text.trimmingCharacters(in: .whitespacesAndNewlines))
                """)
        }
        return parts.joined(separator: "\n\n———\n\n")
    }

    /// Removes the copies of mail and files that an earlier run made for a drag, a preview, a PDF or another app:
    /// iOS empties this folder when it likes, and a mail that was deleted must not stay there.
    static func sweep() {
        for name in ["drag", "eml", "pdf", "compose", "attachments"] { try? FileManager.default.removeItem(at: URL.temporaryDirectory.appending(path: name)) }
    }
}

/// What the finger holds: the mail, or how many.
struct MailDragCard: View {
    let rows: [MailRow]

    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: rows.count > 1 ? "envelope.stack" : "envelope").foregroundStyle(.tint)
            if rows.count > 1 { Text(verbatim: "\(rows.count) messages").font(.headline) } else if let row = rows.first {
                VStack(alignment: .leading) {
                    Text(verbatim: row.who).font(.headline).lineLimit(1)
                    Text(verbatim: row.subject).font(.subheadline).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            if rows.count > 1 {
                Text(rows.count, format: .number).font(.footnote.weight(.semibold)).monospacedDigit().foregroundStyle(.white)
                    .padding(.horizontal, 8).padding(.vertical, 3).background(.red, in: .capsule)
            }
        }
        .padding(.horizontal, 14).padding(.vertical, 10).frame(maxWidth: 320, alignment: .leading)
        .background(.background, in: .rect(cornerRadius: 14))
        .contentShape(.dragPreview, .rect(cornerRadius: 14))
    }
}

/// A row of the sidebar that takes mail, by the rules of the desktop (app/mail_sidebar.go, canDropOnFolder).
@MainActor
struct MailDrop {
    /// nil for a row that only opens: an account, a section.
    let mailbox: Mailbox?
    var name = ""
    /// What opens when the mail stays over the row.
    var spring: (key: String, isOpen: Binding<Bool>)?

    private var model: AppModel { .shared }

    /// Mail cannot be moved to these: a server keeps drafts and sent mail by itself, and Starred is no folder.
    static func takes(_ folder: Core.Folder) -> Bool { !["drafts", "sent", "flagged", "snoozed"].contains(folder.role) }

    /// What a drop here does; nil when it does nothing, or the engine would refuse it.
    var operation: MailOperation? {
        guard let load = MailDrag.shared.load, let mailbox, mailbox != load.mailbox else { return nil }
        let from = load.mailbox?.role(model) ?? ""
        switch mailbox {
        case .folder(let account, let id):
            guard let folder = model.folders[account]?.first(where: { $0.id == id }), Self.takes(folder), canMove(account),
                  // A mail stays in its account.
                  load.targets.allSatisfy({ $0.accountID == 0 || $0.accountID == account }),
                  // The inbox of every account holds this one's.
                  !(!from.isEmpty && folder.role == from && load.mailbox?.account == nil),
                  !load.targets.allSatisfy({ $0.message.map { $0.folderIDs == [id] } ?? false }) else { return nil }
            return .move(folder)
        case .unified(let role) where ["inbox", "archive", "junk", "trash"].contains(role):
            guard role != from, load.targets.allSatisfy({ canMove($0.accountID) }) else { return nil }
            return switch role { case "inbox": .inbox; case "archive": .archive; case "junk": .junk; default: .trash }
        case .label(let id): return .label(id, true)
        default: return nil
        }
    }

    private func canMove(_ account: Int) -> Bool { model.account(account)?.features["move"]?.level != .unsupported }

    /// The mail was dropped here.
    func perform() {
        guard let op = operation, let load = MailDrag.shared.load else { return }
        if case .label(let id, _) = op {
            MailDrag.shared.drop(op, as: { Task { await label(id, load) } })
        } else { MailDrag.shared.drop(op) }
    }

    /// Puts the label on the mail that lacks it, and says so: the undo takes it off that mail alone.
    private func label(_ id: Int, _ load: MailDrag.Load) async {
        let (engine, actions) = (model.engine, model.actions)
        do {
            let threads = try await engine.threadLabels(threadIDs: load.targets.filter { $0.message == nil }.map(\.threadID))
            let messages = try await engine.messageLabels(ids: load.targets.compactMap { $0.message?.id })
            let without = load.targets.filter { t in
                let on = if let message = t.message { messages[message.id] } else { threads[t.threadID] }
                return !(on ?? []).contains { $0.labelID == id }
            }
            guard !without.isEmpty else { return actions.show(.init(text: "Déjà dans « \(name) »")) }
            guard await actions.perform(.label(id, true), on: without, in: load.mailbox) else { return }
            actions.show(.init(text: without.count > 1 ? "\(without.count) ajoutés à « \(name) »" : "Ajouté à « \(name) »") {
                await actions.perform(.label(id, false), on: without, in: load.mailbox)
            })
        } catch { actions.fail(error) }
    }
}

/// Makes a row of the sidebar a place to drop mail.
private struct DropRow: ViewModifier {
    let drop: MailDrop
    @State private var isTargeted = false

    func body(content: Content) -> some View {
        content
            .frame(maxWidth: .infinity, alignment: .leading)
            .background { if isTargeted { RoundedRectangle(cornerRadius: 10).fill(Color.accentColor.opacity(0.25)).padding(.horizontal, -8).padding(.vertical, -6) } }
            // A little more than the words: the space between two rows is of use too.
            .overlay { DropCatcher(drop: drop, isTargeted: $isTargeted).padding(.vertical, -6) }
    }
}

/// UIKit's own drop, over the row: it says before the drop whether the mail can
/// go there, and a list keeps some drops from SwiftUI. Touches go through it.
private struct DropCatcher: UIViewRepresentable {
    let drop: MailDrop
    @Binding var isTargeted: Bool

    final class Cover: UIView {
        override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
            guard MailDrag.shared.load != nil else { return false }
            // A second finger still opens a mailbox while the first holds the mail.
            if let event, NSStringFromClass(type(of: event)).contains("Touch") { return false }
            return super.point(inside: point, with: event)
        }
    }

    final class Coordinator: NSObject, UIDropInteractionDelegate {
        var row: DropCatcher
        private var hovering: Task<Void, Never>?
        init(_ row: DropCatcher) { self.row = row }

        func dropInteraction(_ interaction: UIDropInteraction, canHandle session: any UIDropSession) -> Bool {
            // The type tells mail from an attachment dragged in the same app.
            MailDrag.shared.load != nil && session.hasItemsConforming(toTypeIdentifiers: [UTType.godwitMail.identifier]) && (row.drop.operation != nil || row.drop.spring != nil)
        }

        func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnter session: any UIDropSession) {
            row.isTargeted = row.drop.operation != nil
            guard let spring = row.drop.spring, !spring.isOpen.wrappedValue else { return }
            hovering = Task {
                try? await Task.sleep(for: .milliseconds(600))
                if !Task.isCancelled { MailDrag.shared.spring(spring.key, spring.isOpen) }
            }
        }

        func dropInteraction(_ interaction: UIDropInteraction, sessionDidUpdate session: any UIDropSession) -> UIDropProposal {
            guard row.drop.operation != nil else { return UIDropProposal(operation: .forbidden) }
            return UIDropProposal(operation: session.allowsMoveOperation ? .move : .copy)
        }

        func dropInteraction(_ interaction: UIDropInteraction, sessionDidExit session: any UIDropSession) { left() }
        func dropInteraction(_ interaction: UIDropInteraction, sessionDidEnd session: any UIDropSession) { left() }
        func dropInteraction(_ interaction: UIDropInteraction, performDrop session: any UIDropSession) {
            left()
            row.drop.perform()
        }

        private func left() {
            hovering?.cancel()
            row.isTargeted = false
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> Cover {
        let view = Cover()
        view.backgroundColor = .clear
        view.isAccessibilityElement = false
        view.addInteraction(UIDropInteraction(delegate: context.coordinator))
        return view
    }

    func updateUIView(_ view: Cover, context: Context) { context.coordinator.row = self }
}

extension View {
    /// Mail can be dropped on this row of the sidebar. spring opens when the mail stays over it.
    @ViewBuilder func takesMail(_ mailbox: Mailbox?, _ name: String = "", spring: (key: String, isOpen: Binding<Bool>)? = nil) -> some View {
        if UIDevice.current.userInterfaceIdiom == .pad { modifier(DropRow(drop: MailDrop(mailbox: mailbox, name: name, spring: spring))) } else { self }
    }

    /// Something that can be dragged out, on the iPad: there is somewhere to drop it.
    @ViewBuilder func dragsOut(_ provider: @escaping () -> NSItemProvider) -> some View {
        if UIDevice.current.userInterfaceIdiom == .pad { onDrag(provider) } else { self }
    }

    /// A row that can be dragged: alone, or with the others chosen.
    @ViewBuilder func dragsMail(_ rows: @escaping () -> [MailRow], from mailbox: Mailbox?, act: @escaping (MailOperation, [MailRow]) -> Void) -> some View {
        if UIDevice.current.userInterfaceIdiom == .pad {
            onDrag {
                let rows = rows()
                return MailDrag.shared.begin(rows, from: mailbox) { act($0, rows) }
            } preview: { MailDragCard(rows: rows()) }
        } else { self }
    }
}
