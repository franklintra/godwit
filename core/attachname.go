package core

import (
	"mime"
	"path/filepath"
	"strings"
)

// commonExt is the extension of the media types mail carries most, where
// mime.ExtensionsByType would pick a rare one first (.jfif for JPEG).
var commonExt = map[string]string{
	"application/pdf": ".pdf",
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/gif":       ".gif",
	"image/heic":      ".heic",
	"text/plain":      ".txt",
	"text/html":       ".html",
	"text/csv":        ".csv",
	"text/calendar":   ".ics",
	"message/rfc822":  ".eml",
	"application/zip": ".zip",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
}

// AttachmentName is the file name an attachment opens and saves under: its
// own name made safe (FileName), else "attachment"; without an extension it
// gets the one of its media type, as a nameless PDF a server delivered
// still needs .pdf for Quick Look or an app to know it.
func AttachmentName(filename, contentType string) string {
	name := FileName(filename, "attachment")
	if filepath.Ext(name) != "" {
		return name
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		ct = mt
	}
	if ct == "application/octet-stream" { // says nothing; its extension would come from the system's mime.types
		return name
	}
	if ext, ok := commonExt[ct]; ok {
		return name + ext
	}
	if exts, _ := mime.ExtensionsByType(ct); len(exts) > 0 {
		return name + exts[0]
	}
	return name
}
