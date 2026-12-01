package core_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fork keeps mail bodies in message_bodies and leaves
// messages.body_text and messages.body_html NULL (ADR 0053). Code that
// reads them from messages shows an empty body, so a statement may name
// them only in a draft statement, a statement on message_bodies, or the
// files that own the layout. Read a message's body with bodyText/bodyHTML
// (core/bodysql.go) or store.BodyTextSQL/BodyHTMLSQL. This fails on a merge
// that brings upstream code reading the inline columns (FORK.md).
func TestBodiesReadThroughHelper(t *testing.T) {
	root, err := filepath.Abs("..")
	require.NoError(t, err)
	owners := map[string]bool{
		"core/store/bodies.go":         true, // the helper, the triggers, the move
		"core/store/schema.go":         true, // upstream's migrations
		"scripts/perfbench/rewrite.go": true, // checks the layout itself: both places, before and after the move
	}
	column := regexp.MustCompile(`\bbody_(text|html)\b`)
	ok := regexp.MustCompile(`\b(drafts|message_bodies)\b`)
	messages := regexp.MustCompile(`\bmessages\b`)
	var bad []string
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata" || rel == "web" || rel == "site" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || owners[rel] {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		// A statement split over a concatenation is judged as a whole:
		// "... m.body_text ... FROM drafts d JOIN " + "messages m" reads
		// messages too.
		ast.Inspect(f, func(n ast.Node) bool {
			var text string
			switch e := n.(type) {
			case *ast.BinaryExpr:
				if e.Op != token.ADD {
					return true
				}
				ast.Inspect(e, func(m ast.Node) bool {
					if lit, isLit := m.(*ast.BasicLit); isLit && lit.Kind == token.STRING {
						text += lit.Value
					}
					return true
				})
			case *ast.BasicLit:
				if e.Kind != token.STRING {
					return true
				}
				text = e.Value
			default:
				return true
			}
			if column.MatchString(text) && (!ok.MatchString(text) || messages.MatchString(text)) {
				bad = append(bad, fset.Position(n.Pos()).String())
			}
			return false
		})
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, bad, "read message bodies through bodyText/bodyHTML (core/bodysql.go), not messages.body_text or messages.body_html")
}

// message_bodies.body_html may hold a zstd frame (fork.bodies_zstd, ADR
// 0053): SQL that compares, searches or measures it sees the frame, not
// the HTML. So a statement may only return the HTML body: bodyHTML and
// store.BodyHTMLSQL stand alone in a select list (after "SELECT" or ",",
// before "," or "FROM"), and no statement on message_bodies tests
// body_html. This fails on a merge that brings such SQL (FORK.md).
func TestBodiesNoSQLOnHTML(t *testing.T) {
	root, err := filepath.Abs("..")
	require.NoError(t, err)
	owners := map[string]bool{
		"core/store/bodies.go":         true, // the helper, the triggers, the move
		"core/store/bodies_zstd.go":    true, // the compression itself
		"core/store/schema.go":         true, // upstream's migrations
		"core/bodysql.go":              true, // bodyHTML itself
		"scripts/perfbench/rewrite.go": true, // checks the layout itself
		"scripts/perfbench/fixture.go": true, // picks targets by HTML length when it makes the stock fixture
	}
	predicate := regexp.MustCompile(`(?i)\bbody_html\b\s*(=|<|>|!|\bLIKE\b|\bGLOB\b|\bIS\b|\bIN\b|\bMATCH\b|\bREGEXP\b|\|\|)|\b(instr|length|lower|upper|substr|substring|replace|trim|like|glob|hex|json\w*|octet_length|unicode)\s*\(\s*([\w.]+\.)?body_html\b|\bWHERE\b[^;]*\bbody_html\b`)
	bodies := regexp.MustCompile(`\bmessage_bodies\b`)
	isHTMLCall := func(n ast.Expr) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}
		switch f := c.Fun.(type) {
		case *ast.Ident:
			return f.Name == "bodyHTML"
		case *ast.SelectorExpr:
			return f.Sel.Name == "BodyHTMLSQL"
		}
		return false
	}
	lit := func(n ast.Expr) (string, bool) {
		b, ok := n.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(b.Value)
		return s, err == nil
	}
	before := regexp.MustCompile(`(?i)(\bSELECT|,)\s*$`)
	after := regexp.MustCompile(`(?i)^\s*(,|FROM\b)`)
	var bad []string
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata" || rel == "web" || rel == "site" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || owners[rel] {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		calls := map[ast.Expr]bool{} // every bodyHTML call: true once seen standing alone
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok {
				if _, seen := calls[e]; !seen && isHTMLCall(e) {
					calls[e] = false
				}
				if s, ok := lit(e); ok && bodies.MatchString(s) && predicate.MatchString(s) {
					bad = append(bad, fset.Position(n.Pos()).String()+": a test of message_bodies.body_html")
				}
			}
			b, ok := n.(*ast.BinaryExpr)
			if !ok || b.Op != token.ADD {
				return true
			}
			// the operands of a + chain, left to right
			var ops []ast.Expr
			var flat func(e ast.Expr)
			flat = func(e ast.Expr) {
				if x, ok := e.(*ast.BinaryExpr); ok && x.Op == token.ADD {
					flat(x.X)
					flat(x.Y)
					return
				}
				ops = append(ops, e)
			}
			flat(b)
			for i, op := range ops {
				if !isHTMLCall(op) || i == 0 || i == len(ops)-1 {
					continue
				}
				prev, ok1 := lit(ops[i-1])
				next, ok2 := lit(ops[i+1])
				if ok1 && ok2 && before.MatchString(prev) && after.MatchString(next) {
					calls[op] = true
				}
			}
			return true
		})
		for c, alone := range calls {
			if !alone {
				bad = append(bad, fset.Position(c.Pos()).String()+": bodyHTML not alone in a select list")
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, bad, "SQL may only return the HTML body, never test it: it may be a zstd frame (core/store/bodies_zstd.go)")
}
