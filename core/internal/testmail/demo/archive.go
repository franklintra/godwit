package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core/archivetest"
)

// archiveKey is the key the made-up archive takes.
const archiveKey = "demo-archive-key-0123456789"

// archived is about thirty old mails, which the mailboxes no longer have but
// for "week-1". "toiture" finds words, and "vacances" mail that only means it.
func archived(now time.Time) []archivetest.Mail {
	const me, work = "alice@demo.example", "alice@travail.example"
	type old struct {
		id, account, from, name, subject, text, means string
		date                                          string
		to, cc                                        []string
		html                                          string
		files                                         []archivetest.File
	}
	file := func(name string) []archivetest.File {
		return []archivetest.File{{ID: "1", Name: name, Type: "application/pdf", Data: []byte(pdf)}}
	}
	mails := []old{
		{id: "toit-1", account: me, from: "devis@toitures.example", name: "Toitures Lemaire", subject: "Devis pour la réfection de la toiture", date: "2014-03-11", files: file("devis-toiture-2014.pdf"), means: "maison travaux artisan",
			text: "Bonjour Madame Martin, voici le devis pour la toiture de la maison, comme convenu lors de notre visite. Il reste valable trois mois.",
			html: `<p>Bonjour Madame Martin,</p><p>Voici le devis pour la <b>toiture</b> de la maison, comme convenu lors de notre visite. Il reste valable trois mois.</p><table border="1" cellpadding="6"><tr><td>Tuiles</td><td>6 200 €</td></tr><tr><td>Pose</td><td>4 850 €</td></tr></table><p>Toitures Lemaire</p><img src="https://images.example/logo.png" width="120" height="40" alt="Toitures Lemaire">`},
		{id: "toit-2", account: me, from: "devis@toitures.example", name: "Toitures Lemaire", subject: "Re: Devis pour la réfection de la toiture", date: "2014-03-20", means: "maison travaux artisan",
			text: "Bonjour, c'est noté : nous commencerons la toiture le lundi 14 avril si le temps le permet."},
		{id: "toit-3", account: me, from: "camille@atelier.example", name: "Camille Moreau", subject: "Ton couvreur", date: "2015-09-02", means: "toiture maison artisan", cc: []string{"Hugo Bernard <hugo@projet.example>"},
			text: "Salut Alice, tu m'avais parlé d'un bon couvreur. Tu peux me redonner son nom ?"},
		{id: "normandie-1", account: me, from: "reservation@gite.example", name: "Gîte des Falaises", subject: "Confirmation de votre séjour à Étretat", date: "2016-07-04", files: file("reservation.pdf"), means: "vacances voyage normandie mer",
			text: "Votre séjour du 12 au 19 août est confirmé. Les clés vous attendent dans la boîte à droite de la porte."},
		{id: "normandie-2", account: me, from: "camille@atelier.example", name: "Camille Moreau", subject: "Photos d'Étretat", date: "2016-08-22", means: "vacances voyage normandie mer",
			text: "Les photos sont enfin triées. Celle du bateau est la meilleure !"},
		{id: "italie-1", account: me, from: "billets@train.example", name: "Trains Exemple", subject: "Vos billets Paris – Milan", date: "2017-05-18", files: file("billets.pdf"), means: "vacances voyage italie",
			text: "Vos billets sont en pièce jointe. Départ le 3 juin à 7 h 42, voiture 5, places 61 et 62."},
		{id: "italie-2", account: me, from: "camille@atelier.example", name: "Camille Moreau", subject: "Restaurant à Milan", date: "2017-05-29", means: "vacances voyage italie",
			text: "On m'a conseillé une petite adresse près du canal. Je réserve pour quatre ?"},
		{id: "bail-1", account: me, from: "agence@logement.example", name: "Agence du Canal", subject: "Votre bail signé", date: "2013-06-28", files: file("bail.pdf"), means: "appartement location contrat",
			text: "Bonjour, vous trouverez ci-joint le bail signé par les deux parties. Bienvenue dans votre nouvel appartement."},
		{id: "bail-2", account: me, from: "agence@logement.example", name: "Agence du Canal", subject: "État des lieux de sortie", date: "2018-10-01", means: "appartement location déménagement",
			text: "L'état des lieux aura lieu le vendredi 26 octobre à 9 h. Merci de prévoir les relevés des compteurs."},
		{id: "naissance", account: me, from: "paul@famille.example", name: "Paul Martin", subject: "Elle est là !", date: "2015-01-17", means: "naissance bébé famille", cc: []string{"camille@atelier.example"},
			text: "Louise est née ce matin à 6 h 10. Tout le monde va bien. Des photos ce soir."},
		{id: "recette", account: me, from: "jeanne@famille.example", name: "Jeanne Martin", subject: "La recette de la tarte aux mirabelles", date: "2012-08-19", means: "cuisine dessert grand-mère",
			text: "Ma chérie, 250 g de farine, 125 g de beurre, un œuf, et surtout ne sucre pas les fruits avant la cuisson."},
		{id: "noel", account: me, from: "paul@famille.example", name: "Paul Martin", subject: "Qui apporte quoi à Noël ?", date: "2019-12-08", means: "fête repas famille",
			text: "Je prends le fromage et le vin. Il manque un dessert et de quoi occuper les enfants."},
		{id: "velo", account: me, from: "atelier@velo.example", name: "Atelier Vélo", subject: "Votre vélo est prêt", date: "2020-05-26", means: "réparation bicyclette",
			text: "Freins et transmission remplacés. L'atelier est ouvert jusqu'à 19 h."},
		{id: "assurance", account: me, from: "contact@assurance.example", name: "Assurance Exemple", subject: "Attestation d'assurance habitation", date: "2018-11-05", files: file("attestation.pdf"), means: "appartement contrat",
			text: "Voici l'attestation demandée pour votre nouveau logement."},
		{id: "concert", account: me, from: "billets@salle.example", name: "La Grande Salle", subject: "Vos places pour le concert", date: "2019-03-14", files: file("places.pdf"), means: "musique sortie",
			text: "Ouverture des portes à 19 h. Présentez ce billet à l'entrée."},
		{id: "week-1", account: me, from: "camille@atelier.example", name: "Camille Moreau", subject: "Week-end en Normandie", date: now.Add(-26 * time.Hour).Format(time.DateOnly), means: "vacances voyage",
			text: "Salut, On part toujours vendredi soir ? Je peux prendre la voiture, il reste deux places. Camille"},
		{id: "contrat", account: work, from: "rh@projet.example", name: "Ressources humaines", subject: "Votre contrat de travail", date: "2016-01-11", files: file("contrat.pdf"), means: "embauche emploi",
			text: "Bonjour Alice, voici votre contrat à signer avant votre arrivée le 1er février."},
		{id: "audit-1", account: work, from: "hugo@projet.example", name: "Hugo Bernard", subject: "Rapport d'audit 2018", date: "2018-04-23", files: file("audit-2018.pdf"), means: "comptes bilan",
			text: "Le rapport final est joint. La page 12 répond à ta question sur les stocks.", to: []string{"Alice Martin <" + work + ">", "Direction <direction@projet.example>"}, cc: []string{"compta@projet.example"}},
		{id: "audit-2", account: work, from: "direction@projet.example", name: "Direction", subject: "Re: Rapport d'audit 2018", date: "2018-04-25", means: "comptes bilan",
			text: "Merci à tous les deux, c'est très clair. On en parle lundi."},
	}
	for y := 2012; y < 2024; y++ { // a list to scroll, one a year
		mails = append(mails, old{id: fmt.Sprint("impots-", y), account: me, from: "avis@service.example", name: "Service Exemple", subject: fmt.Sprintf("Votre avis annuel %d", y), date: fmt.Sprintf("%d-08-30", y), means: "impôts administration",
			text: "Votre document annuel est disponible dans votre espace personnel."})
	}
	out := make([]archivetest.Mail, 0, len(mails))
	for i, m := range mails {
		day, _ := time.Parse(time.DateOnly, m.date)
		if len(m.to) == 0 {
			m.to = []string{"Alice Martin <" + m.account + ">"}
		}
		html := m.html
		if html == "" && i%2 == 0 {
			html = "<p>" + strings.ReplaceAll(m.text, ". ", ".</p><p>") + "</p>"
		}
		out = append(out, archivetest.Mail{ID: int64(1000 + i), MessageID: "<" + m.id + "@demo.example>", Account: m.account, From: m.from, FromName: m.name, To: m.to, Cc: m.cc,
			Subject: m.subject, Text: m.text, HTML: html, Means: m.means, Date: day.Add(9 * time.Hour), Files: m.files})
	}
	return out
}
