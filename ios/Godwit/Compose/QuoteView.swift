import GodwitKit
import SwiftUI
import WebKit

/// What the mail holds under the text and the editor does not change:
/// formatting made on the computer, the signature and the quoted mail.
struct QuoteSection: View {
    let session: DraftSession

    @State private var page: Page?
    @State private var height: CGFloat = 1

    struct Page: Equatable {
        var html: String
        /// The draft's own images, by Content-ID.
        var images: [String: Core.InlineImage]
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if !session.body.kept.isEmpty {
                Label("Mise en forme faite sur l'ordinateur : elle part telle quelle, sans modification possible ici.", systemImage: "lock")
                    .font(.footnote).foregroundStyle(.secondary)
            }
            if let page, !page.html.isEmpty {
                QuoteWeb(page: page, height: $height)
                    .frame(height: height)
                    .accessibilityLabel("Signature et message cité")
            }
            if !session.body.quote.isEmpty {
                Button("Supprimer la citation", systemImage: "text.badge.minus") { session.removeQuote() }
            } else if session.removedQuote != nil {
                Button("Remettre la citation", systemImage: "arrow.uturn.backward") { session.restoreQuote() }
            }
        }
        .buttonStyle(.bordered)
        .controlSize(.small)
        .disabled(session.isLocked)
        .padding()
        .task(id: [session.body.kept, session.body.signature, session.body.quote]) { await load() }
    }

    private func load() async {
        let body = session.body
        let signature = body.signature.isEmpty ? "" : (try? await session.engine.signatureShown(block: body.signature)) ?? ""
        let ids = body.imageIDs
        let files = ids.isEmpty ? [] : (try? await session.engine.draftImageFiles(draftID: session.draft.id, cids: ids)) ?? []
        guard !Task.isCancelled else { return }
        let html = [body.kept, signature.isEmpty ? "" : "<div class=\"signature\">\(signature)</div>", body.quote].filter { !$0.isEmpty }.joined(separator: "\n")
        page = Page(html: html, images: Dictionary(files.map { ($0.cid, $0) }) { a, _ in a })
    }
}

/// A read-only page as tall as its content. It runs no script, loads nothing
/// from the network and opens no link.
private struct QuoteWeb: UIViewRepresentable {
    let page: QuoteSection.Page
    @Binding var height: CGFloat

    func makeCoordinator() -> Coordinator { Coordinator(height: $height) }

    func makeUIView(context: Context) -> WKWebView {
        let c = WKWebViewConfiguration()
        c.websiteDataStore = .nonPersistent()
        c.defaultWebpagePreferences.allowsContentJavaScript = false
        c.setURLSchemeHandler(context.coordinator, forURLScheme: "cid")
        let web = WKWebView(frame: .zero, configuration: c)
        web.isOpaque = false
        web.backgroundColor = .clear
        web.scrollView.backgroundColor = .clear
        web.scrollView.isScrollEnabled = false
        web.navigationDelegate = context.coordinator
        context.coordinator.size = web.scrollView.observe(\.contentSize) { [weak coordinator = context.coordinator] scroll, _ in
            MainActor.assumeIsolated { coordinator?.measure(scroll) }
        }
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {
        guard context.coordinator.page != page else { return }
        context.coordinator.page = page
        Task { height = 1 } // the page is never shorter than its view
        web.loadHTMLString(Self.document(page.html), baseURL: nil)
    }

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) { coordinator.size = nil }

    private static func document(_ html: String) -> String {
        // A mail with its own colours was made for white paper.
        let colored = html.range(of: #"(?i)\bbgcolor\s*=|\b(?:color|background(?:-color|-image)?)\s*:"#, options: .regularExpression) != nil
        return """
        <!doctype html><html><head><meta charset="utf-8">
        <meta name="viewport" content="width=device-width, initial-scale=1">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data: cid:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
        <style>
        html { color-scheme: \(colored ? "light" : "light dark"); -webkit-text-size-adjust: none; }
        body { margin: 0; font: -apple-system-body; color: CanvasText; background: \(colored ? "#fff; padding: 8px; border-radius: 8px" : "transparent"); overflow-wrap: anywhere; }
        img { max-width: 100%; height: auto; } .all { overflow-x: auto; } .signature { opacity: 0.7; }
        </style></head><body><div class="all">\(html)</div></body></html>
        """
    }

    @MainActor final class Coordinator: NSObject, WKNavigationDelegate, WKURLSchemeHandler {
        var page: QuoteSection.Page?
        var size: NSKeyValueObservation?
        private let height: Binding<CGFloat>
        /// A quote that sizes itself by its window would grow for ever.
        private static let tallest: CGFloat = 8000

        init(height: Binding<CGFloat>) { self.height = height }

        func measure(_ scroll: UIScrollView) {
            let now = min(scroll.contentSize.height, Self.tallest)
            scroll.isScrollEnabled = scroll.contentSize.height > Self.tallest
            // After this layout pass: the change comes from inside one.
            Task { if abs(height.wrappedValue - now) > 0.5 { height.wrappedValue = now } }
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { measure(webView.scrollView) }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            action.navigationType == .other && action.request.url?.scheme == "about" ? .allow : .cancel
        }

        /// The draft's images, read from the engine's files.
        func webView(_ webView: WKWebView, start task: any WKURLSchemeTask) {
            guard let url = task.request.url else { return }
            let id = String(url.absoluteString.dropFirst("cid:".count))
            guard let image = page?.images[id] ?? page?.images[id.removingPercentEncoding ?? id],
                  let data = try? Data(contentsOf: URL(filePath: image.path), options: .mappedIfSafe) else {
                task.didFailWithError(URLError(.fileDoesNotExist))
                return
            }
            task.didReceive(URLResponse(url: url, mimeType: image.contentType, expectedContentLength: data.count, textEncodingName: nil))
            task.didReceive(data)
            task.didFinish()
        }

        func webView(_ webView: WKWebView, stop task: any WKURLSchemeTask) {}
    }
}
