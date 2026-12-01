package core

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// LogFileMax is how large the log file grows before it rolls to LogFileName+".1",
// which replaces the one before: the two keep at most twice this.
const LogFileMax = 512 << 10

// LogFileName is the log file in a data directory's logs folder.
const LogFileName = "godwit.log"

// LogDir is where a data directory keeps its log file.
func LogDir(dataDir string) string { return filepath.Join(dataDir, "logs") }

// LogFile is the backend's log on disk, so a report made after the backend
// went away, or after a restart, still has what led up to it. It gets what
// the log handler wrote, credentials already redacted; addresses and hosts
// stay, as in the database beside it, and a report masks them (#951).
type LogFile struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

// OpenLogFile appends to dataDir's log file, creating it readable by the
// user alone.
func OpenLogFile(dataDir string) (*LogFile, error) {
	dir := LogDir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l := &LogFile{path: filepath.Join(dir, LogFileName)}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *LogFile) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

// Write appends p, rolling the file first when p would take it past
// LogFileMax. A failed roll keeps writing to the file it has.
func (l *LogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, os.ErrClosed
	}
	if l.size > 0 && l.size+int64(len(p)) > LogFileMax {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			l.f = nil
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// ReadLogTail is the last n lines of dataDir's log, the rolled file's lines
// first; "" when there is none.
func ReadLogTail(dataDir string, n int) string {
	var lines []string
	for _, name := range []string{LogFileName + ".1", LogFileName} {
		b, err := readTail(filepath.Join(LogDir(dataDir), name), LogFileMax)
		if err != nil || len(b) == 0 {
			continue
		}
		lines = append(lines, strings.Split(strings.TrimRight(string(b), "\n"), "\n")...)
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
	}
	return strings.Join(lines, "\n")
}

// readTail is at most limit bytes from the end of path, from a line's start.
func readTail(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	from := max(st.Size()-limit, 0)
	b, err := io.ReadAll(io.NewSectionReader(f, from, st.Size()-from))
	if err != nil {
		return nil, err
	}
	if from > 0 {
		if i := strings.IndexByte(string(b), '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, nil
}
