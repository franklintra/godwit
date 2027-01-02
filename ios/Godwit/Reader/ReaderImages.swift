import GodwitKit
import ImageIO
import UIKit
import UniformTypeIdentifiers
import WebKit

/// Serves a mail's images to its page, from the engine: the page reaches no
/// network. It is the desktop's image proxy (webui.Reader.ImageHandler): an
/// inline image comes from the mail server, a remote one from the engine's
/// cache, and only while the mail's images may load.
@MainActor
final class ReaderImages: NSObject, WKURLSchemeHandler {
    // imagefetch's limits: a page decodes every image at once.
    private nonisolated static let maxBytes = 5 << 20
    private nonisolated static let maxPixels = 12_000_000
    private static let maxTotalPixels = 100_000_000

    private weak var mail: (any ReaderBody)?
    private let engine: Engine
    private var running: [ObjectIdentifier: Task<Void, Never>] = [:]
    private var pixels: [String: Int] = [:]

    // The inline images come in one stream, begun by the page's first request for one.
    private var inline: [String: String] = [:]
    private var waiting: [String: [CheckedContinuation<String?, Never>]] = [:]
    private var stream: Task<Void, Never>?
    private var streamed = false

    init(mail: any ReaderBody, engine: Engine) { (self.mail, self.engine) = (mail, engine) }

    /// For a new body: what was charged and could not be had is forgotten.
    func reset() {
        stop()
        (pixels, inline, streamed) = ([:], [:], false)
    }

    func stop() {
        stream?.cancel()
        stream = nil
        settle()
    }

    // A task WebKit stopped takes no answer: one would raise an exception.
    func webView(_ webView: WKWebView, start task: any WKURLSchemeTask) {
        let key = ObjectIdentifier(task)
        let url = task.request.url
        running[key] = Task { [weak self] in
            let image = await self?.image(url)
            guard let self, running.removeValue(forKey: key) != nil else { return }
            guard let url, let image else { task.didFailWithError(URLError(.resourceUnavailable)); return }
            task.didReceive(URLResponse(url: url, mimeType: image.type, expectedContentLength: image.data.count, textEncodingName: nil))
            task.didReceive(image.data)
            task.didFinish()
        }
    }

    func webView(_ webView: WKWebView, stop task: any WKURLSchemeTask) {
        running.removeValue(forKey: ObjectIdentifier(task))?.cancel()
    }

    private struct Image: Sendable { var data: Data; var type: String; var pixels: Int }

    /// One large image at a time: unpacked, each can take 400 MB, and a page asks for all of its own at once.
    private actor Shrinker {
        static let shared = Shrinker()

        func small(_ data: Data) -> Image? {
            autoreleasepool {
                let options: [CFString: Any] = [
                    kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceCreateThumbnailWithTransform: true, kCGImageSourceThumbnailMaxPixelSize: 2400,
                ]
                guard let source = CGImageSourceCreateWithData(data as CFData, nil),
                      let small = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else { return nil }
                let opaque = [.none, .noneSkipFirst, .noneSkipLast].contains(small.alphaInfo)
                let image = UIImage(cgImage: small)
                guard let out = opaque ? image.jpegData(compressionQuality: 0.85) : image.pngData() else { return nil }
                return Image(data: out, type: opaque ? "image/jpeg" : "image/png", pixels: small.width * small.height)
            }
        }
    }

    private func image(_ url: URL?) async -> Image? {
        guard let token = url?.lastPathComponent, let mail, let src = mail.body?.images[token] else { return nil }
        let revision = mail.revision
        var found: Image?
        if src.hasPrefix("cid:") {
            if let path = await inlinePath(String(src.dropFirst(4))) { found = await Self.read(path) }
        } else if await mayLoad(mail) {
            if let file = try? await engine.cachedImage(src: src) { found = await Self.read(file.path) }
            // The policy may have changed during the download.
            guard await mayLoad(mail) else { return nil }
        } else { return nil }
        guard !Task.isCancelled, mail.revision == revision else { return nil }
        guard let found else { mail.imageFailed(src); return nil }
        pixels[token] = found.pixels
        guard pixels.values.reduce(0, +) <= Self.maxTotalPixels else { return nil }
        return found
    }

    private func mayLoad(_ mail: any ReaderBody) async -> Bool {
        if mail.allowsImages { return true }
        guard let id = mail.messageID else { return false }
        return (try? await engine.imagesAllowed(message: id)) ?? false
    }

    private func inlinePath(_ cid: String) async -> String? {
        if let path = inline[cid] { return path }
        guard !streamed, let id = mail?.messageID else { return nil }
        if stream == nil {
            stream = Task { [weak self, engine] in
                // It holds the account's connection: two minutes at most.
                let limit = Task { try await Task.sleep(for: .seconds(120)); self?.stop() }
                defer { limit.cancel() }
                do {
                    for try await image in engine.inlineImagesStream(id: id) { self?.arrived(image) }
                } catch {}
                if !Task.isCancelled { self?.settle() }
            }
        }
        return await withCheckedContinuation { waiting[cid, default: []].append($0) }
    }

    private func arrived(_ image: Core.InlineImage) {
        inline[image.cid] = image.path
        waiting.removeValue(forKey: image.cid)?.forEach { $0.resume(returning: image.path) }
    }

    /// No more images come: whoever waits for one gets none.
    private func settle() {
        streamed = true
        let left = waiting
        waiting = [:]
        left.values.joined().forEach { $0.resume(returning: nil) }
    }

    /// The image at path when it is one a page may show. A photo past the limits
    /// is made smaller: the page's process has little memory on a phone.
    private nonisolated static func read(_ path: String) async -> Image? {
        await Task.detached(priority: .userInitiated) {
            guard let data = try? Data(contentsOf: URL(filePath: path)), let source = CGImageSourceCreateWithData(data as CFData, nil),
                  let id = CGImageSourceGetType(source) as String?, let type = UTType(id),
                  [UTType.png, .jpeg, .gif, .webP, .heic, .heif].contains(type), let mime = type.preferredMIMEType,
                  let info = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
                  let width = info[kCGImagePropertyPixelWidth] as? Int, let height = info[kCGImagePropertyPixelHeight] as? Int,
                  ReaderHTML.opensImage(width: width, height: height)
            else { return nil }
            if data.count <= maxBytes, width * height <= maxPixels { return Image(data: data, type: mime, pixels: width * height) }
            return await Shrinker.shared.small(data)
        }.value
    }
}
