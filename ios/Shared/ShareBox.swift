import UIKit

/// What the share extension hands to the app. The words are in the shared
/// keychain; files are too big for it and travel on a pasteboard that only the
/// apps of the team can open.
enum ShareBox {
    struct Share: Codable, Identifiable {
        var id = UUID()
        var date = Date.now
        var subject = ""
        var text = ""
        var files: [String] = []
    }

    struct File: Sendable {
        var name: String
        var data: Data
    }

    /// The pasteboard server holds every byte in memory, and mail servers refuse more anyway.
    static let limit = 50 << 20
    /// How long a share waits for the app to be opened.
    static let life: TimeInterval = 24 * 3600

    private static let type = "org.tranie.godwit.file"
    private static func board(_ share: Share) -> UIPasteboard.Name { .init("org.tranie.godwit.share." + share.id.uuidString) }

    static var isEmpty: Bool { waiting.isEmpty }
    private static var waiting: [Share] { SharedStore.get(.shares) ?? [] }

    /// Whether everything is in the box.
    static func put(_ share: Share, files: [File]) -> Bool {
        var share = share
        share.files = files.map(\.name)
        if !files.isEmpty {
            guard let board = UIPasteboard(name: board(share), create: true) else { return false }
            board.setItems(files.map { [type: $0.data] }, options: [.localOnly: true, .expirationDate: Date.now + life])
            guard board.numberOfItems == files.count else { return false }
        }
        return SharedStore.set(waiting + [share], .shares)
    }

    /// The oldest share, which leaves the box. Fewer files than share.files means that the system lost them.
    static func take() -> (share: Share, files: [File])? {
        var left = waiting
        while !left.isEmpty {
            let share = left.removeFirst()
            SharedStore.set(left.isEmpty ? nil : left, .shares)
            defer { UIPasteboard.remove(withName: board(share)) }
            guard share.date > .now - life else { continue }
            guard !share.files.isEmpty else { return (share, []) }
            let board = UIPasteboard(name: board(share), create: false)
            let files = share.files.enumerated().compactMap { i, name in
                board?.data(forPasteboardType: type, inItemSet: [i])?.first.map { File(name: name, data: $0) }
            }
            return (share, files)
        }
        return nil
    }
}
