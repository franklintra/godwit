import GodwitKit
import SwiftUI
import WebKit

/// A mail on paper: printed, or as a PDF. It is laid out apart from the screen,
/// in light colours with its quotes unfolded, under a heading that names it.
@MainActor
final class ReaderPaper: NSObject, WKNavigationDelegate {
    private let view: WKWebView
    private let renderer = Sheet()
    private var loaded: CheckedContinuation<Void, Never>?

    /// A4, with margins of 15 mm.
    private final class Sheet: UIPrintPageRenderer {
        static let size = CGSize(width: 595.2, height: 841.8)
        override var paperRect: CGRect { CGRect(origin: .zero, size: Self.size) }
        override var printableRect: CGRect { paperRect.insetBy(dx: 42.5, dy: 42.5) }
    }

    private init(_ mail: ReaderMail) {
        view = WKWebView(frame: CGRect(origin: .zero, size: Sheet.size), configuration: ReaderWebView.configuration(images: mail.images))
        super.init()
        view.navigationDelegate = self
    }

    static func print(_ mail: ReaderMail) async {
        guard let window = window else { return }
        let paper = ReaderPaper(mail)
        await paper.load(mail, in: window)
        let controller = UIPrintInteractionController.shared
        let info = UIPrintInfo.printInfo()
        info.jobName = subject(mail)
        info.outputType = .general
        controller.printInfo = info
        // The user picks the paper: the formatter fits it, a fixed sheet would not.
        controller.printFormatter = paper.view.viewPrintFormatter()
        let done: UIPrintInteractionController.CompletionHandler = { _, _, _ in paper.view.removeFromSuperview() }
        if UIDevice.current.userInterfaceIdiom == .pad {
            controller.present(from: CGRect(x: window.bounds.maxX - 60, y: window.safeAreaInsets.top, width: 44, height: 44), in: window, animated: true, completionHandler: done)
        } else {
            controller.present(animated: true, completionHandler: done)
        }
    }

    /// The mail as a PDF file, named by its subject.
    static func pdf(_ mail: ReaderMail) async throws -> URL {
        guard let window = window else { throw CocoaError(.fileWriteUnknown) }
        let paper = ReaderPaper(mail)
        await paper.load(mail, in: window)
        defer { paper.view.removeFromSuperview() }
        let sheet = paper.renderer
        sheet.addPrintFormatter(paper.view.viewPrintFormatter(), startingAtPageAt: 0)
        let pages = sheet.numberOfPages
        guard pages > 0 else { throw CocoaError(.fileWriteUnknown) }
        sheet.prepare(forDrawingPages: NSRange(location: 0, length: pages))
        let data = UIGraphicsPDFRenderer(bounds: sheet.paperRect).pdfData { context in
            for page in 0..<pages {
                context.beginPage()
                sheet.drawPage(at: page, in: sheet.paperRect)
            }
        }
        let dir = URL.temporaryDirectory.appending(path: "pdf/\(mail.id)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let file = dir.appending(path: ReaderText.fileName(subject(mail), fallback: "Message") + ".pdf")
        try data.write(to: file)
        return file
    }

    private static var window: UIWindow? {
        UIApplication.shared.connectedScenes.compactMap { ($0 as? UIWindowScene)?.keyWindow }.first
    }

    private static func subject(_ mail: ReaderMail) -> String { mail.summary.subject.isEmpty ? "Message" : mail.summary.subject }

    /// A web view draws only in a window: it goes under everything.
    private func load(_ mail: ReaderMail, in window: UIWindow) async {
        window.insertSubview(view, at: 0)
        view.isUserInteractionEnabled = false
        view.accessibilityElementsHidden = true
        var page = ReaderHTML.Page()
        page.html = mail.body?.html ?? ""
        page.text = mail.message?.text ?? ""
        page.textSize = 14
        page.inset = 0
        page.css = ReaderScript.css
        page.printHead = Self.head(mail)
        await withCheckedContinuation { done in
            loaded = done
            view.loadHTMLString(ReaderHTML.document(page), baseURL: nil)
            // Loading ends with the last image; one that hangs does not hold the paper.
            Task {
                try? await Task.sleep(for: .seconds(20))
                finish()
            }
        }
    }

    private func finish() {
        loaded?.resume()
        loaded = nil
    }

    private static func head(_ mail: ReaderMail) -> String {
        let s = mail.summary
        func line(_ name: String, _ value: String) -> String { value.isEmpty ? "" : "<div><b>\(name) :</b> \(ReaderHTML.escape(value))</div>" }
        return """
            <div style="font:12px -apple-system;color:#000;border-bottom:1px solid #999;padding-bottom:10px;margin-bottom:14px">\
            <div style="font-size:18px;font-weight:600;margin-bottom:8px">\(ReaderHTML.escape(s.subject.isEmpty ? "(Sans objet)" : s.subject))</div>\
            \(line("De", s.from))\(line("À", s.to.joined(separator: ", ")))\(line("Cc", s.cc.joined(separator: ", ")))\(line("Date", ReaderWords.full(s.sentAt.date)))</div>
            """
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { finish() }
    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: any Error) { finish() }
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) { finish() }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        decisionHandler(action.request.url?.absoluteString == "about:blank" ? .allow : .cancel)
    }
}
