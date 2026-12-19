// Command go-git-platform-mcp runs a Model Context Protocol server over
// go-git-platform, exposing one tool surface for GitHub, GitLab, Gitea,
// Forgejo, Gitee, GitCode, and Tencent Code.
//
// Usage:
//
//	go-git-platform-mcp --platform gitea --base-url https://gitea.example.com --token-env GITEA_TOKEN
//
// Flags:
//
//	--platform    one of: github, gitlab, gitea, forgejo, gitee, gitcode, tencentcode
//	--base-url    instance base URL; empty uses the platform's public host
//	--token       API token (prefer --token-env in shells; stdin tokens are
//	              also accepted via GIT_PLATFORM_TOKEN when the flag is unset)
//	--token-env   name of the environment variable holding the token
//	--read-only   mount only read tools (recommended for untrusted agents).
//	              A non-loopback --http listener defaults to read-only;
//	              pass --read-only=false to expose write tools remotely.
//	--toolsets    comma-separated subset (run with --help for the live
//	              list; names come straight from the toolset registry)
//	--http        serve streamable HTTP on this address instead of stdio.
//	              ":port" binds 127.0.0.1; a non-loopback host additionally
//	              requires an HTTP bearer token or the server refuses to
//	              start. The MCP endpoint lives at /mcp.
//	--http-token  require "Authorization: Bearer <token>" on the HTTP
//	              endpoint (required for non-loopback binds). Prefer
//	              --http-token-env: a flag value is visible in the process
//	              argv.
//	--http-token-env
//	              environment variable holding that bearer token (default
//	              MCP_HTTP_TOKEN; used when --http-token is unset)
//	--log-level   log verbosity: debug|info|warn|error|off. The flag wins
//	              over the LOG_LEVEL environment variable, which is the
//	              fallback (empty = info). An invalid value refuses to
//	              start: a silently downgraded level hides the operational
//	              signal the operator asked for. "off" is the full-silence
//	              level (ERROR is not the strictest level); the gate covers
//	              this binary's lifecycle logs and the provider/transport
//	              bridges. Logs go to stderr, so stdio mode never taints
//	              the JSON-RPC stdout stream.
//
// The default transport is MCP over stdio, so a typical client config is:
//
//	{"command": "go-git-platform-mcp", "args": ["--platform", "gitea", "--token-env", "GITEA_TOKEN"]}
//
// For remote/HTTP deployments, front the server with TLS (the listener is
// plain HTTP) and set --http-token so the MCP endpoint is not anonymous.
package main

import (
	"context"
	"crypto/subtle"
	"flag"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	mcpserver "github.com/yi-nology/go-git-platform/mcp"

	// register every shipped backend
	_ "github.com/yi-nology/go-git-platform/adapter/all"
)

// logger is the binary's service logger (kv style). The mcp server is a
// deployable service, so it owns a service name — SDK packages inside the
// process stay on component-attributed loggers instead.
var logger = logx.WithService("go-git-platform-mcp")

func main() {
	if err := run(); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		platform     = flag.String("platform", os.Getenv("GIT_PLATFORM"), "github|gitlab|gitea|forgejo|gitee|gitcode|tencentcode")
		baseURL      = flag.String("base-url", os.Getenv("GIT_PLATFORM_URL"), "instance base URL (empty = public host)")
		token        = flag.String("token", "", "API token (prefer --token-env)")
		tokenEnv     = flag.String("token-env", "GIT_PLATFORM_TOKEN", "environment variable holding the API token")
		skipTLS      = flag.Bool("skip-tls", false, "skip TLS verification for self-hosted instances (not recommended)")
		readOnly     = flag.Bool("read-only", false, "mount read tools only")
		highRisk     = flag.String("high-risk-tools", "allow", "allow|deny: mount high-risk tools (merge/delete/revoke/access-grant/sync); HTTP listeners default to deny unless explicitly set")
		toolsets     = flag.String("toolsets", "", "comma-separated subset of "+strings.Join(mcpserver.ToolsetNames(), ",")+" (empty = all)")
		httpAddr     = flag.String("http", "", "serve streamable HTTP on this address instead of stdio: \":port\" binds loopback only; non-loopback requires an HTTP bearer token and defaults to read-only; high-risk tools stay denied unless --high-risk-tools=allow")
		httpToken    = flag.String("http-token", "", "require Authorization: Bearer <token> on the HTTP endpoint (visible in argv; prefer --http-token-env)")
		httpTokenEnv = flag.String("http-token-env", "MCP_HTTP_TOKEN", "environment variable holding the HTTP bearer token (used when --http-token is unset)")
		logLevel     = flag.String("log-level", os.Getenv("LOG_LEVEL"), "log verbosity: debug|info|warn|error|off (default: $LOG_LEVEL, empty = info)")
	)
	flag.Parse()

	// Track explicitly-set flags: --read-only's default depends on the
	// listener (remote HTTP defaults to read-only), while an explicit
	// --read-only=false must win.
	explicit := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	// --log-level is applied first so every later warning (skip-tls, HTTP
	// policy) is already gated by the operator's chosen verbosity.
	lvl, err := resolveLogLevel(*logLevel)
	if err != nil {
		return err
	}
	applyLogLevel(lvl)

	if *platform == "" {
		return oekiterrors.Newf("--platform (or GIT_PLATFORM) is required: github, gitlab, gitea, forgejo, gitee, gitcode, tencentcode")
	}
	tok := *token
	if tok == "" {
		tok = os.Getenv(*tokenEnv)
	}
	if tok == "" {
		return oekiterrors.Newf("no token: pass --token or set %s", *tokenEnv)
	}

	// The HTTP listener policy (bearer token source, bind/auth checks and the
	// remote read-only default) lives in resolveHTTPMode so run() stays flat.
	listen, listenHost, httpBearer, err := resolveHTTPMode(
		*httpAddr, *httpToken, *httpTokenEnv, readOnly, explicit["read-only"])
	if err != nil {
		return err
	}

	// High-risk tools (merge/delete/revoke/access-grant/sync) are a second
	// gate on top of ReadOnly. The HTTP listener can be reached by agents, so
	// it denies them unless the operator explicitly opts in; stdio keeps the
	// historical allow-by-default behavior.
	highRiskPolicy, err := applyHighRiskPolicy(*highRisk, explicit["high-risk-tools"], listen)
	if err != nil {
		return err
	}

	// The provider logs (HTTP retry/auth/transport events) ride the oekit
	// logx facade via the SDK's component-attributed bridge: lazy-resolved,
	// output gated by the process log level set above. provider.Config has a
	// single Logger slot and the transport derives its logger from it, so
	// "mcp-provider" attribution covers both layers.
	cfg := provider.Config{
		Platform: model.Platform(*platform),
		BaseURL:  *baseURL,
		Token:    tok,
		SkipTLS:  *skipTLS,
		Logger:   provider.NewLogxLogger("mcp-provider"),
	}
	p, err := provider.NewProvider(cfg)
	if err != nil {
		return oekiterrors.Wrap(err, "build provider")
	}

	opts := mcpserver.Options{
		ReadOnly:     *readOnly,
		DenyHighRisk: highRiskPolicy == "deny",
		Logger:       logger, // per-tool-call ops lines, service-attributed
		Toolsets:     selectedToolsets(*toolsets),
	}

	srv, err := mcpserver.NewServer(p, opts)
	if err != nil {
		return oekiterrors.Wrap(err, "build mcp server")
	}

	logger.Info("server starting",
		"version", mcpserver.Version(),
		"transport", map[bool]string{true: "http", false: "stdio"}[listen != ""],
		"toolsets", strings.Join(mcpserver.MountedToolsets(), ","),
		"readonly", *readOnly,
		"deny_high_risk", highRiskPolicy == "deny",
		"log_level", logx.LevelString(lvl))

	if listen != "" {
		if *skipTLS && !isLoopbackHost(listenHost) {
			logger.Warn("skip-tls with non-loopback HTTP listener: token and git traffic travel in plaintext on the network",
				"addr", listen)
		}
		return serveHTTP(listen, httpBearer, srv)
	}

	ctx := context.Background()
	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil {
		return oekiterrors.Wrap(err, "mcp server")
	}
	return nil
}

// selectedToolsets parses --toolsets into the Options.Toolsets slice
// (trimmed, empties dropped). An empty flag value yields nil = mount all
// toolsets, matching Options.Toolsets' documented zero-value semantics.
func selectedToolsets(flagValue string) []string {
	if flagValue == "" {
		return nil
	}
	var out []string
	for _, t := range strings.Split(flagValue, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// resolveLogLevel parses the --log-level value (the flag default already
// carries the LOG_LEVEL env fallback, and the empty default resolves to
// info). An invalid value is fatal — a silently downgraded level hides the
// operational signal the operator explicitly configured.
func resolveLogLevel(value string) (logx.Level, error) {
	if value == "" {
		value = "info"
	}
	lvl, err := logx.ParseLogLevel(value)
	if err != nil {
		return logx.LevelInfo, oekiterrors.Wrapf(err, "invalid --log-level %q (want debug|info|warn|error|off)", value)
	}
	return lvl, nil
}

// applyLogLevel gates the whole process. The default logger carries the
// LOG_LEVEL-derived level and feeds the provider/transport Delegating
// bridges (their caches invalidate on every level write), while the
// binary's own logger is a WithService derivation whose level was copied
// at init — it needs the explicit write too.
func applyLogLevel(lvl logx.Level) {
	logx.Default().SetLevel(lvl)
	logger.SetLevel(lvl)
}

// newHTTPServer builds the listener with the production bounds.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return newHTTPServerWithReadTimeout(addr, handler, httpReadTimeout)
}

// newHTTPServerWithReadTimeout is newHTTPServer with an injectable read bound
// (tests exercise the slow-body guard with a tiny timeout).
func newHTTPServerWithReadTimeout(addr string, handler http.Handler, readTimeout time.Duration) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeaderTimeout, // Slowloris bound; MCP bodies are small JSON-RPC frames
		ReadTimeout:       readTimeout,
		// IdleTimeout 必设：缺省时空闲 keep-alive 连接永不超时，每条连接钉住
		// 一个 goroutine+fd——认证在 header 之后才校验，匿名连接也可无限堆积
		// 钉死 accept 环（预认证 DoS 面）。SSE 在途流算活跃请求不受影响。
		IdleTimeout: httpIdleTimeout,
	}
}

// resolveHTTPMode applies the HTTP listener policy in one place: it resolves
// the bearer token without requiring it in argv, validates a non-loopback
// bind against that token, and mounts read-only by default on ANY HTTP
// listener unless --read-only was set explicitly. addr == "" means stdio: no
// listener, no read-only forcing, but the bearer value is still returned for
// logging.
func resolveHTTPMode(addr, tokenFlag, tokenEnv string, readOnly *bool, explicit bool) (listen, host, bearer string, err error) {
	bearer = resolveHTTPBearer(tokenFlag, tokenEnv)
	if addr == "" {
		return "", "", bearer, nil
	}
	// Any flag-supplied bearer is visible in the process argv — warn on the
	// configuration that actually exposes it (flag set, regardless of whether an
	// environment fallback also exists).
	if tokenFlag != "" {
		logger.Warn("--http-token places the bearer token in the process argv; prefer --http-token-env or a secret injected as an environment variable")
	}
	listen, host, err = resolveListenAddr(addr, bearer != "")
	if err != nil {
		return "", "", "", err
	}
	// Every HTTP listener is reachable by agents (a loopback bind behind a
	// reverse proxy is the documented remote topology), so writes are opt-in
	// via --read-only=false on all of them, not just non-loopback binds.
	if forceReadOnly(explicit) {
		*readOnly = true
		logger.Warn("HTTP listener defaults to read-only; pass --read-only=false to expose write tools",
			"addr", listen)
	}
	return listen, host, bearer, nil
}

// resolveListenAddr normalizes the --http listen address and enforces the
// auth policy: a bare ":port" binds loopback only; an explicit non-loopback
// host (wildcard, public IP, or hostname) refuses to start without an HTTP
// bearer token (from --http-token or --http-token-env), so an anonymous
// remote client can never reach the git credentials this process holds.
func resolveListenAddr(addr string, hasToken bool) (listen, host string, err error) {
	h, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", oekiterrors.Newf("invalid --http address %q: %w", addr, err)
	}
	if port == "" {
		return "", "", oekiterrors.Newf("invalid --http address %q: missing port", addr)
	}
	if h == "" {
		h = "127.0.0.1"
	}
	if !isLoopbackHost(h) && !hasToken {
		return "", "", oekiterrors.Newf("--http address %q is not loopback: refusing to start without an HTTP bearer token (--http-token or --http-token-env); anonymous remote clients would share this process's git credentials", addr)
	}
	return net.JoinHostPort(h, port), h, nil
}

// resolveHTTPBearer returns the bearer token for the HTTP endpoint: the
// explicit flag wins, otherwise the environment variable named by envName.
// The environment path exists so the token need not appear in argv.
func resolveHTTPBearer(flagValue, envName string) string {
	if flagValue != "" {
		return flagValue
	}
	if envName == "" {
		return ""
	}
	return os.Getenv(envName)
}

// forceReadOnly reports whether the HTTP read-only default applies: writes
// are mounted only when the operator explicitly passed --read-only=false.
func forceReadOnly(explicit bool) bool {
	return !explicit
}

// resolveHighRiskPolicy validates --high-risk-tools and applies the HTTP
// default: a listener reachable by agents denies high-risk tools unless the
// operator explicitly opts in. stdio keeps the historical allow-by-default
// behavior (zero behavior change for local agents).
func resolveHighRiskPolicy(flagValue string, explicit, httpListener bool) (string, error) {
	v := strings.ToLower(strings.TrimSpace(flagValue))
	if v != "allow" && v != "deny" {
		return "", oekiterrors.Newf("--high-risk-tools must be allow or deny, got %q", flagValue)
	}
	if httpListener && !explicit {
		return "deny", nil
	}
	return v, nil
}

// applyHighRiskPolicy is run()'s single call site: it resolves the policy and
// logs the HTTP safety default when the operator did not choose explicitly.
func applyHighRiskPolicy(flagValue string, explicit bool, listen string) (string, error) {
	policy, err := resolveHighRiskPolicy(flagValue, explicit, listen != "")
	if err != nil {
		return "", err
	}
	if listen != "" && !explicit {
		logger.Warn("HTTP listener defaults to denying high-risk tools; pass --high-risk-tools=allow to expose merge/delete/revoke/access-grant/sync tools",
			"addr", listen)
	}
	return policy, nil
}

// isLoopbackHost reports whether host is a loopback literal (IP or
// localhost name). Hostname form is intentionally conservative: only
// "localhost" and "*.localhost" qualify; any other name must carry a token.
func isLoopbackHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return h == "localhost" || strings.HasSuffix(h, ".localhost")
}

// HTTP listener bounds. ReadTimeout is the pre-auth slow-body guard: without
// it net/http clears the read deadline after the headers, and a rejected
// request's 401 write drains up to 256 KiB of a declared body — a client that
// sends headers and then stalls pins the handler goroutine indefinitely
// (IdleTimeout only starts after the handler returns).
const (
	httpReadHeaderTimeout = 10 * time.Second
	httpReadTimeout       = 60 * time.Second
	httpIdleTimeout       = 2 * time.Minute
)

// mcpSessionTimeout closes idle streamable-HTTP sessions. The SDK leaves
// sessions open forever when this is zero; reconnects without DELETE would
// otherwise grow the session map and its goroutines monotonically.
const mcpSessionTimeout = 30 * time.Minute

// serveHTTP runs the MCP endpoint as streamable HTTP at /mcp. The stateful
// server instance is shared across sessions, matching the SDK's remote
// deployment pattern. When bearer is non-empty, requests without a matching
// Authorization header are rejected before any MCP traffic.
func serveHTTP(addr, bearer string, srv *mcp.Server) error {
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{
			SessionTimeout: mcpSessionTimeout,
			// The documented remote topology is a same-host TLS reverse proxy
			// in front of a loopback bind: the SDK's Host check would reject
			// the proxy's public Host header with 403. With a bearer token the
			// endpoint is protected by constant-time auth instead; without one
			// the loopback bind keeps the DNS-rebinding check.
			DisableLocalhostProtection: bearer != "",
		},
	))

	var handler http.Handler = mux
	if bearer != "" {
		expected := []byte("Bearer " + bearer)
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), expected) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}

	logger.Info("streamable HTTP listening",
		"version", mcpserver.Version(),
		"url", "http://"+addr+"/mcp",
		"auth", map[bool]string{true: "bearer token", false: "NONE — set --http-token"}[bearer != ""])
	server := newHTTPServer(addr, handler)

	// Graceful shutdown: SIGINT/SIGTERM stop accepting and give in-flight
	// tool calls a grace window instead of dropping them mid-request.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	async.GoSafeWithErrChannel(errCh, func() error { return server.ListenAndServe() })
	select {
	case err := <-errCh:
		if err != nil && !oekiterrors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}
