package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/ownerlock"
)

// fork-undo bodies puts the bodies back inline, where stock Godwit reads
// them, and refuses while Godwit runs on the data directory.
func TestForkUndoBodies(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "godwit.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')",
		"INSERT INTO messages(id, account_id, subject, body_text, body_html) VALUES (1, 1, 's', 'alpha', '<p>alpha</p>')",
	} {
		if _, err := db.Execute(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	release, err := ownerlock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run(ctx, []string{"fork-undo", "bodies", "--data-dir", dir}, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "quit Godwit") {
		t.Fatalf("while Godwit runs: exit %d, %q", code, errb.String())
	}
	release()
	if code := run(ctx, []string{"fork-undo", "nothing", "--data-dir", dir}, nil, &out, &errb); code != 2 {
		t.Fatalf("an unknown rewrite: exit %d", code)
	}
	errb.Reset()
	if code := run(ctx, []string{"fork-undo", "bodies", "--data-dir", dir}, nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}

	raw, err := sqlite.Open(ctx, filepath.Join(dir, "godwit.db"), sqlite.OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rows, err := raw.Query(ctx, "SELECT body_text, body_html, (SELECT count(*) FROM sqlite_master WHERE name = 'message_bodies') FROM messages")
	if err != nil {
		t.Fatal(err)
	}
	if got := rows.Values[0]; store.Str(got[0]) != "alpha" || store.Str(got[1]) != "<p>alpha</p>" || store.Int(got[2]) != 0 {
		t.Fatalf("after fork-undo: %v", got)
	}
}

// fork-undo bodies decompresses the HTML bodies (fork.bodies_zstd) before
// it puts them inline: stock Godwit reads plain TEXT. fork-undo
// bodies_zstd alone decompresses them and leaves them in message_bodies.
func TestForkUndoBodiesCompressed(t *testing.T) {
	ctx := t.Context()
	html := "<table>" + strings.Repeat("<tr><td>row</td><td>cell</td></tr>", 200) + "</table>"
	compressed := func(dir string) {
		t.Helper()
		db, err := store.Open(ctx, filepath.Join(dir, "godwit.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for _, s := range []string{
			"INSERT OR IGNORE INTO accounts(id, email) VALUES (1, 'a@b.c')",
			"INSERT OR IGNORE INTO messages(id, account_id, subject, body_text, body_html) VALUES (1, 1, 's', 'alpha', '" + html + "')",
		} {
			if _, err := db.Execute(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range store.ForkRewrites {
			if err := r.Ensure(ctx, db); err != nil {
				t.Fatal(err)
			}
			for {
				res, err := r.Backfill(ctx, db, store.Batch{Rows: 10, Bytes: 1 << 20})
				if err != nil {
					t.Fatal(err)
				}
				if !res.More {
					break
				}
			}
		}
		rows, err := db.Query(ctx, "SELECT typeof(body_html) FROM message_bodies WHERE message_id = 1")
		if err != nil || len(rows.Values) != 1 || store.Str(rows.Values[0][0]) != "blob" {
			t.Fatalf("not compressed: %v %v", rows.Values, err)
		}
	}
	read := func(dir, q string) []any {
		t.Helper()
		raw, err := sqlite.Open(ctx, filepath.Join(dir, "godwit.db"), sqlite.OpenOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		rows, err := raw.Query(ctx, q)
		if err != nil || len(rows.Values) != 1 {
			t.Fatalf("%s: %v %v", q, rows.Values, err)
		}
		return rows.Values[0]
	}

	dir := t.TempDir()
	compressed(dir)
	var out, errb bytes.Buffer
	if code := run(ctx, []string{"fork-undo", "bodies_zstd", "--data-dir", dir}, nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if got := read(dir, "SELECT typeof(body_html), body_html FROM message_bodies WHERE message_id = 1"); store.Str(got[0]) != "text" || store.Str(got[1]) != html {
		t.Fatalf("after fork-undo bodies_zstd: %v", got[0])
	}

	compressed(dir)
	if code := run(ctx, []string{"fork-undo", "bodies", "--data-dir", dir}, nil, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	got := read(dir, "SELECT typeof(body_html), body_html, body_text, (SELECT count(*) FROM sqlite_master WHERE name = 'message_bodies'), (SELECT count(*) FROM meta WHERE key LIKE 'fork.bodies%') FROM messages")
	if store.Str(got[0]) != "text" || store.Str(got[1]) != html || store.Str(got[2]) != "alpha" || store.Int(got[3]) != 0 || store.Int(got[4]) != 0 {
		t.Fatalf("after fork-undo bodies: %v %v %v %v", got[0], got[2], got[3], got[4])
	}
}
