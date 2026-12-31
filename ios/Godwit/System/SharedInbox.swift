import Foundation
import GodwitKit

/// What the share extension left for the app (ShareBox), as a new mail.
enum SharedInbox {
    /// The oldest share, or nil when there is none. Its files are copies of the
    /// app's: the draft takes its own, so they go the next day.
    @MainActor static func take() -> ComposeRequest? {
        guard let (share, files) = ShareBox.take() else { return nil }
        var request = ComposeRequest.new()
        request.subject = share.subject
        request.text = share.text
        request.files = copies(files, of: share)
        if request.files.count < share.files.count {
            AppModel.shared.actions.failure = "Des fichiers partagés n'ont pas pu être repris. Partagez-les à nouveau."
        }
        return request
    }

    private static let folder = URL.cachesDirectory.appending(path: "Shared", directoryHint: .isDirectory)

    private static func copies(_ files: [ShareBox.File], of share: ShareBox.Share) -> [URL] {
        files.enumerated().compactMap { i, file in
            // One folder each: two photos may have one name.
            let place = folder.appending(path: "\(share.id.uuidString)/\(i)", directoryHint: .isDirectory)
            let url = place.appending(path: file.name.replacing("/", with: "-"))
            do {
                try FileManager.default.createDirectory(at: place, withIntermediateDirectories: true)
                try file.data.write(to: url)
                return url
            } catch { return nil }
        }
    }

    /// Removes the copies of the shares of the days before.
    static func sweep() {
        let old = Date.now - ShareBox.life
        let shares = (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: [.creationDateKey])) ?? []
        for share in shares where ((try? share.resourceValues(forKeys: [.creationDateKey]))?.creationDate ?? .distantPast) < old {
            try? FileManager.default.removeItem(at: share)
        }
    }
}
