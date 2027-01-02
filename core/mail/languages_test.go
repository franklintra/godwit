package mail

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// languageMail is an entry of testdata/languages.txt.
type languageMail struct {
	want       []string // none: no answer is right
	html       bool
	text, head string
}

func languageMails(t testing.TB) []languageMail {
	b, err := os.ReadFile("testdata/languages.txt")
	require.NoError(t, err)
	var out []languageMail
	for _, e := range strings.Split(string(b), "\n@@ ")[1:] {
		head, text, _ := strings.Cut(e, "\n")
		m := languageMail{text: text, head: head}
		for _, f := range strings.Fields(head) {
			switch f {
			case "html":
				m.html = true
			case "-":
			default:
				m.want = append(m.want, f)
			}
		}
		out = append(out, m)
	}
	return out
}

func (m languageMail) languages() []string {
	if m.html {
		return Languages("", m.text)
	}
	return Languages(m.text, "")
}

// TestLanguages: no mail in French or English looks foreign, no mail is taken
// for another language than its own, and few say nothing.
func TestLanguages(t *testing.T) {
	mails := languageMails(t)
	langs := map[string]bool{}
	var readable, foreign, right, silent int
	for _, m := range mails {
		got := m.languages()
		for _, l := range m.want {
			langs[l] = true
		}
		if len(m.want) == 0 {
			assert.Empty(t, got, m.text)
			continue
		}
		reads := slices.Contains(m.want, "fr") || slices.Contains(m.want, "en")
		if reads {
			readable++
		} else {
			foreign++
		}
		switch {
		case len(got) == 0:
			if !reads {
				silent++
			}
			t.Logf("no answer, %s: %.80q", m.head, m.text)
		case reads: // whatever stands beside it, a name or a quote, there is no offer
			assert.Subset(t, got, m.want, m.text)
			if len(m.want) == 1 {
				assert.Equal(t, m.want[0], got[0], m.text)
			}
		case assert.Equal(t, m.want, got, m.text):
			right++
		}
	}
	require.GreaterOrEqual(t, readable+foreign, 150)
	require.GreaterOrEqual(t, len(langs), 20)
	t.Logf("%d languages; %d mails with French or English, none offered; %d foreign: %d right, %d without an answer", len(langs), readable, foreign, right, silent)
	assert.LessOrEqual(t, silent, 2)
}

// BenchmarkLanguages: a mail that opens shows its offer after this.
func BenchmarkLanguages(b *testing.B) {
	p := "<p>Ihre Bestellung wurde versandt. Sie können die Sendung jederzeit <a href=\"https://example.com/x\">online</a> verfolgen.</p>"
	for name, body := range map[string]string{"mail": strings.Repeat(p, 10), "newsletter": "<style>" + strings.Repeat(".a{color:red}", 2000) + "</style>" + strings.Repeat("<table><tr><td>"+p+"</td></tr></table>", 2000)} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				require.Equal(b, []string{"de"}, Languages("", body))
			}
		})
	}
}
