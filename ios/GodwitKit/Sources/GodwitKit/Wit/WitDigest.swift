/// A conversation's summary as the engine asks it of the model (core's
/// threadDigestFormat): its steps, the oldest first, and what waits for the user.
public struct WitDigest: Hashable, Sendable {
    public var steps: [[WitRun]] = []
    /// Empty for nothing to do.
    public var todo: [WitRun] = []

    /// nil when the text is not in that form: it then shows as it is. messages
    /// are the conversation's: a cite names one of them, and becomes its place, from 1.
    public init?(_ text: String, messages: [Int]) {
        for line in text.split(whereSeparator: \.isNewline) {
            let line = line.trimmingWhitespace
            if line.hasPrefix("TODO:") { todo = Self.runs(line.dropFirst(5), messages) } else if line.hasPrefix("- ") {
                let step = Self.runs(line.dropFirst(2), messages)
                if !step.isEmpty { steps.append(step) }
            }
        }
        if steps.isEmpty { return nil }
    }

    private static func runs(_ text: Substring, _ messages: [Int]) -> [WitRun] {
        let runs = WitInline.runs(text.trimmingWhitespace, isOpen: false).compactMap { run -> WitRun? in
            guard let id = run.cite else { return run }
            guard let at = messages.firstIndex(of: id) else { return nil }
            var run = run
            run.cite = at + 1
            return run
        }
        return runs.contains { $0.cite == nil && $0.text.contains { !$0.isWhitespace } } ? runs : []
    }
}
