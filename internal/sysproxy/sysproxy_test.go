package sysproxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestBypassed(t *testing.T) {
	list := []string{"*.local", "169.254/16", "corp.example", ".internal.example", "<local>", "10.0.0.0/8", ""}
	for host, want := range map[string]bool{
		"printer.local":         true,
		"169.254.10.1":          true,
		"corp.example":          true,
		"mail.corp.example":     true,
		"a.internal.example":    true,
		"intranet":              true, // <local>: no dot
		"10.1.2.3":              true,
		"images.example":        false,
		"notcorp.example":       false,
		"8.8.8.8":               false,
		"internal.example":      false, // .suffix needs a label before it
		"CORP.EXAMPLE.":         true,
		"169.254.10.1.nip.io.x": false,
	} {
		if got := Bypassed(host, list); got != want {
			t.Errorf("Bypassed(%q) = %v", host, got)
		}
	}
}

func TestOnThisComputer(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost":         true,
		"localhost.":        true,
		"LOCALHOST.":        true,
		"foo.localhost":     true,
		"bridge.LocalHost.": true,
		"127.0.0.1":         true,
		"127.8.9.10":        true,
		"::1":               true,
		"::ffff:127.0.0.1":  true,
		"example.com":       false,
		"localhost.example": false,
		"notlocalhost":      false,
		"10.0.0.1":          false,
		"":                  false,
	} {
		if got := OnThisComputer(host); got != want {
			t.Errorf("OnThisComputer(%q) = %v", host, got)
		}
	}
}

func TestParseWindows(t *testing.T) {
	s := parseWindows("127.0.0.1:7890", "localhost;*.lan;<local>")
	if s.http.String() != "http://127.0.0.1:7890" || s.https != s.http || s.socks != nil || len(s.bypass) != 3 {
		t.Errorf("one for all: %+v", s)
	}
	s = parseWindows("http=proxy:80;https=proxy:443;socks=127.0.0.1:1080", "")
	if s.http.String() != "http://proxy:80" || s.https.String() != "http://proxy:443" || s.socks.String() != "socks5://127.0.0.1:1080" || s.bypass != nil {
		t.Errorf("per scheme: %+v", s)
	}
	if s := parseWindows("garbage", ""); s.http != nil {
		t.Errorf("no port: %+v", s)
	}
}

func TestForEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("NO_PROXY", "corp.example")
	u, _ := url.Parse("https://images.example/a.png")
	if p := For(u); p == nil || p.Host != "127.0.0.1:7890" {
		t.Errorf("HTTPS_PROXY: %v", p)
	}
	u, _ = url.Parse("https://cdn.corp.example/a.png")
	if p := For(u); p != nil {
		t.Errorf("NO_PROXY: %v", p)
	}
}

func TestDialKeepsDataAfterConnect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		http.ReadRequest(bufio.NewReader(c))
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n* OK ready\r\n") // the greeting in the same write
		c.Read(make([]byte, 1))                                    // hold the tunnel open until the client closes
	}()
	c, err := Dial(t.Context(), &url.URL{Scheme: "http", Host: ln.Addr().String()}, "imap.example:143")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "* OK ready\r\n" {
		t.Errorf("greeting: %q, %v", line, err)
	}
}

// connectServer answers one CONNECT on c with 200 and target's greeting,
// recording the request line's target in got.
func connectServer(c net.Conn, got chan<- string) {
	defer c.Close()
	req, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		got <- err.Error()
		return
	}
	got <- req.Method + " " + req.Host
	io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n* OK ready\r\n")
	c.Read(make([]byte, 1))
}

// An https:// proxy (HTTPS_PROXY=https://…) takes CONNECT over TLS.
func TestDialHTTPSProxy(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS() // only for its certificate
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	old := proxyRoots
	proxyRoots = pool
	defer func() { proxyRoots = old }()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", srv.TLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		connectServer(c, got)
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	// httptest's certificate names example.com and 127.0.0.1
	c, err := Dial(t.Context(), &url.URL{Scheme: "https", Host: net.JoinHostPort("127.0.0.1", port)}, "imap.example:993")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if g := <-got; g != "CONNECT imap.example:993" {
		t.Errorf("proxy got %q", g)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "* OK ready\r\n" {
		t.Errorf("greeting: %q, %v", line, err)
	}
}

// An https:// proxy whose certificate does not verify is not used.
func TestDialHTTPSProxyUntrusted(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	defer srv.Close()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srv.TLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	_, err = Dial(t.Context(), &url.URL{Scheme: "https", Host: ln.Addr().String()}, "imap.example:993")
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("err = %v, want ErrUnreachable", err)
	}
}

// socks5h:// (HTTPS_PROXY=socks5h://…) is SOCKS5 with the name left to the proxy.
func TestDialSOCKS5H(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		b := make([]byte, 262)
		io.ReadFull(c, b[:3]) // version, 1 method, no auth
		c.Write([]byte{5, 0}) // no auth
		io.ReadFull(c, b[:5]) // ver, CONNECT, rsv, ATYP, name length
		if b[3] != 3 {        // ATYP domain name
			got <- "address type " + string(rune('0'+b[3]))
			return
		}
		name := make([]byte, int(b[4])+2)
		io.ReadFull(c, name)
		got <- string(name[:len(name)-2])
		c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
		io.WriteString(c, "* OK ready\r\n")
		c.Read(make([]byte, 1))
	}()
	c, err := Dial(t.Context(), &url.URL{Scheme: "socks5h", Host: ln.Addr().String()}, "imap.example:993")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if g := <-got; g != "imap.example" {
		t.Errorf("proxy was asked for %q", g)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "* OK ready\r\n" {
		t.Errorf("greeting: %q, %v", line, err)
	}
}
