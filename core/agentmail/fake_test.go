package agentmail

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
)

// The tests run this test binary in place of ssh and of the msgvault CLI
// (SSHCommand, MsgvaultCommand): with fakeEnv set, TestMain plays the next
// scripted fakeOutcome and records how it was called.
const fakeEnv = "GODWIT_AGENTMAIL_FAKE"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeEnv); dir != "" {
		os.Exit(runFake(dir))
	}
	os.Exit(m.Run())
}

type fakeOutcome struct {
	Answer  string // one JSON line answered to the first request
	ServeDB string // answer every request from this database, as msgvault-tool sqlite-ro
	Stdout  string // written to --output when given, else to standard output
	Stderr  string
	Code    int
}

type fakeCall struct {
	Args  []string
	Env   map[string]string
	Stdin string
}

// fake scripts the next runs of ssh and msgvault; the function it returns
// lists the runs so far.
func fake(t *testing.T, outcomes ...fakeOutcome) func() []fakeCall {
	t.Helper()
	dir := t.TempDir()
	b, _ := json.Marshal(outcomes)
	if err := os.WriteFile(filepath.Join(dir, "outcomes.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	ssh, mv, delay := SSHCommand, MsgvaultCommand, AuthRetryDelay
	SSHCommand, MsgvaultCommand, AuthRetryDelay = os.Args[0], os.Args[0], 0
	t.Setenv(fakeEnv, dir)
	t.Cleanup(func() { SSHCommand, MsgvaultCommand, AuthRetryDelay = ssh, mv, delay })
	return func() []fakeCall {
		var calls []fakeCall
		for n := 0; ; n++ {
			b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("call-%d.json", n)))
			if err != nil {
				return calls
			}
			var c fakeCall
			json.Unmarshal(b, &c)
			calls = append(calls, c)
		}
	}
}

func runFake(dir string) int {
	var outcomes []fakeOutcome
	b, _ := os.ReadFile(filepath.Join(dir, "outcomes.json"))
	json.Unmarshal(b, &outcomes)
	n := 0
	for ; ; n++ {
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("call-%d.json", n)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			break
		}
	}
	o := outcomes[min(n, len(outcomes)-1)]
	call := fakeCall{Args: os.Args[1:], Env: map[string]string{}}
	for _, k := range []string{"SSH_AUTOMATION", "PERSONAL_NO_TS_GUARD"} {
		call.Env[k] = os.Getenv(k)
	}
	record := func() {
		b, _ := json.Marshal(call)
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("call-%d.json", n)), b, 0o600)
	}
	in := bufio.NewReader(os.Stdin)
	switch {
	case o.ServeDB != "":
		defer record()
		return serveDB(o.ServeDB, in, &call)
	case o.Answer != "":
		line, _ := in.ReadString('\n')
		call.Stdin = line
		record()
		fmt.Println(o.Answer)
		io.Copy(io.Discard, in)
		return 0
	}
	record()
	if i := slices.Index(call.Args, "--output"); i >= 0 && i+1 < len(call.Args) {
		os.WriteFile(call.Args[i+1], []byte(o.Stdout), 0o600)
	} else {
		os.Stdout.WriteString(o.Stdout)
	}
	os.Stderr.WriteString(o.Stderr)
	return o.Code
}

// serveDB is msgvault-tool sqlite-ro over the fixture database at path.
func serveDB(path string, in *bufio.Reader, call *fakeCall) int {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: true, BusyTimeout: time.Second})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer db.Close()
	enc := json.NewEncoder(os.Stdout)
	for {
		line, err := in.ReadString('\n')
		if line == "" && err != nil {
			return 0
		}
		call.Stdin += line
		var req struct {
			SQL    string `json:"sql"`
			Params []any  `json:"params"`
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			enc.Encode(map[string]string{"error": err.Error()})
			continue
		}
		for i, p := range req.Params {
			if n, ok := p.(json.Number); ok {
				if v, err := n.Int64(); err == nil {
					req.Params[i] = v
				}
			}
		}
		rows, err := db.Query(ctx, req.SQL, req.Params...)
		if err != nil {
			enc.Encode(map[string]string{"error": err.Error()})
			continue
		}
		out := [][]any{}
		for _, r := range rows.Values {
			for i, v := range r {
				if b, ok := v.([]byte); ok {
					r[i] = map[string]string{"b64": base64.StdEncoding.EncodeToString(b)}
				}
			}
			out = append(out, r)
		}
		enc.Encode(map[string]any{"rows": out})
	}
}
