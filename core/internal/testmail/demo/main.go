// Command demo serves two made-up French mailboxes, an archive of older mail
// and a Wit that knows its answers (wit.go) on 127.0.0.1 for the iOS app's run
// in the simulator (ios/Tools/run-simulator.sh): it writes
// {"accounts": [core.AccountInput], "archive": core.ArchiveServer, "wit": core.WitServer}
// to the file it is given, and serves until it is killed. What the app sends lands in the Sent folder, nowhere else.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/godwit-email/godwit/core/archivetest"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/wittest"
)

// tb lets the test servers run outside a test: a failure ends the program.
type tb struct{ testing.TB }

func (tb) Helper()                   {}
func (tb) Cleanup(func())            {}
func (tb) Fatal(a ...any)            { log.Fatal(a...) }
func (tb) Fatalf(f string, a ...any) { log.Fatalf(f, a...) }
func (tb) Errorf(f string, a ...any) { log.Printf(f, a...) }
func (tb) Error(a ...any)            { log.Print(a...) }
func (tb) Logf(f string, a ...any)   { log.Printf(f, a...) }

type mail struct {
	folder, id, reply, from, to, subject, html, text, file string
	ago                                                    time.Duration
	flags                                                  []imap.Flag
}

const pdf = "%PDF-1.1\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 300 200]>>endobj\ntrailer<</Root 1 0 R>>\n"

func (m mail) bytes(now time.Time) []byte {
	var b bytes.Buffer
	h := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	name, addr, _ := strings.Cut(m.from, " <")
	h("From", mime.QEncoding.Encode("utf-8", name)+" <"+addr)
	h("To", m.to)
	h("Subject", mime.QEncoding.Encode("utf-8", m.subject))
	h("Date", now.Add(-m.ago).Format(time.RFC1123Z))
	h("Message-ID", "<"+m.id+"@demo.example>")
	if m.reply != "" {
		h("In-Reply-To", "<"+m.reply+"@demo.example>")
		h("References", "<"+m.reply+"@demo.example>")
	}
	h("MIME-Version", "1.0")
	typ, body := "text/plain", m.text
	if m.html != "" {
		typ, body = "text/html", m.html
	}
	part := func(typ, body string) {
		h("Content-Type", typ)
		h("Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		s := base64.StdEncoding.EncodeToString([]byte(body))
		for len(s) > 76 {
			b.WriteString(s[:76] + "\r\n")
			s = s[76:]
		}
		b.WriteString(s + "\r\n")
	}
	if m.file == "" {
		part(typ+"; charset=utf-8", body)
		return b.Bytes()
	}
	h("Content-Type", `multipart/mixed; boundary="demo"`)
	b.WriteString("\r\n--demo\r\n")
	part(typ+"; charset=utf-8", body)
	b.WriteString("--demo\r\n")
	h("Content-Disposition", `attachment; filename="`+m.file+`"`)
	part(`application/pdf; name="`+m.file+`"`, pdf)
	b.WriteString("--demo--\r\n")
	return b.Bytes()
}

func mails(me string) []mail {
	seen := []imap.Flag{imap.FlagSeen}
	out := []mail{
		{folder: "INBOX", id: "week-1", from: "Camille Moreau <camille@atelier.example>", to: me, subject: "Week-end en Normandie", ago: 26 * time.Hour, flags: seen,
			text: "Salut,\n\nOn part toujours vendredi soir ? Je peux prendre la voiture, il reste deux places.\n\nCamille"},
		{folder: "Sent", id: "week-2", reply: "week-1", from: "Alice Martin <" + me + ">", to: "camille@atelier.example", subject: "Re: Week-end en Normandie", ago: 25 * time.Hour, flags: seen,
			text: "Oui, parfait. Je sors du travail à 18 h."},
		{folder: "INBOX", id: "week-3", reply: "week-2", from: "Camille Moreau <camille@atelier.example>", to: me, subject: "Re: Week-end en Normandie", ago: 12 * time.Minute,
			html: "<p>Super, je passe te prendre à <b>18 h 15</b>.</p><p>Pense aux bottes, ils annoncent de la pluie. L'adresse : <a href=\"https://maison.example/plan\">le plan</a>.</p><p>Camille</p>"},
		{folder: "INBOX", id: "code-1", from: "Banque Exemple <securite@banque.example>", to: me, subject: "Votre code de connexion", ago: 2 * time.Minute,
			text: "Votre code de vérification est 482913. Il expire dans 10 minutes. Ne le communiquez à personne."},
		{folder: "INBOX", id: "bill-1", from: "Électricité Exemple <factures@energie.example>", to: me, subject: "Votre facture de décembre est disponible", ago: 3 * time.Hour, file: "facture-decembre.pdf",
			html: "<table width=\"600\" cellpadding=\"24\" style=\"background:#f4f6fb\"><tr><td><h1 style=\"color:#1a3c8b\">Votre facture</h1><p>Bonjour Alice,</p><p>Votre facture de décembre, d'un montant de <b>64,20 €</b>, est jointe à ce message.</p><p><a href=\"https://energie.example\" style=\"background:#1a3c8b;color:#fff;padding:12px 20px;text-decoration:none\">Voir mon compte</a></p></td></tr></table>"},
		{folder: "INBOX", id: "news-1", from: "La Lettre du matin <bonjour@lettre.example>", to: me, subject: "Cinq idées pour ralentir en janvier", ago: 7 * time.Hour, flags: seen,
			html: "<div style=\"max-width:640px;margin:auto;font-family:Georgia\"><h2>Cinq idées pour ralentir</h2><img src=\"https://images.example/hiver.jpg\" width=\"600\" height=\"300\"><p>Janvier est un mois long. Et si on en profitait ?</p><ol><li>Marcher sans téléphone</li><li>Cuisiner une soupe</li><li>Relire un vieux livre</li></ol></div>"},
		{folder: "INBOX", id: "work-1", from: "Hugo Bernard <hugo@projet.example>", to: me, subject: "Compte rendu de la réunion", ago: 49 * time.Hour, flags: []imap.Flag{imap.FlagSeen, imap.FlagFlagged},
			text: "Bonjour à tous,\n\nVoici les décisions :\n- la maquette part mardi ;\n- le budget reste le même ;\n- prochain point le 8 janvier.\n\nMerci,\nHugo"},
	}
	for i := range 40 {
		m := mail{folder: "INBOX", id: "old-" + strconv.Itoa(i), from: "Service Exemple <info@service.example>", to: me, subject: fmt.Sprintf("Rappel n° %d", 40-i), ago: time.Duration(60+i*31) * time.Hour,
			text: "Ceci est un ancien message, pour faire défiler la liste."}
		if i%7 != 0 {
			m.flags = seen
		}
		out = append(out, m)
	}
	return append(out, mail{folder: "INBOX", id: "stay-1", from: "The Harbour Guest House <stay@harbour.example>", to: me, subject: "Your stay in Edinburgh", ago: 30 * time.Hour, flags: seen,
		html: "<p>Dear Alice,</p><p>Your room is booked from 14 to 16 March.</p><p>Breakfast is included, and the door opens at 3 pm.</p><p>You can cancel for free until 7 March.</p><p>See you soon,</p><p>The Harbour Guest House</p>"})
}

type server struct {
	Protocol, Host string
	Port           int
	Security, Auth string
}

type account struct {
	Email, Name, Alias, Username, Password string
	Receiving, Sending                     server
}

func at(protocol, addr string) server {
	host, port, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(port)
	return server{protocol, host, n, "none", "password"}
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: demo FILE")
	}
	b, _ := json.Marshal(serve(tb{}))
	if err := os.WriteFile(os.Args[1]+".tmp", b, 0o600); err != nil {
		log.Fatal(err)
	}
	if err := os.Rename(os.Args[1]+".tmp", os.Args[1]); err != nil {
		log.Fatal(err)
	}
	select {}
}

// where is what the app reads to find the servers.
type where struct {
	Accounts []account         `json:"accounts"`
	Archive  map[string]string `json:"archive"`
	Wit      map[string]string `json:"wit"`
}

func serve(t testing.TB) where {
	now := time.Now()
	var out []account
	for _, a := range [][2]string{{"alice@demo.example", "Perso"}, {"alice@travail.example", "Travail"}} {
		im := testmail.StartIMAP(t)
		for _, f := range []string{"Drafts", "Junk", "Projets"} {
			if err := im.User.Create(f, nil); err != nil {
				log.Fatal(err)
			}
		}
		all := mails(a[0])
		if a[1] == "Travail" {
			all = all[6:12]
		}
		for _, m := range all {
			body := m.bytes(now)
			if _, err := im.User.Append(m.folder, literal{bytes.NewReader(body)}, &imap.AppendOptions{Flags: m.flags, Time: now.Add(-m.ago)}); err != nil {
				log.Fatal(err)
			}
		}
		smtp, _ := testmail.StartSMTP(t, testmail.SaveToSent(im))
		out = append(out, account{Email: a[0], Name: "Alice Martin", Alias: a[1], Username: "alice", Password: "secret", Receiving: at("imap", im.Addr), Sending: at("smtp", smtp)})
	}
	archive, wit := archivetest.Start(t, archiveKey, archived(now)...), startWit(t)
	return where{out, map[string]string{"URL": archive.URL, "Key": archive.Key},
		map[string]string{"URL": wit.URL, "Key": wit.Key, "DefaultModel": wittest.Models[0], "SmallModel": wittest.Models[1]}}
}

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return l.Reader.Size() }
