package mail

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMaySpeakOfCode(t *testing.T) {
	for _, c := range []struct {
		subject, snippet string
		want             bool
	}{
		{"Votre code de connexion", "Bonjour Alice, voici de quoi vous connecter", true},
		{"Connexion", "Votre code de vérification est 482913. Il expire dans 10 minutes", true},
		{"Sign in", "Please enter 694258 when prompted", true},
		{"登录", "您的驗證碼是 482913", true},
		{"Compte rendu de la réunion", "Bonjour à tous, voici les décisions du 12 mars 2026", false},
		{"Week-end en Normandie", "Super, je passe te prendre à 18 h 15", false},
	} {
		require.Equal(t, c.want, MaySpeakOfCode(c.subject, c.snippet), c.subject)
	}
}

// The words looked for first lose no match: every text of this package's own
// code tests that the expressions match still does.
func TestCodeProbesMissNothing(t *testing.T) {
	for _, p := range codeProbes() {
		require.NotNil(t, p.words)
		require.Greater(t, shortest(p.words), 1, p.words)
	}
	files, err := filepath.Glob("sign*_test.go")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		for line := range strings.Lines(string(b)) {
			s := simplified(line)
			if codeSpoken.MatchString(s) || enteredCode.MatchString(s) {
				n++
				require.True(t, MaySpeakOfCode("", line), line)
			}
		}
	}
	require.Greater(t, n, 100)
}

func BenchmarkMaySpeakOfCode(b *testing.B) {
	snippet := "Bonjour à tous, voici les décisions de la réunion du 12 mars : la maquette part mardi, le budget reste le même et Hugo écrit au fournisseur avant la fin de la semaine prochaine."
	for b.Loop() {
		MaySpeakOfCode("Compte rendu de la réunion du comité", snippet)
	}
}
