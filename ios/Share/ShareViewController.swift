import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// The share sheet's "Godwit": puts what was shared in the box (ShareBox) and
/// opens the app on it. It has its own small card, for the time the files take
/// and for what the user has to know.
final class ShareViewController: UIViewController {
    private let progress = ShareProgress()

    override func viewDidLoad() {
        super.viewDidLoad()
        let card = UIHostingController(rootView: ShareCard(progress: progress) { [weak self] in self?.close() })
        addChild(card)
        card.view.frame = view.bounds
        card.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(card.view)
        card.didMove(toParent: self)
        Task { await share() }
    }

    private func share() async {
        let items = extensionContext?.inputItems.compactMap { $0 as? NSExtensionItem } ?? []
        do {
            let (share, files) = try await SharedContent.read(items)
            guard ShareBox.put(share, files: files) else { return progress.step = .failed("Godwit n'a pas pu garder ce partage. Réessayez.") }
        } catch {
            return progress.step = .failed(error.localizedDescription)
        }
        if await openApp() { close() } else { progress.step = .waiting }
    }

    /// Apple gives share extensions no call for this. The app object at the end
    /// of the responder chain opens the link where iOS lets it.
    private func openApp() async -> Bool {
        var next: UIResponder? = self
        while let responder = next {
            if let app = responder as? UIApplication { return await app.open(appLink("share")) }
            next = responder.next
        }
        return false
    }

    private func close() { extensionContext?.completeRequest(returningItems: nil) }
}

@MainActor @Observable
final class ShareProgress {
    enum Step { case reading, waiting, failed(String) }
    var step = Step.reading
}

struct ShareCard: View {
    let progress: ShareProgress
    let close: () -> Void

    var body: some View {
        VStack(spacing: 16) {
            switch progress.step {
            case .reading:
                ProgressView("Préparation du message…")
            case .waiting:
                Image(systemName: "envelope.badge").font(.largeTitle).foregroundStyle(.tint)
                Text("Ouvre Godwit pour finir").font(.headline)
                Button("OK", action: close).buttonStyle(.borderedProminent).controlSize(.large)
            case .failed(let why):
                Image(systemName: "exclamationmark.triangle.fill").font(.largeTitle).foregroundStyle(.orange)
                Text(verbatim: why).multilineTextAlignment(.center)
                Button("Fermer", action: close).buttonStyle(.bordered).controlSize(.large)
            }
        }
        .padding(24)
        .frame(maxWidth: 320)
        .background(.regularMaterial, in: .rect(cornerRadius: 28))
        .padding()
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// Reads what the other app shares.
@MainActor
enum SharedContent {
    struct Failure: LocalizedError {
        var errorDescription: String?
        init(_ text: String) { errorDescription = text }
    }

    static func read(_ items: [NSExtensionItem]) async throws -> (ShareBox.Share, [ShareBox.File]) {
        var share = ShareBox.Share(), files: [ShareBox.File] = [], texts: [String] = [], links: [String] = []
        for item in items {
            if let title = item.attributedTitle?.string, share.subject.isEmpty { share.subject = title }
            if let text = item.attributedContentText?.string { add(text, to: &texts) }
            for provider in item.attachments ?? [] {
                switch kind(of: provider) {
                case .link: if let url = await url(provider) { add(url.absoluteString, to: &links) }
                case .text: if let text = await text(provider) { add(text, to: &texts) }
                case .file:
                    guard let file = await file(provider) else { throw Failure("Un des fichiers n'a pas pu être lu. Réessayez.") }
                    files.append(file)
                    guard files.reduce(0, { $0 + $1.data.count }) <= ShareBox.limit else {
                        throw Failure("Ces fichiers sont trop lourds pour un mail : 50 Mo au plus.")
                    }
                }
            }
        }
        // A browser gives the page's title as the text of its link: it is the subject.
        if share.subject.isEmpty, !links.isEmpty, texts.count == 1, !texts[0].contains("\n"), texts[0].count < 200, !links.contains(texts[0]) {
            share.subject = texts.removeFirst()
        }
        share.text = (texts + links.filter { link in !texts.contains { $0.contains(link) } }).joined(separator: "\n\n")
        guard !share.text.isEmpty || !share.subject.isEmpty || !files.isEmpty else { throw Failure("Rien à partager ici.") }
        return (share, files)
    }

    private static func add(_ text: String, to list: inout [String]) {
        let text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.isEmpty, !list.contains(text) { list.append(text) }
    }

    private enum Kind { case link, text, file }

    private static func kind(of provider: NSItemProvider) -> Kind {
        func has(_ type: UTType) -> Bool { provider.hasItemConformingToTypeIdentifier(type.identifier) }
        if has(.fileURL) || has(.image) || has(.audiovisualContent) || has(.pdf) { return .file }
        if has(.url) { return .link }
        // Text from an app has no file name; a text file has one.
        return has(.plainText) && provider.suggestedName == nil ? .text : .file
    }

    private static func url(_ provider: NSItemProvider) async -> URL? {
        await withCheckedContinuation { k in _ = provider.loadObject(ofClass: URL.self) { url, _ in k.resume(returning: url) } }
    }

    private static func text(_ provider: NSItemProvider) async -> String? {
        await withCheckedContinuation { k in _ = provider.loadObject(ofClass: String.self) { text, _ in k.resume(returning: text) } }
    }

    private static func file(_ provider: NSItemProvider) async -> ShareBox.File? {
        let types = provider.registeredContentTypes.filter { $0 != .fileURL && $0.conforms(to: .data) }
        // Photos offers HEIC first; everyone can open a JPEG.
        if let type = types.first(where: { $0 == .jpeg }) ?? types.first, let file = await copy(provider, type) { return file }
        // A file by its address alone.
        if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier), let url = await url(provider), url.isFileURL {
            let isOpen = url.startAccessingSecurityScopedResource()
            defer { if isOpen { url.stopAccessingSecurityScopedResource() } }
            return try? ShareBox.File(name: url.lastPathComponent, data: Data(contentsOf: url, options: .mappedIfSafe))
        }
        // An image without a file, as a screenshot shared at once.
        guard provider.canLoadObject(ofClass: UIImage.self) else { return nil }
        let data: Data? = await withCheckedContinuation { k in
            _ = provider.loadObject(ofClass: UIImage.self) { image, _ in k.resume(returning: (image as? UIImage)?.pngData()) }
        }
        return data.map { ShareBox.File(name: (provider.suggestedName ?? "Image") + ".png", data: $0) }
    }

    private static func copy(_ provider: NSItemProvider, _ type: UTType) async -> ShareBox.File? {
        let suggested = provider.suggestedName
        return await withCheckedContinuation { k in
            _ = provider.loadFileRepresentation(forTypeIdentifier: type.identifier) { url, _ in
                // The file goes when this returns, but its mapped bytes stay: a long
                // video is refused by its size without filling the extension's memory.
                guard let url, let data = try? Data(contentsOf: url, options: .alwaysMapped) else { return k.resume(returning: nil) }
                var name = suggested ?? url.lastPathComponent
                if !url.pathExtension.isEmpty, !name.lowercased().hasSuffix("." + url.pathExtension.lowercased()) { name += "." + url.pathExtension }
                k.resume(returning: ShareBox.File(name: name, data: data))
            }
        }
    }
}
