package main

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/oekit/logx"
)

func TestResolveListenAddr(t *testing.T) {
	cases := []struct {
		name       string
		addr       string
		hasToken   bool
		wantListen string
		wantErr    bool
	}{
		{"empty host defaults loopback", ":8080", false, "127.0.0.1:8080", false},
		{"empty addr rejected", "", false, "", true},
		{"missing port rejected", "foo", false, "", true},
		{"empty port rejected", "127.0.0.1:", false, "", true},
		{"explicit loopback ok", "127.0.0.1:9000", false, "127.0.0.1:9000", false},
		{"localhost ok", "localhost:9000", false, "localhost:9000", false},
		{"ipv6 loopback ok", "[::1]:9000", false, "[::1]:9000", false},
		{"wildcard no token rejected", "0.0.0.0:8080", false, "", true},
		{"wildcard with token ok", "0.0.0.0:8080", true, "0.0.0.0:8080", false},
		{"public ip no token rejected", "203.0.113.7:8080", false, "", true},
		{"public ip with token ok", "203.0.113.7:8080", true, "203.0.113.7:8080", false},
		{"hostname no token rejected", "gitea.internal:8080", false, "", true},
		{"hostname with token ok", "gitea.internal:8080", true, "gitea.internal:8080", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			listen, _, err := resolveListenAddr(c.addr, c.hasToken)
			if c.wantErr {
				if err == nil {
					t.Fatalf("resolveListenAddr(%q, %v) = %q, want error", c.addr, c.hasToken, listen)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveListenAddr(%q, %v): %v", c.addr, c.hasToken, err)
			}
			if listen != c.wantListen {
				t.Fatalf("resolveListenAddr(%q, %v) = %q, want %q", c.addr, c.hasToken, listen, c.wantListen)
			}
		})
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "localhost": true,
		"LOCALHOST.": true, "foo.localhost": true,
		"0.0.0.0": false, "192.168.1.1": false, "example.com": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Fatalf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// TestResolveHTTPBearer pins the token-source precedence: the flag wins when
// set, otherwise the named environment variable supplies the token — the
// path that keeps the secret out of argv.
func TestResolveHTTPBearer(t *testing.T) {
	t.Setenv("MCP_TEST_BEARER", "env-token")

	if got := resolveHTTPBearer("flag-token", "MCP_TEST_BEARER"); got != "flag-token" {
		t.Errorf("flag must win: got %q", got)
	}
	if got := resolveHTTPBearer("", "MCP_TEST_BEARER"); got != "env-token" {
		t.Errorf("env fallback: got %q, want env-token", got)
	}
	if got := resolveHTTPBearer("", ""); got != "" {
		t.Errorf("empty env name must yield empty token: got %q", got)
	}
}

// TestForceReadOnly pins the HTTP safety default: writes are opt-in on every
// HTTP listener (a loopback bind behind a reverse proxy is the documented
// remote topology), and an explicit --read-only=false wins.
func TestForceReadOnly(t *testing.T) {
	if !forceReadOnly(false) {
		t.Fatal("HTTP without an explicit --read-only flag must default to read-only")
	}
	if forceReadOnly(true) {
		t.Fatal("explicit --read-only/--read-only=false must win")
	}
}

// TestResolveHighRiskPolicy pins the high-risk gate: explicit allow/deny
// wins, an HTTP listener defaults to deny (agents can reach it), and stdio
// keeps the historical allow-by-default behavior.
func TestResolveHighRiskPolicy(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		explicit bool
		http     bool
		want     string
		wantErr  bool
	}{
		{"stdio default allow", "allow", false, false, "allow", false},
		{"stdio explicit deny", "deny", true, false, "deny", false},
		{"http default deny", "allow", false, true, "deny", false},
		{"http explicit allow", "allow", true, true, "allow", false},
		{"value normalized", " DENY ", false, false, "deny", false},
		{"invalid value", "sometimes", true, false, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := resolveHighRiskPolicy(c.value, c.explicit, c.http)
			if c.wantErr {
				if err == nil {
					t.Fatalf("resolveHighRiskPolicy(%q, %v, %v) = %q, want error", c.value, c.explicit, c.http, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveHighRiskPolicy(%q, %v, %v): %v", c.value, c.explicit, c.http, err)
			}
			if got != c.want {
				t.Fatalf("resolveHighRiskPolicy(%q, %v, %v) = %q, want %q", c.value, c.explicit, c.http, got, c.want)
			}
		})
	}
}

// TestResolveHTTPMode covers the combined policy: token source precedence,
// loopback vs remote bind, and the remote read-only default.
func TestResolveHTTPMode(t *testing.T) {
	t.Setenv("MCP_TEST_BEARER", "env-token")

	// stdio: no listener, no read-only forcing, env bearer still resolved.
	ro := false
	listen, host, bearer, err := resolveHTTPMode("", "", "MCP_TEST_BEARER", &ro, false)
	if err != nil || listen != "" || host != "" || bearer != "env-token" || ro {
		t.Fatalf("stdio: listen=%q host=%q bearer=%q ro=%v err=%v", listen, host, bearer, ro, err)
	}

	// loopback: no bearer required, but any HTTP listener defaults read-only.
	ro = false
	listen, host, bearer, err = resolveHTTPMode(":8080", "", "MCP_TEST_BEARER", &ro, false)
	if err != nil || listen != "127.0.0.1:8080" || host != "127.0.0.1" || bearer != "env-token" || !ro {
		t.Fatalf("loopback: listen=%q host=%q bearer=%q ro=%v err=%v", listen, host, bearer, ro, err)
	}

	// loopback with an explicit --read-only=false: writes are allowed.
	ro = false
	if _, _, _, err := resolveHTTPMode(":8080", "", "MCP_TEST_BEARER", &ro, true); err != nil || ro {
		t.Fatalf("loopback explicit read-write: ro=%v err=%v", ro, err)
	}

	// remote without an explicit --read-only: forced read-only.
	ro = false
	if _, _, _, err := resolveHTTPMode("0.0.0.0:8080", "flag-token", "MCP_TEST_BEARER", &ro, false); err != nil || !ro {
		t.Fatalf("remote default: ro=%v err=%v, want forced read-only", ro, err)
	}

	// remote with explicit --read-only=false: the operator wins.
	ro = false
	_, _, bearer, err = resolveHTTPMode("0.0.0.0:8080", "flag-token", "MCP_TEST_BEARER", &ro, true)
	if err != nil || ro || bearer != "flag-token" {
		t.Fatalf("explicit read-write: bearer=%q ro=%v err=%v", bearer, ro, err)
	}

	// remote with no token from either source: refused.
	if _, _, _, err := resolveHTTPMode("0.0.0.0:8080", "", "", &ro, false); err == nil {
		t.Fatal("remote bind without any bearer token must be refused")
	}
}

// TestHTTPServerTimeoutsConfigured pins the pre-auth DoS bounds: dynamic
// readers (no ReadTimeout) and idle keep-alive (no IdleTimeout) must stay
// bounded, and streamable sessions must expire.
func TestHTTPServerTimeoutsConfigured(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatalf("timeouts must all be bounded: header=%v read=%v idle=%v",
			srv.ReadHeaderTimeout, srv.ReadTimeout, srv.IdleTimeout)
	}
	if mcpSessionTimeout <= 0 {
		t.Fatalf("mcpSessionTimeout = %v, want > 0 (SDK zero means sessions never close)", mcpSessionTimeout)
	}
}

// TestResolveLogLevel pins the --log-level vocabulary and the empty-value
// fallback (the flag default already carries the LOG_LEVEL env value, so an
// empty resolved value means "nothing configured anywhere" = info). An
// invalid value must be fatal, never a silent downgrade.
func TestResolveLogLevel(t *testing.T) {
	cases := []struct {
		value   string
		want    logx.Level
		wantErr bool
	}{
		{"", logx.LevelInfo, false}, // nothing configured → info
		{"info", logx.LevelInfo, false},
		{"DEBUG", logx.LevelDebug, false}, // case-insensitive, logx contract
		{"warn", logx.LevelWarn, false},
		{"error", logx.LevelError, false},
		{"off", logx.LevelOff, false},
		{"verbose", logx.LevelInfo, true},
		{"  ", logx.LevelInfo, true}, // whitespace is not "empty"
	}
	for _, c := range cases {
		lvl, err := resolveLogLevel(c.value)
		if c.wantErr {
			if err == nil {
				t.Fatalf("resolveLogLevel(%q) = %v, want error", c.value, lvl)
			}
			continue
		}
		if err != nil {
			t.Fatalf("resolveLogLevel(%q): %v", c.value, err)
		}
		if lvl != c.want {
			t.Fatalf("resolveLogLevel(%q) = %v, want %v", c.value, lvl, c.want)
		}
	}
}

// TestHTTPServerReadTimeoutBoundsSlowBody is the behavioral pin: a request
// whose headers declare a body that never arrives must not pin the handler
// goroutine. The handler rejects without reading the body (the bearer
// middleware path); net/http's post-handler drain would block forever without
// ReadTimeout.
func TestHTTPServerReadTimeoutBoundsSlowBody(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	srv := newHTTPServerWithReadTimeout(ln.Addr().String(), handler, 200*time.Millisecond)
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: x\r\nContent-Length: 100000\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	start := time.Now()
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("slow-body connection still open after %v: ReadTimeout is not bounding the drain", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("slow-body connection lingered %v", elapsed)
	}
}
