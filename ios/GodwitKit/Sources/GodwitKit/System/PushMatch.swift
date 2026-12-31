import Foundation

/// Which stored mail a notification is about. A sender chooses the Message-ID
/// of their mail, so another person's can carry the same one: the sender the
/// notification showed decides.
public enum PushMatch {
    /// Those of found that sender wrote; all of them when it is "" (a link names no sender).
    public static func copies(_ found: [Core.MessageRef], from sender: String) -> [Core.MessageRef] {
        let key = Addresses.key(sender)
        return key.isEmpty ? found : found.filter { Addresses.key($0.from) == key }
    }

    /// Whether a reply may go unseen: it answers one mail, and goes to the
    /// sender shown and nobody else. A Reply-To or a list leads elsewhere.
    public static func maySend(_ reply: Core.Draft, answering copies: [Core.MessageRef], to sender: String) -> Bool {
        let key = Addresses.key(sender)
        return !key.isEmpty && Set(copies.map { "\($0.sentAt.seconds)\n\($0.subject)" }).count == 1
            && !reply.to.isEmpty && reply.to.allSatisfy { Addresses.key($0) == key }
    }

    /// What archiving the mail takes out of the inbox: its copies and the older
    /// mail of its conversation. What came since stays: nobody has seen it.
    public static func toArchive(_ copies: [Core.MessageRef], in conversation: [Core.MessageSummary], inboxes: Set<Int>) -> [Int] {
        guard let date = copies.map(\.date.seconds).max() else { return [] }
        let own = copies.filter { inboxes.contains($0.folderID) }.map(\.id)
        return own + conversation.filter { inboxes.contains($0.folderID) && $0.date.seconds < date && !own.contains($0.id) }.map(\.id)
    }
}
