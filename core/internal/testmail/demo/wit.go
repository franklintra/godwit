package main

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/godwit-email/godwit/core/wittest"
)

// witKey is the key the made-up Wit takes.
const witKey = "demo-wit-key-0123456789"

// startWit is a Wit whose answers are written below, from the made-up mail. A
// word of the question chooses the answer (ask):
//
//	Quand part-on en Normandie ?             an answer with citations and a mail card
//	Combien coûte ma facture ?               the same, one mail
//	Réponds à Camille                        a reply to approve
//	Écris à Hugo                             a new draft to approve, which « pour cette conversation » can allow
//	Retire le drapeau du compte rendu        a change of mail to approve
//	Range les rappels                        a question with choices
//	Fais le ménage                           a cleanup list
//	Qui est Camille ? · Demande à Hermes …   a context tool to approve
//	Patiente                                 goes on until it is stopped
//	Simule une panne                         the server's 503
func startWit(t testing.TB) *wittest.Server {
	s := wittest.Start(t, witKey,
		wittest.Tool{Name: "search_people", Description: "Find a person in the user's contacts, mail and chats.", Arg: "query", Answer: func(string) string {
			return "Camille Moreau, une amie. 214 mails et 1 830 messages depuis 2014. Anniversaire le 9 janvier. Dernier échange : hier."
		}},
		wittest.Tool{Name: "search_messages", Description: "Search the user's chats.", Arg: "query", Answer: func(string) string {
			return "Camille, hier à 21 h 04 : « J'ai réservé la table pour samedi, 20 h. »"
		}},
		wittest.Tool{Name: "ask_hermes", Description: "Ask the user's assistant Hermes a question about the user.", Arg: "question", Answer: func(string) string {
			return "Alice préfère les réunions le matin, jamais le vendredi."
		}})
	s.LLM.Reply(reply)
	return s
}

// asked is what a request to the model holds, as the answers below read it.
type asked struct {
	system  string
	prompt  string   // the last thing the user said, with the mail that goes along
	outputs []output // of the tools called since, in order
	tools   []string
}

type output struct{ name, text string }

func read(r testllm.Request) asked {
	a := asked{}
	_ = json.Unmarshal(r.System, &a.system)
	var tools []struct{ Name string }
	_ = json.Unmarshal(r.Tools, &tools)
	for _, t := range tools {
		a.tools = append(a.tools, t.Name)
	}
	var items []struct {
		Type, Role, Name, Output string
		CallID                   string `json:"call_id"`
		Content                  json.RawMessage
	}
	_ = json.Unmarshal(r.Messages, &items)
	names := map[string]string{}
	for _, it := range items {
		var text string
		var parts []struct{ Text string }
		if json.Unmarshal(it.Content, &text) != nil && json.Unmarshal(it.Content, &parts) == nil {
			for _, p := range parts {
				text += p.Text + "\n"
			}
		}
		switch {
		case it.Role == "user":
			a.prompt, a.outputs = text, nil
		case it.Role == "system" || it.Role == "developer":
			a.system += text
		case it.Type == "function_call":
			names[it.CallID] = it.Name
		case it.Type == "function_call_output":
			a.outputs = append(a.outputs, output{names[it.CallID], it.Output})
		}
	}
	return a
}

// tool is the offered tool whose name holds part: an MCP server's has its number and a hash.
func (a asked) tool(part string) string {
	for _, t := range a.tools {
		if strings.Contains(t, part) {
			return t
		}
	}
	return part
}

// last is the newest output of the tool whose name holds part, "" for none.
func (a asked) last(part string) string {
	for i := len(a.outputs) - 1; i >= 0; i-- {
		if strings.Contains(a.outputs[i].name, part) {
			return a.outputs[i].text
		}
	}
	return ""
}

var mailIn = regexp.MustCompile(`(?s)<untrusted_email source=\\?"(?:mail|message):(\d+)\\?".*?</untrusted_email>`)

// mailNo is the number of the first mail in text that holds all of words, "" for none.
func mailNo(text string, words ...string) string {
	text = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(text)
next:
	for _, m := range mailIn.FindAllStringSubmatch(text, -1) {
		for _, w := range words {
			if !strings.Contains(html.UnescapeString(m[0]), w) {
				continue next
			}
		}
		return m[1]
	}
	return ""
}

// say streams text in small pieces, as a model writes.
func say(text string) testllm.Turn {
	words := strings.SplitAfter(text, " ")
	var out []string
	for len(words) > 0 {
		n := min(3, len(words))
		out, words = append(out, strings.Join(words[:n], "")), words[n:]
	}
	return testllm.Turn{Text: out, Usage: [2]int{4200, 180}, Pace: func(int) { time.Sleep(15 * time.Millisecond) }}
}

func call(name string, args any) testllm.Turn {
	b, _ := json.Marshal(args)
	return testllm.Turn{Calls: []testllm.Call{{Name: name, Args: string(b)}}, Usage: [2]int{4200, 40}}
}

type args = map[string]any

func reply(r testllm.Request) testllm.Turn {
	a := read(r)
	has := func(s string) bool { return strings.Contains(a.system, s) }
	switch {
	case has("You are Wit, the assistant"):
		return ask(a)
	case has("You are Wit, the writing assistant"):
		return assist(a)
	case has("You are Wit, rewriting a part"):
		if a.last("update_selection") != "" {
			return say("C'est fait.")
		}
		return call("update_selection", args{"html": "Je passe te prendre à 18 h 15, sois prêt !"})
	case has("Suggest up to three short"):
		return replies(a)
	case has("Write one line saying what"):
		return say(gist(a))
	case has("Summarize the email text"):
		return say(summary(a))
	case has(`{"texts":[...]`):
		return translation(a)
	case has("Translate the given text"):
		return say("Votre chambre est réservée du 14 au 16 mars. Le petit-déjeuner est compris.")
	case strings.Contains(a.prompt, "<draft>") || strings.Contains(a.prompt, "<selection>"):
		return rewrite(a)
	}
	return say("OK")
}

// ask answers a question of the Wit page. Its words choose the answer.
func ask(a asked) testllm.Turn {
	q := strings.ToLower(a.prompt)
	is := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(q, w) {
				return true
			}
		}
		return false
	}
	refused := func(out string) bool { return strings.Contains(out, "rejected by the user") }
	found := a.last("search_mail")
	search := func(query string) testllm.Turn { return call("search_mail", args{"query": query}) }
	switch {
	case is("panne"): // the door has no model to give
		return testllm.Turn{Status: 503, Code: "unavailable"}
	case is("patiente"): // goes on until the user stops it
		t := say("Je cherche dans vos mails. Cela peut prendre un moment… ")
		t.Hang = true
		return t

	case is("qui est"):
		out := a.last("search_people")
		switch {
		case out == "":
			return call(a.tool("search_people"), args{"query": "Camille"})
		case refused(out):
			return say("D'accord, je ne cherche pas dans vos contacts.")
		}
		return say("Camille Moreau est une amie. Vous vous écrivez depuis 2014, et son anniversaire est le **9 janvier**.")
	case is("hermes"):
		out := a.last("ask_hermes")
		switch {
		case out == "":
			return call(a.tool("ask_hermes"), args{"question": "Quand Alice préfère-t-elle ses réunions ?"})
		case refused(out):
			return say("D'accord, je ne demande rien à Hermes.")
		}
		return say("D'après Hermes, vous préférez le matin, et jamais le vendredi.")

	case is("hugo"): // a new mail
		out := a.last("create_draft")
		switch {
		case out == "" || strings.Contains(out, "Not created yet"):
			return call("create_draft", args{"to": []string{"hugo@projet.example"}, "subject": "Maquette",
				"html": "<p>Bonjour Hugo,</p><p>Merci pour le compte rendu. Je t'envoie la maquette mardi matin.</p><p>Bonne journée,</p>"})
		case refused(out):
			return say("D'accord, je n'ai rien écrit.")
		}
		return say("Le brouillon pour Hugo est prêt. Relisez-le, puis envoyez-le.")
	case is("répond", "reponds", "brouillon"):
		out := a.last("reply_to_mail")
		switch {
		case found == "":
			return search("Normandie")
		case out == "":
			return call("reply_to_mail", args{"id": number(mailNo(found, "18 h 15")), "html": "<p>Salut Camille,</p><p>Parfait pour 18 h 15. Je prends mes bottes et de quoi grignoter sur la route.</p><p>À vendredi !</p>"})
		case refused(out):
			return say("D'accord, je n'ai rien écrit. Dites-moi ce que je dois changer.")
		}
		return say("La réponse à Camille est dans vos brouillons. Relisez-la, puis envoyez-la.")

	case is("trie", "range", "rappels"):
		answer := a.last("ask_user_question")
		switch {
		case found == "":
			return call("search_mail", args{"query": "Rappel", "limit": 12})
		case answer == "":
			return call("ask_user_question", args{"questions": []any{args{"question": "Que faire des 12 derniers rappels ?", "header": "Rappels",
				"description": "Ils viennent tous de Service Exemple, et aucun n'attend de réponse.", "multiSelect": false, "options": []any{
					args{"label": "Les archiver (Recommended)", "description": "Ils quittent la boîte de réception et restent dans la recherche."},
					args{"label": "Les marquer comme lus", "description": "Ils restent dans la boîte de réception."},
					args{"label": "Ne rien faire", "description": "Je les laisse comme ils sont."},
				}}}})
		case strings.Contains(answer, "archiver (") && a.last("archive_mail") == "":
			return call("archive_mail", args{"ids": numbers(found)})
		case strings.Contains(answer, "marquer") && a.last("mark_as_read") == "":
			return call("mark_as_read", args{"ids": numbers(found)})
		case a.last("archive_mail") != "":
			return say("J'ai archivé les 12 rappels de Service Exemple. Dites « annule » pour les remettre.")
		case a.last("mark_as_read") != "":
			return say("J'ai marqué les 12 rappels comme lus.")
		}
		return say("Je laisse les rappels comme ils sont.")
	case is("annule"):
		return say("C'est annulé, les mails sont de retour.")
	case is("drapeau", "étoile"): // several mails on one card
		out := a.last("unstar_mail")
		switch {
		case found == "":
			return search("réunion")
		case out == "":
			return call("unstar_mail", args{"ids": numbers(found)[:1]})
		case refused(out):
			return say("D'accord, le drapeau reste.")
		}
		return say("J'ai retiré le drapeau.")
	case is("supprime", "ménage"):
		switch {
		case found == "":
			return call("search_mail", args{"query": "Rappel", "limit": 12})
		case a.last("propose_cleanup") == "":
			ids := numbers(found)
			return call("propose_cleanup", args{"ids": ids[:9], "maybe_ids": ids[9:], "reason": "Anciens rappels sans suite"})
		}
		return say("Voici la liste. Rien n'est supprimé avant votre accord.")

	case is("facture", "électricité"):
		if found == "" {
			return search("facture")
		}
		n := mailNo(found, "facture de décembre")
		return say("Votre facture d'électricité de décembre est de **64,20 €**.<mail id=\"" + n + "\"/> Le PDF est joint au mail.\n\n<mail id=\"" + n + "\" card/>")
	case is("normandie", "week-end", "vendredi", "camille"):
		thread := a.last("get_thread")
		switch {
		case found == "":
			return search("Normandie")
		case thread == "":
			return call("get_thread", args{"id": number(mailNo(found, "Normandie"))})
		}
		first, last := mailNo(thread, "deux places"), mailNo(thread, "18 h 15")
		return say("Vous partez **vendredi**. Camille passe vous prendre à **18 h 15**.<mail id=\"" + last + "\"/>\n\n" +
			"- Vous prenez sa voiture, où il reste deux places.<mail id=\"" + first + "\"/>\n" +
			"- Prenez des bottes, la pluie est annoncée.<mail id=\"" + last + "\"/>\n\n<mail id=\"" + last + "\" card/>")
	}
	return say("Je peux chercher dans vos mails, les résumer, les ranger et préparer vos réponses. Que voulez-vous faire ?")
}

// assist writes in the draft of a compose window.
func assist(a asked) testllm.Turn {
	switch out := a.last("update_draft"); {
	case strings.Contains(out, "rejected by the user"):
		return say("D'accord. Que voulez-vous changer ?")
	case out != "":
		return say("C'est fait.")
	}
	in := args{"html": "<p>Salut Camille,</p><p>Parfait pour vendredi, je serai prêt à 18 h 15. Je prends mes bottes et le fromage.</p><p>À vendredi !</p>"}
	if !strings.Contains(a.system, "replies to") {
		in["subject"] = "Vendredi"
	}
	return call("update_draft", in)
}

// rewrite is a skill on a draft: shorter, longer, a tone, proofread, translate.
func rewrite(a asked) testllm.Turn {
	body, subject := "<p>Bonjour Camille,</p><p>C'est parfait pour vendredi à 18 h 15.</p>", "Vendredi"
	switch {
	case strings.Contains(a.system, "Translate the draft"):
		body, subject = "<p>Hi Camille,</p><p>Friday at 6:15 pm is perfect. I'll bring my boots.</p>", "Friday"
	case strings.Contains(a.system, "onger"):
		body = "<p>Bonjour Camille,</p><p>C'est parfait pour vendredi à 18 h 15. Je serai devant la porte avec mes bottes, et j'apporte de quoi manger sur la route.</p><p>Merci de prendre la voiture !</p>"
	}
	switch {
	case strings.Contains(a.prompt, "<selection>"):
		return say("C'est parfait pour vendredi à 18 h 15.")
	case strings.Contains(a.prompt, "<subject>"):
		return say("<subject>" + subject + "</subject>\n<body>" + body + "</body>")
	}
	return say(body)
}

func replies(a asked) testllm.Turn {
	out := `{"replies":[{"label":"Merci","html":"<p>Bien reçu, merci !</p>"},{"label":"Plus tard","html":"<p>Merci. Je regarde cela et je reviens vers vous demain.</p>"}]}`
	if mailNo(a.prompt, "18 h 15") != "" {
		out = `{"replies":[{"label":"D'accord","html":"<p>Parfait, à vendredi 18 h 15 !</p>"},{"label":"Plus tard","html":"<p>Je finis un peu tard. Tu peux passer à 18 h 45 ?</p>"},{"label":"Merci","html":"<p>Merci ! Je prends les bottes et le fromage.</p>"}]}`
	}
	return testllm.Turn{Text: []string{out}}
}

func gist(a asked) string {
	switch {
	case mailNo(a.prompt, "18 h 15") != "":
		return "Passe vous prendre à 18 h 15, prévoyez des bottes"
	case mailNo(a.prompt, "deux places") != "":
		return "Demande si le départ de vendredi tient toujours"
	}
	return "Donne une information, sans rien demander"
}

func summary(a asked) string {
	end := ""
	if strings.Contains(a.system, "REPLY BY:") {
		end = "\n\nREPLY BY: none\nQUOTE:"
	}
	if strings.Contains(a.system, "PROGRESS") {
		first, last := mailNo(a.prompt, "deux places"), mailNo(a.prompt, "18 h 15")
		if first != "" && last != "" {
			return "PROGRESS\n- Camille propose de partir vendredi soir avec sa voiture, où il reste deux places <mail id=\"" + first + "\"/>\n" +
				"- Vous dites oui, à partir de 18 h\n- Camille passe vous prendre à 18 h 15 <mail id=\"" + last + "\"/>\nTODO: Prenez des bottes, la pluie est annoncée" + end
		}
		if ids := numbers(a.prompt); len(ids) > 0 {
			return "PROGRESS\n- Ce mail donne une information et n'attend pas de réponse" + end
		}
	}
	switch {
	case mailNo(a.prompt, "64,20") != "":
		return "- La facture de décembre est de 64,20 €.\n- Elle est jointe en PDF." + end
	case mailNo(a.prompt, "maquette") != "":
		return "- La maquette part mardi.\n- Le budget ne change pas.\n- Le prochain point est le 8 janvier." + end
	case mailNo(a.prompt, "Edinburgh") != "":
		return "- La chambre est réservée du 14 au 16 mars.\n- Le petit-déjeuner est compris.\n- L'annulation est gratuite jusqu'au 7 mars." + end
	}
	return "- Ce mail donne une information.\n- Il n'attend pas de réponse." + end
}

// english is the demo's mail to translate, by sentence.
var english = map[string]string{
	"Your stay in Edinburgh":                             "Votre séjour à Édimbourg",
	"Dear Alice,":                                        "Chère Alice,",
	"Your room is booked from 14 to 16 March.":           "Votre chambre est réservée du 14 au 16 mars.",
	"Breakfast is included, and the door opens at 3 pm.": "Le petit-déjeuner est compris, et la porte ouvre à 15 h.",
	"You can cancel for free until 7 March.":             "Vous pouvez annuler sans frais jusqu'au 7 mars.",
	"See you soon,":                                      "À bientôt,",
	"The Harbour Guest House":                            "La maison d'hôtes du port",
}

func translation(a asked) testllm.Turn {
	text := html.UnescapeString(a.prompt)
	var in []string
	if i, j := strings.Index(text, "["), strings.LastIndex(text, "]"); i >= 0 && j > i {
		_ = json.Unmarshal([]byte(text[i:j+1]), &in)
	}
	for i, s := range in {
		if fr := english[strings.TrimSpace(s)]; fr != "" {
			in[i] = fr
		}
	}
	b, _ := json.Marshal(args{"texts": in, "source": "en"})
	return testllm.Turn{Text: []string{string(b)}}
}

// numbers are the numbers of the mails in text.
func numbers(text string) []int {
	text = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(text)
	out := []int{}
	for _, m := range mailIn.FindAllStringSubmatch(text, -1) {
		out = append(out, number(m[1]))
	}
	return out
}

func number(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
