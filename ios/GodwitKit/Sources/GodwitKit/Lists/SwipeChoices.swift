/// What a swipe of a mail does, as the user chooses it.
public enum SwipeAction: String, CaseIterable, Sendable { case none, read, archive, trash, snooze, star, move, junk }

/// What a swipe's button does in the mailbox where it shows.
public enum SwipeButton: Hashable, Sendable {
    case read, archive, inbox, trash, purge, snooze, star, move, junk
}

/// The user's four swipes. A short one shows its buttons, a full one does its
/// own at once.
public struct SwipeChoices: Hashable, Sendable {
    public var leftShort = SwipeAction.trash
    public var leftFull = SwipeAction.archive
    public var rightShort = SwipeAction.none
    public var rightFull = SwipeAction.read

    public init() {}

    /// The buttons of the swipe to the left (or right) in a mailbox of this
    /// role, from the edge inwards, and whether a full swipe does the first:
    /// never another choice than the full one, when the mailbox has no such action.
    public func buttons(left: Bool, role: String) -> (buttons: [SwipeButton], full: Bool) {
        let full = left ? leftFull : rightFull, short = left ? leftShort : rightShort
        let first = Self.button(full, role)
        var out: [SwipeButton] = []
        for b in [first, Self.button(short, role)] { if let b, !out.contains(b) { out.append(b) } }
        // In the trash and the junk, the delete is what a full swipe asks for: it asks the user too.
        if out == [.inbox, .purge] { out.reverse() }
        // Sent mail is not archived: as in Mail, the swipe that archives elsewhere deletes it, when the delete is beside it.
        return (out, first != nil || role == "sent" && full == .archive && out == [.trash])
    }

    private static func button(_ action: SwipeAction, _ role: String) -> SwipeButton? {
        let gone = role == "trash" || role == "junk"
        switch action {
        case .none: return nil
        case .read: return .read
        case .star: return .star
        case .move: return .move
        // Out of the archive, the junk and the trash, mail goes back.
        case .archive: return gone || role == "archive" ? .inbox : role == "sent" ? nil : .archive
        case .trash: return gone ? .purge : .trash
        case .junk: return role == "junk" ? .inbox : role == "sent" ? nil : .junk
        // Only mail of the inbox can wait.
        case .snooze: return gone || role == "archive" || role == "sent" ? nil : .snooze
        }
    }
}

/// As the app's preferences keep it. Not Codable too: that would encode itself without end.
extension SwipeChoices: RawRepresentable {
    public init?(rawValue: String) {
        let parts = rawValue.split(separator: ",", omittingEmptySubsequences: false).compactMap { SwipeAction(rawValue: String($0)) }
        guard parts.count == 4 else { return nil }
        (leftShort, leftFull, rightShort, rightFull) = (parts[0], parts[1], parts[2], parts[3])
    }
    public var rawValue: String { [leftShort, leftFull, rightShort, rightFull].map(\.rawValue).joined(separator: ",") }
}
