import Testing
@testable import GodwitKit

@Suite struct SpokenTextTests {
    @Test func dropsTheMarks() {
        let answer = """
            ## Réponse
            **Hugo** demande un retour avant mardi <mail id="2"/>.

            - Le budget reste `inchangé` <mail id="3"/>
            * Voir [le plan](https://example.com/plan)
            """
        #expect(SpokenText.plain(answer) == "Réponse\nHugo demande un retour avant mardi.\n\n• Le budget reste inchangé\n• Voir le plan")
    }

    @Test func namesTheCards() {
        let answer = "Deux mails :\n<mail id=\"1\" card/>\n- <mail id=\"2\" card/>\n<mail id=\"9\" card/>\nC'est tout."
        #expect(SpokenText.plain(answer, cites: [1: "Devis, de Claire", 2: "Facture, de Marc"]) == "Deux mails :\n• Devis, de Claire\n• Facture, de Marc\nC'est tout.")
    }

    @Test func startsLongTexts() {
        #expect(SpokenText.start("Court.", limit: 10) == "Court.")
        #expect(SpokenText.start("Une phrase entière. Puis une autre", limit: 25) == "Une phrase entière.")
        #expect(SpokenText.start("unmotsansfinquidure", limit: 8) == "unmotsan…")
        #expect(SpokenText.plain("") == "")
    }
}
