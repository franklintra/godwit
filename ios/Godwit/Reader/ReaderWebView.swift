import GodwitKit
import SwiftUI
import WebKit

/// A mail's body. The mail runs no script and reaches no network: its page has a
/// closed content policy, its images come from ReaderImages, and nothing
/// navigates. The app's own script (Tools/reader-js) runs in a world apart.
struct ReaderWebView: UIViewRepresentable {
    let mail: ReaderMail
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
        private let mail: ReaderMail
        var open: (URL) -> Void
        private var shown: (page: ReaderHTML.Page, revision: Int)?
        private var crashes = 0

        init(mail: ReaderMail, open: @escaping (URL) -> Void) { (self.mail, self.open) = (mail, open) }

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
