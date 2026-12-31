package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/godwit-email/godwit/core/store"
	markitdown "github.com/godwit-email/markitdown-go"
	_ "github.com/godwit-email/markitdown-go/csv"
	_ "github.com/godwit-email/markitdown-go/docx"
	_ "github.com/godwit-email/markitdown-go/html"
	_ "github.com/godwit-email/markitdown-go/pdf"
	_ "github.com/godwit-email/markitdown-go/pptx"
	_ "github.com/godwit-email/markitdown-go/text"
	_ "github.com/godwit-email/markitdown-go/xls"
	_ "github.com/godwit-email/markitdown-go/xlsx"
)

// An attachment's text is extracted in a process of its own. The file is a
// stranger's, and how deep its parser recurses, how long it loops and how much
// it allocates is up to the file: a stack overflow or running out of memory
// ends a Go process whatever it recovers, and a goroutine cannot be stopped.
// That process may die; the one that receives the mail must not.

// textProcessArg is the command line of that process: this executable with it alone.
const textProcessArg = "attachment-text"

const (
	textStack    = 128 << 20 // bytes the process's parser may take of the stack
	textExitSize = 5         // its exit code past textMemory
)

// What one extraction may take; variables so tests can lower them.
var (
	textTimeout       = time.Minute
	textMemory  int64 = 1 << 30 // bytes the process may hold, in memory and in temporary files together
)

// textSlots bounds the extractions running at once. Wit's are its own: a
// program with a few files that never end cannot keep the user's Wit waiting.
type textSlots chan struct{}

var witText, programText = make(textSlots, 2), make(textSlots, 2)

// textRequest is the first line of the process's input; the file follows it.
type textRequest struct {
	ContentType, Filename string
	MaxOut                int
	Memory                int64  // textMemory
	Dir                   string // its temporary files'
}

type textReply struct {
	Result markitdown.Result
	Err    string // a key of textErrors, or ""
}

var textErrors = map[string]error{"unsupported": markitdown.ErrUnsupported, "too_large": markitdown.ErrTooLarge, "corrupt": markitdown.ErrCorrupt}

// init serves as that process when extractAttachment started this executable
// as one. Here and not in main, so that it holds for every executable with a
// Service in it: a test's would otherwise start all its tests again.
func init() {
	if len(os.Args) == 2 && os.Args[1] == textProcessArg {
		out := os.Stdout
		os.Stdout = os.Stderr // where a parser's prints go: they are not the answer
		os.Exit(serveAttachmentText(os.Stdin, out))
	}
}

// extractAttachment is the text of the attachment file at path, at most maxOut
// bytes. A file that crashes its parser, or keeps it past textTimeout, is
// ErrCorrupt; one that takes more than textMemory is ErrTooLarge.
func extractAttachment(ctx context.Context, slots textSlots, path string, info AttachmentInfo, maxOut int) (markitdown.Result, error) {
	exe, err := os.Executable()
	if err != nil {
		return markitdown.Result{}, err
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return markitdown.Result{}, ctx.Err()
	}
	data, err := os.ReadFile(path) // not left open for the process: Windows deletes no open file
	if err != nil {
		return markitdown.Result{}, err
	}
	dir, err := os.MkdirTemp("", "godwit-text-") // removed here: a process stopped halfway leaves its files
	if err != nil {
		return markitdown.Result{}, err
	}
	defer store.RemoveAll(dir)
	head, err := json.Marshal(textRequest{info.ContentType, info.Filename, maxOut, textMemory, dir})
	if err != nil {
		return markitdown.Result{}, err
	}
	run, cancel := context.WithTimeout(ctx, textTimeout)
	defer cancel()
	cmd := exec.CommandContext(run, exe, textProcessArg)
	cmd.Env = []string{"TMPDIR=" + dir, "TMP=" + dir, "TEMP=" + dir} // none of the user's
	cmd.Stdin = io.MultiReader(bytes.NewReader(append(head, '\n')), bytes.NewReader(data))
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return markitdown.Result{}, ctx.Err()
	}
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) || run.Err() != nil {
		slog.Warn("attachment text: the parser was stopped", "attachment", info.ID, "err", err)
		if exit != nil && exit.ExitCode() == textExitSize {
			return markitdown.Result{}, markitdown.ErrTooLarge
		}
		return markitdown.Result{}, markitdown.ErrCorrupt
	}
	if err != nil {
		return markitdown.Result{}, err
	}
	var r textReply
	if err := json.Unmarshal(out, &r); err != nil {
		return markitdown.Result{}, err
	}
	return r.Result, textErrors[r.Err]
}

// serveAttachmentText is the process: it answers the one request on in and
// returns its exit code. It ends itself past its limits.
func serveAttachmentText(in io.Reader, out io.Writer) int {
	runtime.GOMAXPROCS(2)
	debug.SetMaxStack(textStack)
	time.AfterFunc(textTimeout+10*time.Second, func() { os.Exit(1) }) // a Godwit that died did not stop it
	r := bufio.NewReader(in)
	head, err := r.ReadBytes('\n')
	if err != nil {
		return 1
	}
	var req textRequest
	if json.Unmarshal(head, &req) != nil {
		return 1
	}
	debug.SetMemoryLimit(req.Memory / 2)
	go func() {
		m := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
		for ; ; time.Sleep(10 * time.Millisecond) {
			if metrics.Read(m); int64(m[0].Value.Uint64()-m[1].Value.Uint64())+filesUnder(req.Dir) > req.Memory {
				os.Exit(textExitSize)
			}
		}
	}()
	data, err := io.ReadAll(r)
	if err != nil {
		return 1
	}
	var reply textReply
	reply.Result, err = attachmentText(data, req)
	if err != nil {
		reply = textReply{Err: "corrupt"}
		for k, e := range textErrors {
			if errors.Is(err, e) {
				reply.Err = k
			}
		}
	}
	if json.NewEncoder(out).Encode(reply) != nil {
		return 1
	}
	return 0
}

// attachmentText is data's text: by its type, else (senders mislabel files) by
// its name, else as plain text when it is that.
func attachmentText(data []byte, req textRequest) (markitdown.Result, error) {
	extract := func(mime string) (markitdown.Result, error) {
		return markitdown.Extract(context.Background(), markitdown.Request{R: bytes.NewReader(data), MIME: mime, Filename: req.Filename, MaxOut: req.MaxOut})
	}
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		return extract("application/pdf")
	}
	types := []string{req.ContentType, ""}
	zipOrOLE := bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0"))
	if zipOrOLE && strings.HasPrefix(strings.ToLower(req.ContentType), "text/") {
		types = types[1:]
	}
	var failed error
	for _, t := range types {
		res, err := extract(t)
		if err == nil {
			return res, nil
		}
		if failed == nil || errors.Is(failed, markitdown.ErrUnsupported) {
			failed = err
		}
	}
	if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
		return extract("text/plain")
	}
	return markitdown.Result{}, failed
}
