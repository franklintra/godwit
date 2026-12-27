package core

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/gateway"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestReadAttachment(t *testing.T) {
	s := newMailContextService(t)
	id := addMessage(t, s, "Report", "Bob <bob@x>", "see attached", "", 1_700_000_000)
	add := func(name, ctype, content string) int64 {
		p := filepath.Join(t.TempDir(), name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		res, err := s.db.Execute(t.Context(), "INSERT INTO attachments(message_id, filename, content_type, size, inline, cache_path) VALUES (?, ?, ?, ?, 0, ?)", id, name, ctype, len(content), p)
		require.NoError(t, err)
		return res.LastInsertID
	}
	scope := &gateway.Scope{}
	ctx := context.WithValue(t.Context(), runKey{}, &runJob{scope: scope})
	args := func(id int64) json.RawMessage { b, _ := json.Marshal(idArgs{ID: id}); return b }
	csv := add("q.csv", "text/csv", "name,qty\nwidget,2\n")
	for _, f := range []struct{ file, ctype, want string }{
		{"attachment.pdf", "application/pdf", "REPAIR"},
		{"attachment.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ""},
	} {
		b, err := os.ReadFile("testdata/" + f.file)
		require.NoError(t, err)
		out, err := s.readAttachment(ctx, args(add(f.file, f.ctype, string(b))))
		require.NoError(t, err, f.file)
		txt := out.(map[string]any)["text"].(string)
		require.Contains(t, txt, f.want, f.file)
	}
	img := add("a.png", "image/png", "\x89PNG")

	out, err := s.readAttachment(ctx, args(csv))
	require.NoError(t, err)
	require.Contains(t, out.(map[string]any)["text"], "widget")
	require.True(t, scope.ReadMail())

	_, err = s.readAttachment(ctx, args(img))
	require.ErrorContains(t, err, "not a type")

	items, err := s.mailContext(ctx, scope, []int64{id}, defaultMailBudget)
	require.NoError(t, err)
	require.Contains(t, items[0].Block, "attachment 1,")
}

// cachedAttachment adds a downloaded attachment, on a message of its own, to account 1.
func cachedAttachment(t *testing.T, s *Service, name, ctype string, content []byte) int64 {
	t.Helper()
	msg := addMessage(t, s, "Files", "Bob <bob@x>", "see attached", "", 1_700_000_000)
	p := filepath.Join(t.TempDir(), "cached")
	require.NoError(t, os.WriteFile(p, content, 0o600))
	res, err := s.db.Execute(t.Context(), "INSERT INTO attachments(message_id, filename, content_type, size, inline, cache_path) VALUES (?, ?, ?, ?, 0, ?)", msg, name, ctype, len(content), p)
	require.NoError(t, err)
	return res.LastInsertID
}

// testPDF is a PDF of the objects, the first its catalog.
func testPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	xref := fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for i, o := range objs {
		xref += fmt.Sprintf("%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "%strailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref, len(objs)+1, at)
	return b.Bytes()
}

// testXLSX is a workbook whose sheet is in the archive twice: a small one,
// which a check of its size finds, and one of size bytes.
func testXLSX(t *testing.T, size int) []byte {
	t.Helper()
	const rels = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	const main = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	row := `<row r="1"><c r="A1"><v>1</v></c></row>`
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	add := func(name string, parts ...string) {
		w, err := z.Create(name)
		require.NoError(t, err)
		for _, p := range parts {
			_, err = w.Write([]byte(p))
			require.NoError(t, err)
		}
	}
	add("[Content_Types].xml", `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`)
	add("_rels/.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rels+`/officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	add("xl/workbook.xml", `<?xml version="1.0"?><workbook xmlns="`+main+`" xmlns:r="`+rels+`"><sheets><sheet name="A" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rels+`/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)
	add("xl/worksheets/sheet1.xml", `<?xml version="1.0"?><worksheet xmlns="`+main+`"><sheetData>`+row+`</sheetData></worksheet>`)
	big := []string{`<?xml version="1.0"?><worksheet xmlns="` + main + `"><sheetData>` + row}
	for blank := strings.Repeat(" ", 1<<20); size > 0; size -= len(blank) {
		big = append(big, blank)
	}
	add("xl/worksheets/sheet1.xml", append(big, `</sheetData></worksheet>`)...)
	require.NoError(t, z.Close())
	return b.Bytes()
}

// A file made to crash its parser, to keep it busy or to fill the memory fails
// its own call, and the next file is read as ever.
func TestAttachmentTextHostile(t *testing.T) {
	s := newMailContextService(t)
	temp := t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, temp)
	}
	defer func(d time.Duration, n int64) { textTimeout, textMemory = d, n }(textTimeout, textMemory)
	for _, f := range []struct {
		what, name, ctype string
		content           []byte
		timeout           time.Duration
		memory            int64
		want              error
	}{
		{"its page's contents are themselves: the stack overflows", "a.pdf", "application/pdf", testPDF("<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /Resources << >> /Contents 4 0 R >>", "[4 0 R]"), time.Minute, 1 << 30, ErrAttachmentCorrupt},
		{"a billion pages", "b.pdf", "application/pdf", testPDF("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [2 0 R] /Count 1000000000 >>"), time.Second, 1 << 30, ErrAttachmentCorrupt},
		{"every row as wide as the widest", "c.csv", "text/csv", []byte(strings.Repeat(",", 60_000) + strings.Repeat("\na", 60_000)), time.Minute, 64 << 20, ErrTooLarge},
		{"its sheet, given twice, unpacks into a temporary file", "d.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", testXLSX(t, 600<<20), time.Minute, 256 << 20, ErrTooLarge},
	} {
		textTimeout, textMemory = f.timeout, f.memory
		_, err := s.AttachmentText(t.Context(), cachedAttachment(t, s, f.name, f.ctype, f.content), 0)
		assert.ErrorIs(t, err, f.want, f.what)
	}
	textTimeout, textMemory = time.Minute, 1<<30
	assert.Empty(t, programText, "each gave its place back")
	left, err := os.ReadDir(temp)
	require.NoError(t, err)
	assert.Empty(t, left, "nor left a file")

	for _, f := range []struct{ name, ctype string }{
		{"q.csv", "text/csv"},
		{"q.csv", "application/vnd.ms-excel"}, // as a Windows with Excel sends one
		{"q", "application/pdf"},
	} {
		p, err := s.AttachmentText(t.Context(), cachedAttachment(t, s, f.name, f.ctype, []byte("name,qty\nwidget,2\n")), 0)
		require.NoError(t, err, f)
		assert.Contains(t, p.Text, "widget", f)
	}
	docx, err := os.ReadFile("testdata/attachment.docx")
	require.NoError(t, err)
	const docxType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	want, err := s.AttachmentText(t.Context(), cachedAttachment(t, s, "a.docx", docxType, docx), 0)
	require.NoError(t, err)
	byName, err := s.AttachmentText(t.Context(), cachedAttachment(t, s, "a.docx", "application/x-word", docx), 0)
	require.NoError(t, err)
	assert.Equal(t, want.Text, byName.Text)
	_, err = s.AttachmentText(t.Context(), cachedAttachment(t, s, "a.docx", docxType, docx[:len(docx)/2]), 0)
	assert.ErrorIs(t, err, ErrAttachmentCorrupt)
	xls, err := os.ReadFile("testdata/noeof.xls") // whose parser prints "unexpected EOF" on stdout and goes on
	require.NoError(t, err)
	p, err := s.AttachmentText(t.Context(), cachedAttachment(t, s, "a.xls", "application/vnd.ms-excel", xls), 0)
	require.NoError(t, err)
	assert.NotEmpty(t, p.Text)
	pdf, err := os.ReadFile("testdata/attachment.pdf")
	require.NoError(t, err)
	p, err = s.AttachmentText(t.Context(), cachedAttachment(t, s, "scan.txt", "text/plain", pdf), 0)
	require.NoError(t, err)
	assert.Contains(t, p.Text, "REPAIR", "a PDF whatever it is called")
}

func TestSaveAttachmentCopyRefuses(t *testing.T) {
	s := newMailContextService(t)
	pe := append([]byte("MZ"), make([]byte, 80)...)
	pe[60] = 64
	copy(pe[64:], "PE\x00\x00")
	for _, f := range []struct {
		name, content string
		want          string // the copy's name; "" is refused
	}{
		{"part.step", "ISO-10303-21;", "part.step"},
		{"macros.xlsm", "PK\x03\x04", "macros.xlsm"},
		{"numbers.csv", "MZ-Nr;Menge\n" + strings.Repeat("1;2\n", 50), "numbers.csv"},
		{"$(touch x)`id`;&'.pdf", "%PDF-", "__touch_x__id____.pdf"},
		{strings.Repeat("ž", 300) + ".pdf", "%PDF-", strings.Repeat("ž", 75) + ".pdf"},
		{"..", "x", "attachment"},
		{"RUN.Command", "echo hi", ""},
		{"run.desktop", "[Desktop Entry]", ""},
		{"run.fileloc", "<plist>", ""},
		{"run.settingcontent-ms", "<x>", ""},
		{"run.sh. ", "echo hi", ""},
		{"invoice.pdf", string(pe), ""},
		{"invoice.pdf", "\xcf\xfa\xed\xfe\x00", ""},
		{"invoice.pdf", "#!/bin/sh\n", ""},
		{strings.Repeat("a", 146) + ".bat" + strings.Repeat("x", 20), "echo hi", ""},  // cut to end in .bat
		{strings.Repeat("a", 145) + ".bat." + strings.Repeat("x", 20), "echo hi", ""}, // and in .bat., which Windows opens as .bat
	} {
		c, err := s.SaveAttachmentCopy(t.Context(), cachedAttachment(t, s, f.name, "application/octet-stream", []byte(f.content)))
		if f.want == "" {
			assert.ErrorIs(t, err, ErrAttachmentBlocked, f.name)
			continue
		}
		require.NoError(t, err, f.name)
		assert.Equal(t, f.want, filepath.Base(c.Path))
	}
}

func TestAttachmentCopies(t *testing.T) {
	s := newMailContextService(t)
	id := cachedAttachment(t, s, "part.step", "application/octet-stream", bytes.Repeat([]byte("x"), 1000))
	save := func() string {
		c, err := s.SaveAttachmentCopy(t.Context(), id)
		require.NoError(t, err)
		return c.Path
	}

	// Calls at once each get a file of their own.
	var wg sync.WaitGroup
	var mu sync.Mutex
	paths := map[string]bool{}
	for range 16 {
		wg.Go(func() {
			c, err := s.SaveAttachmentCopy(t.Context(), id)
			assert.NoError(t, err)
			mu.Lock()
			defer mu.Unlock()
			paths[c.Path] = true
		})
	}
	wg.Wait()
	assert.Len(t, paths, 16)
	for p := range paths {
		assert.FileExists(t, p)
	}

	// Clearing the account's attachment cache takes them along.
	used, err := s.AttachmentCacheUsage(t.Context(), 1)
	require.NoError(t, err)
	assert.EqualValues(t, 16_000, used)
	require.NoError(t, s.ClearAttachmentCache(t.Context(), 1))
	for p := range paths {
		assert.NoFileExists(t, p)
	}
	assert.NoDirExists(t, s.accountCopies(1))
	id = cachedAttachment(t, s, "part.step", "application/octet-stream", bytes.Repeat([]byte("x"), 1000))

	// Past the limit the oldest go, with what was unpacked beside them; a
	// folder that is not a copy stays.
	defer func(n int64) { attachmentCopyBytes = n }(attachmentCopyBytes)
	attachmentCopyBytes = 2500
	first := save()
	unpacked := filepath.Join(filepath.Dir(first), "unpacked")
	require.NoError(t, os.Mkdir(unpacked, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(unpacked, "a.txt"), nil, 0o600))
	require.NoError(t, os.Chmod(unpacked, 0o500))
	others := []string{"mine", "2026", "2026-12", "1700000000000000", "1700000000000000-report"}
	for _, n := range others {
		require.NoError(t, os.Mkdir(filepath.Join(s.accountCopies(1), n), 0o700))
	}
	second := save()
	assert.FileExists(t, first, "a new copy leaves the earlier one")
	third := save()
	assert.NoDirExists(t, filepath.Dir(first))
	assert.FileExists(t, second)
	assert.FileExists(t, third)

	// Older than the limit they go too, whatever a program did to their times.
	future := time.Now().AddDate(1, 0, 0)
	require.NoError(t, os.Chtimes(filepath.Dir(second), future, future))
	s.copiesMu.Lock()
	s.sweepAttachmentCopies(time.Now().Add(time.Second), attachmentCopyBytes) // past the last one on a coarse clock too
	s.copiesMu.Unlock()
	assert.NoDirExists(t, filepath.Dir(second))
	assert.NoDirExists(t, filepath.Dir(third))
	for _, n := range others {
		assert.DirExists(t, filepath.Join(s.accountCopies(1), n))
	}

	last := save()
	require.NoError(t, s.RemoveAccount(t.Context(), 1))
	assert.NoFileExists(t, last)
	assert.DirExists(t, filepath.Join(s.accountCopies(1), "mine"))
	_, err = s.SaveAttachmentCopy(t.Context(), id)
	assert.ErrorIs(t, err, ErrAttachmentNotFound)
}

// The text comes in parts of so many characters, not bytes, and says when the
// file has more than was read.
func TestAttachmentTextParts(t *testing.T) {
	s := newMailContextService(t)
	id := cachedAttachment(t, s, "a.txt", "text/plain", []byte(strings.Repeat("邮", attachmentPageRunes)+"END"))
	p, err := s.AttachmentText(t.Context(), id, 0)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("邮", attachmentPageRunes), p.Text)
	assert.Equal(t, attachmentPageRunes, p.NextOffset)
	p, err = s.AttachmentText(t.Context(), id, p.NextOffset)
	require.NoError(t, err)
	assert.Equal(t, "END", p.Text)
	assert.Zero(t, p.NextOffset)
	assert.False(t, p.Partial)

	id = cachedAttachment(t, s, "b.txt", "text/plain", bytes.Repeat([]byte("0123456789abcde\n"), 200_000))
	p, err = s.AttachmentText(t.Context(), id, 0)
	require.NoError(t, err)
	assert.True(t, p.Partial)
}

func TestAttachmentCopiesExpireAtStart(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	made := func(age time.Duration) string {
		p := filepath.Join(dir, "mcp-files", "1", fmt.Sprintf("%d-1", time.Now().Add(-age).UnixMicro()), "a.step")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		return p
	}
	old, recent := made(attachmentCopyAge+time.Hour), made(time.Hour)
	s, err := New(t.Context(), Options{DataDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	assert.Eventually(t, func() bool { _, err := os.Stat(filepath.Dir(old)); return os.IsNotExist(err) }, 10*time.Second, 10*time.Millisecond)
	assert.FileExists(t, recent)
}

// A link a program left in the copies' place is neither written through nor emptied.
func TestAttachmentCopiesFollowNoLink(t *testing.T) {
	s := newMailContextService(t)
	outside := t.TempDir()
	const expired = "1700000000000000-1"
	theirs := []string{filepath.Join(outside, expired), filepath.Join(outside, "1", expired)}
	for _, p := range theirs {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	id := cachedAttachment(t, s, "a.step", "", []byte("x"))
	for _, link := range []string{s.attachmentCopies(), s.accountCopies(1)} { // the whole folder, then the account's
		require.NoError(t, os.RemoveAll(s.attachmentCopies()))
		require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
		if err := os.Symlink(outside, link); err != nil {
			t.Skip("no links here:", err)
		}
		_, err := s.SaveAttachmentCopy(t.Context(), id)
		assert.ErrorContains(t, err, "not a folder")
		require.NoError(t, s.removeAccountCopies(1))
		for _, p := range theirs {
			assert.DirExists(t, p)
			left, err := os.ReadDir(filepath.Dir(p))
			require.NoError(t, err)
			assert.LessOrEqual(t, len(left), 2, "nothing written")
		}
	}
}

// A program whose files never end leaves Wit's reading alone.
func TestAttachmentTextSlots(t *testing.T) {
	s := newMailContextService(t)
	id := cachedAttachment(t, s, "q.csv", "text/csv", []byte("name,qty\nwidget,2\n"))
	for range cap(programText) {
		programText <- struct{}{}
		defer func() { <-programText }()
	}
	ctx := context.WithValue(t.Context(), runKey{}, &runJob{scope: &gateway.Scope{}})
	args, err := json.Marshal(idArgs{ID: id})
	require.NoError(t, err)
	_, err = s.readAttachment(ctx, args)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = s.AttachmentText(ctx, id, 0)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
