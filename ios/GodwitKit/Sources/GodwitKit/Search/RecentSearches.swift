import Foundation

/// The last searches, kept on this device alone. As text, it fits in the app's defaults.
public struct RecentSearches: RawRepresentable, Equatable, Sendable {
    public struct Item: Codable, Hashable, Identifiable, Sendable {
        public var words: String
        public var person: SearchPerson?
        public init(words: String, person: SearchPerson? = nil) { (self.words, self.person) = (words, person) }
        public var id: String { words.lowercased() + "\n" + (person?.id ?? "") }
    }

    static let limit = 8
    /// The newest first.
    public private(set) var items: [Item] = []
    public init() {}

    public init?(rawValue: String) { items = (try? JSONDecoder().decode([Item].self, from: Data(rawValue.utf8))) ?? [] }
    public var rawValue: String {
        // Two equal values have the same text: RawRepresentable compares by it.
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        guard !items.isEmpty, let data = try? encoder.encode(items) else { return "" }
        return String(decoding: data, as: UTF8.self)
    }

    public mutating func add(words: String, person: SearchPerson?) {
        let item = Item(words: words.trimmingCharacters(in: .whitespacesAndNewlines), person: person)
        guard !item.words.isEmpty || person != nil else { return }
        items = Array(([item] + items.filter { $0.id != item.id }).prefix(Self.limit))
    }

    public mutating func remove(_ item: Item) { items.removeAll { $0.id == item.id } }
}
