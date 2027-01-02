import Foundation

/// The page a mail's body shows in: what webui.prepareBody and buildSrcdoc
/// (web/src/reader/frame.ts) do for the desktop reader. The body comes
/// sanitized from the engine (core/mail/sanitize.go).
public enum ReaderHTML {
    /// The scheme the page loads the mail's images from; the app serves it from
    /// the engine, so the page itself never reaches the network.
    public static let imageScheme = "godwit-img"
    /// imagefetch.MaxImages: a page loads every image at once.
    public static let maxImages = 50

    /// Whether an image of that many pixels is worth opening. A small file can claim billions: to make it smaller,
    /// the app itself would unpack them, and end each time the mail is opened. A photo of a phone has 50 million.
    public static func opensImage(width: Int, height: Int) -> Bool { width > 0 && height > 0 && width <= 100_000_000 / height }

    static let policy = "default-src 'none'; style-src 'unsafe-inline'; img-src data: \(imageScheme):"

    // MARK: Images

    public struct Prepared: Hashable, Sendable {
        public var html = ""
        /// The image each godwit-img://m/<token> stands for: a web address, or cid:<id>.
        public var images: [String: String] = [:]
        public init() {}
        public init(html: String, images: [String: String]) { (self.html, self.images) = (html, images) }
    }

    /// The web images of a sanitized body, each once, as `prepare` names them.
    public static func remoteImages(_ safe: String) -> [String] {
        var seen = Set<String>(), out: [String] = []
        _ = rewrite(safe) { tag in
            for name in ["src", "data-bg"] where tag.name == "img" || name == "data-bg" {
                if let v = tag[name], isWeb(v), seen.insert(v).inserted { out.append(v) }
            }
            return false
        }
        return out
    }

    /// Points every image that is not in the body itself at the app. size is
    /// what is known of a web image's pixels: its space is kept before it loads.
    /// key tells this page's images from those of the one before.
    public static func prepare(_ safe: String, key: Int, size: (String) -> (width: Int, height: Int)? = { _ in nil }) -> Prepared {
        var tokens: [String: String] = [:]
        func proxy(_ src: String) -> String? {
            if let t = tokens[src] { return "\(imageScheme)://m/\(t)" }
            guard tokens.count < maxImages else { return nil }
            let t = "\(key)-\(tokens.count)"
            tokens[src] = t
            return "\(imageScheme)://m/\(t)"
        }
        let html = rewrite(safe) { tag in
            var changed = false
            if tag.name == "img", let src = tag["src"], !src.lowercased().hasPrefix("data:") {
                changed = true
                tag["src"] = isWeb(src) || src.hasPrefix("cid:") ? proxy(src) : nil
                let style = tag["style"]?.lowercased() ?? ""
                if tag["src"] != nil, tag["width"] == nil, tag["height"] == nil, !style.contains("width"), !style.contains("height"), let s = size(src) {
                    tag["width"] = String(s.width)
                    tag["height"] = String(s.height)
                }
            }
            if let bg = tag["data-bg"] {
                changed = true
                tag["data-bg"] = nil
                if isWeb(bg), let u = proxy(bg) {
                    var style = (tag["style"] ?? "").trimmingCharacters(in: .whitespaces)
                    while style.hasSuffix(";") { style.removeLast() }
                    tag["style"] = (style.isEmpty ? "" : style + ";") + "background-image:url(\(u))"
                }
            }
            return changed
        }
        return Prepared(html: html, images: Dictionary(uniqueKeysWithValues: tokens.map { ($1, $0) }))
    }

    private static func isWeb(_ s: String) -> Bool {
        let l = s.prefix(8).lowercased()
        return l.hasPrefix("http://") || l.hasPrefix("https://")
    }

    /// A start tag as Go's html.Render writes it: name="escaped value", always.
    struct Tag {
        var name: String
        var attributes: [(name: String, value: String)]
        subscript(_ key: String) -> String? {
            get { attributes.first { $0.name == key }?.value }
            set {
                let i = attributes.firstIndex { $0.name == key }
                switch (i, newValue) {
                case (let i?, let v?): attributes[i].value = v
                case (let i?, nil): attributes.remove(at: i)
                case (nil, let v?): attributes.append((key, v))
                case (nil, nil): break
                }
            }
        }
    }

    /// Gives edit each start tag with an image; it answers whether it changed it.
    /// Go escapes < and > in texts and in values, so a tag ends at its first >;
    /// only a stylesheet's text is raw, and it is passed over.
    static func rewrite(_ html: String, edit: (inout Tag) -> Bool) -> String {
        let b = Array(html.utf8)
        var out: [UInt8] = []
        out.reserveCapacity(b.count)
        var i = 0
        while let open = b[i...].firstIndex(of: 60) {
            out += b[i..<open]
            guard let close = b[open...].firstIndex(of: 62) else { i = open; break }
            i = close + 1
            let raw = b[open...close]
            let text = String(decoding: raw, as: UTF8.self)
            if text.hasPrefix("<style") {
                let end = find(Array("</style>".utf8), in: b, from: i) ?? b.count
                out += b[open..<end]
                i = end
            } else if text.contains(" src=\"") || text.contains(" data-bg=\""), var tag = parse(text), edit(&tag) {
                let attributes = tag.attributes.map { " \($0.name)=\"\(escape($0.value))\"" }.joined()
                out += Array("<\(tag.name)\(attributes)\(text.hasSuffix("/>") ? "/>" : ">")".utf8)
            } else {
                out += raw
            }
        }
        out += b[i...]
        return String(decoding: out, as: UTF8.self)
    }

    private static func find(_ needle: [UInt8], in b: [UInt8], from: Int) -> Int? {
        var i = from
        while let at = b[i...].firstIndex(of: needle[0]) {
            if b[at...].starts(with: needle) { return at }
            i = at + 1
        }
        return nil
    }

    private static func parse(_ text: String) -> Tag? {
        var rest = text.dropFirst()
        let name = rest.prefix { $0 != " " && $0 != ">" && $0 != "/" }
        rest = rest.dropFirst(name.count)
        var tag = Tag(name: String(name), attributes: [])
        while rest.first == " " {
            rest = rest.dropFirst()
            guard let eq = rest.firstIndex(of: "="), rest[eq...].hasPrefix("=\"") else { return nil }
            let value = rest[rest.index(eq, offsetBy: 2)...]
            guard let end = value.firstIndex(of: "\"") else { return nil }
            tag.attributes.append((String(rest[..<eq]), unescape(String(value[..<end]))))
            rest = value[value.index(after: end)...]
        }
        return rest == ">" || rest == "/>" ? tag : nil
    }

    static func unescape(_ s: String) -> String {
        guard s.contains("&") else { return s }
        var out = s
        for (entity, c) in [("&lt;", "<"), ("&gt;", ">"), ("&#34;", "\""), ("&#39;", "'"), ("&#13;", "\r"), ("&amp;", "&")] {
            out = out.replacingOccurrences(of: entity, with: c)
        }
        return out
    }

    public static func escape(_ s: String) -> String {
        var out = ""
        out.reserveCapacity(s.count)
        for c in s.unicodeScalars {
            switch c {
            case "&": out += "&amp;"
            case "<": out += "&lt;"
            case ">": out += "&gt;"
            case "\"": out += "&#34;"
            case "'": out += "&#39;"
            case "\r": out += "&#13;"
            default: out.unicodeScalars.append(c)
            }
        }
        return out
    }

    // MARK: The page

    /// The colours of the app's own surfaces, as CSS: what a mail without
    /// colours of its own takes, and what a light mail is darkened towards.
    public struct Colors: Hashable, Sendable {
        public var background, text, secondaryText, surface: String
        public init(background: String, text: String, secondaryText: String, surface: String) {
            (self.background, self.text, self.secondaryText, self.surface) = (background, text, secondaryText, surface)
        }
        var variables: [String: String] {
            ["--background": background, "--foreground": text, "--muted-foreground": secondaryText, "--muted": surface]
        }
    }

    public struct Page: Hashable, Sendable {
        /// The sanitized and prepared body, "" for a mail with only text.
        public var html = ""
        public var text = ""
        public var dark = false
        public var foldsQuotes = false
        /// The body text's size in points at the user's text size, 17 by default.
        public var textSize = 17.0
        /// The margin of what is text, aligned with the header above it.
        public var inset = 16.0
        public var light = Colors(background: "#ffffff", text: "#000000", secondaryText: "#6c6c70", surface: "#f2f2f7")
        public var night = Colors(background: "#000000", text: "#ffffff", secondaryText: "#a1a1a6", surface: "#1c1c1e")
        public var css = ""
        /// Escaped HTML above the body on paper; nil on screen.
        public var printHead: String?
        public init() {}
    }

    private struct Theme: Encodable { var mode: String; var light, dark: [String: String]; var fontSize, bodyFontSize: Double }
    private struct Options: Encodable { var theme: Theme; var plain, fold, print: Bool; var expand, collapse: String }

    public static func document(_ p: Page) -> String {
        let plain = p.html.isEmpty
        // The engine marks a stylesheet with dark rules of its own.
        let ownDark = p.html.hasPrefix(#"<style data-dark="">"#)
        let auto = p.dark && !plain && !ownDark
        let kind = plain ? "godwit-plain" : p.dark ? (ownDark ? "godwit-dark" : "godwit-light godwit-auto") : "godwit-light"
        let options = Options(theme: Theme(mode: p.dark ? "dark" : "light", light: p.light.variables, dark: p.night.variables, fontSize: p.textSize, bodyFontSize: p.textSize),
                              plain: plain, fold: p.foldsQuotes, print: p.printHead != nil, expand: "Afficher le texte cité", collapse: "Replier le texte cité")
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        let json = (try? encoder.encode(options)).map { String(decoding: $0, as: UTF8.self) } ?? "{}"
        // A mail that sizes its own text is scaled with the user's text size;
        // plain text takes the size itself. Past twice, a layout falls apart.
        let size = plain ? p.textSize : 17
        let scale = plain ? 100 : Int((min(max(p.textSize / 17, 0.8), 2) * 100).rounded())
        let style = """
            html{font:\(size)px/\(plain ? "1.4" : "normal") -apple-system,BlinkMacSystemFont,sans-serif;\
            -webkit-text-size-adjust:\(scale)%;color-scheme:\(p.dark ? "dark" : "light");\
            --godwit-fg-light:\(p.light.text);--godwit-fg-dark:\(p.night.text);\
            --godwit-plain-fg:\(p.dark ? p.night.text : p.light.text);--godwit-inset:\(p.inset)px}
            """
        // The policy comes first: nothing before it could load anything.
        return """
            <!doctype html><html lang="fr" data-godwit="\(escape(json))"><head>\
            <meta http-equiv="Content-Security-Policy" content="\(policy)">\
            <meta charset="utf-8"><meta name="viewport" content="width=device-width">\
            <style>\(p.css)\(style)</style></head><body>\(p.printHead ?? "")\
            <div id="godwit-body" class="\(kind)"\(auto ? " data-auto-dark=\"\"" : "")>\(plain ? escape(p.text.replacingOccurrences(of: "\r\n", with: "\n")) : p.html)</div></body></html>
            """
    }
}
