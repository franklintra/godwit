package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	markitdown "github.com/godwit-email/markitdown-go"

	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/store"
)

// attachmentRunes caps the text one read_attachment call shows the model,
// the same as one message body.
const attachmentRunes = 24000

// readAttachment is the read_attachment tool: the attachment's text (PDF,
// Office, CSV, HTML, plain text), fetched on demand and shown like a mail
// body, as untrusted content. No OCR and no archives: images and zips are unsupported.
func (s *Service) readAttachment(ctx context.Context, args json.RawMessage) (any, error) {
	var in idArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	runOf(ctx).scope.MarkReadMail()
	path, info, err := s.GetAttachment(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	res, err := extractAttachment(ctx, witText, path, info, 4*attachmentRunes)
	if errors.Is(err, markitdown.ErrUnsupported) {
		return nil, fmt.Errorf("attachment %d (%s) is not a type whose text can be read", in.ID, info.ContentType)
	}
	if err != nil {
		return nil, err
	}
	text, cut := res.Text, res.Partial
	if utf8.RuneCountInString(text) > attachmentRunes {
		text, cut = string([]rune(text)[:attachmentRunes]), true
	}
	head := fmt.Sprintf("Attachment: %s (%s)\n\n", info.Filename, info.ContentType)
	block := ai.Untrusted(fmt.Sprintf("attachment:%d", in.ID), head+text, ai.InjectionQuote(head+text) != "")
	if cut {
		block += truncatedNote
	}
	return map[string]any{"attachment_id": in.ID, "text": block}, nil
}

// Failures of the two calls below that a program may be told.
var (
	ErrAttachmentNotFound = errors.New("attachment not found")
	ErrAttachmentNoText   = errors.New("not a type whose text can be read")
	ErrAttachmentCorrupt  = errors.New("the attachment is damaged or protected and cannot be read")
	ErrAttachmentBlocked  = errors.New("the attachment is a program, script or installer: only the user can save it, in Godwit")
)

const (
	attachmentPageRunes = 48000              // AttachmentText's text per call
	attachmentTimeout   = 2 * time.Minute    // download and extraction
	attachmentCopyAge   = 7 * 24 * time.Hour // SaveAttachmentCopy's files go after it (startRetention)
)

// attachmentCopyBytes bounds all of SaveAttachmentCopy's files together: past
// it the oldest go. A variable so tests can lower it.
var attachmentCopyBytes int64 = 1 << 30

// AttachmentPage is a part of an attachment's text.
type AttachmentPage struct {
	Info       AttachmentInfo
	Text       string
	NextOffset int  // where the next part starts, in characters; 0 at the end
	Partial    bool // the file has more text than can be extracted
}

// programAttachment is attachment id, and its account's ID, for a program over
// the Local API, downloaded from the user's mail server first if needed. For
// the mcp role its message must be in the access scope (ADR 0045): one outside
// it answers as one that does not exist. ctx is a begun call's: removing the
// account ends it.
func (s *Service) programAttachment(ctx context.Context, id int64) (string, AttachmentInfo, int64, error) {
	rows, err := s.db.Query(ctx, "SELECT m.account_id FROM attachments a JOIN messages m ON m.id = a.message_id WHERE a.id = ? AND "+s.accessScope(ctx).messages("m"), id)
	if err != nil {
		return "", AttachmentInfo{}, 0, err
	}
	if len(rows.Values) == 0 {
		return "", AttachmentInfo{}, 0, ErrAttachmentNotFound
	}
	accountID := store.Int(rows.Values[0][0])
	if err := s.bind(ctx, accountID); err != nil {
		return "", AttachmentInfo{}, 0, err
	}
	path, info, err := s.GetAttachment(ctx, id)
	return path, info, accountID, err
}

// AttachmentText reads an attachment's text (PDF, Word, Excel, PowerPoint,
// CSV, HTML, plain text) from character offset on, for a program over the
// Local API. No OCR and no archives. It gives no path, and changes nothing but
// the attachment cache, where a download goes.
func (s *Service) AttachmentText(ctx context.Context, attachmentID int64, offset int) (AttachmentPage, error) {
	ctx, cancel := context.WithTimeout(ctx, attachmentTimeout)
	defer cancel()
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return AttachmentPage{}, err
	}
	defer end()
	path, info, _, err := s.programAttachment(ctx, attachmentID)
	if err != nil {
		return AttachmentPage{}, err
	}
	res, err := extractAttachment(ctx, programText, path, info, markitdown.DefaultMaxOut)
	switch {
	case errors.Is(err, markitdown.ErrUnsupported):
		return AttachmentPage{}, ErrAttachmentNoText
	case errors.Is(err, markitdown.ErrTooLarge):
		return AttachmentPage{}, ErrTooLarge
	case errors.Is(err, markitdown.ErrCorrupt):
		return AttachmentPage{}, ErrAttachmentCorrupt
	case err != nil:
		return AttachmentPage{}, err
	}
	text := []rune(res.Text)
	start := min(max(offset, 0), len(text))
	next := min(start+attachmentPageRunes, len(text))
	p := AttachmentPage{Info: info, Text: string(text[start:next]), Partial: res.Partial}
	if next < len(text) {
		p.NextOffset = next
	}
	return p, nil
}

// AttachmentCopy is a file SaveAttachmentCopy wrote.
type AttachmentCopy struct {
	Info AttachmentInfo
	Path string
}

// attachmentCopies holds SaveAttachmentCopy's files: a directory per account,
// and in it one per copy, named by when it was made (Unix microseconds) and
// the attachment's ID.
func (s *Service) attachmentCopies() string { return filepath.Join(s.dataDir, "mcp-files") }

func (s *Service) accountCopies(accountID int64) string {
	return filepath.Join(s.attachmentCopies(), strconv.FormatInt(accountID, 10))
}

// SaveAttachmentCopy writes a copy of an attachment for a program over the
// Local API to work with, and returns its path. The caller chooses neither
// folder nor name: the file goes into Godwit's own folder under a safe name,
// readable by the user only (on Windows as the user's profile is), marked as
// from the internet. It is removed after attachmentCopyAge, with its account,
// with the account's attachment cache, and when newer copies need its place
// (attachmentCopyBytes). Each call makes a new copy and leaves the earlier
// ones, which the program may be working on. A known kind of program, script or
// installer, by name or content (runnable), is refused. Each copy is in the
// audit log.
func (s *Service) SaveAttachmentCopy(ctx context.Context, attachmentID int64) (AttachmentCopy, error) {
	ctx, cancel := context.WithTimeout(ctx, attachmentTimeout)
	defer cancel()
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return AttachmentCopy{}, err
	}
	defer end()
	src, info, accountID, err := s.programAttachment(ctx, attachmentID)
	if err != nil {
		return AttachmentCopy{}, err
	}
	s.copiesMu.Lock() // before the file is read: calls at once hold one in memory, not one each
	defer s.copiesMu.Unlock()
	data, err := os.ReadFile(src)
	if err != nil {
		return AttachmentCopy{}, err
	}
	name := copyName(info.Name())
	// The name it gets too: a cut can end a harmless one in ".bat".
	if runnable(info.Name(), data) || runnable(name, data) {
		return AttachmentCopy{}, ErrAttachmentBlocked
	}
	parent, err := filepath.Abs(s.accountCopies(accountID))
	if err != nil {
		return AttachmentCopy{}, err
	}
	if err := s.auditAPI(ctx, "SaveAttachmentCopy", attachmentID); err != nil {
		return AttachmentCopy{}, err
	}
	now := time.Now()
	s.sweepAttachmentCopies(now.Add(-attachmentCopyAge), attachmentCopyBytes-int64(len(data)))
	for _, p := range []string{filepath.Dir(parent), parent} {
		if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return AttachmentCopy{}, err
		}
		if !isFolder(p) { // a link left there would pick the folder
			return AttachmentCopy{}, fmt.Errorf("%s is not a folder", p)
		}
	}
	var dir string
	for made := now.UnixMicro(); ; made++ { // one already there is another copy's (Windows' clock stands still for ms) or a link
		dir = filepath.Join(parent, fmt.Sprintf("%d-%d", made, attachmentID))
		if err = os.Mkdir(dir, 0o700); !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return AttachmentCopy{}, err
	}
	path := filepath.Join(dir, name)
	if err := store.WriteFileAtomic(path, data); err != nil {
		return AttachmentCopy{}, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return AttachmentCopy{}, err
	}
	_ = markFromInternet(path) // best effort, as app.copyFile: a volume without the mark still gets the file
	return AttachmentCopy{Info: info, Path: path}, nil
}

// copyName is name as SaveAttachmentCopy writes it: at most 170 bytes, all of
// them letters, digits or ._-, because the program may put the path in a shell
// command, where the sender's quotes, $ or ; would run. It ends in no dot:
// Windows drops one, and "a.bat." would be a script.
func copyName(name string) string {
	ext := filepath.Ext(name)
	if len(ext) > 20 {
		ext = ""
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || strings.ContainsRune("._-", r) {
			return r
		}
		return '_'
	}, capBytes(strings.TrimSuffix(name, ext), 150)+ext)
	return cmp.Or(strings.TrimRight(name, "."), "attachment")
}

// copyDir is a copy's directory.
type copyDir struct {
	path string
	made int64 // Unix microseconds
}

// copyDirs are the directories of the account's copies. Whatever else is in
// its folder, by its name (copyDirName) or as a link, is not Godwit's. A copy's
// time is the one in the name: a program can change the file's.
func (s *Service) copyDirs(accountID int64) []copyDir {
	if !isFolder(s.attachmentCopies()) || !isFolder(s.accountCopies(accountID)) { // none yet, or a link
		return nil
	}
	dirs, _ := os.ReadDir(s.accountCopies(accountID))
	var out []copyDir
	for _, d := range dirs {
		if m := copyDirName.FindStringSubmatch(d.Name()); m != nil && d.IsDir() {
			made, _ := strconv.ParseInt(m[1], 10, 64) // 16 digits
			out = append(out, copyDir{filepath.Join(s.accountCopies(accountID), d.Name()), made})
		}
	}
	return out
}

// sweepAttachmentCopies removes the copies made before t, then the oldest of
// the rest until they take at most limit bytes. s.copiesMu is held.
func (s *Service) sweepAttachmentCopies(t time.Time, limit int64) {
	remove := func(dir string) {
		if err := removeCopy(dir); err != nil {
			slog.Warn("attachment copy not removed", "err", err)
		}
	}
	var kept []copyDir
	size := map[string]int64{}
	var total int64
	accounts, _ := os.ReadDir(s.attachmentCopies())
	for _, a := range accounts {
		id, err := strconv.ParseInt(a.Name(), 10, 64)
		if err != nil {
			continue
		}
		for _, c := range s.copyDirs(id) {
			if c.made < t.UnixMicro() {
				remove(c.path)
				continue
			}
			size[c.path] = filesUnder(c.path)
			total += size[c.path]
			kept = append(kept, c)
		}
	}
	slices.SortFunc(kept, func(a, b copyDir) int { return cmp.Compare(a.made, b.made) })
	for _, c := range kept {
		if total <= limit {
			return
		}
		remove(c.path)
		total -= size[c.path]
	}
}

// copyDirName is the name of a copy's directory: its time, 16 digits until the
// year 2286, and the attachment's ID.
var copyDirName = regexp.MustCompile(`^(\d{16})-\d+$`)

// isFolder reports whether path is a folder itself, not a link to one.
func isFolder(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir()
}

// filesUnder is the bytes of the files under dir that can be seen: a program
// may have left a folder there that cannot be read.
func filesUnder(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// removeCopy removes a copy's directory with what a program put beside the
// copy, such as an unpacked archive's read-only folders.
func removeCopy(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return store.RemoveAll(dir)
}

// removeAccountCopies removes the account's copies, and its folder if nothing
// else is in it.
func (s *Service) removeAccountCopies(accountID int64) error {
	s.copiesMu.Lock()
	defer s.copiesMu.Unlock()
	var errs []error
	for _, c := range s.copyDirs(accountID) {
		errs = append(errs, removeCopy(c.path))
	}
	if isFolder(s.attachmentCopies()) {
		_ = os.Remove(s.accountCopies(accountID)) // fails when something is
	}
	return errors.Join(errs...)
}

// runnableExts are the names of files that a double click, a shell or an
// interpreter runs, installs or mounts, or that point at one elsewhere: the
// known ones, for no list has them all. Macro
// documents (.docm, .xlsm) are not: Office holds back the macros of a file
// marked as from the internet.
var runnableExts = strings.Fields(`.action .ade .adp .afploc .ahk .air .apk .app .appcontent-ms .appimage .appinstaller .applescript
	.application .appref-ms .appx .appxbundle .au3 .bash .bat .cab .chm .cjs .cmd .com .command .cpl .crx .csh .deb .desktop .diagcab
	.dll .dmg .dylib .exe .fileloc .fish .flatpak .flatpakref .ftploc .gadget .gem .hlp .hta .img .inetloc .inf .ins .ipa .iqy .iso .isp
	.jar .jnlp .job .js .jse .jsx .ksh .library-ms .lnk .lua .mde .mjs .mobileconfig .mpkg .msc .msh .msi .msix .msixbundle .msp .mst
	.msu .nupkg .ocx .osax .oxt .pex .phar .php .pif .pkg .pl .ppa .ppam .ppkg .prefpane .ps1 .ps1xml .psc1 .psd1 .psm1 .py .pyc .pyo
	.pyw .pyz .pyzw .rb .rbw .rdp .reg .rpm .run .scf .scpt .scptd .scr .sct .search-ms .searchconnector-ms .settingcontent-ms .sh .shar
	.shb .shs .snap .so .sparsebundle .sparseimage .tcl .tcsh .terminal .theme .themepack .toast .tool .url .vb .vbe .vbs .vhd .vhdx
	.vncloc .vsix .vsto .webloc .website .whl .wll .workflow .ws .wsb .wsc .wsf .wsh .xbap .xla .xlam .xll .xpi .zsh`)

// runnableMagic is how a program's or script's content begins, whatever its
// name; a Windows program is isPE.
var runnableMagic = []string{"#!", "\x7fELF", "\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe",
	"\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf", "\xbe\xba\xfe\xca", "\xbf\xba\xfe\xca", "xar!"}

func runnable(name string, data []byte) bool {
	return slices.Contains(runnableExts, strings.ToLower(filepath.Ext(name))) || isPE(data) ||
		slices.ContainsFunc(runnableMagic, func(m string) bool { return bytes.HasPrefix(data, []byte(m)) })
}

// isPE reports whether data is a Windows program: "MZ" alone also begins text.
func isPE(data []byte) bool {
	if len(data) < 64 || !bytes.HasPrefix(data, []byte("MZ")) {
		return false
	}
	at := int64(binary.LittleEndian.Uint32(data[60:]))
	return at < int64(len(data)) && bytes.HasPrefix(data[at:], []byte("PE\x00\x00"))
}
