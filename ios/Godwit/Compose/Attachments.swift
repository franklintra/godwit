import GodwitKit
import PhotosUI
import QuickLook
import SwiftUI
import UniformTypeIdentifiers
import VisionKit

/// The files of the draft, and those on their way.
struct AttachmentRows: View {
    let session: DraftSession
    @State private var preview: URL?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(session.files, id: \.id) { file in
                HStack(spacing: 12) {
                    Button { Task { preview = await session.preview(file) } } label: {
                        HStack(spacing: 12) {
                            Image(systemName: Self.symbol(file)).font(.title2).foregroundStyle(.tint).frame(width: 32)
                            VStack(alignment: .leading) {
                                Text(verbatim: file.filename).lineLimit(1).truncationMode(.middle)
                                Text(Int64(file.size), format: .byteCount(style: .file)).font(.caption).foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 0)
                        }
                        .contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("Ouvre un aperçu")
                    Button("Supprimer \(file.filename)", systemImage: "xmark.circle.fill") { Task { await session.remove(file) } }
                        .labelStyle(.iconOnly)
                        .foregroundStyle(.secondary)
                        .frame(width: 44, height: 44)
                        .disabled(session.isLocked)
                }
                .padding(.leading, 12)
                .frame(minHeight: 52)
                .background(.fill.quaternary, in: .rect(cornerRadius: 12))
            }
            ForEach(session.incoming) { file in
                HStack(spacing: 12) {
                    ProgressView().frame(width: 32)
                    VStack(alignment: .leading) {
                        Text(verbatim: file.name).lineLimit(1).truncationMode(.middle)
                        if let progress = file.progress { ProgressView(progress).progressViewStyle(.linear).labelsHidden() }
                    }
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 52)
                .background(.fill.quaternary, in: .rect(cornerRadius: 12))
                .accessibilityElement(children: .combine)
                .accessibilityLabel(Text(verbatim: "Ajout de \(file.name)"))
            }
            if let problem = session.attachmentProblem {
                Label { Text(verbatim: problem) } icon: { Image(systemName: "exclamationmark.triangle.fill") }.font(.footnote).foregroundStyle(.red)
            }
            // A file grows by a third in a mail.
            if session.files.reduce(0, { $0 + $1.size }) / 3 * 4 > PickedFile.limit {
                Label("Le message dépassera 25 Mo avec ces pièces jointes et ne partira pas.", systemImage: "exclamationmark.triangle.fill")
                    .font(.footnote).foregroundStyle(.orange)
            }
        }
        .padding(.horizontal)
        .quickLookPreview($preview)
    }

    private static func symbol(_ file: Core.DraftAttachment) -> String {
        guard let type = UTType(filenameExtension: (file.filename as NSString).pathExtension) else { return "doc" }
        if type.conforms(to: .image) { return "photo" }
        if type.conforms(to: .movie) { return "film" }
        if type.conforms(to: .audio) { return "waveform" }
        if type.conforms(to: .pdf) { return "doc.richtext" }
        if type.conforms(to: .archive) { return "doc.zipper" }
        if type.conforms(to: .spreadsheet) { return "tablecells" }
        return "doc"
    }
}

/// Where a file comes from.
enum AttachmentSource: Hashable {
    case photos, camera, scanner, files

    /// iOS ends an app that opens the camera without saying why in its Info.plist.
    private static let mayUseCamera = Bundle.main.object(forInfoDictionaryKey: "NSCameraUsageDescription") != nil

    @MainActor var isAvailable: Bool {
        switch self {
        case .photos, .files: true
        case .camera: Self.mayUseCamera && UIImagePickerController.isSourceTypeAvailable(.camera)
        case .scanner: Self.mayUseCamera && VNDocumentCameraViewController.isSupported
        }
    }
}

/// The paperclip: photos, camera, scanner, files and an image of the pasteboard.
struct AttachMenu: View {
    let session: DraftSession
    @Binding var source: AttachmentSource?

    @State private var canPaste = false
    @Environment(\.scenePhase) private var phase

    var body: some View {
        Menu("Joindre", systemImage: "paperclip") {
            Button("Photothèque", systemImage: "photo.on.rectangle") { source = .photos }
            if AttachmentSource.camera.isAvailable { Button("Prendre une photo", systemImage: "camera") { source = .camera } }
            if AttachmentSource.scanner.isAvailable { Button("Scanner un document", systemImage: "document.viewfinder") { source = .scanner } }
            Button("Choisir un fichier", systemImage: "folder") { source = .files }
            Button("Coller l'image", systemImage: "doc.on.clipboard") { Task { await session.attach(items: UIPasteboard.general.itemProviders) } }
                .disabled(!canPaste)
        }
        .disabled(session.isLocked)
        .onChange(of: phase, initial: true) { canPaste = UIPasteboard.general.hasImages }
        .task {
            for await _ in NotificationCenter.default.notifications(named: UIPasteboard.changedNotification).map({ _ in () }) {
                canPaste = UIPasteboard.general.hasImages
            }
        }
    }
}

/// The pickers of AttachMenu, on the sheet's content: a toolbar's item goes with its menu.
struct AttachmentPickers: ViewModifier {
    let session: DraftSession
    @Binding var source: AttachmentSource?
    @State private var photos: [PhotosPickerItem] = []

    func body(content: Content) -> some View {
        content
            .photosPicker(isPresented: shows(.photos), selection: $photos, matching: .any(of: [.images, .videos]), preferredItemEncoding: .compatible)
            .onChange(of: photos) { _, picked in
                guard !picked.isEmpty else { return }
                photos = []
                Task { for photo in picked { await session.attach(photo: photo) } }
            }
            .fileImporter(isPresented: shows(.files), allowedContentTypes: [.item], allowsMultipleSelection: true) { result in
                switch result {
                case .success(let urls): Task { for url in urls { await session.attach(file: url) } }
                case .failure(let error): session.attachmentProblem = error.localizedDescription
                }
            }
            .fullScreenCover(isPresented: shows(.camera)) {
                CameraView { image in Task { await session.attach(image: image) } }.ignoresSafeArea()
            }
            .fullScreenCover(isPresented: shows(.scanner)) {
                ScannerView { scan in Task { await session.attach(scan: scan) } }.ignoresSafeArea()
            }
    }

    private func shows(_ s: AttachmentSource) -> Binding<Bool> { Binding { source == s } set: { if !$0, source == s { source = nil } } }
}

extension DraftSession {
    func attach(photo: PhotosPickerItem) async {
        let isVideo = photo.supportedContentTypes.contains { $0.conforms(to: .movie) }
        await attach(name: isVideo ? "Vidéo" : "Photo") { row in
            let file: PickedFile? = try await withCheckedThrowingContinuation { k in
                // From iCloud, a video can take a while: its progress shows.
                setProgress(photo.loadTransferable(type: PickedFile.self) { k.resume(with: $0) }, of: row)
            }
            guard let file else { throw EngineError(message: "Photos ne l'a pas donné.") }
            return file
        }
    }

    /// Images and files pasted.
    func attach(items: [NSItemProvider]) async {
        for item in items where item.hasItemConformingToTypeIdentifier(UTType.image.identifier) || item.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
            await attach(name: item.suggestedName ?? "Image") { row in
                try await withCheckedThrowingContinuation { k in
                    setProgress(item.loadTransferable(type: PickedFile.self) { k.resume(with: $0) }, of: row)
                }
            }
        }
    }

    /// What another app, or a mail on screen, dropped on the mail: a file is attached, words and links go to the text.
    func take(_ items: [NSItemProvider]) async {
        for item in items {
            if let words = await Self.words(of: item) { write(words); continue }
            await attach(name: item.suggestedName ?? "Fichier") { row in
                try await withCheckedThrowingContinuation { k in
                    setProgress(item.loadTransferable(type: PickedFile.self) { k.resume(with: $0) }, of: row)
                }
            }
        }
    }

    /// The words of a selection or a link; nil for a file, a text file too: a file has a name, a selection none.
    private static func words(of item: NSItemProvider) async -> String? {
        let isFile = item.suggestedName != nil || item.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) || item.hasItemConformingToTypeIdentifier(UTType.image.identifier)
        // Safari names a link after its page.
        if item.hasItemConformingToTypeIdentifier(UTType.url.identifier), !item.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
            return try? await withCheckedThrowingContinuation { k in _ = item.loadTransferable(type: URL.self) { k.resume(with: $0) } }.absoluteString
        }
        guard !isFile, item.hasItemConformingToTypeIdentifier(UTType.text.identifier) else { return nil }
        return try? await withCheckedThrowingContinuation { k in _ = item.loadTransferable(type: String.self) { k.resume(with: $0) } }
    }

    func attach(image: UIImage) async {
        await attach(name: "Photo.jpg") { _ in
            guard let data = image.jpegData(compressionQuality: 0.85) else { throw CocoaError(.fileWriteUnknown) }
            return try PickedFile(named: "Photo.jpg") { try data.write(to: $0) }
        }
    }

    /// A scan goes as one PDF, a page for each picture.
    func attach(scan: VNDocumentCameraScan) async {
        let name = "Document scanné.pdf"
        await attach(name: name) { _ in
            try PickedFile(named: name) { url in
                try UIGraphicsPDFRenderer(bounds: CGRect(x: 0, y: 0, width: 595, height: 842)).writePDF(to: url) { pdf in
                    for i in 0..<scan.pageCount {
                        autoreleasepool {
                            let image = scan.imageOfPage(at: i)
                            // An A4 page wide, as tall as the picture asks; as JPEG, or the PDF is huge.
                            let page = CGRect(x: 0, y: 0, width: 595, height: 595 * image.size.height / max(image.size.width, 1))
                            pdf.beginPage(withBounds: page, pageInfo: [:])
                            (image.jpegData(compressionQuality: 0.6).flatMap(UIImage.init) ?? image).draw(in: page)
                        }
                    }
                }
            }
        }
    }
}

private struct CameraView: UIViewControllerRepresentable {
    let take: (UIImage) -> Void
    @Environment(\.dismiss) private var dismiss

    func makeUIViewController(context: Context) -> UIImagePickerController {
        let c = UIImagePickerController()
        c.sourceType = .camera
        c.delegate = context.coordinator
        return c
    }

    func updateUIViewController(_ c: UIImagePickerController, context: Context) {}
    func makeCoordinator() -> Coordinator { Coordinator(take: take, dismiss: dismiss) }

    final class Coordinator: NSObject, UIImagePickerControllerDelegate, UINavigationControllerDelegate {
        let take: (UIImage) -> Void
        let dismiss: DismissAction
        init(take: @escaping (UIImage) -> Void, dismiss: DismissAction) { (self.take, self.dismiss) = (take, dismiss) }

        func imagePickerController(_ picker: UIImagePickerController, didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]) {
            if let image = info[.originalImage] as? UIImage { take(image) }
            dismiss()
        }

        func imagePickerControllerDidCancel(_ picker: UIImagePickerController) { dismiss() }
    }
}

private struct ScannerView: UIViewControllerRepresentable {
    let take: (VNDocumentCameraScan) -> Void
    @Environment(\.dismiss) private var dismiss

    func makeUIViewController(context: Context) -> VNDocumentCameraViewController {
        let c = VNDocumentCameraViewController()
        c.delegate = context.coordinator
        return c
    }

    func updateUIViewController(_ c: VNDocumentCameraViewController, context: Context) {}
    func makeCoordinator() -> Coordinator { Coordinator(take: take, dismiss: dismiss) }

    final class Coordinator: NSObject, @MainActor VNDocumentCameraViewControllerDelegate {
        let take: (VNDocumentCameraScan) -> Void
        let dismiss: DismissAction
        init(take: @escaping (VNDocumentCameraScan) -> Void, dismiss: DismissAction) { (self.take, self.dismiss) = (take, dismiss) }

        @MainActor func documentCameraViewController(_ controller: VNDocumentCameraViewController, didFinishWith scan: VNDocumentCameraScan) {
            take(scan)
            dismiss()
        }

        @MainActor func documentCameraViewControllerDidCancel(_ controller: VNDocumentCameraViewController) { dismiss() }
        @MainActor func documentCameraViewController(_ controller: VNDocumentCameraViewController, didFailWithError error: any Error) { dismiss() }
    }
}
