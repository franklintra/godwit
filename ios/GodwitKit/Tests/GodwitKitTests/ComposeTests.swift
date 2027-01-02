import Foundation
import Testing
@testable import GodwitKit

private typealias Run = RichText.Run

// MARK: Body

@Test func writesParagraphsAsTheRecipientSeesThem() {
    #expect(RichText("").html() == "")
    #expect(RichText("Bonjour,\n\nÀ demain\nFranklin").html() == "<p>Bonjour,</p><p>À demain<br>Franklin</p>")
    #expect(RichText("a\n\n\nb\n\n").html() == "<p>a<br><br></p><p>b</p>")
    #expect(RichText("a\r\nb").html() == "<p>a<br>b</p>")
}

@Test func escapesWhatTheUserTyped() {
    #expect(RichText(#"<script>&amp; "x" 'y'"#).html() == "<p>&lt;script&gt;&amp;amp; &#34;x&#34; &#39;y&#39;</p>")
    let link = RichText([Run("ici", link: #"https://a.b/?q="><img src=x>&c=1"#)])
    #expect(link.html() == "<p><a href=\"https://a.b/?q=&#34;&gt;&lt;img src=x&gt;&amp;c=1\">ici</a></p>")
    #expect(RichText([Run("non", link: "javascript:alert(1)")]).html() == "<p>non</p>")
}

@Test func keepsSpacesAndDropsControls() {
    #expect(RichText("  a   b").html() == "<p>\u{A0} a \u{A0} b</p>")
    #expect(RichText("a\tb\u{0}\u{FFFC}").html() == "<p>a\u{A0}\u{A0}\u{A0} b</p>")
    #expect(RichText("  a   b\n\n\nc\n").html(plain: true) == "<p>  a   b<br><br></p><p>c</p>")
    #expect(RichText("•\ta").html(plain: true) == "<p>•\ta</p>")
}

@Test func writesStyles() {
    let t = RichText([Run("a "), Run("b", bold: true), Run("c", bold: true, italic: true), Run("d", underline: true, strikethrough: true)])
    #expect(t.html() == "<p>a <strong>b</strong><strong><em>c</em></strong><u><s>d</s></u></p>")
    #expect(RichText([Run("a", bold: true), Run("b", bold: true)]) == RichText([Run("ab", bold: true)]))
}

@Test func writesLists() {
    #expect(RichText("Courses\n•\tpain\n•\tlait\nVoilà").html() == "<p>Courses</p><ul><li>pain</li><li>lait</li></ul><p>Voilà</p>")
    #expect(RichText("1.\ta\n2.\tb\n•\tc").html() == "<ol><li>a</li><li>b</li></ol><ul><li>c</li></ul>")
    #expect(RichText([Run("•", bold: true), Run("\t"), Run("a", bold: true)]).html() == "<ul><li><strong>a</strong></li></ul>")
    #expect(RichText("1. a\n- b").html() == "<p>1. a<br>- b</p>")
    #expect(RichText("•\ta\u{2028}b").html() == "<ul><li>a<br>b</li></ul>")
}

@Test func readsWhatItWrites() {
    let texts = [
        "Bonjour,\n\nÀ demain\nFranklin", "a\n\n\nb", "a\n\n\n\n\nb", "\n\nx", "x\n\n•\ta\n•\tb\n\ny", "•\ta\n\n\n\ny", "1.\ta\n2.\tb\n\n•\tc",
        "•\ta\u{2028}b\n•\t", "•\ta\n\n\n\n1.\tb", "<b>&nbsp;", "\u{A0}!\u{202F}?", "x\n\n\n•\ta", "\n\n•\ta",
    ]
    for t in texts {
        let html = RichText(t).html()
        let back = DraftBody(html: html)
        #expect(back.text.string == t, "\(t.debugDescription) → \(html)")
        #expect(back.kept.isEmpty)
        #expect(RichText(back.text.runs).html() == html)
    }
    for t in ["a  b\n\n\nc\nd", "•\tx\n> y", " a"] {
        #expect(DraftBody(html: RichText(t).html(plain: true), plain: true).text.string == t)
    }
    let styled = RichText([Run("a"), Run("b", bold: true, italic: true), Run("c", underline: true, strikethrough: true), Run("de", bold: true, link: "https://a.b/?x=1&y=2")])
    #expect(DraftBody(html: styled.html()).text == styled)
}

@Test func readsTheDesktopsHTML() {
    let html = "<p>Bonjour <strong>toi</strong><br/></p><ul><li><p>un</p></li><li><p>deux</p></li></ul><p><br/></p><p>fin</p>"
    #expect(DraftBody(html: html).text.string == "Bonjour toi\n\n•\tun\n•\tdeux\n\n\n\nfin")
    #expect(DraftBody(html: "<div>a</div><div>b</div>\n<div><br/></div><div>c</div>").text.string == "a\nb\n\nc")
    #expect(DraftBody(html: "<p>\n  a\n  b\n</p>").text.string == "a b")
    #expect(DraftBody(html: "<p></p>").text.string == "")
}

@Test func keepsQuoteAndSignatureAsWritten() {
    let quote = ##"<blockquote data-godwit="quote" style="margin:0;padding:0;border:0"><p>Le 3, A &lt;a@b.c&gt; :</p><blockquote><table><tbody><tr><td bgcolor="#fff">é &#39;x&#39;</td></tr></tbody></table><img src="cid:a@b"/></blockquote></blockquote>"##
    let signature = #"<div data-godwit="signature"><p>-- <br/>Franklin</p></div>"#
    var body = DraftBody(html: "<p></p>" + signature + quote)
    #expect(body.text.string.isEmpty)
    #expect(body.html == "<p></p>" + signature + quote)
    body.text = RichText("Merci")
    #expect(body.html == "<p>Merci</p>" + signature + quote)
    #expect(body.imageIDs == ["a@b"])
    body.sign(as: #"<p>ignored</p><div data-godwit="signature"><p>Autre</p></div>"#)
    body.quote = ""
    #expect(body.html == #"<p>Merci</p><div data-godwit="signature"><p>Autre</p></div>"#)
}

@Test func keepsFormattingItDoesNotKnow() {
    let table = #"<table border="1"><tbody><tr><td>x</td></tr></tbody></table><p>après</p>"#
    var body = DraftBody(html: "<p>avant</p>" + table)
    #expect(body.text.string == "avant")
    #expect(body.kept == table)
    #expect(body.html == "<p>avant</p>" + table)
    body.text = RichText("avant tout")
    #expect(body.html == "<p>avant tout</p>" + table)
    for html in [#"<p>a <span style="font-size: 18pt">b</span></p>"#, #"<p><img src="cid:img-0@godwit"/></p>"#, "<blockquote><p>q</p></blockquote>",
                 "<ul><li>a<ul><li>b</li></ul></li></ul>", "<h1>t</h1>", #"<p style="text-align: center">c</p>"#, "text <b>a</b> <img/>", "<p>broken"] {
        let b = DraftBody(html: html)
        #expect(b.text.string.isEmpty && b.kept == html && b.html == html, "\(html)")
    }
}

// MARK: Lists

@Test func togglesLists() {
    func toggled(_ s: ListEditing.Style, _ t: String, _ r: Range<Int>) -> String { ListEditing.apply(ListEditing.toggle(s, in: t, selection: r), to: t) }
    #expect(toggled(.bullet, "", 0..<0) == "•\t")
    #expect(toggled(.bullet, "a\nb\nc", 0..<3) == "•\ta\n•\tb\nc")
    #expect(toggled(.bullet, "•\ta\n•\tb", 0..<7) == "a\nb")
    #expect(toggled(.number, "•\ta\n\n•\tb", 0..<8) == "1.\ta\n\n1.\tb")
    #expect(toggled(.number, "1.\ta\nb\n2.\tc", 5..<5) == "1.\ta\n2.\tb\n3.\tc")
    #expect(toggled(.number, "1.\ta\n2.\tb\n3.\tc", 5..<5) == "1.\ta\nb\n1.\tc")
    #expect(ListEditing.style(in: "a\n1.\tb", at: 4) == .number)
}

@Test func returnGoesOnWithTheList() {
    func typed(_ old: String, _ new: String, _ caret: Int?) -> String { ListEditing.apply(ListEditing.follow(from: old, to: new, caret: caret), to: new) }
    #expect(typed("•\ta", "•\ta\n", 4) == "•\ta\n•\t")
    #expect(typed("•\ta\n\nb", "•\ta\n\n\nb", 4) == "•\ta\n•\t\n\nb")
    #expect(typed("1.\ta\n2.\tb", "1.\ta\n\n2.\tb", 5) == "1.\ta\n2.\t\n3.\tb")
    #expect(typed("•\ta\n•\t", "•\ta\n•\t\n", 7) == "•\ta\n")
    #expect(typed("•\tab", "•\ta\nb", nil) == "•\ta\n•\tb")
    #expect(typed("a", "a\n", 2) == "a\n")
    #expect(typed("•\ta", "•\tab", 4) == "•\tab")
    #expect(typed("x\n•\ta", "x\n•a", 3) == "x\na") // Backspace after the marker
    #expect(typed("12.\ta", "12.a", 3) == "a")
}

@Test func theCursorFollowsTheMarkers() {
    func caret(_ old: String, _ new: String, _ at: Int) -> Int { ListEditing.moved(at, by: ListEditing.follow(from: old, to: new, caret: at)) }
    #expect(caret("•\ta", "•\ta\n", 4) == 6)
    #expect(caret("•\ta\n•\t", "•\ta\n•\t\n", 7) == 4)
    #expect(caret("1.\ta\n2.\tb", "1.\ta\n\n2.\tb", 5) == 8)
    #expect(caret("x\n•\ta", "x\n•a", 3) == 2)
    #expect(ListEditing.moved(3, by: ListEditing.toggle(.bullet, in: "a\nb\nc", selection: 0..<3)) == 7)
}

// MARK: Addresses

@Test func splitsPastedAddresses() {
    #expect(Addresses.split(#"a@b.c, "Dupont, Jean" <j@d.fr>; x@y.z"# + "\nk@l.m") == ["a@b.c", #""Dupont, Jean" <j@d.fr>"#, "x@y.z", "k@l.m"])
    #expect(Addresses.split("a@b.c d@e.f") == ["a@b.c", "d@e.f"])
    #expect(Addresses.split("Jean Dupont <j@d.fr>") == ["Jean Dupont <j@d.fr>"])
    #expect(Addresses.split(" , ") == [])
    #expect(Addresses.adding("A@b.c, d@e.f", to: ["a@B.c"]) == ["a@B.c", "d@e.f"])
    #expect(!Addresses.isComplete(#""Dupont, J"#) && Addresses.isComplete("a@b.c,"))
}

@Test func checksAddresses() {
    for a in ["a@b.c", "é.x+1@b-c.fr", "Jean <a@b.c>", #""D, J" <a@b.c>"#, #""a b"@c.d"#, "<a@b.c>"] { #expect(Addresses.isValid(a), "\(a)") }
    for a in ["", "a", "a@", "@b.c", "a@b..c", "a b@c.d", "D, J <a@b.c>", "a@b.c>", "a@@b.c", "a@b.c."] { #expect(!Addresses.isValid(a), "\(a)") }
    #expect(Addresses.display(#""Dupont, \"J\"" <j@d.fr>"#) == #"Dupont, "J""#)
    #expect(Addresses.entry(name: "Dupont, Jean", address: "j@d.fr") == #""Dupont, Jean" <j@d.fr>"#)
    #expect(Addresses.entry(name: "Zoé D'Arc", address: "z@d.fr") == "Zoé D'Arc <z@d.fr>")
    #expect(Addresses.isValid(Addresses.entry(name: #"a\"b"#, address: "z@d.fr")))
    #expect(Addresses.key("Jean <J@d.FR>") == "j@d.fr")
}

@Test func tellsBackspaceAtTheStart() {
    let a = RecipientTyping.anchor
    #expect(RecipientTyping.change(to: a + "x", typed: "") == .text("x"))
    #expect(RecipientTyping.change(to: "", typed: "") == .backspace)
    #expect(RecipientTyping.change(to: "xy", typed: "xy") == .backspace)
    #expect(RecipientTyping.change(to: "z", typed: "xy") == .text("z")) // typed over a selection of all
    #expect(RecipientTyping.change(to: a, typed: "x") == .text(""))
}

// MARK: Saving

@MainActor private final class Store {
    var saves: [Int] = [], revision = 1, running = 0, overlaps = 0
    var error: (any Error)?
    func save(_ r: Int) async throws -> Int {
        running += 1
        if running > 1 { overlaps += 1 }
        defer { running -= 1 }
        try await Task.sleep(for: .milliseconds(5))
        if let error { throw error }
        guard r == revision else { throw EngineError(code: ErrorCode.staleDraft, message: "stale") }
        saves.append(r)
        revision += 1
        return revision
    }
}

@MainActor @Test func savesOnceAfterTheLastEdit() async throws {
    let store = Store()
    let saver = DraftSaver(revision: 1, delay: .milliseconds(30), save: store.save)
    for _ in 0..<5 { saver.edited() }
    #expect(saver.status == .unsaved && saver.isDirty)
    while saver.isDirty { try await Task.sleep(for: .milliseconds(10)) }
    #expect(store.saves == [1] && saver.revision == 2 && saver.status == .saved)
}

@MainActor @Test func changesNeverOverlapSaves() async throws {
    let store = Store()
    let saver = DraftSaver(revision: 1, delay: .milliseconds(1), save: store.save)
    saver.edited()
    async let a = saver.flush()
    async let b = saver.run { r in (try await store.save(r), "b") }
    saver.edited()
    async let c = saver.run { r in (try await store.save(r), "c") }
    let got = try await (a, b, c)
    #expect(got.0 && got.1 == "b" && got.2 == "c")
    #expect(store.overlaps == 0 && saver.revision == store.revision && !saver.isDirty)
}

@MainActor @Test func aConflictStopsUntilItIsSettled() async throws {
    let store = Store()
    let saver = DraftSaver(revision: 1, delay: .milliseconds(1), save: store.save)
    store.revision = 5
    saver.edited()
    #expect(await !saver.flush())
    #expect(saver.status == .conflict)
    #expect(try await saver.run { ($0, true) } == nil)
    #expect(try await saver.adopt { (store.revision, true) })
    #expect(store.saves == [5] && saver.status == .saved && saver.revision == 6)
    store.revision = 9
    saver.edited()
    await saver.flush()
    #expect(try await saver.adopt { (store.revision, false) })
    #expect(store.saves == [5] && !saver.isDirty && saver.revision == 9 && saver.status == .saved)
}

@MainActor @Test func aFailedSaveKeepsTheEdit() async throws {
    let store = Store()
    let saver = DraftSaver(revision: 1, delay: .milliseconds(60), save: store.save)
    store.error = EngineError(message: "disk full")
    saver.edited()
    #expect(await !saver.flush())
    #expect(saver.isDirty && saver.status == .unsaved && saver.failure != nil)
    #expect(try await saver.run { ($0, true) } == nil)
    store.error = nil
    while saver.isDirty { try await Task.sleep(for: .milliseconds(5)) } // tried again by itself
    #expect(store.saves == [1] && saver.failure == nil)
    await #expect(throws: EngineError.self) { try await saver.run { _ -> (Int, Bool) in throw EngineError(code: "too_large", message: "") } }
    #expect(saver.status == .saved)
}

// MARK: Sending

@Test func offersTimes() {
    var c = Calendar(identifier: .gregorian)
    c.timeZone = TimeZone(identifier: "Europe/Paris")!
    func at(_ d: Int, _ h: Int, _ m: Int = 0) -> Date { c.date(from: DateComponents(year: 2026, month: 12, day: d, hour: h, minute: m))! }
    #expect(SendTime.presets(now: at(30, 14), calendar: c) == [.tonight(at(30, 21)), .tomorrow(at(31, 8))])
    #expect(SendTime.presets(now: at(30, 21), calendar: c) == [.tomorrow(at(31, 8))])
    #expect(SendTime.next(after: at(30, 14, 20), calendar: c) == at(30, 15))
}

@Test func showsWhatADraftCarriesBesides() {
    var draft = Core.Draft()
    #expect(DraftExtras(draft) == nil)
    draft.readReceipt = true
    #expect(DraftExtras(draft)?.headers.isEmpty == true)
    var header = Core.Header()
    (header.name, header.value) = ("X-Example", "12345")
    draft.headers = [header]
    #expect(DraftExtras(draft)?.title == "1 en-tête ajouté (5 caractères)")
    draft.headers = [header, header]
    #expect(DraftExtras(draft)?.title == "2 en-têtes ajoutés (10 caractères)")
}

@Test func noticesAMissingAttachment() {
    for t in ["Vous trouverez ci-joint le devis.", "En pièce jointe :", "Les PIÈCES JOINTES", "See the attached file", "ci-jointe la facture", "Le contrat est en PJ."] {
        #expect(SendHints.mentionsAttachment(t), "\(t)")
    }
    for t in ["À demain", "un joint d'étanchéité", "je suis attaché à"] { #expect(!SendHints.mentionsAttachment(t), "\(t)") }
}

@Test func completesLinks() {
    #expect(RichTextLink.normalised("exemple.fr/a") == "https://exemple.fr/a")
    #expect(RichTextLink.normalised("a@b.c") == "mailto:a@b.c")
    #expect(RichTextLink.normalised("http://a.b") == "http://a.b")
    for bad in ["", "a b.c", "bonjour", "https://", "ftp://a.b", "javascript:alert(1)"] { #expect(RichTextLink.normalised(bad) == nil, "\(bad)") }
}
