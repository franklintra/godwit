package mail

import (
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
)

// MaySpeakOfCode: a mail's subject or the start of its text, which lists show,
// speaks of a code or tells to enter one. It is the cheap question before
// SignInCode, which reads the whole text: where the answer is no, what a list
// shows holds no code.
func MaySpeakOfCode(subject, snippet string) bool {
	s := simplified(subject + "\n" + snippet)
	low := strings.ToLower(s)
	for _, p := range codeProbes() {
		if p.may(low) && p.re.MatchString(s) {
			return true
		}
	}
	return false
}

// probe is an expression with words of which each match holds one: looking for
// those first is a hundred times faster than the expression alone.
type probe struct {
	re    *regexp.Regexp
	words []string // nil: unknown, the expression decides
}

func (p probe) may(low string) bool {
	if p.words == nil {
		return true
	}
	for _, w := range p.words {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

var codeProbes = sync.OnceValue(func() []probe {
	var out []probe
	for _, re := range []*regexp.Regexp{codeSpoken, enteredCode} {
		p := probe{re: re}
		if tree, err := syntax.Parse(re.String(), syntax.Perl); err == nil {
			p.words = needed(tree)
		}
		out = append(out, p)
	}
	return out
})

// needed are lower-case words of which every match of re holds at least one;
// nil when there is no such set.
func needed(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpLiteral:
		return []string{strings.ToLower(string(re.Rune))}
	case syntax.OpCapture, syntax.OpPlus:
		return needed(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return needed(re.Sub[0])
		}
	case syntax.OpAlternate:
		var all []string
		for _, sub := range re.Sub {
			words := needed(sub)
			if words == nil {
				return nil
			}
			all = append(all, words...)
		}
		return all
	case syntax.OpConcat:
		// The part whose shortest word is the longest tells the most.
		var best []string
		for _, sub := range re.Sub {
			if words := needed(sub); words != nil && shortest(words) > shortest(best) {
				best = words
			}
		}
		return best
	}
	return nil
}

func shortest(words []string) int {
	if len(words) == 0 {
		return 0
	}
	n := len(words[0])
	for _, w := range words {
		n = min(n, len(w))
	}
	return n
}
