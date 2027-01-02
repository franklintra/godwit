import GodwitKit
import SwiftUI

/// Wit in the app: whether it is set up, what it can use, its conversations
/// and the one beside the mail. One per process, as the engine is: an answer
/// goes on while its view is away.
@MainActor @Observable
final class Wit {
    static let shared = Wit()

    struct Model: Identifiable, Hashable { var id: String; var name: String }

    @ObservationIgnored let app = AppModel.shared
    private var engine: Engine { app.engine }

    private(set) var models: [Model] = []
    private(set) var skills: [Core.SkillInfo] = []
    /// The conversations, the newest first; nil until they are read.
    private(set) var conversations: [Core.Conversation]?
    /// The conversation beside the mail, or in its sheet.
    private(set) var panel = WitSession()
    /// The one of the page « Wit ».
    private(set) var page = WitSession()
    @ObservationIgnored private var readings: [WitReading] = []
    /// When the page was left; in the future while it shows, or before it first did.
    @ObservationIgnored private var left = Date.distantFuture
    @ObservationIgnored private let refresher = Refresher()

    /// Made-up data on a build machine: nothing is asked of the engine (Wit/WitDemo.swift).
    @ObservationIgnored private(set) var isDemo = false
    private var demoIsReady = false

    /// A model answers. Without one every entry says how to set Wit up (WitSetup).
    var isReady: Bool { demoIsReady || !isDemo && !app.settings.defaultModel.isEmpty }
    /// The skills a question can name, and those that rewrite a draft.
    var askable: [Core.SkillInfo] { skills.filter { $0.enabled && $0.error.isEmpty && (!$0.ui || $0.output == "wit") } }
    var writing: [Core.SkillInfo] { skills.filter { $0.enabled && $0.error.isEmpty && $0.output == "replace-draft" } }

    // MARK: Following

    private init() { app.observers.append { [weak self] in self?.take($0) } }

    private func take(_ event: Core.Event) {
        switch event.type {
        case "approvals.changed": for s in sessions where s.id == event.conversationID { Task { await s.settle() } }
        case "runs.changed": if conversations != nil { Task { await loadConversations() } }
        case "skills.changed": Task { await loadSkills() }
        case "events.dropped": for s in sessions { Task { await s.reload() } }
        default: break
        }
    }

    private var sessions: [WitSession] { panel === page ? [panel] : [panel, page] }

    /// What the menus list. Read as they come on screen: the settings can change it.
    func loadChoices() async {
        guard !isDemo else { return }
        await loadSkills()
        guard let services = try? await engine.listModelServices() else { return }
        models = services.filter { !$0.kind.isEmpty }.flatMap { s in s.models.map { Model(id: "\(s.slug)/\($0)", name: Self.name(ofModel: s.names[$0] ?? $0)) } }
    }

    private func loadSkills() async { if !isDemo, let v = try? await engine.listSkills() { skills = v } }

    func loadConversations() async {
        guard !isDemo else { return }
        await refresher.run { [self] in if let v = try? await engine.listConversations(kind: "ask") { conversations = v.filter { !$0.title.isEmpty || $0.activeRunID != 0 } } }
    }

    /// A model as the menus name it: "gpt-6.2-sol" is « GPT 6.2 Sol ».
    static func name(ofModel id: String) -> String {
        guard !id.contains(" ") else { return id }
        return (id.split(separator: "/").last ?? "").split(separator: "-").map { $0.lowercased() == "gpt" ? "GPT" : $0.prefix(1).uppercased() + $0.dropFirst() }.joined(separator: " ")
    }

    func name(of ref: String) -> String {
        let ref = ref.isEmpty ? app.settings.defaultModel : ref
        return models.first { $0.id == ref }?.name ?? Self.name(ofModel: ref)
    }

    // MARK: Leading there

    /// The page, in the conversation it was left in a short while ago, else in a new one.
    func openPage(_ router: Router) {
        if !page.isNew, !page.talk.isLive, page.draft.isEmpty, left.timeIntervalSinceNow < -30 * 60 { page = WitSession() }
        showPage(router)
    }

    private func showPage(_ router: Router) {
        left = .distantFuture
        router.mailbox = .wit
        router.compactColumn = .detail
        // A row chosen in the sidebar leads to the next column by itself, after this.
        Task { if router.mailbox == .wit, router.thread == nil { router.compactColumn = .detail } }
    }

    func leavePage() { left = .now }

    func open(_ id: Int, _ router: Router) {
        if page.id != id { page = id == panel.id ? panel : WitSession(id: id) }
        showPage(router)
    }

    func open(inPanel id: Int) { if panel.id != id { panel = id == page.id ? page : WitSession(id: id) } }

    /// A question from outside the app's views: a shortcut, a notification.
    func ask(_ question: String, _ router: Router) {
        page = WitSession()
        router.sheet = nil
        openPage(router)
        if isReady { page.ask(question) }
    }

    /// The keyboard's: in the column where there is one, else in the page.
    func startConversation(_ router: Router) {
        if router.hasWitColumn { newPanel(router) } else {
            page = WitSession()
            openPage(router)
        }
    }

    func newPage() { page = WitSession() }

    /// A new conversation beside the mail, about the one that this window shows.
    func newPanel(_ router: Router) {
        panel = WitSession()
        attachMail(of: router)
    }

    /// Wit beside the mail on a wide screen, else over it, in the conversation about that mail.
    func openPanel(_ router: Router, wide: Bool) {
        if let now = router.reads, panel.thread != now.thread, !(wide && router.showsWit) {
            // What was typed and not sent comes along: it would be nowhere else.
            let typed = panel.editing == nil ? panel.draft : ""
            panel = WitThreads.conversation(about: now.thread).map { WitSession(id: $0, thread: now.thread) } ?? WitSession()
            panel.draft = typed
        }
        attachMail(of: router)
        if wide { router.showsWit = true } else { router.sheet = .wit }
    }

    /// A window's reader shows another mail: the next question asked there is about that one.
    func reads(_ mail: WitMail?, _ router: Router) {
        router.reads = mail
        if Windows.shared.isFront(router) { came(router) }
    }

    /// The window is in front now. All share one conversation: its next question is about the mail of this one.
    func came(_ router: Router) {
        // One that the user took out stays out.
        if router.hasWitColumn || router.sheet == .wit, panel.attached != router.reads?.mail.messageID { attachMail(of: router) }
    }

    private func attachMail(of router: Router) { if let now = router.reads { panel.attach(now.mail, thread: now.thread) } }

    func forget(_ id: Int) {
        conversations?.removeAll { $0.id == id }
        WitThreads.forget(id)
        if panel.id == id { panel = WitSession() }
        if page.id == id { page = WitSession() }
    }

    func delete(_ conversation: Core.Conversation) async {
        do {
            // A run under way keeps a conversation there.
            if conversation.activeRunID != 0 { try? await engine.cancelRun(runID: conversation.activeRunID) }
            if !isDemo { try await engine.deleteConversation(id: conversation.id) }
            forget(conversation.id)
        } catch {
            app.actions.failure = WitWords.sentence(error)
            await loadConversations()
        }
    }

    /// What Wit made of a conversation in the reader: kept while the app runs, for the last few.
    func reading(of thread: Int) -> WitReading {
        if let known = readings.first(where: { $0.thread == thread }) { return known }
        let new = WitReading(thread: thread)
        readings = [new] + readings.prefix(19)
        return new
    }

    #if DEBUG
    func show(isReady: Bool = true, panel: WitSession? = nil, page: WitSession? = nil, models: [Model] = [], skills: [Core.SkillInfo] = [], conversations: [Core.Conversation] = []) {
        (isDemo, demoIsReady) = (true, isReady)
        (self.models, self.skills, self.conversations) = (models, skills, conversations)
        if let panel { self.panel = panel }
        if let page { self.page = page }
    }
    #endif
}

/// The mail in a reader, and its conversation.
struct WitMail { var thread: Int; var mail: Core.Citation }

/// The conversation about each mail thread, so that the reader's button leads back to it.
@MainActor
private enum WitThreads {
    private static let key = "witThreads"
    private static var known: [String: Int] {
        get { UserDefaults.standard.dictionary(forKey: key) as? [String: Int] ?? [:] }
        set { UserDefaults.standard.set(newValue, forKey: key) }
    }
    static func conversation(about thread: Int) -> Int? { known[String(thread)] }
    static func forget(_ id: Int) { known = known.filter { $0.value != id } }
    static func remember(_ id: Int, about thread: Int) {
        // The newest 200: a conversation's number grows.
        var all = known
        all[String(thread)] = id
        known = all.count > 200 ? Dictionary(uniqueKeysWithValues: all.sorted { $0.value > $1.value }.prefix(200).map { ($0, $1) }) : all
    }
}

extension WitSession { func remember() { if let thread, let id { WitThreads.remember(id, about: thread) } } }

extension Mailbox {
    /// Wit's conversations, in the place of a list of mail.
    static let wit = Mailbox.unified("wit")
}

extension Core.Citation {
    init(_ m: Core.MessageSummary) {
        self.init()
        (messageID, subject, from, date, snippet) = (m.id, m.subject, m.from, m.sentAt.isZero ? m.date : m.sentAt, m.snippet)
    }
    init(_ c: Core.Cited) {
        self.init()
        (n, messageID, subject, from, date, snippet, gone) = (c.n, c.messageID, c.subject, c.from, c.date, c.snippet, c.gone)
    }
}
