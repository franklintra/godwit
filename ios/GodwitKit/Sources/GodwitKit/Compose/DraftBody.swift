/// A draft's body: what the phone edits, and what it keeps as the engine wrote it.
public struct DraftBody: Hashable, Sendable {
    public var text: RichText {
        didSet { if text != oldValue { written = nil } }
    }
    /// From the first thing this editor cannot write back to the end of the
    /// editable part: shown, not edited, and sent as it is.
    public private(set) var kept = ""
    public var quote = ""
    public private(set) var signature = ""
    public let plain: Bool
    /// The HTML text was read from, until it is edited.
    private var written: String?

    public init(html: String = "", plain: Bool = false) {
        self.plain = plain
        let parts = Self.split(html)
        (quote, signature) = (parts.quote, parts.signature)
        guard let nodes = HTMLNode.parse(parts.editable) else {
            (text, kept, written) = (RichText(), parts.editable, "")
            return
        }
        let (read, known) = RichText.read(nodes)
        let cut = known < nodes.count ? nodes[known].range.lowerBound : parts.editable.utf8.count
        let bytes = Array(parts.editable.utf8)
        text = read
        kept = String(decoding: bytes[cut...], as: UTF8.self)
        written = String(decoding: bytes[..<cut], as: UTF8.self)
    }

    /// The whole body, in the engine's order (mail.JoinDraft).
    public var html: String { (written ?? text.html(plain: plain)) + kept + signature + quote }

    /// Takes the signature of a draft whose sender changed; the rest stays as it is here.
    public mutating func sign(as html: String) { signature = Self.split(html).signature }

    /// The Content-IDs of the draft's images that the read-only parts show.
    public var imageIDs: [String] {
        var out: [String] = []
        func walk(_ nodes: [HTMLNode]) {
            for n in nodes {
                if n.name == "img", let src = n.attributes["src"], src.lowercased().hasPrefix("cid:") { out.append(String(src.dropFirst(4))) }
                walk(n.children)
            }
        }
        walk(HTMLNode.parse(kept) ?? [])
        walk(HTMLNode.parse(quote) ?? [])
        return out
    }

    /// The first top-level blocks marked "quote" and "signature"; the rest is
    /// editable, as the engine reads it (mail.SplitDraft).
    static func split(_ html: String) -> (editable: String, quote: String, signature: String) {
        guard let nodes = HTMLNode.parse(html) else { return (html, "", "") }
        let bytes = Array(html.utf8)
        var editable = "", quote = "", signature = ""
        for n in nodes {
            let source = String(decoding: bytes[n.range], as: UTF8.self)
            switch n.attributes["data-godwit"] {
            case "quote" where quote.isEmpty: quote = source
            case "signature" where signature.isEmpty: signature = source
            default: editable += source
            }
        }
        return (editable, quote, signature)
    }
}
