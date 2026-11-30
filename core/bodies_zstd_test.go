package core

import (
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fork compresses the HTML bodies in message_bodies (fork.bodies_zstd,
// ADR 0053). Every reader of a body returns the same with the HTML plain,
// compressed, and decompressed again (fork-undo bodies_zstd), and with
// the bodies inline after fork-undo bodies.

// bigHTMLMail is an HTML mail large enough to compress, with a link and
// an inline-styled table as newsletters have.
func bigHTMLMail(date string) string {
	var b strings.Builder
	b.WriteString("<html><body><table>")
	for i := range 400 {
		b.WriteString(`<tr><td style="padding:4px;color:#333">row `)
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString(`</td><td><a href="https://example.com/item">pangolin</a></td></tr>`)
	}
	b.WriteString("</table></body></html>")
	return "Message-ID: <bightml@x>\r\nFrom: Hana <hana@example.com>\r\nTo: alice@example.com\r\nSubject: big html\r\nDate: " + date +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + b.String() + "\r\n"
}

func compressedBodies(t *testing.T, s *Service) int {
	t.Helper()
	r, err := s.db.Query(bg, "SELECT count(*) FROM message_bodies WHERE typeof(body_html) = 'blob'")
	require.NoError(t, err)
	return int(store.Int(r.Values[0][0]))
}

func TestBodiesSameCompressed(t *testing.T) {
	e := newSyncEnv(t)
	date := time.Now().Add(-time.Hour).Format(time.RFC1123Z)
	mails := bodyMails(date)
	mails["bightml@x"] = bigHTMLMail(date)
	ids := map[string]int64{}
	for mid, raw := range mails {
		e.put(t, "INBOX", raw)
		ids[mid] = 0
	}
	waitBodiesMoved(t, e.s) // both rewrites are done before the mail comes in
	e.sync(t)
	for mid := range ids {
		ids[mid] = e.idOf(t, mid)
	}
	require.Zero(t, compressedBodies(t, e.s), "the sync stores plain HTML")
	plain := bodyReads(t, e.s, e.acc.ID, ids)
	require.Contains(t, plain["StoredHTML bightml@x"], "pangolin", "the big HTML mail is read")

	// Reclaim's pass compresses the mail that came in after the rewrite.
	require.NoError(t, e.s.db.Reclaim(bg))
	require.Positive(t, compressedBodies(t, e.s))
	assert.Equal(t, plain, bodyReads(t, e.s, e.acc.ID, ids), "HTML compressed")
	require.NoError(t, e.s.RebuildSearchIndex(bg))
	ftsIntegrity(t, e.s)
	assert.Equal(t, plain, bodyReads(t, e.s, e.acc.ID, ids), "HTML compressed, index rebuilt")

	zr, ok := store.Rewrite("bodies_zstd")
	require.True(t, ok)
	require.NoError(t, zr.Undo(bg, e.s.db, nil))
	require.Zero(t, compressedBodies(t, e.s))
	assert.Equal(t, plain, bodyReads(t, e.s, e.acc.ID, ids), "HTML decompressed")

	require.NoError(t, zr.Ensure(bg, e.s.db))
	for {
		res, err := zr.Backfill(bg, e.s.db, store.Batch{Rows: 1, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			break
		}
	}
	require.Positive(t, compressedBodies(t, e.s))
	inlineLayout(t, e.s) // fork-undo bodies: decompressed, then inline
	require.Zero(t, compressedBodies(t, e.s))
	assert.Equal(t, plain, bodyReads(t, e.s, e.acc.ID, ids), "bodies inline")
	r, err := e.s.db.Query(bg, "SELECT count(*) FROM messages WHERE typeof(body_html) = 'blob'")
	require.NoError(t, err)
	assert.Zero(t, store.Int(r.Values[0][0]), "inline HTML is plain")
}
