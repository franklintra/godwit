import CoreTransferable
import GodwitKit
import UniformTypeIdentifiers

/// A copy of a file the user picked, dropped or took, alone in a folder of its
/// own: the engine attaches it under its name, then the copy goes.
struct PickedFile: Transferable, Sendable {
    let url: URL
    /// Over the limit: it was not copied. Not an error, as a drop would then say nothing.
    var isTooLarge = false
    var name: String { url.lastPathComponent }

    /// The engine's own limit (core MaxMessageBytes).
    static let limit = 25 << 20

    static var transferRepresentation: some TransferRepresentation {
        // The first that fits wins: a photo as a picture, anything else as the file it is.
        FileRepresentation(importedContentType: .image) { try copy($0.file) }
        FileRepresentation(importedContentType: .movie) { try copy($0.file) }
        FileRepresentation(importedContentType: .pdf) { try copy($0.file) }
        FileRepresentation(importedContentType: .data) { try copy($0.file) }
    }

    init(named name: String, _ write: (URL) throws -> Void) throws {
        let clean = name.replacing("/", with: "-")
        let folder = URL.temporaryDirectory.appending(path: "compose/\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        url = folder.appending(path: clean.isEmpty || clean.hasPrefix(".") ? "Fichier\(clean)" : clean)
        do { try write(url) } catch { try? FileManager.default.removeItem(at: folder); throw error }
    }

    private init(tooLarge url: URL) { (self.url, isTooLarge) = (url, true) }

    static func copy(_ source: URL, name: String? = nil) throws -> PickedFile {
        let size = try source.resourceValues(forKeys: [.fileSizeKey, .isDirectoryKey])
        if size.isDirectory == true { throw EngineError(message: "Un dossier ne peut pas être joint. Compressez-le d'abord.") }
        if size.fileSize ?? 0 > limit { return PickedFile(tooLarge: source) }
        return try PickedFile(named: name ?? source.lastPathComponent) { try FileManager.default.copyItem(at: source, to: $0) }
    }

    /// Off the main thread: a file of iCloud Drive may have to come first.
    static func copy(of source: URL, name: String? = nil) async throws -> PickedFile {
        try await Task.detached(priority: .userInitiated) {
            let scoped = source.startAccessingSecurityScopedResource()
            defer { if scoped { source.stopAccessingSecurityScopedResource() } }
            var failure: NSError?
            var result: Result<PickedFile, any Error>?
            NSFileCoordinator().coordinate(readingItemAt: source, error: &failure) { url in result = Result { try copy(url, name: name) } }
            guard let result else { throw failure ?? CocoaError(.fileReadUnknown) }
            return try result.get()
        }.value
    }

    func remove() { if !isTooLarge { try? FileManager.default.removeItem(at: url.deletingLastPathComponent()) } }
}

/// Only an image: a paste of text stays the text view's.
struct PickedImage: Transferable, Sendable {
    let file: PickedFile
    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .image) { PickedImage(file: try PickedFile.copy($0.file)) }
    }
}
