// Package skills loads SKILL.md directories (Agent Skills standard). It never
// executes scripts/ and only reads references/ and assets/.
package skills

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
)

//go:embed builtin
var builtinFS embed.FS

// MaxFileBytes is the largest file ReadFile returns.
const MaxFileBytes = 256 << 10

type Skill struct {
	Name, Description, Body string
	DisplayName, Icon       string
	On                      []string
	Output, Model           string
	Tier                    string // godwit-model-tier; only "small" is kept
	Builtin                 bool
	External                bool   // loaded with LoadLinkedDir: an agent gateway put it there
	Version                 string // first 16 hex digits of SHA-256 of SKILL.md
	FS                      fs.FS  // the skill directory (built-ins)
	dir                     string // real directory (user skills); read through a fresh os.Root per call
}

var (
	nameRE  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	onSet   = []string{"message", "thread", "selection", "draft"}
	outSet  = []string{"panel", "replace-body", "replace-draft", "wit"}
	iconSet = []string{"sparkles", "file-text", "mail", "list", "list-ordered", "check", "time", "languages", "search", "shield", "tag", "code", "pen-line", "quote"}
	errRead = errors.New("skill file not readable")
)

// ValidName reports whether name is a valid skill (or plugin) name: lowercase
// letters, digits and single hyphens between them.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// Label 优先保留显式显示名称，否则把稳定标识转为首字母大写的词组。
func Label(name, displayName string) string {
	displayName = NormalizeDisplayName(displayName)
	if displayName != "" {
		return displayName
	}
	words := strings.Split(name, "-")
	for i, word := range words {
		if len(word) > 0 && word[0] >= 'a' && word[0] <= 'z' {
			words[i] = string(word[0]-'a'+'A') + word[1:]
		}
	}
	return strings.Join(words, " ")
}

// NormalizeDisplayName 让手写文件、创建审批和各界面使用同一个单行展示值。
func NormalizeDisplayName(name string) string { return strings.Join(strings.Fields(name), " ") }

// IconNames 返回 Skill 可选择的内置图标。
func IconNames() []string { return slices.Clone(iconSet) }

func ValidIcon(icon string) bool { return slices.Contains(iconSet, icon) }

// IconOrDefault keeps hand-written skills usable when an icon is unknown.
func IconOrDefault(icon string) string {
	if ValidIcon(icon) {
		return icon
	}
	return "sparkles"
}

// Parse reads SKILL.md from fsys, the skill directory named name. The warnings
// are non-fatal (a scripts/ directory, which is never run).
func Parse(name string, fsys fs.FS) (Skill, []string, error) {
	if !ValidName(name) {
		return Skill{}, nil, fmt.Errorf("skill name %q: lowercase letters, digits and hyphens only", name)
	}
	raw, err := fs.ReadFile(fsys, "SKILL.md")
	if err != nil {
		return Skill{}, nil, fmt.Errorf("skill %s: %w", name, err)
	}
	s, err := ParseContent(name, raw)
	if err != nil {
		return Skill{}, nil, err
	}
	s.FS = fsys
	var warns []string
	if st, err := fs.Stat(fsys, "scripts"); err == nil && st.IsDir() {
		warns = append(warns, "scripts/ is ignored: Godwit never runs skill scripts")
	}
	return s, warns, nil
}

// ParseContent 在保存前按加载时的同一规则校验 SKILL.md。
func ParseContent(name string, raw []byte) (Skill, error) {
	if !ValidName(name) {
		return Skill{}, fmt.Errorf("skill name %q: lowercase letters, digits and hyphens only", name)
	}
	front, body, ok := bytes.Cut(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), []byte("\n---"))
	if !ok || !bytes.HasPrefix(front, []byte("---")) {
		return Skill{}, fmt.Errorf("skill %s: SKILL.md needs --- front matter", name)
	}
	var fm struct {
		Name, Description string
		Metadata          map[string]string
	}
	if err := yaml.Unmarshal(bytes.TrimPrefix(front, []byte("---")), &fm); err != nil {
		return Skill{}, fmt.Errorf("skill %s: front matter: %w", name, err)
	}
	if fm.Name != name {
		return Skill{}, fmt.Errorf("skill %s: name %q must match its directory", name, fm.Name)
	}
	if strings.TrimSpace(fm.Description) == "" {
		return Skill{}, fmt.Errorf("skill %s: description is required", name)
	}
	_, rest, _ := strings.Cut(string(body), "\n") // after the closing --- line
	sum := sha256.Sum256(raw)
	s := Skill{
		Name: name, Description: strings.TrimSpace(fm.Description), Body: strings.TrimSpace(rest),
		DisplayName: NormalizeDisplayName(fm.Metadata["godwit-display-name"]), Icon: IconOrDefault(fm.Metadata["godwit-icon"]),
		Output: fm.Metadata["godwit-action-output"], Model: fm.Metadata["godwit-model"],
		Version: hex.EncodeToString(sum[:])[:16],
	}
	if fm.Metadata["godwit-model-tier"] == "small" {
		s.Tier = "small"
	}
	if on := fm.Metadata["godwit-action-on"]; on != "" {
		for _, v := range strings.Split(on, ",") {
			v = strings.TrimSpace(v)
			if !slices.Contains(onSet, v) {
				return Skill{}, fmt.Errorf("skill %s: godwit-action-on %q is not one of %v", name, v, onSet)
			}
			s.On = append(s.On, v)
		}
	}
	if s.Output != "" && !slices.Contains(outSet, s.Output) {
		return Skill{}, fmt.Errorf("skill %s: godwit-action-output %q is not one of %v", name, s.Output, outSet)
	}
	if (len(s.On) == 0) != (s.Output == "") {
		return Skill{}, fmt.Errorf("skill %s: godwit-action-on and godwit-action-output go together", name)
	}
	if s.Output == "wit" {
		if !slices.Equal(s.On, []string{"message"}) {
			return Skill{}, fmt.Errorf("skill %s: wit output requires godwit-action-on: message", name)
		}
		if s.Model != "" || fm.Metadata["godwit-model-tier"] != "" {
			return Skill{}, fmt.Errorf("skill %s: wit output uses the conversation's model; remove godwit-model and godwit-model-tier", name)
		}
	}
	return s, nil
}

// ReadFile returns a file under references/ or assets/ of the skill directory.
// For user skills every path component must be a real directory or file inside
// the skill: symlinks are refused, so links cannot reach scripts/ or other skills.
func (s Skill) ReadFile(p string) ([]byte, error) {
	if strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || slices.Contains(strings.Split(p, "/"), "..") {
		return nil, fmt.Errorf("%w: %q", errRead, p)
	}
	p = path.Clean(p)
	if !strings.HasPrefix(p, "references/") && !strings.HasPrefix(p, "assets/") {
		return nil, fmt.Errorf("%w: only references/ and assets/ can be read", errRead)
	}
	fsys := s.FS
	if s.dir != "" {
		root, err := os.OpenRoot(s.dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		for i := 0; i < len(p); i++ {
			if i == len(p)-1 || p[i+1] == '/' {
				st, err := root.Lstat(p[:i+1])
				if err != nil {
					return nil, err
				}
				if st.Mode()&fs.ModeSymlink != 0 {
					return nil, fmt.Errorf("%w: %q contains a symlink", errRead, p)
				}
			}
		}
		fsys = root.FS()
	}
	f, err := fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", errRead, p)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileBytes {
		return nil, fmt.Errorf("%w: %q exceeds %d bytes", errRead, p, MaxFileBytes)
	}
	return b, nil
}

// References lists the regular files under references/, as paths ReadFile
// takes. Symlinks are left out (ReadFile refuses them).
func (s Skill) References() ([]string, error) {
	fsys := s.FS
	if s.dir != "" {
		root, err := os.OpenRoot(s.dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		fsys = root.FS()
	}
	var out []string
	err := fs.WalkDir(fsys, "references", func(p string, d fs.DirEntry, err error) error {
		switch {
		case p == "references" && errors.Is(err, fs.ErrNotExist):
			return fs.SkipAll
		case err != nil:
			return err
		case d.Type().IsRegular():
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// Load parses every directory of root as a skill. Directories that fail are
// returned in failed, keyed by name.
func Load(root fs.FS, builtin bool) (ok []Skill, failed map[string]error) {
	failed = map[string]error{}
	ents, _ := fs.ReadDir(root, ".")
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		sub, err := fs.Sub(root, e.Name())
		if err == nil {
			var s Skill
			if s, _, err = Parse(e.Name(), sub); err == nil {
				s.Builtin = builtin
				ok = append(ok, s)
				continue
			}
		}
		failed[e.Name()] = err
	}
	return ok, failed
}

// LoadDir loads the user skills in dir. A missing dir means none; any other
// error reading it is returned. Per-skill failures go in failed.
func LoadDir(dir string) (ok []Skill, failed map[string]error, err error) {
	return loadDir(dir, false)
}

// LoadLinkedDir is LoadDir for a directory an agent gateway fills (ADR 0041),
// which may link each skill's folder from its own library: a top-level
// symlink to a directory is loaded from where it points. Links inside a skill
// stay unreadable, as in LoadDir.
func LoadLinkedDir(dir string) (ok []Skill, failed map[string]error, err error) {
	return loadDir(dir, true)
}

func loadDir(dir string, links bool) (ok []Skill, failed map[string]error, err error) {
	failed = map[string]error{}
	// Stat first: Windows reports reading a file as a directory as a missing
	// path, which must not pass for "no skills installed".
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, failed, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !fi.IsDir() {
		return nil, nil, fmt.Errorf("skills: %s is not a directory", dir)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range ents {
		sd := filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		if links && e.Type()&fs.ModeSymlink != 0 {
			st, err := os.Stat(sd)
			isDir = err == nil && st.IsDir()
		}
		if !isDir || strings.HasPrefix(e.Name(), ".") { // 不加载符号链接及未发布的暂存目录。
			continue
		}
		root, err := os.OpenRoot(sd)
		if err != nil {
			failed[e.Name()] = err
			continue
		}
		sk, _, err := Parse(e.Name(), root.FS())
		root.Close()
		if err != nil {
			failed[e.Name()] = err
			continue
		}
		sk.FS, sk.dir, sk.External = nil, sd, links
		ok = append(ok, sk)
	}
	return ok, failed, nil
}

// Builtins returns the skills compiled into the binary.
func Builtins() []Skill {
	root, _ := fs.Sub(builtinFS, "builtin")
	ok, _ := Load(root, true)
	return ok
}

// Prompts are the files of a user skill that a model may read: SKILL.md as it
// is stored and what is under references/, by path. Its scripts and assets
// stay out.
func (s Skill) Prompts() (map[string][]byte, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile("SKILL.md")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{"SKILL.md": raw}
	refs, err := s.References()
	if err != nil {
		return nil, err
	}
	for _, p := range refs {
		if out[p], err = s.ReadFile(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PromptPath reports whether p is a path Prompts gives.
func PromptPath(p string) bool {
	return p == "SKILL.md" || strings.HasPrefix(p, "references/") && path.Clean(p) == p && fs.ValidPath(p)
}
