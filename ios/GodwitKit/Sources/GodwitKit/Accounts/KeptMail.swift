/// How much mail this device keeps, for every account at once.
public enum KeptMail {
    /// Months; 0 is all of it.
    public static let choices = [1, 3, 6, 12, 0]
    public static let standard = 6

    /// The accounts set up with the first version's 3 months, to move to 6 once.
    public static func toMove(_ accounts: [Core.Account]) -> [Int] {
        accounts.filter { takesRange($0) && $0.sync.months == 3 && $0.sync.limit == 0 }.map(\.id)
    }

    /// A local archive keeps all it has (core.ErrLocalArchive).
    public static func takesRange(_ account: Core.Account) -> Bool { account.kind != "local_archive" }

    /// The months all the accounts have, nil when they differ.
    public static func common(_ accounts: [Core.Account]) -> Int? {
        let ranges = Set(accounts.filter(takesRange).map(\.sync))
        guard ranges.count == 1, let only = ranges.first, only.limit == 0 else { return nil }
        return only.months
    }

    /// What mail takes on this device: so many bytes for each month kept, and
    /// those of the accounts whose range is no number of months.
    public struct Rate: Codable, Equatable, Sendable {
        public var perMonth = 0.0
        public var fixed = 0.0

        /// bytes is what all the mail takes; the messages of each account say its share.
        public init?(bytes: Int, accounts: [(range: Core.SyncRange, messages: Int)]) {
            let all = accounts.reduce(0) { $0 + $1.messages }
            guard bytes > 0, all > 0 else { return nil }
            for a in accounts {
                let share = Double(bytes) * Double(a.messages) / Double(all)
                if a.range.limit == 0, a.range.months > 0 { perMonth += share / Double(a.range.months) } else { fixed += share }
            }
            guard perMonth > 0 else { return nil }
        }

        /// The bytes that so many months take. Nothing is erased when the
        /// range gets shorter, so it is never less than what is stored.
        public func bytes(months: Int, stored: Int) -> Int { max(stored, Int(fixed + perMonth * Double(months))) }
    }
}
