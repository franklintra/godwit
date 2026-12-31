//go:build ios

package main

import "mime"

// attachmentTypes are the media types of files that a phone attaches and Go
// does not know. Elsewhere Go reads the system's mime.types; iOS has none, and
// the files would go out as application/octet-stream, without a preview.
var attachmentTypes = map[string]string{
	".3gp":        "video/3gpp",
	".7z":         "application/x-7z-compressed",
	".aac":        "audio/aac",
	".aif":        "audio/x-aiff",
	".aiff":       "audio/x-aiff",
	".avi":        "video/x-msvideo",
	".caf":        "audio/x-caf",
	".dng":        "image/x-adobe-dng",
	".epub":       "application/epub+zip",
	".gpx":        "application/gpx+xml",
	".heic":       "image/heic",
	".heif":       "image/heif",
	".key":        "application/vnd.apple.keynote",
	".m4v":        "video/x-m4v",
	".md":         "text/markdown",
	".mkv":        "video/x-matroska",
	".mov":        "video/quicktime",
	".numbers":    "application/vnd.apple.numbers",
	".odp":        "application/vnd.oasis.opendocument.presentation",
	".ods":        "application/vnd.oasis.opendocument.spreadsheet",
	".odt":        "application/vnd.oasis.opendocument.text",
	".pages":      "application/vnd.apple.pages",
	".pkpass":     "application/vnd.apple.pkpass",
	".rar":        "application/vnd.rar",
	".tar":        "application/x-tar",
	".tgz":        "application/gzip",
	".usdz":       "model/vnd.usdz+zip",
	".vcf":        "text/vcard",
	".webarchive": "application/x-webarchive",
	// Go 1.27 knows these; an older one does not.
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".m4a":  "audio/mp4",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

func registerTypes() error {
	for ext, t := range attachmentTypes {
		if err := mime.AddExtensionType(ext, t); err != nil {
			return err
		}
	}
	return nil
}
