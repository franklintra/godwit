import Foundation

/// What an approval asks, as its card shows it. The engine fixed these
/// arguments before it asked: what shows is what will be done.
public enum WitCard: Hashable, Sendable {
    /// A new draft, an answer or a forward.
    case draft(WitDraftCard)
    /// A change of a draft that exists.
    case edit(WitEditCard)
    /// One action on several mails.
    case batch([WitBatchItem])
    case questions(WitQuestions)
    case rule(WitRule)
    /// A request to host, or a mail to write when there is none.
    case unsubscribe(list: String, host: String, method: String)
    case link(String)
    case deadline(date: String, time: String, quote: String)
    case deleteDraft(subject: String)
    case skill(name: String, about: String, instructions: String)
    /// A tool of a server: its arguments as they go.
    case other([WitField])

    public init(_ a: Core.Approval) {
        if a.form != .null, let form = try? a.form.decode(WitQuestions.self), !form.questions.isEmpty { self = .questions(form); return }
        let args = a.args
        switch a.tool {
        case "ask_user_question": self = .questions((try? args.decode(WitQuestions.self)) ?? WitQuestions())
        case "create_draft", "reply_to_mail", "forward_mail": self = .draft(WitDraftCard(args))
        case "edit_draft": self = .edit(WitEditCard(args))
        case "unsubscribe": self = .unsubscribe(list: args["list"].text, host: args["host"].text, method: args["method"].text)
        case "open_link_in_browser": self = .link(args["url"].text)
        case "set_reply_deadline": self = .deadline(date: args["date"].text, time: args["time"].text, quote: args["quote"].text)
        case "delete_draft": self = .deleteDraft(subject: args["subject"].text)
        case "create_skill": self = .skill(name: args["display_name"].text.isEmpty ? args["name"].text : args["display_name"].text, about: args["description"].text, instructions: args["instructions"].text)
        case "propose_rule": if let rule = try? args.decode(WitRule.self) { self = .rule(rule) } else { self = .other(WitField.of(args)) }
        case _ where WitWords.batches.contains(a.tool): self = .batch((try? args["items"].decode([WitBatchItem].self)) ?? [])
        default: self = .other(WitField.of(args))
        }
    }
}

public struct WitDraftCard: Hashable, Sendable {
    public struct File: Hashable, Sendable { public var name: String; public var size: Int }
    public var to: [String], cc: [String], subject: String
    /// The text the user can change; the engine keeps the rest.
    public var text: String
    public var hasSignature: Bool, hasQuote: Bool
    public var files: [File]

    init(_ args: JSONValue) {
        (to, cc, subject) = (args["to"].texts, args["cc"].texts, args["subject"].text)
        let parts = DraftBody.split(args["html"].text)
        (text, hasSignature, hasQuote) = (HTMLText.plain(parts.editable), !parts.signature.isEmpty, !parts.quote.isEmpty)
        files = args["attachments"].items.map { File(name: $0["filename"].text, size: $0["size"].number) }
    }

    /// What ResolveApprovalWithArgs takes for a text changed on the card.
    public static func edited(subject: String, text: String) -> JSONValue { .object(["subject": .string(subject), "html": .string(text)]) }
}

public struct WitEditCard: Hashable, Sendable {
    public struct Change: Hashable, Sendable { public var old: String; public var new: String }
    public var subject: String
    public var newSubject: Change?, to: Change?, cc: Change?, text: Change?

    init(_ args: JSONValue) {
        func change(_ key: String, _ old: String, _ show: (JSONValue) -> String) -> Change? { args[key] == .null ? nil : Change(old: show(args[old]), new: show(args[key])) }
        subject = args["old_subject"].text
        newSubject = change("subject", "old_subject") { $0.text }
        to = change("to", "old_to") { $0.texts.joined(separator: ", ") }
        cc = change("cc", "old_cc") { $0.texts.joined(separator: ", ") }
        text = change("html", "old") { HTMLText.plain($0.text) }
    }
}

public struct WitBatchItem: Hashable, Sendable, Decodable, Identifiable {
    /// The mail's number in the conversation.
    public var id: Int
    public var message: Int
    public var subject: String, from: String
    enum CodingKeys: String, CodingKey { case id, message = "msg_id", subject, from }

    /// The arguments with only these items left: what ResolveApprovalWithArgs takes.
    public static func keep(_ ids: Set<Int>, of args: JSONValue) -> JSONValue {
        guard case .object(var fields) = args else { return args }
        let kept = fields["items", default: .null].items.filter { ids.contains($0["id"].number) }
        let numbers = JSONValue.array(kept.map { $0["id"] })
        (fields["items"], fields["ids"], fields["selected_ids"]) = (.array(kept), numbers, numbers)
        return .object(fields)
    }
}

/// Questions of Wit, or the form of a tool server.
public struct WitQuestions: Hashable, Sendable, Decodable {
    public struct Option: Hashable, Sendable {
        public var label: String
        public var about: String
        public init(label: String, about: String = "") { (self.label, self.about) = (label, about) }
    }
    public struct Question: Hashable, Sendable {
        public var question: String, header: String, about: String
        public var takesSeveral: Bool
        public var options: [Option]
        /// A form's field: choice, text, number, integer or boolean; "" for a question of Wit.
        public var kind: String
        public var isRequired: Bool
        /// Words of one's own are an answer too.
        public var takesWords: Bool { kind != "choice" && kind != "boolean" }
    }
    public var questions: [Question] = []
    public var answers: [[String]] = []
    /// The server that asks; "" for Wit.
    public var server = ""
    public var round = 0
    public var message = ""

    init() {}
    public init(from decoder: any Decoder) throws {
        let v = try JSONValue(from: decoder)
        questions = v["questions"].items.map { q in
            Question(question: q["question"].text, header: q["header"].text, about: q["description"].text, takesSeveral: q["multiSelect"] == .bool(true),
                     options: q["options"].items.map { Option(label: $0["label"].text, about: $0["description"].text) }, kind: q["kind"].text, isRequired: q["required"] == .bool(true))
        }
        answers = v["answers"].items.map(\.texts)
        (server, round, message) = (v["server"].text, v["round"].number, v["message"].text)
    }
}

/// A rule Wit proposes (core's ruleProposal).
public struct WitRule: Hashable, Sendable, Decodable {
    public struct Mail: Hashable, Sendable { public var id: Int; public var from: String; public var subject: String }
    public var name = "", trigger = "", account = ""
    /// Each on a line: what must be true, and what is then done.
    public var conditions: [String] = [], actions: [String] = []
    /// How many of the mails here it is about.
    public var matches = 0
    public var mail: [Mail] = []
    /// It would send mail to somebody.
    public var forwards: [String] = []

    public init(from decoder: any Decoder) throws {
        let v = try JSONValue(from: decoder), rule = v["rule"]
        guard rule != .null else { throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "no rule")) }
        func label(_ slug: String) -> String { v["labels"][slug].text.isEmpty ? slug : v["labels"][slug].text }
        (name, account, matches) = (rule["name"].text, v["account_name"].text, v["matches"].number)
        trigger = WitWords.trigger(rule["trigger"].text, label(rule["trigger_arg"].text))
        let any = rule["match"].text == "any"
        conditions = rule["conditions"].items.enumerated().map { i, c in
            let group = c["group"].items, inside = group.map { WitWords.condition($0["field"].text, $0["op"].text, $0["value"].text, label) }
            let text = group.isEmpty ? WitWords.condition(c["field"].text, c["op"].text, c["value"].text, label) : inside.joined(separator: c["match"].text == "any" ? " ou " : " et ")
            return i == 0 ? text : (any ? "ou " : "et ") + text
        }
        let all = rule["actions"].items
        actions = all.map { WitWords.action($0["kind"].text, label($0["label"].text), $0["to"].text, $0["dir"].text) }
        forwards = all.filter { $0["kind"].text == "forward" }.map { $0["to"].text }
        mail = v["mail"].items.map { Mail(id: $0["id"].number, from: $0["from"].text, subject: $0["subject"].text) }
    }

    /// The rule in words, to ask for it again on the computer.
    public var words: String {
        var out = trigger
        if !account.isEmpty { out += " (\(account))" }
        if !conditions.isEmpty { out += ", si " + conditions.joined(separator: " ") }
        return out + " : " + actions.joined(separator: ", puis ")
    }
}

/// An argument of a tool, in a line.
public struct WitField: Hashable, Sendable {
    public var name: String
    public var value: String

    static func of(_ args: JSONValue) -> [WitField] {
        guard case .object(let fields) = args else { return args == .null ? [] : [WitField(name: "", value: args.shown)] }
        return fields.filter { $0.value != .null }.sorted { $0.key < $1.key }.map { WitField(name: $0.key.replacing("_", with: " "), value: $0.value.shown) }
    }
}

extension Core.Approval {
    /// The number in the conversation of the one mail it is about; 0 for none.
    public var mailNumber: Int { ["reply_to_mail", "forward_mail", "unsubscribe", "set_reply_deadline"].contains(tool) ? args["id"].number : 0 }
}

/// A cleanup list that a tool's result shows the user (core's witList).
extension WitCall {
    public var cleanupList: Int? {
        guard name == "propose_cleanup" || name == "delete_mail", phase == .done else { return nil }
        let id = output["cleanup_list"]["list_id"].number
        return id > 0 ? id : nil
    }
    /// What a sorting of mail, or a delete that waits, did at once.
    public struct Done: Hashable, Sendable {
        public var count: Int
        /// What UndoCleanup takes back.
        public var batches: [Int]
        /// The day a delete is for good, as YYYY-MM-DD.
        public var until = ""
    }
    public var sorted: Done? {
        guard approval == nil, phase == .done else { return nil }
        if name == "delete_mail" {
            let batch = output["batch_id"].number, count = output["messages"].number
            return batch > 0 && count > 0 ? Done(count: count, batches: [batch], until: output["deleted_for_good_on"].text) : nil
        }
        let batches = output["batch_ids"].items.map(\.number).filter { $0 > 0 }
        return WitWords.batches.contains(name) && !batches.isEmpty ? Done(count: output["applied"].number, batches: batches) : nil
    }
    /// What it searched for, when it says so.
    public var query: String {
        for key in ["query", "q", "question", "name", "person"] { if !args[key].text.isEmpty { return args[key].text } }
        return ""
    }
}

extension JSONValue {
    /// A field of an object; null for none.
    public subscript(_ key: String) -> JSONValue { if case .object(let o) = self { o[key] ?? .null } else { .null } }
    public var text: String { if case .string(let s) = self { s } else { "" } }
    var items: [JSONValue] { if case .array(let a) = self { a } else { [] } }
    var texts: [String] { if case .string(let s) = self { [s] } else { items.map(\.text).filter { !$0.isEmpty } } }
    var number: Int { switch self { case .int(let n): n; case .double(let d) where d.magnitude < 1e15: Int(d); default: 0 } }

    /// For a person to read.
    var shown: String {
        switch self {
        case .null: ""
        case .bool(let b): b ? "oui" : "non"
        case .int(let n): String(n)
        case .double(let d): String(d)
        case .string(let s): s
        case .array(let a): a.map(\.shown).joined(separator: ", ")
        case .object(let o): o.sorted { $0.key < $1.key }.map { "\($0.key) : \($0.value.shown)" }.joined(separator: ", ")
        }
    }
}

/// A draft's HTML as plain text.
enum HTMLText {
    private static let blocks: Set<String> = ["p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "blockquote", "pre", "table", "tr"]

    static func plain(_ html: String) -> String {
        guard let nodes = HTMLNode.parse(html) else {
            return HTMLNode.unescape(html.replacing(#/<br\s*\/?>/#, with: "\n").replacing(#/<\/(p|div|li)>/#, with: "\n").replacing(#/<[^>]*>/#, with: "")).trimmingWhitespace
        }
        var out = ""
        func line(_ n: Int) { while !out.isEmpty, !out.hasSuffix(String(repeating: "\n", count: n)) { out += "\n" } }
        func walk(_ nodes: [HTMLNode], _ list: (ordered: Bool, at: Int)?) {
            var number = 0
            for n in nodes {
                switch n.name {
                case "": out += n.text.contains(where: \.isNewline) ? n.text.replacing(#/\s*\n\s*/#, with: out.last?.isWhitespace == false ? " " : "") : n.text
                case "br": out += "\n"
                case "style", "script", "#comment": break
                case "li":
                    number += 1
                    line(1)
                    out += list?.ordered == true ? "\(number). " : "• "
                    walk(n.children, nil)
                case "ul", "ol": line(1); walk(n.children, (n.name == "ol", 0)); line(1)
                case _ where blocks.contains(n.name):
                    // In an item, its paragraph is on the marker's line.
                    if !(out.hasSuffix("• ") || out.hasSuffix(". ")) { line(n.name == "p" ? 2 : 1) }
                    walk(n.children, nil)
                    line(1)
                default: walk(n.children, nil)
                }
            }
        }
        walk(nodes, nil)
        return out.replacing("\u{A0}", with: " ").trimmingWhitespace
    }
}
