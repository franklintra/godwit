package agentmail

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// A remote archive is read over ssh as mail-send-mcp read it (its
// msgvault.py), because the same jobs share the same host:
//
//   - Every call goes through one ControlMaster (ControlPath
//     ~/.ssh/cm-godwit-msgvault-%C, kept 10 minutes), so a burst of tool
//     calls logs in once.
//   - SSH_AUTOMATION=1 picks the user's key that needs no Touch ID, so a
//     tool call never waits on a prompt; PERSONAL_NO_TS_GUARD=1 skips a
//     tailnet check that can hang when Godwit runs in the background.
//   - A refused login (exit 255 with "Permission denied" or "communication
//     with agent failed") is retried once, 3 s later, and never more: each
//     failed login makes sshd's PerSourcePenalties refuse the whole computer
//     for a while, and a signing agent run in the background sometimes
//     fails once.
//   - ssh's standard error goes to a file, not a pipe: a ControlPersist
//     master forks off holding it, so a pipe would never reach its end.
var (
	// SSHCommand is the ssh client (a variable for tests).
	SSHCommand = "ssh"
	// AuthRetryDelay is the wait before the one retry of a refused login.
	AuthRetryDelay = 3 * time.Second

	sshOptions = []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=20",
		"-o", "LogLevel=ERROR",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=~/.ssh/cm-godwit-msgvault-%C",
		"-o", "ControlPersist=10m",
		"-o", "ServerAliveInterval=30",
	}
	authFailure = regexp.MustCompile(`(?i)permission denied|communication with agent failed`)
	hostRE      = regexp.MustCompile(`^[A-Za-z0-9_.@:\[\]%-]+$`)
)

// DefaultHost is the ssh host the settings start with: this fork's VPS,
// where msgvault runs, as in mail-send-mcp.
const DefaultHost = "personal"

// ValidHost reports whether host can be an ssh destination as Godwit runs
// ssh: no option (a leading "-"), no space and no shell syntax.
func ValidHost(host string) bool {
	return host != "" && !strings.HasPrefix(host, "-") && hostRE.MatchString(host)
}

func sshArgs(host, remote string) []string {
	return append(append(append([]string{}, sshOptions...), host), remote)
}

func sshEnv() []string {
	return append(os.Environ(), "SSH_AUTOMATION=1", "PERSONAL_NO_TS_GUARD=1")
}

func isAuthFailure(code int, stderr string) bool {
	return code == 255 && authFailure.MatchString(stderr)
}

// remote is one ssh session to `msgvault-tool sqlite-ro`: a JSON request
// per line ({"sql", "params"}), a JSON answer per line ({"rows"} or
// {"error"}), a BLOB as {"b64": …}.
type remote struct {
	ctx               context.Context
	host              string
	cmd               *exec.Cmd
	in                io.WriteCloser
	out               *bufio.Reader
	errf              *os.File
	retried, answered bool
}

func dialRemote(ctx context.Context, host string) (*remote, error) {
	if !ValidHost(host) {
		return nil, fmt.Errorf("msgvault ssh host %q is not a valid host name", host)
	}
	r := &remote{ctx: ctx, host: host}
	return r, r.start()
}

func (r *remote) start() error {
	errf, err := os.CreateTemp("", "godwit-msgvault-ssh-*")
	if err != nil {
		return err
	}
	os.Remove(errf.Name()) // the open file stays readable
	cmd := exec.CommandContext(r.ctx, SSHCommand, sshArgs(r.host, "msgvault-tool sqlite-ro")...)
	cmd.Env, cmd.Stderr = sshEnv(), errf
	in, err := cmd.StdinPipe()
	if err != nil {
		errf.Close()
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		errf.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		errf.Close()
		return fmt.Errorf("could not start ssh to msgvault on %s: %w", r.host, err)
	}
	r.cmd, r.in, r.out, r.errf = cmd, in, bufio.NewReaderSize(out, 64<<10), errf
	return nil
}

func (r *remote) ask(req []byte) string {
	if _, err := r.in.Write(req); err != nil {
		return ""
	}
	line, err := r.out.ReadString('\n')
	if err != nil && !strings.HasSuffix(line, "\n") {
		return ""
	}
	return line
}

// wait is ssh's exit code once it ends, or -1 if it has not within d.
func (r *remote) wait(d time.Duration) int {
	done := make(chan struct{})
	go func() { r.cmd.Wait(); close(done) }()
	select {
	case <-done:
		return r.cmd.ProcessState.ExitCode()
	case <-time.After(d):
		r.cmd.Process.Kill()
		<-done
		return -1
	}
}

func (r *remote) stderr() string {
	if _, err := r.errf.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(r.errf, 16<<10))
	return string(b)
}

func (r *remote) query(ctx context.Context, sql string, args ...any) ([][]any, error) {
	if args == nil {
		args = []any{}
	}
	req, err := json.Marshal(map[string]any{"sql": sql, "params": args})
	if err != nil {
		return nil, err
	}
	req = append(req, '\n')
	line := r.ask(req)
	if line == "" && !r.answered && !r.retried {
		// A login refused before any answer: once, 3 s later, never more.
		if isAuthFailure(r.wait(10*time.Second), r.stderr()) {
			r.retried = true
			r.close()
			select {
			case <-time.After(AuthRetryDelay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if err := r.start(); err != nil {
				return nil, err
			}
			line = r.ask(req)
		}
	}
	if line == "" {
		return nil, fmt.Errorf("msgvault on %s is unreachable over ssh", r.host)
	}
	r.answered = true
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var resp struct {
		Rows  [][]any `json:"rows"`
		Error *string `json:"error"`
	}
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("msgvault on %s answered something that is not JSON", r.host)
	}
	if resp.Error != nil {
		return nil, errors.New("msgvault: " + *resp.Error)
	}
	for _, row := range resp.Rows {
		for i, v := range row {
			if m, ok := v.(map[string]any); ok && len(m) == 1 {
				if s, ok := m["b64"].(string); ok {
					b, err := base64.StdEncoding.DecodeString(s)
					if err != nil {
						return nil, fmt.Errorf("msgvault on %s sent a BLOB that is not base64", r.host)
					}
					row[i] = b
				}
			}
		}
	}
	return resp.Rows, nil
}

func (r *remote) close() {
	if r.cmd == nil {
		return
	}
	r.in.Close()
	if r.cmd.ProcessState == nil {
		r.wait(10 * time.Second)
	}
	r.errf.Close()
	r.cmd = nil
}

// exportRemote streams the attachment with content hash into the file dst
// over the shared ControlMaster, retrying once, 3 s later, a refused login;
// detail is the failure's error output when the export itself failed.
func (a Archive) exportRemote(ctx context.Context, hash, dst string) (detail string, err error) {
	if !ValidHost(a.Host) {
		return "", fmt.Errorf("msgvault ssh host %q is not a valid host name", a.Host)
	}
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	cmdline := "msgvault-cli export-attachment " + shellQuote(hash) + " -o -"
	for attempt := 1; ; attempt++ {
		code, stderr, err := runSSH(ctx, a.Host, cmdline, out)
		if err != nil {
			return "", err
		}
		if attempt == 1 && isAuthFailure(code, stderr) {
			if err := out.Truncate(0); err != nil {
				return "", err
			}
			if _, err := out.Seek(0, io.SeekStart); err != nil {
				return "", err
			}
			select {
			case <-time.After(AuthRetryDelay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			continue
		}
		if code != 0 {
			return cmpOr(strings.TrimSpace(stderr), fmt.Sprintf("ssh exited with status %d", code)), nil
		}
		return "", nil
	}
}

// runSSH runs remote on host with its output into out; err is set only
// when ssh could not run at all.
func runSSH(ctx context.Context, host, remote string, out io.Writer) (code int, stderr string, err error) {
	errf, err := os.CreateTemp("", "godwit-msgvault-ssh-*")
	if err != nil {
		return 0, "", err
	}
	os.Remove(errf.Name())
	defer errf.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, SSHCommand, sshArgs(host, remote)...)
	cmd.Env, cmd.Stdout, cmd.Stderr = sshEnv(), out, errf
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 0, "", err
		}
	}
	errf.Seek(0, io.SeekStart)
	b, _ := io.ReadAll(io.LimitReader(errf, 16<<10))
	return cmd.ProcessState.ExitCode(), string(b), nil
}

// shellQuote quotes s as one word for the remote shell.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
