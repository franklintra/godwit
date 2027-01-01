import Foundation
import Testing
@testable import GodwitKit

private func json(_ s: String) -> JSONValue { try! JSONDecoder().decode(JSONValue.self, from: Data(s.utf8)) }

private func approval(_ tool: String, _ args: String, form: String? = nil) -> Core.Approval {
    var a = Core.Approval()
    (a.id, a.tool, a.args, a.state) = (7, tool, json(args), "pending")
    if let form { a.form = json(form) }
    return a
}

@Test func draftsShowAllThatWillBeWritten() {
    guard case .draft(let d) = WitCard(approval("reply_to_mail", """
        {"to":["Camille <c@a.example>"],"cc":["s@a.example"],"subject":"Re: Plan","html":"<p>Bonjour,</p><ul><li>un</li><li><p>deux</p></li></ul><p>A &amp; B<br>suite</p><div data-godwit=\\"signature\\">Moi</div><div data-godwit=\\"quote\\">avant</div>",
         "attachments":[{"id":3,"filename":"plan.pdf","size":2048}]}
        """)) else { Issue.record("no draft"); return }
    #expect(d.to == ["Camille <c@a.example>"])
    #expect(d.cc == ["s@a.example"])
    #expect(d.text == "Bonjour,\n• un\n• deux\n\nA & B\nsuite")
    #expect(d.hasSignature && d.hasQuote)
    #expect(d.files == [.init(name: "plan.pdf", size: 2048)])
}

@Test func editsShowWhatChanges() {
    guard case .edit(let e) = WitCard(approval("edit_draft", #"{"draft_id":1,"old_subject":"Avant","to":["a@b.example"],"html":"<p>neuf</p>","old":"<p>vieux</p>"}"#)) else { Issue.record("no edit"); return }
    #expect(e.subject == "Avant" && e.newSubject == nil && e.cc == nil)
    #expect(e.to == .init(old: "", new: "a@b.example"))
    #expect(e.text == .init(old: "vieux", new: "neuf"))
}

@Test func batchesKeepWhatIsChecked() {
    let a = approval("unstar_mail", #"{"action":"unstar_mail","ids":[1,2],"selected_ids":[1,2],"items":[{"id":1,"msg_id":11,"account_id":1,"subject":"A","from":"a@b.example","date":1},{"id":2,"msg_id":12,"account_id":1,"subject":"B","from":"b@b.example","date":1}]}"#)
    guard case .batch(let items) = WitCard(a) else { Issue.record("no batch"); return }
    #expect(items.map(\.message) == [11, 12])
    let kept = WitBatchItem.keep([2], of: a.args)
    #expect(kept["selected_ids"] == .array([.int(2)]) && kept["ids"] == .array([.int(2)]))
    #expect(kept["items"].items.map { $0["msg_id"].number } == [12])
    #expect(kept["action"].text == "unstar_mail")
}

@Test func questionsAndForms() {
    guard case .questions(let q) = WitCard(approval("ask_user_question", #"{"questions":[{"question":"Lequel ?","header":"Choix","options":[{"label":"A","description":"le premier"},{"label":"B","description":""}],"multiSelect":true}]}"#)) else { Issue.record("no questions"); return }
    #expect(q.server.isEmpty && q.round == 0)
    #expect(q.questions[0].takesSeveral && q.questions[0].takesWords)
    #expect(q.questions[0].options.map(\.label) == ["A", "B"])
    // A form of a server comes over its call.
    guard case .questions(let f) = WitCard(approval("mcp_2_ask_0a1b2c", "{}", form: #"{"server":"Agenda","round":2,"message":"Quel jour ?","questions":[{"question":"Jour","kind":"choice","required":true,"options":[{"label":"lundi"}],"multiSelect":false}]}"#)) else { Issue.record("no form"); return }
    #expect(f.server == "Agenda" && f.round == 2 && f.questions[0].isRequired && !f.questions[0].takesWords)
}

@Test func rulesReadAsASentence() {
    guard case .rule(let r) = WitCard(approval("propose_rule", """
        {"rule":{"name":"Factures","trigger":"receive","match":"all","conditions":[{"field":"from","op":"contains","value":"@shop.example"},{"field":"label","op":"is","value":"bill"}],
        "actions":[{"kind":"label","label":"bill"},{"kind":"forward","to":"compta@a.example"}]},"background":false,"first_time":null,"matches":12,"mail":[{"id":4,"from":"Shop <x@shop.example>","subject":"Facture","date":"2027-01-01T00:00:00Z"}],"labels":{"bill":"Factures"}}
        """)) else { Issue.record("no rule"); return }
    #expect(r.words == "Quand un e-mail arrive, si l'expéditeur contient « @shop.example » et l'étiquette est « Factures » : poser l'étiquette « Factures », puis transférer à compta@a.example")
    #expect(r.matches == 12 && r.forwards == ["compta@a.example"] && r.mail.count == 1)
}

@Test func aServersToolShowsItsArguments() {
    guard case .other(let f) = WitCard(approval("mcp_12_ask_hermes_0a1b2c", #"{"question":"Où en est le devis ?","max_items":3,"deep":true}"#)) else { Issue.record("no fields"); return }
    #expect(f == [.init(name: "deep", value: "oui"), .init(name: "max items", value: "3"), .init(name: "question", value: "Où en est le devis ?")])
    #expect(WitWords.name("mcp_12_ask_hermes_0a1b2c") == "Question à Hermes")
    #expect(WitWords.name("mcp_12_list_open_loops_0a1b2c") == "List open loops")
}

@Test func callsReadAsALine() {
    func call(_ name: String, _ args: String = "{}") -> WitCall { WitCall(id: "1", name: name, args: json(args)) }
    #expect(WitWords.line([call("search_mail", #"{"query":"facture"}"#)], isLive: true) == "Recherche dans les e-mails : « facture »")
    #expect(WitWords.line([call("get_message"), call("get_message")], isLive: false) == "2 messages lus")
    #expect(WitWords.line([call("mcp_3_search_messages_0a1b2c", #"{"query":"toit"}"#)], isLive: false) == "Recherche dans l'archive : « toit »")
    var sorted = call("archive_mail")
    (sorted.isOver, sorted.output) = (true, json(#"{"applied":3,"batch_ids":[8]}"#))
    #expect(sorted.sorted?.count == 3 && sorted.sorted?.batches == [8])
    var deleted = call("delete_mail")
    (deleted.isOver, deleted.output) = (true, json(#"{"batch_id":9,"messages":12,"deleted_for_good_on":"2027-01-08"}"#))
    #expect(deleted.sorted == .init(count: 12, batches: [9], until: "2027-01-08"))
    #expect(WitWords.sorted("delete_mail", 12) == "12 e-mails supprimés")
    var list = call("propose_cleanup")
    (list.isOver, list.output) = (true, json(#"{"cleanup_list":{"list_id":5}}"#))
    #expect(list.cleanupList == 5)
}

@Test func thoughtsHaveATitle() {
    let text = "**Chercher la facture**\nIl faut voir.\n\n**Vérifier la date**\nPuis lire."
    #expect(WitWords.title(ofThought: text, isLive: true) == "Vérifier la date")
    #expect(WitWords.title(ofThought: text, isLive: false) == "Chercher la facture")
    #expect(WitWords.title(ofThought: "Je lis. Puis je réponds.", isLive: false) == "Je lis.")
    #expect(WitWords.duration(.milliseconds(400)) == "1 s")
    #expect(WitWords.duration(.seconds(95)) == "1 min 35 s")
}

@Test func failuresSayWhatToDo() {
    #expect(WitWords.failure("ai:unavailable").contains("Tailscale"))
    #expect(WitWords.failure("ai:unavailable:wit_unavailable").contains("pas ses modèles"))
    #expect(WitWords.failure("ai:cut") == WitWords.failure("ai:incomplete"))
    #expect(WitWords.failure("ai_not_configured").contains("code du Mac"))
    #expect(WitWords.failure("ai:internal") == WitWords.failure("?"))
    #expect(WitWords.sentence(CancellationError()).isEmpty)
    #expect(WitWords.reason(EngineError(code: "x", cause: "run_active", message: "")) == "x")
}

// MARK: Rewriting

@Test func aSelectionFindsItsHTML() {
    func found(_ select: String, in text: String, _ html: String) -> String? {
        guard let r = text.range(of: select) else { return "no selection" }
        let range = text.distance(from: text.startIndex, to: r.lowerBound)..<text.distance(from: text.startIndex, to: r.upperBound)
        return WitSelection.bytes(of: range, in: text, editable: html).map { String(decoding: Array(html.utf8)[$0], as: UTF8.self) }
    }
    let html = "<p>Bonjour <strong>Zoé</strong> &amp; co,</p><p>À vendredi<br>au café.</p>"
    let text = "Bonjour Zoé & co,\n\nÀ vendredi\nau café."
    #expect(found("Bonjour", in: text, html) == "Bonjour")
    #expect(found("Zoé", in: text, html) == "<strong>Zoé</strong>" || found("Zoé", in: text, html) == "Zoé")
    #expect(found("& co", in: text, html) == "&amp; co")
    #expect(found(" Zoé & ", in: text, html) == "<strong>Zoé</strong> &amp;")
    #expect(found("vendredi\nau", in: text, html) == "vendredi<br>au")
    #expect(found("co,\n\nÀ", in: text, html) == "co,</p><p>À")
    #expect(found(text, in: text, html) == html)
    // Lists: the editor's markers are not in the HTML.
    let list = RichText("Voici\n•\tun\n•\tdeux mots\n1. fin")
    #expect(found("deux mots", in: list.string, list.html()) == "deux mots")
    #expect(found("•\tun\n•\tdeux mots", in: list.string, list.html()) == "<li>un</li><li>deux mots</li>")
    // What the editor does not know comes after its text.
    #expect(found("Oui", in: "Oui", "<p>Oui</p><table><tr><td>x</td></tr></table>") == "Oui")
    #expect(found("Non", in: "Non", "<p>Oui</p>") == nil)
    #expect(WitSelection.bytes(of: 0..<1, in: " a", editable: "<p>a</p>") == nil)
}

@Test func diffsShowTheWords() {
    let d = WitDiff(old: "Bonjour, je viens vendredi soir.", new: "Bonjour, nous venons vendredi soir.")
    #expect(d.runs == [.init(kind: .same, text: "Bonjour, "), .init(kind: .removed, text: "je viens"), .init(kind: .added, text: "nous venons"), .init(kind: .same, text: " vendredi soir.")])
    #expect(!d.isRewrite && d.hasChanges)
    #expect(!WitDiff(old: "a b", new: "a b").hasChanges)
    #expect(WitDiff(old: "un deux trois", new: "quatre cinq six").isRewrite)
    #expect(WitDiff(old: "", new: "tout neuf").isRewrite)
}

@Test func proposalsReadTheDraftsEdit() {
    var a = approval("update_draft", #"{"draft_id":1,"revision":4,"old":"<p>Salut</p>","html":"<p>Bonjour</p>","old_subject":"x","subject":"Plan"}"#)
    #expect(WitProposal(a) == nil)
    a.draftEdit = true
    let p = WitProposal(a)
    #expect(p?.old == "Salut" && p?.new == "Bonjour" && p?.subject == "Plan" && p?.oldSubject == "x")
}

@Test func aBodyIsTranslatedInPlace() {
    let html = #"<style>p{color:red}</style><p class="a">Hello <b>world</b> &amp; you</p><pre>Hello </pre><code>world</code><p>Same</p>"#
    let out = ReaderHTML.translated(html, ["Hello ": "Bonjour ", "world": "<monde>", " & you": " & vous", "p{color:red}": "non"])
    #expect(out == #"<style>p{color:red}</style><p class="a">Bonjour <b>&lt;monde&gt;</b> &amp; vous</p><pre>Hello </pre><code>world</code><p>Same</p>"#)
    #expect(ReaderHTML.translated(html, [:]) == html)
}
