package mail

import (
	"io"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	maxInlineInputBytes    = 2 << 20
	maxInlineOutputBytes   = 4 << 20
	maxInlineNodes         = 20000
	maxInlineSelectors     = 3000
	maxInlineSelectorBytes = 1024
	maxInlineSelectorDepth = 32
	maxInlineClasses       = 32
)

type inlineWriter struct{ b strings.Builder }

func (w *inlineWriter) Write(p []byte) (int, error) {
	if len(p) > maxInlineOutputBytes-w.b.Len() {
		return 0, io.ErrShortWrite
	}
	return w.b.Write(p)
}

// A quoted mail goes through SanitizeCompose, which has no <style> and no
// classes: the formatting a received mail takes from its stylesheet (nearly
// every template does) would be lost. InlineStyles moves that formatting into
// style attributes first, so the quote keeps it through the compose whitelist,
// which still drops everything unsafe (url(), position…) from the result.
//
// Only what can be applied with certainty is: top-level rules of sheets without
// a media condition, with selectors of types, classes and ids joined by
// descendant or child combinators. A selector with anything else (attributes,
// pseudo-classes, sibling combinators…) is left out whole, as is any at-rule.

// InlineStyles is the HTML src with the declarations of its <style> sheets
// written into the style attribute of each element they apply to, before the
// element's own declarations, which win as they do in a browser. src is
// returned as is when it does not parse.
func InlineStyles(src string) string {
	out, _ := inlineStyles(src, false)
	return out
}

// preserveVisibility is only used by the quote-image projection, before hidden
// sources are removed. It does not widen the compose sanitizer's whitelist.
// ok is false when src came back unprocessed (a limit, or no parse): its
// sheets were not applied, so nothing about visibility can be read from it.
func inlineStyles(src string, preserveVisibility bool) (out string, ok bool) {
	if len(src) > maxInlineInputBytes {
		return src, false
	}
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return src, false
	}
	var nodes []*html.Node
	for n := doc; n != nil; {
		nodes = append(nodes, n)
		if len(nodes) > maxInlineNodes {
			return src, false
		}
		if n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for n != nil && n.NextSibling == nil {
			n = n.Parent
		}
		if n != nil {
			n = n.NextSibling
		}
	}
	var rules []inlineRule
	total, cssBytes, selectorCount := 0, 0, 0
	for _, n := range nodes {
		if n.Type != html.ElementNode || n.DataAtom != atom.Style {
			continue
		}
		if m, _ := attr(n, "media"); strings.TrimSpace(m) != "" && !strings.EqualFold(strings.TrimSpace(m), "all") {
			continue
		}
		text := nodeText(n)
		cssBytes += len(text)
		if cssBytes > maxCSSBytes {
			return src, false
		}
		for _, r := range parseSheet(text) {
			total++
			if total > maxCSSRules {
				return src, false
			}
			if r.at != "" {
				continue
			}
			selectorCount += strings.Count(r.prelude, ",") + 1
			if selectorCount > maxInlineSelectors {
				return src, false
			}
			normal, important := plainDeclarations(r.decls, preserveVisibility)
			if normal == "" && important == "" {
				continue
			}
			for _, sel := range strings.Split(r.prelude, ",") {
				if len(sel) > maxInlineSelectorBytes {
					return src, false
				}
				s, ok := parseSelector(sel)
				if !ok && preserveVisibility && hidesContent(r) {
					// A selector the inliner cannot apply may still hide an
					// image: the cascade is not complete, so fail closed.
					return src, false
				}
				if ok {
					if len(s.compounds) > maxInlineSelectorDepth {
						return src, false
					}
					for _, c := range s.compounds {
						if len(c.classes) > maxInlineClasses {
							return src, false
						}
					}
					rules = append(rules, inlineRule{sel: s, normal: normal, important: important, order: total})
				}
			}
		}
	}
	slices.SortStableFunc(rules, func(a, b inlineRule) int {
		for i := range a.sel.specificity {
			if a.sel.specificity[i] != b.sel.specificity[i] {
				return a.sel.specificity[i] - b.sel.specificity[i]
			}
		}
		return a.order - b.order
	})
	steps := 0
	outputBytes := len(src)
	for _, n := range nodes {
		if n.Type != html.ElementNode || n.DataAtom == atom.Style {
			continue
		}
		var normal, important []string
		matched := false
		styleBytes := 0
		for _, r := range rules {
			if r.sel.matches(n, &steps) {
				if len(r.normal)+len(r.important) > maxInlineOutputBytes-outputBytes-styleBytes {
					return src, false
				}
				styleBytes += len(r.normal) + len(r.important)
				matched = true
				normal = append(normal, r.normal)
				important = append(important, r.important)
			}
			if steps > maxInlineSteps {
				return src, false
			}
		}
		if !matched {
			continue
		}
		own, hasOwn := attr(n, "style")
		if hasOwn && strings.TrimSpace(own) != "" {
			parsed := parseSheet("x{" + own + "}")
			if len(parsed) != 1 {
				return src, false
			}
			n, i := plainDeclarations(parsed[0].decls, preserveVisibility)
			if len(n)+len(i) > maxInlineOutputBytes-outputBytes-styleBytes {
				return src, false
			}
			styleBytes += len(n) + len(i)
			normal = append(normal, n)
			important = append(important, i)
		}
		style := strings.Join(append(normal, important...), "")
		outputBytes += len(style)
		if outputBytes > maxInlineOutputBytes {
			return src, false
		}
		if hasOwn && !strings.HasSuffix(strings.TrimSpace(own), ";") {
			style = strings.TrimSuffix(style, ";")
		}
		setAttr(n, "style", style)
	}
	// Compose keeps body children, not the body wrapper. Carry its resolved
	// styles on an inner wrapper so message-wide font/color/layout survives.
	for _, n := range nodes {
		if n.Type == html.ElementNode && n.DataAtom == atom.Body {
			if style, ok := attr(n, "style"); ok && style != "" {
				w := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div,
					Attr: []html.Attribute{{Key: "style", Val: style}}}
				for n.FirstChild != nil {
					c := n.FirstChild
					n.RemoveChild(c)
					w.AppendChild(c)
				}
				n.AppendChild(w)
				delAttr(n, "style")
			}
		}
	}
	var sb inlineWriter
	if err := html.Render(&sb, doc); err != nil {
		return src, false
	}
	return sb.b.String(), true
}

// hidesContent reports whether r can hide what it matches: a display:none or
// a hidden or collapsed visibility. (Conditional at-rules are not counted: a
// template's @media rule hides for narrow screens, not in the quote.)
func hidesContent(r *cssRule) bool {
	for _, d := range r.decls {
		v := strings.ToLower(strings.TrimSpace(d.value))
		if d.prop == "display" && strings.Contains(v, "none") ||
			d.prop == "visibility" && (strings.Contains(v, "hidden") || strings.Contains(v, "collapse")) {
			return true
		}
	}
	return false
}

// plainDeclarations partitions declarations by importance, preserving their
// order. Emitting all important declarations last preserves shorthand/longhand
// interactions even after the compose sanitizer removes !important.
func plainDeclarations(ds []cssDecl, preserveVisibility bool) (string, string) {
	var normal, important strings.Builder
	for _, d := range ds {
		if (!cssAllowed[d.prop] && !(preserveVisibility && d.prop == "visibility")) || !safeValue(d.value) {
			continue
		}
		b := &normal
		if d.important {
			b = &important
		}
		b.WriteString(d.prop + ":" + d.value + ";")
	}
	return normal.String(), important.String()
}

type inlineRule struct {
	sel               selector
	normal, important string
	order             int
}

// selector is a chain of compounds, the last the subject; combinators[i]
// joins compounds[i] to compounds[i+1] (' ' descendant, '>' child).
type selector struct {
	compounds   []compound
	combinators []byte
	specificity [3]int // IDs, classes, types; compared lexicographically
}

type compound struct {
	tag, id string
	classes []string
}

func isIdentByte(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// parseSelector reads s when it is made only of what InlineStyles applies.
func parseSelector(s string) (selector, bool) {
	var sel selector
	s = strings.TrimSpace(s)
	if s == "" {
		return sel, false
	}
	var cur compound
	inCompound, comb := false, byte(0)
	flush := func() bool {
		if !inCompound {
			return true
		}
		if len(sel.compounds) > 0 {
			if comb == 0 {
				comb = ' '
			}
			sel.combinators = append(sel.combinators, comb)
		}
		sel.compounds = append(sel.compounds, cur)
		cur, inCompound, comb = compound{}, false, 0
		return true
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			flush()
			i++
		case c == '>':
			if !inCompound && len(sel.compounds) == 0 || comb == '>' {
				return sel, false
			}
			flush()
			comb = '>'
			i++
		case c == '.' || c == '#' || isIdentByte(c):
			start := i
			if c == '.' || c == '#' {
				i++
			}
			for i < len(s) && isIdentByte(s[i]) {
				i++
			}
			word := s[start:i]
			if len(word) == 1 && (c == '.' || c == '#') {
				return sel, false
			}
			inCompound = true
			switch c {
			case '.':
				cur.classes = append(cur.classes, word[1:])
				sel.specificity[1]++
			case '#':
				if cur.id != "" {
					return sel, false
				}
				cur.id = word[1:]
				sel.specificity[0]++
			default:
				if cur.tag != "" || len(cur.classes) > 0 || cur.id != "" {
					return sel, false
				}
				cur.tag = strings.ToLower(word)
				sel.specificity[2]++
			}
		default: // attribute, pseudo, *, sibling combinators, escapes…
			return sel, false
		}
	}
	if inCompound {
		flush()
	}
	if comb != 0 || len(sel.compounds) == 0 {
		return sel, false
	}
	return sel, true
}

func (c compound) matches(n *html.Node, steps *int) bool {
	// attr scans the node's attributes. Charge both potential lookups before
	// scanning so long irrelevant attribute lists cannot evade the work cap.
	scans := 0
	if c.id != "" {
		scans++
	}
	if len(c.classes) > 0 {
		scans++
	}
	cost := len(n.Attr) * scans
	if cost > maxInlineSteps-*steps {
		*steps = maxInlineSteps + 1
		return false
	}
	*steps += cost
	if n.Type != html.ElementNode {
		return false
	}
	if c.tag != "" && n.Data != c.tag {
		return false
	}
	if c.id != "" {
		if id, _ := attr(n, "id"); id != c.id {
			return false
		}
	}
	if len(c.classes) > 0 {
		have, _ := attr(n, "class")
		cost := len(have) * (len(c.classes) + 1)
		if cost > maxInlineSteps-*steps {
			*steps = maxInlineSteps + 1
			return false
		}
		*steps += cost
		fields := strings.Fields(have)
		for _, want := range c.classes {
			if !slices.Contains(fields, want) {
				return false
			}
		}
	}
	return true
}

// matches reports whether n is selected, matching from the subject outwards.
func (s selector) matches(n *html.Node, steps *int) bool {
	return s.matchFrom(len(s.compounds)-1, n, steps)
}

// maxInlineSteps bounds the work of matching one mail's selectors (compound
// tests): a hostile sheet of long descendant selectors over a deep document
// would otherwise take minutes.
const maxInlineSteps = 1_000_000

func (s selector) matchFrom(i int, n *html.Node, steps *int) bool {
	if *steps++; *steps > maxInlineSteps {
		return false
	}
	if !s.compounds[i].matches(n, steps) {
		return false
	}
	if i == 0 {
		return true
	}
	if s.combinators[i-1] == '>' {
		return n.Parent != nil && s.matchFrom(i-1, n.Parent, steps)
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if s.matchFrom(i-1, p, steps) {
			return true
		}
		if *steps > maxInlineSteps {
			return false
		}
	}
	return false
}
