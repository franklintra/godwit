import GodwitKit
import QuickLook
import SwiftUI
import UniformTypeIdentifiers

/// The attachments of the mails on screen: their downloads, and the copies
/// other apps and Quick Look get.
@MainActor @Observable
final class ReaderFiles {
    /// The attachments on their way.
    private(set) var loading: Set<Int> = []
    @ObservationIgnored private var tasks: [Int: Task<[URL], any Error>] = [:]
    @ObservationIgnored private let engine: Engine
    /// Set for a mail of the archive: its number and its files, which have their place in it as id.
    @ObservationIgnored private let archived: (mail: Int, files: [Core.ArchivedFile])?

    // The engine's cache names files by their content; a copy has the mail's name.
    private nonisolated static let folder: URL = {
        let dir = URL.temporaryDirectory.appending(path: "attachments")
        try? FileManager.default.removeItem(at: dir) // the last launch's
        return dir
    }()

    init(engine: Engine) { (self.engine, archived) = (engine, nil) }
    init(engine: Engine, archived mail: Core.ArchivedMail) { (self.engine, archived) = (engine, (mail.id, mail.attachments)) }

    /// The archive's files as the views below take them.
    static func infos(_ files: [Core.ArchivedFile]) -> [Core.AttachmentInfo] {
        files.enumerated().map { i, file in
            var info = Core.AttachmentInfo()
            (info.id, info.filename, info.contentType, info.size) = (i, file.name, file.contentType, file.size)
            return info
        }
    }

    /// Copies of the attachments under their own names, downloaded first if
    /// needed over one connection. The engine tells when each file is there, not
    /// how far it is.
    func copies(of files: [Core.AttachmentInfo]) async throws -> [URL] {
        let ids = files.map(\.id)
        let task = Task { [engine, archived] in
            var out: [URL] = []
            if let archived {
                for info in files {
                    let path = try await engine.archivedAttachment(id: archived.mail, file: archived.files[info.id].id)
                    out.append(try await Task.detached { try Self.copy(path, info, in: "archive/\(archived.mail)") }.value)
                    loading.remove(info.id)
                }
                return out
            }
            for try await file in engine.fetchAttachmentsStream(attachmentIDs: ids) {
                let info = file.info, path = file.path
                out.append(try await Task.detached { try Self.copy(path, info) }.value)
                loading.remove(info.id)
            }
            try Task.checkCancellation()
            return out
        }
        for id in ids {
            loading.insert(id)
            tasks[id] = task
        }
        defer { for id in ids where tasks[id] == task { loading.remove(id); tasks[id] = nil } }
        return try await withTaskCancellationHandler { try await task.value } onCancel: { task.cancel() }
    }

    func cancel(_ id: Int) { tasks[id]?.cancel() }

    /// An attachment on its way to another app or to a mail being written: it is downloaded when it is dropped.
    func dragged(_ file: Core.AttachmentInfo) -> NSItemProvider {
        let provider = NSItemProvider(), name = Self.name(file)
        // The system adds the type's extension to the name.
        provider.suggestedName = (name as NSString).deletingPathExtension
        provider.registerFileRepresentation(for: UTType(filenameExtension: (name as NSString).pathExtension) ?? .data) { @Sendable done in
            nonisolated(unsafe) let done = done
            return MailExport.run { url, error in done(url, false, error) } _: {
                guard let url = try await self.copies(of: [file]).first else { throw CocoaError(.fileNoSuchFile) }
                return url
            }
        }
        return provider
    }

    private nonisolated static func copy(_ path: String, _ info: Core.AttachmentInfo, in place: String = "mail") throws -> URL {
        let dir = folder.appending(path: "\(place)/\(info.id)")
        let to = dir.appending(path: name(info))
        if FileManager.default.fileExists(atPath: to.path) { return to }
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        try FileManager.default.copyItem(at: URL(filePath: path), to: to)
        return to
    }

    /// The attachment's own name made safe, with its type's extension when it
    /// has none: Quick Look goes by it (core's AttachmentName).
    nonisolated static func name(_ info: Core.AttachmentInfo) -> String {
        let name = ReaderText.fileName(info.filename, fallback: "Pièce jointe")
        guard (name as NSString).pathExtension.isEmpty else { return name }
        let mime = info.contentType.prefix { $0 != ";" }.trimmingCharacters(in: .whitespaces).lowercased()
        if mime == "message/rfc822" { return name + ".eml" }
        guard mime != "application/octet-stream", let ext = UTType(mimeType: mime)?.preferredFilenameExtension else { return name }
        return name + "." + ext
    }

    nonisolated static func icon(_ info: Core.AttachmentInfo) -> String {
        let ext = (name(info) as NSString).pathExtension
        guard let type = UTType(filenameExtension: ext) else { return "doc" }
        if type.conforms(to: .image) { return "photo" }
        if type.conforms(to: .movie) { return "film" }
        if type.conforms(to: .audio) { return "waveform" }
        if type.conforms(to: .pdf) { return "doc.richtext" }
        if type.conforms(to: .spreadsheet) || type.conforms(to: .commaSeparatedText) { return "tablecells" }
        if type.conforms(to: .presentation) { return "rectangle.on.rectangle" }
        if type.conforms(to: .archive) { return "doc.zipper" }
        if type.conforms(to: .calendarEvent) { return "calendar" }
        if type.conforms(to: .contact) { return "person.crop.square" }
        if type.conforms(to: .emailMessage) { return "envelope" }
        return type.conforms(to: .text) ? "doc.plaintext" : "doc"
    }
}

/// The attachments in one line above the body, the files before the images the
/// body shows.
struct ReaderAttachments: View {
    let files: [Core.AttachmentInfo]
    let state: ReaderFiles
    let preview: (Core.AttachmentInfo) -> Void
    let export: ([Core.AttachmentInfo], _ save: Bool) -> Void

    private var all: [Core.AttachmentInfo] { files.filter { !$0.inline } + files.filter(\.inline) }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if files.count > 1 {
                HStack {
                    Text(verbatim: "\(files.count) pièces jointes · \(ReaderWords.size(files.reduce(0) { $0 + $1.size }))")
                        .font(.footnote).foregroundStyle(.secondary)
                    Spacer()
                    Menu {
                        Button("Tout enregistrer dans Fichiers", systemImage: "folder") { export(all, true) }
                        Button("Tout partager", systemImage: "square.and.arrow.up") { export(all, false) }
                    } label: {
                        Image(systemName: "ellipsis.circle").frame(minWidth: 44, minHeight: 44)
                    }
                    .accessibilityLabel("Toutes les pièces jointes")
                }
                .padding(.horizontal)
            }
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) { ForEach(all, id: \.id) { chip($0) } }.padding(.horizontal)
            }
        }
    }

    private func chip(_ file: Core.AttachmentInfo) -> some View {
        let loading = state.loading.contains(file.id), name = ReaderFiles.name(file)
        return Button { loading ? state.cancel(file.id) : preview(file) } label: {
            HStack(spacing: 8) {
                if loading { ProgressView().frame(width: 24) } else {
                    Image(systemName: ReaderFiles.icon(file)).font(.title3).foregroundStyle(.tint).frame(width: 24)
                }
                VStack(alignment: .leading) {
                    Text(verbatim: name).font(.subheadline).lineLimit(1).truncationMode(.middle)
                    Text(verbatim: loading ? "Téléchargement…" : ReaderWords.size(file.size)).font(.caption).foregroundStyle(.secondary)
                }
            }
            .frame(maxWidth: 220, minHeight: 44)
            .padding(.horizontal, 12).padding(.vertical, 4)
            .background(.fill.tertiary, in: .rect(cornerRadius: 12))
        }
        .buttonStyle(.plain)
        .contentShape(.hoverEffect, .rect(cornerRadius: 12)).hoverEffect(.highlight)
        .dragsOut { state.dragged(file) }
        .contextMenu {
            Button("Aperçu", systemImage: "eye") { preview(file) }
            Button("Partager", systemImage: "square.and.arrow.up") { export([file], false) }
            Button("Enregistrer dans Fichiers", systemImage: "folder") { export([file], true) }
        }
        .accessibilityLabel("Pièce jointe \(name), \(ReaderWords.size(file.size))")
        .accessibilityHint(loading ? "Annule le téléchargement" : "Affiche un aperçu")
    }
}

/// The share sheet, or Files' « Enregistrer ».
struct ReaderExport: UIViewControllerRepresentable {
    let urls: [URL]
    let save: Bool

    func makeUIViewController(context: Context) -> UIViewController {
        if save { return UIDocumentPickerViewController(forExporting: urls, asCopy: true) }
        let share = UIActivityViewController(activityItems: urls, applicationActivities: nil)
        // iOS ends an app that saves to Photos without saying why it may.
        if Bundle.main.object(forInfoDictionaryKey: "NSPhotoLibraryAddUsageDescription") == nil { share.excludedActivityTypes = [.saveToCameraRoll] }
        return share
    }
    func updateUIViewController(_ controller: UIViewController, context: Context) {}
}
