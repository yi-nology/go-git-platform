package main

import "testing"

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

// TestForceReadOnly pins the remote-listener safety default: read-only is
// forced only for non-loopback listeners and only when the operator did not
// set --read-only explicitly.
func TestForceReadOnly(t *testing.T) {
	cases := []struct {
		name       string
		explicit   bool
		remoteHTTP bool
		want       bool
	}{
		{"stdio default keeps writes", false, false, false},
		{"loopback http keeps writes", false, false, false},
		{"remote http defaults to read-only", false, true, true},
		{"explicit --read-only on remote", true, true, false},
		{"explicit --read-only=false on remote", true, true, false},
	}
	for _, tc := range cases {
		if got := forceReadOnly(tc.explicit, tc.remoteHTTP); got != tc.want {
			t.Errorf("%s: forceReadOnly(%v, %v) = %v, want %v", tc.name, tc.explicit, tc.remoteHTTP, got, tc.want)
		}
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

	// loopback: no bearer required, writes stay allowed.
	ro = false
	listen, host, bearer, err = resolveHTTPMode(":8080", "", "MCP_TEST_BEARER", &ro, false)
	if err != nil || listen != "127.0.0.1:8080" || host != "127.0.0.1" || bearer != "env-token" || ro {
		t.Fatalf("loopback: listen=%q host=%q bearer=%q ro=%v err=%v", listen, host, bearer, ro, err)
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
