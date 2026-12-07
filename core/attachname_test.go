package core

import "testing"

func TestAttachmentName(t *testing.T) {
	for _, c := range []struct{ filename, ct, want string }{
		{"", "application/pdf", "attachment.pdf"},
		{"", "image/jpeg", "attachment.jpg"},
		{"scan", "application/pdf", "scan.pdf"},
		{"report.pdf", "application/octet-stream", "report.pdf"},
		{"notes.txt", "application/pdf", "notes.txt"},
		{"", "application/x-unknown-thing", "attachment"},
		{"", "application/octet-stream", "attachment"},
		{"a/b", "", "a_b"},
	} {
		if got := AttachmentName(c.filename, c.ct); got != c.want {
			t.Errorf("AttachmentName(%q, %q) = %q, want %q", c.filename, c.ct, got, c.want)
		}
	}
}
