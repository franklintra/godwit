package mail

import (
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"slices"
	"strings"
)

// ProjectQuoteImages keeps only compose-safe references visible under the
// supported stylesheet cascade. Visibility survives inlining only long enough
// to make that decision, then the ordinary compose sanitizer removes it.
// When the cascade could not be applied (an inliner limit), a stylesheet may
// still hide an image, so no reference is kept and no image is copied.
func ProjectQuoteImages(src string, cids map[string]bool) string {
	inlined, ok := inlineStyles(src, true)
	if !ok {
		return ""
	}
	return SanitizeDraft(WithoutHiddenQuoteImages(inlined), cids)
}

// quoteVisibilityValue recognizes the supported display/visibility grammar.
// Unknown syntax is ignored, just as invalid declarations are by a browser;
// this deliberately cannot turn a preceding hidden declaration into visible.
func quoteVisibilityValue(prop, v string) bool {
	if slices.Contains([]string{"inherit", "initial", "unset", "revert", "revert-layer"}, v) {
		return true
	}
	if prop == "visibility" {
		return v == "visible" || v == "hidden" || v == "collapse"
	}
	return slices.Contains([]string{
		"none", "contents", "block", "inline", "inline-block", "flow-root",
		"flex", "inline-flex", "grid", "inline-grid", "table", "inline-table",
		"table-row-group", "table-header-group", "table-footer-group", "table-row",
		"table-cell", "table-column-group", "table-column", "table-caption", "list-item",
		"block flow", "inline flow", "block flow-root", "inline flow-root",
		"block flex", "inline flex", "block grid", "inline grid", "block table", "inline table",
		"block list-item", "inline list-item", "flow list-item", "flow-root list-item",
		"block flow list-item", "inline flow list-item", "block flow-root list-item", "inline flow-root list-item",
	}, v)
}

// WithoutHiddenQuoteImages removes image sources in explicitly hidden subtrees
// before source CIDs are considered for copying into a reply.
func WithoutHiddenQuoteImages(src string) string {
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return ""
	}
	type item struct {
		node       *html.Node
		hidden     bool
		visibility string
	}
	stack := []item{{node: doc, visibility: "visible"}}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n, hidden, visibility := x.node, x.hidden, x.visibility
		if n.Type == html.ElementNode {
			if _, ok := attr(n, "hidden"); ok {
				hidden = true
			}
			if style, ok := attr(n, "style"); ok {
				values, important := map[string]string{}, map[string]bool{}
				for _, r := range parseSheet("x{" + style + "}") {
					for _, d := range r.decls {
						if d.prop != "display" && d.prop != "visibility" {
							continue
						}
						v := strings.ToLower(strings.Join(strings.Fields(d.value), " "))
						// CSS ignores invalid values; they must not erase a
						// preceding hidden declaration, even with !important.
						if !quoteVisibilityValue(d.prop, v) {
							continue
						}
						if important[d.prop] && !d.important {
							continue
						}
						values[d.prop] = v
						important[d.prop] = d.important
					}
				}
				if values["display"] == "none" {
					hidden = true
				}
				switch v := values["visibility"]; v {
				case "visible", "hidden", "collapse":
					visibility = v
				case "initial":
					visibility = "visible"
				}
			}
			if (hidden || visibility == "hidden" || visibility == "collapse") && n.DataAtom == atom.Img {
				delAttr(n, "src")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			stack = append(stack, item{node: c, hidden: hidden, visibility: visibility})
		}
	}
	var out inlineWriter
	if html.Render(&out, doc) != nil {
		return ""
	}
	return out.b.String()
}
