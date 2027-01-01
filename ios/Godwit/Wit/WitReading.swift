import GodwitKit
import SwiftUI

/// What Wit made of one conversation of mail, when the user asked: its summary,
/// its mails in another language, and replies to choose from.
@MainActor @Observable
final class WitReading {
    enum Phase: Equatable { case none, running, done, failed(String) }
    enum Place: Hashable { case summary, replies }

    struct Translation {
        var language: String
        var phase = Phase.running
        var isShown = true
        var texts: [String: String] = [:]
        var subject = ""
    }

    let thread: Int

    private(set) var summary = WitText()
    private(set) var digest: WitDigest?
    private(set) var summaryPhase = Phase.none
    /// The mails it is of: one that came since is not in it.
    private(set) var summarised: [Int] = []
    var hidesSummary = false

    private(set) var translations: [Int: Translation] = [:]

    /// The language of each open mail, found on the device, and what the settings say to do about it.
    private(set) var languages: [Int: Core.MailLanguage] = [:]
    /// The language the user asked not to hear about any more, by the mail he said it on.
    private(set) var muted: [Int: String] = [:]

    private(set) var replies: [Core.QuickReply] = []
    private(set) var repliesPhase = Phase.none
    /// The mail they answer. One that came since can be from someone else.
    private(set) var answered: Int?

    /// Where the reader goes to show what was asked; it takes it and clears it.
    var goal: Place?

    @ObservationIgnored private var work: [String: Task<Void, Never>] = [:]
    private var engine: Engine { AppModel.shared.engine }

    init(thread: Int) { self.thread = thread }

    /// Starts a job in place of the same one under way.
    private func run(_ name: String, _ job: @escaping @MainActor () async -> Void) {
        work[name]?.cancel()
        work[name] = Task { await job() }
    }

    // MARK: Summary

    /// mails are those the reader acts on, the oldest first: several are a
    /// conversation. isAsked is false when the setting does it as mail opens.
    func summarise(_ mails: [Int], isAsked: Bool = true) {
        hidesSummary = false
        if isAsked { goal = .summary }
        if summaryPhase == .running || summaryPhase == .done && summarised == mails { return }
        var target = Core.Target()
        (target.kind, target.id) = mails.count > 1 ? ("thread", thread) : ("message", mails.first ?? 0)
        (summary, digest, summarised, summaryPhase) = (WitText(), nil, mails, .running)
        run("summary") { [self] in
            do {
                for try await event in engine.runSkill(name: "summarize", t: target) {
                    switch event.kind {
                    case "text": summary.append(event.text)
                    case "error": throw RunFailure(event)
                    default: break
                    }
                }
                guard !Task.isCancelled else { return }
                summary.close()
                digest = mails.count > 1 ? WitDigest(summary.raw, messages: mails) : nil
                summaryPhase = summary.blocks.isEmpty ? .failed("Wit n'a rien trouvé à résumer.") : .done
            } catch { if let why = Self.sentence(error) { summaryPhase = .failed(why) } }
        }
    }

    // MARK: Translation

    /// Finds the language of a mail that opened. Nothing leaves the device, unless the user chose « Traduire à l'ouverture ».
    func identify(_ mail: Int) async {
        guard let found = try? await engine.mailLanguage(messageID: mail), !Task.isCancelled else { return }
        languages[mail] = found
        // Taken out of « Langues que je lis » since: what the line says is over.
        if found.offer { muted[mail] = nil }
        if found.auto, translations[mail] == nil, Wit.shared.isReady { translate(mail, to: found.to) }
    }

    /// The mail's language, where its translation is offered.
    func offer(for mail: Int) -> Core.MailLanguage? { languages[mail].flatMap { $0.offer && translations[mail] == nil ? $0 : nil } }

    /// Adds the mail's language to those the user reads, or takes that back.
    func mute(_ mail: Int, _ on: Bool) async throws {
        guard let language = on ? languages[mail]?.lang : muted[mail] else { return }
        var settings = AppModel.shared.settings
        settings.noTranslate.removeAll { $0 == language }
        if on { settings.noTranslate.append(language) }
        try await AppModel.shared.save(settings)
        muted[mail] = on ? language : nil
    }

    /// again asks the model anew in place of showing what it said before.
    func translate(_ mail: Int, to language: String, again: Bool = false) {
        if !again, var had = translations[mail], had.language == language, had.phase == .done {
            had.isShown = true
            translations[mail] = had
            return
        }
        translations[mail] = Translation(language: language)
        var target = Core.Target()
        (target.kind, target.id, target.preserveHTML, target.lang) = ("message", mail, true, language)
        target.again = again
        run("translate \(mail)") { [self] in
            do {
                var made = Translation(language: language)
                for try await event in engine.runSkill(name: "translate", t: target) {
                    if event.kind == "error" { throw RunFailure(event) }
                    if !event.translations.isEmpty { (made.texts, made.subject) = (event.translations, event.subject) }
                }
                guard !Task.isCancelled else { return }
                made.phase = .done
                translations[mail] = made
            } catch { if let why = Self.sentence(error) { translations[mail]?.phase = .failed(why) } }
        }
    }

    func showOriginal(_ mail: Int) {
        work["translate \(mail)"]?.cancel()
        if translations[mail]?.phase == .done { translations[mail]?.isShown = false } else { translations[mail] = nil }
    }

    func showTranslation(_ mail: Int) { translations[mail]?.isShown = true }

    /// The mail's texts to show in place of its own.
    func texts(of mail: Int) -> [String: String]? {
        guard let t = translations[mail], t.isShown, t.phase == .done, !t.texts.isEmpty else { return nil }
        return t.texts
    }

    // MARK: Replies

    func suggest(to mail: Int, isAsked: Bool = true) {
        if isAsked { goal = .replies }
        if answered == mail, repliesPhase == .running || repliesPhase == .done && !replies.isEmpty { return }
        (replies, repliesPhase, answered) = ([], .running, mail)
        run("replies") { [self] in
            do {
                let made = try await engine.suggestReplies(messageID: mail)
                guard !Task.isCancelled else { return }
                (replies, repliesPhase) = (made, made.isEmpty ? .failed("Wit n'a pas de réponse à proposer pour ce message.") : .done)
            } catch { if let why = Self.sentence(error) { repliesPhase = .failed(why) } }
        }
    }

    func hideReplies() {
        work["replies"]?.cancel()
        (replies, repliesPhase) = ([], .none)
    }

    // MARK: Failures

    private struct RunFailure: Error {
        let reason: String
        init(_ event: Core.WitEvent) {
            let code = event.err?.code.rawValue ?? "", detail = event.err?.detail ?? ""
            reason = code == "canceled" ? "" : "ai:\(code)" + (detail.hasPrefix("wit_") ? ":\(detail)" : "")
        }
    }

    /// nil for a stop, which the user asked for.
    private static func sentence(_ error: any Error) -> String? {
        let text = (error as? RunFailure).map { $0.reason.isEmpty ? "" : WitWords.failure($0.reason) } ?? WitWords.sentence(error)
        return text.isEmpty ? nil : text
    }

    #if DEBUG
    func show(summary text: String, mails: [Int]) { (summary, digest, summarised, summaryPhase) = (WitText(text), WitDigest(text, messages: mails), mails, .done) }
    #endif
}

/// The languages to translate into: the desktop's (webui/wit.go), by their names in French.
enum WitLanguages {
    static let all = ["de", "en", "es", "fr", "it", "ja", "ko", "nl", "pl", "pt", "ru", "tr", "vi", "zh-Hans", "zh-Hant"]
    static func name(_ tag: String) -> String { Locale(identifier: "fr_FR").localizedString(forIdentifier: tag) ?? tag }
    /// As it follows « pour »: « l'allemand », « le suédois ».
    static func the(_ tag: String) -> String {
        let name = name(tag), first = name.folding(options: .diacriticInsensitive, locale: nil).lowercased().first ?? " "
        return "aeiou".contains(first) || tag == "he" ? "l'\(name)" : "le \(name)"
    }

    static var byName: [String] { all.sorted { name($0).localizedCompare(name($1)) == .orderedAscending } }

    /// The one that mail is translated into first, then the rest by name.
    @MainActor static var choices: [String] {
        let st = AppModel.shared.settings, own = [st.translateTo, st.readingLanguage, "fr"].first { !$0.isEmpty } ?? "fr"
        let first = all.first { $0 == own } ?? all.first { own.hasPrefix($0) } ?? "fr"
        return [first] + all.filter { $0 != first }.sorted { name($0).localizedCompare(name($1)) == .orderedAscending }
    }
}
