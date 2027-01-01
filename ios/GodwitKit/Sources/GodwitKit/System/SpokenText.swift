import Foundation

/// A model's answer as Siri says it and a shortcut passes it on: words alone,
/// without the marks that the app draws.
public enum SpokenText {
    /// cites has the mail that the answer names by number: « Objet, de Nom ».
    public static func plain(_ answer: String, cites: [Int: String] = [:]) -> String {
        var lines: [String] = []
        for line in answer.components(separatedBy: "\n") {
            var line = line
            // A card stands for its mail; a tag after a sentence only says where that is from.
            if let card = line.firstMatch(of: /^\s*(?:[-*]\s+)?<mail id="(\d+)"[^>]*\bcard\b[^>]*>\s*$/) {
                guard let n = Int(card.1), let mail = cites[n] else { continue }
                lines.append("• \(mail)")
                continue
            }
            line.replace(/\s*<mail\b[^>]*>/, with: "")
            line.replace(/^\s*#{1,6}\s+/, with: "")
            line.replace(/^\s*[-*]\s+/, with: "• ")
            line.replace(/\[([^\]]+)\]\([^)]*\)/) { String($0.1) }
            line.replace("**", with: "")
            line.replace("`", with: "")
            lines.append(line)
        }
        let text = lines.joined(separator: "\n").replacing(/\n{3,}/, with: "\n\n")
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// The start of a long text, up to the end of a sentence: nobody listens to five minutes of Siri.
    public static func start(_ text: String, limit: Int = 700) -> String {
        guard text.count > limit else { return text }
        let head = text.prefix(limit)
        if let end = head.lastIndex(where: { ".!?\n".contains($0) }), head.distance(from: head.startIndex, to: end) > limit / 2 {
            return String(head[...end]).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        return head.trimmingCharacters(in: .whitespacesAndNewlines) + "…"
    }
}
