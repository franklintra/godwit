import Foundation

/// A stored signature read as text (core.Signature.HTML).
enum SignatureText {
    /// core.SignatureHTMLPrefix: editor HTML follows; anything else is plain text.
    private static let mark = "<!--godwit:html-->"

    static func isFormatted(_ stored: String) -> Bool { stored.hasPrefix(mark) }

    static func plain(_ stored: String) -> String {
        guard isFormatted(stored) else { return stored }
        var s = String(stored.dropFirst(mark.count))
        s = s.replacing(#/\s+/#, with: " ")
        s = s.replacing(#/(?i)<br\s*/?>|</(p|div|tr|li|table|h[1-6])>/#, with: "\n")
        s = s.replacing(#/<[^>]*>/#, with: "")
        for (entity, text) in [("&nbsp;", " "), ("&lt;", "<"), ("&gt;", ">"), ("&quot;", "\""), ("&#34;", "\""), ("&#39;", "'"), ("&amp;", "&")] {
            s = s.replacingOccurrences(of: entity, with: text)
        }
        return s.split(separator: "\n").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }.joined(separator: "\n")
    }
}

/// The recent log, fit to be sent to someone. The engine removed the secrets;
/// this removes what names the user, as the desktop app does (app/errors.go).
enum LogText {
    static func masked(_ log: String, home: String) -> String {
        var s = log
        if !home.isEmpty { s = s.replacingOccurrences(of: home, with: "~") }
        s = s.replacing(#/[\w.+\-]+@[\w\-]+(\.[\w\-]+)+/#, with: "<email>")
        s = s.replacing(#/(?i)\b([a-z0-9]([a-z0-9\-]*[a-z0-9])?\.)+[a-z]{2,}\b/#, with: "<host>")
        return s.replacing(#/\b\d{1,3}(\.\d{1,3}){3}\b/#, with: "<ip>")
    }
}
