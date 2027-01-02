import Testing
@testable import GodwitKit

/// An answer's blocks on one line each, for a test to read.
private func lines(_ text: WitText) -> [String] {
    text.blocks.map { b in
        let inline = b.runs.map { r in
            if let n = r.cite { return "{\(n)}" }
            var s = r.text
            if r.code { s = "`\(s)`" }
            if r.italic { s = "/\(s)/" }
            if r.bold { s = "*\(s)*" }
            if r.strikethrough { s = "~\(s)~" }
            return r.link.isEmpty ? s : "\(s)<\(r.link)>"
        }.joined()
        let depth = String(repeating: ">", count: b.depth)
        switch b.kind {
        case .paragraph: return depth + inline
        case .heading: return "# " + inline
        case .item(let marker): return depth + marker + " " + inline
        case .quote: return "| " + inline
        case .code: return "code:" + b.code
        case .table(let rows): return "table:" + rows.map { $0.map { $0.map(\.text).joined() }.joined(separator: ",") }.joined(separator: ";")
        case .rule: return "---"
        case .card(let n): return depth + "card \(n)"
        }
    }
}

@Test func answerBlocks() {
    let text = WitText("""
        Trois messages **attendent** votre réponse <mail id="2"/>.

        **Le plus urgent**
        La facture de *Camille*, avant le 4.

        1. Payer la facture
           sur le site
        2. Répondre
           - à Camille
           - à Sacha

        ## Ensuite ##
        > une citation
        > sur deux lignes

        ---
        ```swift
        let a = 1

        // **rien**
        ```
        """)
    #expect(lines(text) == [
        "Trois messages *attendent* votre réponse{2}.", "*Le plus urgent* La facture de /Camille/, avant le 4.",
        "1. Payer la facture sur le site", "2. Répondre", ">• à Camille", ">• à Sacha", "# Ensuite", "| une citation sur deux lignes", "---",
        "code:let a = 1\n\n// **rien**",
    ])
    #expect(text.cited == [2])
}

@Test func answerHeadsWithBold() {
    #expect(lines(WitText("**À faire**\n\nPayer.")) == ["# *À faire*", "Payer."])
}

@Test func answerCards() {
    let text = WitText("Voici :\n\n<mail id=\"1\" card/>\n\n<mail id=\"12\" card/>\n- un point <mail id=\"3\" card/> suite")
    #expect(lines(text) == ["Voici :", "card 1", "card 12", "• un point", "card 3", "suite"])
    #expect(text.cited == [1, 3, 12])
    #expect(WitText("Payé <mail id=\"4\"/>.").plain == "Payé [4].")
}

@Test func answerInline() {
    func inline(_ s: String) -> String { lines(WitText(s)).joined(separator: "¶") }
    #expect(inline("5 * 3 = 15 et snake_case_name") == "5 * 3 = 15 et snake_case_name")
    #expect(inline("***les deux*** et ~~rien~~ et `a * b`") == "*/les deux/* et ~rien~ et `a * b`")
    #expect(inline("un **gras jamais fermé") == "un **gras jamais fermé")
    #expect(inline(#"\*pas gras\*"#) == "*pas gras*")
    #expect(inline("Voir https://a.example/x?y=1. Puis (https://b.example)") == "Voir https://a.example/x?y=1<https://a.example/x?y=1>. Puis (https://b.example<https://b.example>)")
    #expect(inline("[le **site**](https://a.example/a_(b)) ici") == "le <https://a.example/a_(b)>*site*<https://a.example/a_(b)> ici")
    #expect(inline("ligne\nsuite  \nautre") == "ligne suite\nautre")
}

/// The model writes the answer, maybe with a mail's words: none of it runs or loads.
@Test func answerTrustsNothing() {
    func inline(_ s: String) -> String { lines(WitText(s)).joined(separator: "¶") }
    #expect(inline("[clic](javascript:alert(1))") == "clic")
    #expect(inline("[clic](godwit://setup?k=1)") == "clic")
    #expect(inline("![suivi](https://pixel.example/1.png)") == "suivi")
    #expect(inline("<script>x</script>") == "<script>x</script>")
    #expect(inline("<https://ok.example>") == "https://ok.example<https://ok.example>")
}

@Test func answerTables() {
    let text = WitText("| Qui | Combien |\n|---|--:|\n| Camille | 12 € |\n| Sacha |\nFin")
    #expect(lines(text) == ["table:Qui,Combien;Camille,12 €;Sacha,", "Fin"])
}

/// As it comes, what is half written shows as it will most likely end.
@Test func answerGrows() {
    var text = WitText()
    text.append("Un **mot")
    #expect(lines(text) == ["Un *mot*"])
    text.append("** et <mail id=")
    #expect(lines(text) == ["Un *mot* et"])
    text.append("\"2\"/> [un lien](https://a.ex")
    #expect(lines(text) == ["Un *mot* et{2} un lien"])
    text.append("ample)\n\n```\nlet a")
    #expect(lines(text) == ["Un *mot* et{2} un lien<https://a.example>", "code:let a"])
    text.append(" = 1\n``")
    #expect(lines(text).last == "code:let a = 1")
    text.append("`\n\nFin **non fermé")
    text.close()
    #expect(lines(text) == ["Un *mot* et{2} un lien<https://a.example>", "code:let a = 1", "Fin **non fermé"])
}

/// Word by word or whole, an answer reads the same, and its blocks keep their place.
@Test func answerGrowsToTheSame() {
    let whole = """
        Bonjour. Voici **trois** points :

        - le *premier*

          avec une suite
        - le deuxième <mail id="1"/>
        - le troisième

        1. un

        2. deux

        <mail id="3" card/>

        | a | b |
        |---|---|
        | 1 | 2 |

        ```
        code

        ici
        ```

        Un * seul et la fin.
        """
    for step in [1, 3, 7] {
        var grown = WitText(), rest = whole[...], seen: [Int] = []
        while !rest.isEmpty {
            grown.append(String(rest.prefix(step)))
            rest = rest.dropFirst(step)
            #expect(grown.blocks.map(\.id) == Array(0..<grown.blocks.count))
            seen.append(grown.blocks.count)
        }
        grown.close()
        #expect(lines(grown) == lines(WitText(whole)), "in steps of \(step)")
    }
}

@Test func longAnswersStayQuick() {
    var text = WitText()
    let clock = ContinuousClock.now
    for i in 0..<6000 { text.append(i % 40 == 39 ? "fin.\n\n" : "mot\(i) **gras** ") }
    #expect(text.blocks.count == 150)
    // A word costs its paragraph, not the answer. The bound is wide: a debug build on a busy machine.
    #expect(ContinuousClock.now - clock < .seconds(20))
}

@Test func digests() {
    let text = "PROGRESS\n- Camille propose mardi <mail id=\"11\"/>.\n- Sacha accepte <mail id=\"12\"/><mail id=\"99\"/>\n-  \nTODO: Confirmer l'heure avant lundi"
    let digest = WitDigest(text, messages: [11, 12])
    #expect(digest?.steps.count == 2)
    #expect(digest?.steps[0].map { $0.cite.map { "{\($0)}" } ?? $0.text } == ["Camille propose mardi", "{1}", "."])
    #expect(digest?.steps[1].compactMap(\.cite) == [2])
    #expect(digest?.todo.map(\.text) == ["Confirmer l'heure avant lundi"])
    #expect(WitDigest("Un simple résumé.", messages: [11]) == nil)
}
