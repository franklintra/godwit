import Foundation
import Testing
@testable import GodwitKit

@Test func imagesGoThroughTheApp() {
    let safe = #"<style>a > img[src="https://x/y"]{color:red}</style><p>1 &lt; 2</p><img src="https://a.b/c?x=1&amp;y=2" alt="é"/><img src="cid:logo@x"/><img src="data:image/png;base64,AA=="/><img src="HTTPS://a.b/c?x=1&amp;y=2"/>"#
    let p = ReaderHTML.prepare(safe, key: 7) { $0 == "https://a.b/c?x=1&y=2" ? (30, 20) : nil }
    #expect(p.html == #"<style>a > img[src="https://x/y"]{color:red}</style><p>1 &lt; 2</p><img src="godwit-img://m/7-0" alt="é" width="30" height="20"/><img src="godwit-img://m/7-1"/><img src="data:image/png;base64,AA=="/><img src="godwit-img://m/7-2"/>"#)
    #expect(p.images == ["7-0": "https://a.b/c?x=1&y=2", "7-1": "cid:logo@x", "7-2": "HTTPS://a.b/c?x=1&y=2"])
    #expect(ReaderHTML.remoteImages(safe) == ["https://a.b/c?x=1&y=2", "HTTPS://a.b/c?x=1&y=2"])
}

@Test func backgroundsAndOtherSources() {
    let p = ReaderHTML.prepare(##"<td data-bg="https://a.b/i.png" style="color: red;">x</td><div data-bg="https://a.b/i.png"></div><img src="file:///etc/passwd"/><img style="width: 3px" src="https://a.b/i.png"/>"##, key: 1) { _ in (9, 9) }
    #expect(p.html == ##"<td style="color: red;background-image:url(godwit-img://m/1-0)">x</td><div style="background-image:url(godwit-img://m/1-0)"></div><img/><img style="width: 3px" src="godwit-img://m/1-0"/>"##)
}

@Test func webImagesNotAllowedAreLeftOut() {
    let p = ReaderHTML.prepare(##"<img src="https://a.b/i.png"/><img src="data:image/png;base64,AA=="/><img src="cid:x"/><td data-bg="http://a.b/i.png">x</td>"##, key: 1, web: false)
    #expect(p.html == ##"<img/><img src="data:image/png;base64,AA=="/><img src="godwit-img://m/1-0"/><td>x</td>"##)
    #expect(p.images == ["1-0": "cid:x"])
}

@Test func imagesStopAtTheBudget() {
    let p = ReaderHTML.prepare((0..<60).map { #"<img src="https://a.b/\#($0)"/>"# }.joined(), key: 1)
    #expect(p.images.count == ReaderHTML.maxImages)
    #expect(p.html.hasSuffix("<img/>"))
    #expect(!p.html.contains("https:"))
}

@Test func untouchedBodiesStayAsTheyAre() {
    for s in ["", "a", "<", "<p", "<style>x", "<p>é</p>", #"<img src="x"#, #"<a data-href="https://x/?a=1&amp;b">y</a>"#] {
        #expect(ReaderHTML.prepare(s, key: 1).html == s)
    }
}

@Test func pageStartsWithItsPolicy() {
    var page = ReaderHTML.Page()
    page.text = "a <b> & \"c\"\r\nd"
    page.dark = true
    let plain = ReaderHTML.document(page)
    #expect(plain.contains(#"<head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data: godwit-img:">"#))
    #expect(plain.contains("a &lt;b&gt; &amp; &#34;c&#34;\nd</div>"))
    #expect(plain.contains(#"class="godwit-plain">"#))
    page.html = "<p>x</p>"
    #expect(ReaderHTML.document(page).contains(#"class="godwit-light godwit-auto" data-auto-dark="">"#))
    page.html = #"<style data-dark="">p{}</style><p>x</p>"#
    #expect(ReaderHTML.document(page).contains(#"class="godwit-dark">"#))
    page.textSize = 53
    #expect(ReaderHTML.document(page).contains("-webkit-text-size-adjust:200%"))
}

@Test func addressParts() {
    #expect(ReaderText.Address("Zoé <z@x.fr>") == .init(name: "Zoé", address: "z@x.fr"))
    #expect(ReaderText.Address(#""Doe, \"J\" <x>" <j@x.fr>"#) == .init(name: #"Doe, "J" <x>"#, address: "j@x.fr"))
    #expect(ReaderText.Address("z@x.fr").shown == "z@x.fr")
    #expect(ReaderText.addresses(#""Doe, J" <j@x.fr>, z@x.fr"#) == [#""Doe, J" <j@x.fr>"#, "z@x.fr"])
}

@Test func recipientLine() {
    func line(_ to: [String], _ cc: [String] = []) -> String {
        ReaderText.recipients(to: to, cc: cc, own: ["me@x.fr"]) { _ in "moi" }
    }
    #expect(line(["Me <ME@x.fr>"]) == "à moi")
    #expect(line(["a@b.c", "me@x.fr"], ["d@e.f"]) == "à moi et 2 autres")
    #expect(line(["Al <a@b.c>"], ["me@x.fr"]) == "à Al · Cc moi")
    #expect(line(["Al <a@b.c>", "d@e.f"]) == "à Al et 1 autre")
    #expect(line([]) == "à moi")
}

@Test func replyToAll() {
    func differs(_ from: String, _ to: [String], _ cc: [String] = [], replyTo: String = "") -> Bool {
        ReaderText.replyAllDiffers(from: from, replyTo: replyTo, to: to, cc: cc, own: ["me@x.fr", "alias@x.fr"])
    }
    #expect(!differs("a@b.c", ["me@x.fr"]))
    #expect(!differs("a@b.c", ["me@x.fr", "Alias <ALIAS@x.fr>", "a@b.c"]))
    #expect(differs("a@b.c", ["me@x.fr", "d@e.f"]))
    #expect(differs("a@b.c", ["me@x.fr"], ["d@e.f"]))
    #expect(!differs("me@x.fr", ["a@b.c", "d@e.f"]))
    #expect(differs("me@x.fr", ["a@b.c"], ["d@e.f"]))
    #expect(differs("list@b.c", ["list@b.c"], replyTo: "a@b.c"))
}

@Test func fileNames() {
    #expect(ReaderText.fileName("a/b:c\u{202E}fdp.exe", fallback: "x") == "a_b_c_fdp.exe")
    #expect(ReaderText.fileName(" .. ", fallback: "message") == "message")
    let long = ReaderText.fileName(String(repeating: "é", count: 300) + ".pdf", fallback: "x")
    #expect(long.utf8.count < 255 && long.hasSuffix(".pdf"))
}
