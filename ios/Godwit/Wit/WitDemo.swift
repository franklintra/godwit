#if DEBUG
import Foundation
import GodwitKit

/// Made-up conversations for the pictures of App/Demo.swift. They come from
/// here alone: no engine and no network has a part in them.
@MainActor
enum WitDemo {
    /// What the editor of a draft opens with.
    static var writer: ((DraftSession) -> WitWriter)?
    /// What a cleanup card shows.
    static var cleanup: Core.CleanupList?

    static func start(_ screen: String, _ router: Router) {
        switch screen {
        case "wit-setup":
            Wit.shared.show(isReady: false)
            Wit.shared.openPage(router)
        case "wit":
            ready(page: WitSession())
            Wit.shared.openPage(router)
        case "wit-answer":
            ready(page: WitSession(demo: answer))
            Wit.shared.openPage(router)
        case "wit-approval":
            ready(page: WitSession(demo: approval))
            Wit.shared.openPage(router)
        case "wit-cleanup":
            cleanup = list
            ready(page: WitSession(demo: tidy))
            Wit.shared.openPage(router)
        case "wit-compose":
            ready()
            writer = { session in
                let w = WitWriter(session)
                w.show(WitSession(demo: rewrite))
                return w
            }
            var request = ComposeRequest.new()
            (request.to, request.subject, request.text) = (["camille@exemple.example"], "Week-end en Normandie", "Bonjour Camille,\n\nJe voulais te dire que je pense que je vais pouvoir venir vendredi soir.")
            router.sheet = .compose(request)
        case "wit-settings":
            ready()
            router.sheet = .settings(account: nil, page: .wit)
        default: ready() // wit-panel and wit-summary go on from a mail (Demo.swift)
        }
    }

    /// Beside the mail on an iPad, over it on an iPhone.
    static func showPanel(_ router: Router, wide: Bool) {
        ready(panel: WitSession(demo: about, draft: "Et le train du retour ?"))
        if wide { router.showsWit = true } else { router.sheet = .wit }
    }

    static func summarise(_ thread: Int, _ mails: [Int]) {
        guard let first = mails.first, let last = mails.last else { return }
        Wit.shared.reading(of: thread).show(summary: """
            PROGRESS
            - Camille propose la maison de Honfleur du 8 au 10 janvier <mail id="\(first)"/>.
            - Le train de 18 h 12 est retenu pour quatre <mail id="\(last)"/>.
            TODO: Dire à Camille, avant mardi, si vous apportez les draps.
            """, mails: mails)
    }

    private static func ready(panel: WitSession? = nil, page: WitSession? = nil) {
        Wit.shared.show(panel: panel, page: page,
                        models: [.init(id: "wit/gpt-6.2-sol", name: "GPT 6.2 Sol"), .init(id: "wit/gpt-6.2-luna", name: "GPT 6.2 Luna")],
                        skills: skills, conversations: [answer, approval, tidy, about])
    }

    // MARK: The data

    static let server: WitServer = {
        var s = WitServer()
        (s.url, s.keySet, s.models, s.tools) = ("https://wit.exemple.example", true, ["gpt-6.2-sol", "gpt-6.2-luna"], 4)
        (s.defaultModel, s.smallModel) = ("gpt-6.2-sol", "gpt-6.2-luna")
        return s
    }()

    static let tools: Core.MCPServer = {
        var s = Core.MCPServer()
        (s.id, s.name, s.url, s.enabled, s.granted) = (1, "Wit", "https://wit.exemple.example/mcp", true, true)
        s.tools = [("search_people", true), ("search_messages", true), ("timeline", true), ("ask_hermes", false)].map { name, trusted in
            var t = Core.MCPTool()
            (t.name, t.trusted) = (name, trusted)
            return t
        }
        return s
    }()

    private static let skills: [Core.SkillInfo] = ["shorter", "longer", "proofread", "tone-formal", "tone-friendly", "translate-draft", "humanize"].map { name in
        var s = Core.SkillInfo()
        (s.name, s.enabled, s.builtin, s.ui, s.output, s.on) = (name, true, true, true, "replace-draft", ["draft", "selection"])
        return s
    }

    private static func conversation(_ id: Int, _ title: String, _ turns: [Core.Turn]) -> Core.Conversation {
        var c = Core.Conversation()
        (c.id, c.kind, c.title, c.turns, c.updatedAt) = (id, "ask", title, turns, GoTime(.now - Double(id) * 9000))
        return c
    }

    private static func cited(_ n: Int, _ from: String, _ subject: String, _ snippet: String, days: Double) -> Core.Cited {
        var c = Core.Cited()
        (c.n, c.messageID, c.from, c.subject, c.snippet, c.date, c.callIDs) = (n, 900_000 + n, from, subject, snippet, GoTime(.now - days * 86_400), ["c1"])
        return c
    }

    private static func call(_ id: String, _ name: String, _ args: JSONValue, result: JSONValue? = .object([:]), approval: Core.Approval? = nil) -> Core.TurnCall {
        var c = Core.TurnCall()
        (c.id, c.name, c.args, c.approval) = (id, name, args, approval)
        if let result {
            var r = Core.ToolResult()
            (r.callID, r.name, r.output) = (id, name, result)
            c.result = r
        }
        return c
    }

    /// A turn whose calls come first, then its text.
    private static func turn(_ id: String, _ question: String, thought: String = "", calls: [Core.TurnCall] = [], text: String = "", cited: [Core.Cited] = [], seconds: Int = 9) -> Core.Turn {
        var t = Core.Turn()
        (t.id, t.question, t.calls, t.cited, t.canAskAgain, t.elapsed) = (id, question, calls, cited, true, seconds * 1_000_000_000)
        func step(_ kind: String, _ text: String = "", _ call: Int = 0) { var s = Core.TurnStep(); (s.kind, s.text, s.call) = (kind, text, call); t.steps.append(s) }
        if !thought.isEmpty { step("reasoning", thought) }
        for i in calls.indices { step("call", "", i) }
        if !text.isEmpty { step("text", text) }
        return t
    }

    private static func waiting(_ id: Int, _ tool: String, _ args: JSONValue, destinations: [String] = [], draftEdit: Bool = false, forConversation: Bool = false) -> Core.Approval {
        var a = Core.Approval()
        (a.id, a.runID, a.callID, a.tool, a.args, a.state) = (id, 1, "c\(id)", tool, args, "pending")
        (a.destinations, a.draftEdit, a.sessionAllow) = (destinations, draftEdit, forConversation)
        return a
    }

    private static let mails = [
        cited(1, "Camille Moreau <camille@exemple.example>", "Week-end en Normandie", "La maison est libre du 8 au 10. Il faut confirmer avant mardi.", days: 1),
        cited(2, "Atelier Martin <contact@atelier.example>", "Facture 2026-118", "Votre facture de 240 € est à régler avant le 15 janvier.", days: 3),
        cited(3, "Hugo Petit <hugo@exemple.example>", "Compte rendu", "Peux-tu relire la page 2 avant vendredi ?", days: 2),
    ]

    private static var answer: Core.Conversation {
        conversation(1, "Qui attend encore ma réponse ?", [turn("1", "Qui attend encore ma réponse ?", thought: "**Chercher les questions sans réponse**\nJe regarde les dix derniers jours.",
            calls: [call("c1", "search_mail", .object(["query": .string("question")])), call("c2", "get_thread", .object(["id": .int(1)]))],
            text: """
                **Trois personnes** attendent une réponse :

                1. Camille veut savoir si vous venez, avant mardi <mail id="1"/>.
                2. L'atelier Martin attend 240 € pour le 15 janvier <mail id="2"/>.
                3. Hugo vous demande de relire la page 2 <mail id="3"/>.

                Le plus pressé :

                <mail id="1" card/>
                """, cited: mails)])
    }

    private static var approval: Core.Conversation {
        let a = waiting(2, "reply_to_mail", .object([
            "id": .int(1), "to": .array([.string("Camille Moreau <camille@exemple.example>")]), "cc": .array([]), "subject": .string("Re: Week-end en Normandie"),
            "html": .string("<p>Bonjour Camille,</p><p>C'est oui pour le 8 janvier. J'apporte les draps et de quoi dîner le premier soir.</p><p>À vendredi !</p><div data-godwit=\"signature\">Alice</div><div data-godwit=\"quote\">…</div>"),
        ]))
        let b = waiting(3, "mcp_1_ask_hermes_0a1b2c", .object(["question": .string("Alice est-elle libre le vendredi 8 janvier au soir ?")]), destinations: ["wit.exemple.example"])
        return conversation(2, "Réponds à Camille que je viens", [turn("1", "Réponds à Camille que je viens", calls: [
            call("c1", "search_mail", .object(["query": .string("Camille Normandie")])), call("c2", a.tool, a.args, result: nil, approval: a), call("c3", b.tool, b.args, result: nil, approval: b),
        ], cited: [mails[0]])])
    }

    private static var tidy: Core.Conversation {
        conversation(3, "Fais le ménage dans les publicités", [turn("1", "Fais le ménage dans les publicités", calls: [
            call("c1", "archive_mail", .object([:]), result: .object(["applied": .int(4), "batch_ids": .array([.int(7)])])),
            call("c2", "propose_cleanup", .object([:]), result: .object(["cleanup_list": .object(["list_id": .int(5)])])),
        ], text: "J'ai archivé les quatre reçus. Pour les publicités, cochez ce qui peut partir.")])
    }

    private static var about: Core.Conversation {
        conversation(4, "Que dois-je faire ?", [turn("1", "Que dois-je faire ?", calls: [call("c1", "get_thread", .object(["id": .int(1)]))],
            text: "Deux choses, avant mardi :\n\n- dire à Camille si vous venez <mail id=\"1\"/> ;\n- choisir entre les draps et le dîner du premier soir.\n\nJe peux préparer la réponse.", cited: [mails[0]], seconds: 4)])
    }

    private static var rewrite: Core.Conversation {
        let a = waiting(6, "update_draft", .object([
            "draft_id": .int(1), "revision": .int(1),
            "old": .string("<p>Bonjour Camille,</p><p>Je voulais te dire que je pense que je vais pouvoir venir vendredi soir.</p>"),
            "html": .string("<p>Bonjour Camille,</p><p>Bonne nouvelle : je vais pouvoir venir vendredi soir.</p>"),
        ]), draftEdit: true)
        return conversation(9, "", [turn("1", "Plus court", calls: [call("c6", a.tool, a.args, result: nil, approval: a)])])
    }

    private static var list: Core.CleanupList {
        var l = Core.CleanupList()
        (l.id, l.reason, l.expires) = (5, "Des publicités de plus de six mois, que vous n'avez jamais ouvertes.", GoTime(.now + 86_400))
        func group(_ kind: String, _ name: String, _ sender: String, _ count: Int, _ at: Int, protected: String = "") -> Core.CleanupGroup {
            var g = Core.CleanupGroup()
            (g.kind, g.name, g.sender, g.messages, g.bytes, g.protected) = (kind, name, sender, count, count * 84_000, protected)
            g.items = (0..<count).map { i in
                var m = Core.CleanupItem()
                (m.id, m.subject, m.bytes, m.checked) = (at + i, "Offre n° \(i + 1)", 84_000, kind == "suggested")
                return m
            }
            return g
        }
        l.groups = [group("suggested", "Boutique Exemple", "promo@boutique.example", 38, 100), group("suggested", "Voyages Exemple", "offres@voyages.example", 21, 200),
                    group("maybe", "Gazette", "lettre@gazette.example", 6, 300), group("protected", "", "", 2, 400, protected: "starred")]
        l.messages = 67
        return l
    }
}
#endif
