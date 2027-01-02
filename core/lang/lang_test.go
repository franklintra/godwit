package lang

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mail this is for is in core/mail's TestLanguages.
func TestDetect(t *testing.T) {
	for text, want := range map[string]string{
		"":                    "",
		"12 345,67 € — 14:30": "",
		"Ok merci":            "",
		"Παρακαλώ δείτε το συνημμένο αρχείο.":                                                       "el",
		"我们在会议室见面，请带上你的电脑。":                                                                         "zh-Hans",
		"我們在會議室見面，請帶上你的電腦。":                                                                         "zh-Hant",
		"水山川林田中小大人日月":                                                                               "", // both write it so
		"会議は明日の午後です。":                                                                               "ja",
		"Saya akan datang ke kantor besok pagi dan membawa dokumen itu.":                            "id",
		"Jeg kan desværre ikke komme i morgen, men vi kan mødes i næste uge i stedet for.":          "da",
		"Jeg kan dessverre ikke komme i morgen, men vi kan møtes i neste uke i stedet for.":         "no",
		"Não posso ir amanhã, mas podemos falar na próxima semana se você quiser.":                  "pt",
		"No puedo ir mañana, pero podemos hablar la próxima semana si quieres.":                     "es",
		"Ich kann morgen leider nicht kommen, aber wir können uns naechste Woche treffen.":          "de",
		"ICH KANN MORGEN LEIDER NICHT KOMMEN, ABER WIR KÖNNEN UNS NÄCHSTE WOCHE TREFFEN.":           "de",
		"Ik kan morgen helaas niet komen, maar we kunnen elkaar volgende week zien.":                "nl",
		"func main() { for der, die := range das { ich(nicht); wir = ist + sind } }":                "",
		"https://example.com/der/die/das/ist/nicht und@example.com ich_bin_nicht.das C:\\wir\\sind": "",
	} {
		assert.Equal(t, want, strings.Join(Detect(text), " "), text)
	}
	assert.NotPanics(t, func() { Detect("\xff\xfe ' ’ " + strings.Repeat("é\xcc ", 9000)) })
}

func TestTables(t *testing.T) {
	tab := load()
	require.LessOrEqual(t, len(tab.tags), maxLangs)
	assert.ElementsMatch(t, tab.tags[:len(tab.tags)-2], func() (l []string) { // hi and mr share their letters
		for tag := range letters {
			l = append(l, tag)
		}
		return l
	}())
	for line := range strings.Lines(endingList) {
		tag, _, _ := strings.Cut(line, ":")
		assert.Contains(t, tab.tags, tag)
	}
}

func BenchmarkDetect(b *testing.B) {
	text := strings.Repeat("Ich kann morgen leider nicht kommen, aber wir können uns nächste Woche treffen.\n", 15)
	for b.Loop() {
		Detect(text)
	}
}
