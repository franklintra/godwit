import GodwitKit
import SwiftUI
import WebKit

/// A mail whose body a page shows: one of a conversation, or one of the archive.
@MainActor
protocol ReaderBody: AnyObject {
    var body: ReaderHTML.Prepared? { get }
    /// What shows when the mail has no HTML.
    var text: String { get }
    /// Moves with each body read.
    var revision: Int { get }
    /// The user or the settings let its remote images load.
    var allowsImages: Bool { get }
    /// The engine's number, for the images its server has; nil in the archive.
    var messageID: Int? { get }
    var images: ReaderImages { get }
    var size: CGSize? { get set }
    var lies: [String: String] { get set }
    var web: WKWebView? { get set }
    func imageFailed(_ src: String)
}

/// A mail's body. The mail runs no script and reaches no network: its page has a
/// closed content policy, its images come from ReaderImages, and nothing
/// navigates. The app's own script (Tools/reader-js) runs in a world apart.
struct ReaderWebView: UIViewRepresentable {
    let mail: any ReaderBody
    let page: ReaderHTML.Page
    let revision: Int
    let size: CGSize?
    let open: (URL) -> Void

    static let world = WKContentWorld.world(name: "godwit")
    /// In memory only, and shared: it stays empty.
    private static let store = WKWebsiteDataStore.nonPersistent()

    static func configuration(images: ReaderImages?) -> WKWebViewConfiguration {
        let c = WKWebViewConfiguration()
        c.websiteDataStore = store
        c.defaultWebpagePreferences.allowsContentJavaScript = false
        c.preferences.javaScriptCanOpenWindowsAutomatically = false
        c.mediaTypesRequiringUserActionForPlayback = .all
        c.dataDetectorTypes = []
        if let images { c.setURLSchemeHandler(images, forURLScheme: ReaderHTML.imageScheme) }
        c.userContentController.addUserScript(WKUserScript(source: ReaderScript.source, injectionTime: .atDocumentEnd, forMainFrameOnly: true, in: world))
        return c
    }

    func makeCoordinator() -> Coordinator { Coordinator(mail: mail, open: open) }

    func makeUIView(context: Context) -> ReaderPageView {
        let c = Self.configuration(images: mail.images)
        // On screen only: a link on paper is of no use. iOS finds them on the device, without the page's scripts.
        c.dataDetectorTypes = [.phoneNumber, .address, .calendarEvent, .trackingNumber, .flightNumber]
        c.userContentController.add(context.coordinator, contentWorld: Self.world, name: "godwit")
        let view = ReaderPageView(frame: .zero, configuration: c)
        view.navigationDelegate = context.coordinator
        view.uiDelegate = context.coordinator
        view.scrollView.delegate = context.coordinator
        view.isOpaque = false
        view.backgroundColor = .clear
        view.scrollView.backgroundColor = .clear
        // The conversation scrolls; the page does only while it is zoomed.
        view.scrollView.isScrollEnabled = false
        view.scrollView.bounces = false
        view.scrollView.showsVerticalScrollIndicator = false
        view.scrollView.showsHorizontalScrollIndicator = false
        view.scrollView.contentInsetAdjustmentBehavior = .never
        view.scrollView.isDirectionalLockEnabled = true
        mail.web = view
        return view
    }

    func updateUIView(_ view: ReaderPageView, context: Context) {
        context.coordinator.open = open
        context.coordinator.show(page, revision: revision, in: view)
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: ReaderPageView, context: Context) -> CGSize? {
        guard let width = proposal.width, width > 0, width.isFinite else { return nil }
        guard let size, size.width > 0 else { return CGSize(width: width, height: 120) }
        return CGSize(width: width, height: max(1, (size.height * width / size.width).rounded(.up)))
    }

    static func dismantleUIView(_ view: ReaderPageView, coordinator: Coordinator) {
        view.stopLoading()
        view.configuration.userContentController.removeAllScriptMessageHandlers()
    }

    @MainActor
    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler, UIScrollViewDelegate {
        private let mail: any ReaderBody
        var open: (URL) -> Void
        private var shown: (page: ReaderHTML.Page, revision: Int)?
        private var crashes = 0

        init(mail: any ReaderBody, open: @escaping (URL) -> Void) { (self.mail, self.open) = (mail, open) }

        func show(_ page: ReaderHTML.Page, revision: Int, in view: ReaderPageView) {
            if let shown, shown.revision == revision, shown.page == page { return }
            shown = (page, revision)
            view.show(ReaderHTML.document(page))
        }

        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let told = message.body as? [String: Any] else { return }
            if let height = told["height"] as? Double, let width = told["width"] as? Double, width > 0 {
                mail.size = CGSize(width: width, height: height)
            }
            if let links = told["links"] as? [[String: String]] {
                mail.lies = Dictionary(links.compactMap { l in l["href"].flatMap { h in l["shown"].map { (h, $0) } } }) { first, _ in first }
            }
        }

        // MARK: Links

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
            // The page the app gives is the only one there is.
            if action.navigationType == .other, action.targetFrame?.isMainFrame == true, action.request.url?.absoluteString == "about:blank" {
                decisionHandler(.allow)
                return
            }
            decisionHandler(.cancel)
            if action.navigationType == .linkActivated, let url = action.request.url { open(url) }
        }

        /// A long press shows where a link goes, in full, and loads nothing.
        func webView(_ webView: WKWebView, contextMenuConfigurationForElement element: WKContextMenuElementInfo, completionHandler: @escaping @MainActor (UIContextMenuConfiguration?) -> Void) {
            // What iOS found in the text has iOS's own menu.
            guard let url = element.linkURL, let scheme = url.scheme?.lowercased(), ["http", "https", "mailto"].contains(scheme) else { completionHandler(nil); return }
            let mailto = scheme == "mailto"
            let address = mailto ? ReaderWords.mailtoAddress(url) : url.absoluteString
            completionHandler(UIContextMenuConfiguration(identifier: nil, previewProvider: { ReaderLinkPreview.controller(url) }, actionProvider: { [weak self] _ in
                var actions = [UIAction(title: mailto ? "Nouveau message" : "Ouvrir", image: UIImage(systemName: mailto ? "square.and.pencil" : "safari")) { _ in self?.open(url) }]
                actions.append(UIAction(title: mailto ? "Copier l'adresse" : "Copier le lien", image: UIImage(systemName: "doc.on.doc")) { _ in UIPasteboard.general.string = address })
                return UIMenu(children: actions)
            }))
        }

        // MARK: Page

        /// The script tells the height; should it ever fail to, the page still shows.
        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            Task { [mail] in
                try? await Task.sleep(for: .seconds(1))
                if mail.size == nil { mail.size = CGSize(width: webView.bounds.width, height: webView.scrollView.contentSize.height) }
            }
        }

        /// iOS ends a page's process when memory is short: it loads again, twice at most.
        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            crashes += 1
            guard crashes <= 2, let shown, let view = webView as? ReaderPageView else { return }
            view.show(ReaderHTML.document(shown.page))
        }

        func scrollViewWillBeginZooming(_ scrollView: UIScrollView, with view: UIView?) { scrollView.isScrollEnabled = true }

        func scrollViewDidEndZooming(_ scrollView: UIScrollView, with view: UIView?, atScale scale: CGFloat) {
            let zoomed = scrollView.zoomScale > scrollView.minimumZoomScale * 1.01
            scrollView.isScrollEnabled = zoomed
            if !zoomed { scrollView.contentOffset = .zero }
        }
    }
}

/// A web view that loads once it has a width, and tells its page when that changes.
final class ReaderPageView: WKWebView {
    private var pending: String?
    private var width: CGFloat = 0

    func show(_ html: String) {
        pending = html
        loadPending()
    }

    private func loadPending() {
        guard width > 0, let html = pending else { return }
        pending = nil
        loadHTMLString(html, baseURL: nil)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard bounds.width != width else { return }
        width = bounds.width
        if pending != nil { loadPending() } else {
            evaluateJavaScript("globalThis.godwitResized?.()", in: nil, in: ReaderWebView.world) { _ in }
        }
    }
}

/// The body on screen, in the app's colours and at the user's text size.
struct ReaderBodyView: View {
    let mail: any ReaderBody
    let content: ReaderHTML.Prepared
    /// Its texts in another language, by the original (WitReading).
    var translation: [String: String]?
    let open: (URL) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.self) private var environment
    /// The body text style's size at the user's text size.
    @ScaledMetric(relativeTo: .body) private var textSize = 17.0

    var body: some View {
        ReaderWebView(mail: mail, page: document, revision: mail.revision, size: mail.size, open: open)
            .opacity(mail.size == nil ? 0 : 1)
            .overlay { if mail.size == nil { ProgressView() } }
    }

    private var document: ReaderHTML.Page {
        var p = ReaderHTML.Page()
        p.html = translation.map { ReaderHTML.translated(content.html, $0) } ?? content.html
        p.text = translation?[mail.text] ?? mail.text
        p.dark = environment.colorScheme == .dark
        if p.dark {
            // As they are here: iPadOS lightens a window beside another.
            p.night.background = css(.systemBackground)
            p.night.text = css(.label)
            p.night.surface = css(.secondarySystemBackground)
        }
        p.foldsQuotes = model.settings.collapseQuotes
        p.textSize = textSize
        p.css = ReaderScript.css
        return p
    }

    private func css(_ color: UIColor) -> String {
        let c = Color(uiColor: color).resolve(in: environment)
        func hex(_ v: Float) -> String { String(format: "%02x", Int((min(max(v, 0), 1) * 255).rounded())) }
        return "#" + hex(c.red) + hex(c.green) + hex(c.blue)
    }
}

/// A link to ask about before it opens.
struct ReaderDoubt {
    let url: URL
    /// The site its text names, when that is another one; nil when it is the sender who is in doubt.
    let shown: String?
}

extension View {
    func asksBeforeLink(_ doubt: Binding<ReaderDoubt?>) -> some View {
        alert("Ouvrir ce lien ?", isPresented: Binding { doubt.wrappedValue != nil } set: { if !$0 { doubt.wrappedValue = nil } }, presenting: doubt.wrappedValue) { doubt in
            Button("Annuler", role: .cancel) {}
            Button("Copier le lien") { UIPasteboard.general.string = doubt.url.absoluteString }
            Button("Ouvrir", role: .destructive) { UIApplication.shared.open(doubt.url) }
        } message: { doubt in
            let host = doubt.url.host(percentEncoded: true) ?? ""
            Text(verbatim: (doubt.shown.map { "Le texte du lien indique \($0), mais il ouvre \(host)." } ?? "L'expéditeur de ce message est suspect. Le lien ouvre \(host).") + "\n\n\(doubt.url.absoluteString.prefix(300))")
        }
    }
}

/// The whole address of a link, its site in bold.
private struct ReaderLinkPreview: View {
    let url: URL

    static func controller(_ url: URL) -> UIViewController {
        let host = UIHostingController(rootView: ReaderLinkPreview(url: url))
        let fit = host.sizeThatFits(in: CGSize(width: 340, height: 400))
        host.preferredContentSize = CGSize(width: 340, height: fit.height)
        return host
    }

    var body: some View {
        Text(ReaderWords.address(url))
            .font(.callout)
            .lineLimit(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding()
    }
}
