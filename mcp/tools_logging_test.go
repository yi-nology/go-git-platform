package mcpserver

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/provider"
)

// --- Options.Logger capture fake ---

// logEvent is one captured logger call. kv pairs are kept raw: the fake
// must not assume every key is a string (provider.Logger is kv-style but
// untyped), lookups use get().
type logEvent struct {
	level string
	msg   string
	kv    []any
}

func (e logEvent) get(key string) any {
	for i := 0; i+1 < len(e.kv); i += 2 {
		if k, ok := e.kv[i].(string); ok && k == key {
			return e.kv[i+1]
		}
	}
	return nil
}

// captureLogger implements provider.Logger by collecting every call, so
// tests can assert the exact per-call ops lines add() emits.
type captureLogger struct {
	mu     sync.Mutex
	events []logEvent
}

var _ provider.Logger = (*captureLogger)(nil)

func (c *captureLogger) Debug(msg string, kv ...any) { c.add("debug", msg, kv) }
func (c *captureLogger) Info(msg string, kv ...any)  { c.add("info", msg, kv) }
func (c *captureLogger) Warn(msg string, kv ...any)  { c.add("warn", msg, kv) }
func (c *captureLogger) Error(msg string, kv ...any) { c.add("error", msg, kv) }

func (c *captureLogger) add(level, msg string, kv []any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, logEvent{level: level, msg: msg, kv: kv})
}

func (c *captureLogger) eventsOf(level string) []logEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []logEvent
	for _, e := range c.events {
		if e.level == level {
			out = append(out, e)
		}
	}
	return out
}

func (c *captureLogger) all() []logEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]logEvent(nil), c.events...)
}

// --- helpers ---

// connectWithClient is connect() with client options, so tests can attach a
// LoggingMessageHandler and observe the protocol-log bridge (notifications/
// message) the server emits for failed tool calls.
func connectWithClient(t *testing.T, p provider.Provider, opts Options, clientOpts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	server, err := NewServer(p, opts)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, clientOpts)
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = server.Run(ctx, serverTransport)
	}()
	sess, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() {
		_ = sess.Close()
		<-srvDone
	})
	return sess
}

// waitLogMessage waits for one notifications/message from the server. The
// notification is dispatched asynchronously by the SDK, so the test parks on
// the channel instead of racing CallTool's return.
func waitLogMessage(t *testing.T, ch <-chan *mcp.LoggingMessageParams) *mcp.LoggingMessageParams { //nolint:staticcheck // exercising the deprecated (SEP-2577) logging channel is the point of this test
	t.Helper()
	select {
	case p := <-ch:
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("no notifications/message arrived within 2s")
		return nil
	}
}

// --- per-call ops log assertions ---

// TestToolCallLogsOutcomeOK pins the per-call ops line: every successful
// tool call emits exactly one Info "mcp tool call" with tool, duration_ms
// and outcome=ok — the operational signal dashboards read.
func TestToolCallLogsOutcomeOK(t *testing.T) {
	capt := &captureLogger{}
	p := fakeProvider{caps: provider.CapabilitySet{}}
	sess := connect(t, p, Options{Logger: capt})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_file",
		Arguments: map[string]any{"owner": "o", "repo": "r", "path": "README.md"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", res.Content)
	}

	events := capt.eventsOf("info")
	if len(events) != 1 {
		t.Fatalf("want exactly one Info event per call, got %d: %+v", len(events), capt.all())
	}
	e := events[0]
	if e.msg != "mcp tool call" {
		t.Errorf("msg = %q, want %q", e.msg, "mcp tool call")
	}
	if got := e.get("tool"); got != "get_file" {
		t.Errorf("tool = %v, want get_file", got)
	}
	if got, ok := e.get("duration_ms").(int64); !ok || got < 0 {
		t.Errorf("duration_ms = %v, want int64 >= 0", e.get("duration_ms"))
	}
	if got := e.get("outcome"); got != outcomeOK {
		t.Errorf("outcome = %v, want %q", got, outcomeOK)
	}
	for _, level := range []string{"warn", "error", "debug"} {
		if n := len(capt.eventsOf(level)); n != 0 {
			t.Errorf("unexpected %s events: %d", level, n)
		}
	}
}

// TestToolCallLogsOutcomeError pins the error path: a tool failure (here the
// tool-boundary permission vocabulary check, no provider round trip) is an
// outcome, not a protocol error — one Info line with outcome=error and the
// err text, plus the protocol-log bridge delivering the same failure to a
// client that subscribed via the request _meta logLevel (SEP-2575,
// new-protocol sessions; old-protocol ones via logging/setLevel instead).
func TestToolCallLogsOutcomeError(t *testing.T) {
	capt := &captureLogger{}
	p := fakeProvider{caps: provider.CapabilitySet{}}

	logCh := make(chan *mcp.LoggingMessageParams, 4) //nolint:staticcheck // deprecated (SEP-2577) channel — exercising it is the point
	clientOpts := &mcp.ClientOptions{
		LoggingMessageHandler: func(ctx context.Context, req *mcp.LoggingMessageRequest) { //nolint:staticcheck // see above
			logCh <- req.Params
		},
	}
	sess := connectWithClient(t, p, Options{Logger: capt}, clientOpts)

	params := &mcp.CallToolParams{
		Name:      "add_collaborator",
		Arguments: map[string]any{"owner": "o", "repo": "r", "user": "dev", "permission": "owner"},
	}
	params.SetMeta(map[string]any{mcp.MetaKeyLogLevel: "warning"}) //nolint:staticcheck // see above

	res, err := sess.CallTool(context.Background(), params)
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.IsError {
		t.Fatalf("invalid permission must be a tool error, got: %v", res.Content)
	}

	events := capt.eventsOf("info")
	if len(events) != 1 {
		t.Fatalf("want exactly one Info event per call, got %d: %+v", len(events), capt.all())
	}
	e := events[0]
	if got := e.get("outcome"); got != outcomeError {
		t.Errorf("outcome = %v, want %q", got, outcomeError)
	}
	if got := e.get("tool"); got != "add_collaborator" {
		t.Errorf("tool = %v, want add_collaborator", got)
	}
	errText, _ := e.get("err").(string)
	if errText == "" {
		t.Errorf("err kv must carry the failure text, got %q", errText)
	}
	if len(capt.eventsOf("error")) != 0 {
		t.Errorf("error path must not emit an Error line (that is panic-only)")
	}

	// Protocol bridge: the failure reaches the client's log channel at
	// warning severity (routine tool failures; panics escalate to error).
	note := waitLogMessage(t, logCh)
	if note.Level != "warning" {
		t.Errorf("notification level = %q, want warning", note.Level)
	}
	data, ok := note.Data.(string)
	if !ok || data == "" {
		t.Fatalf("notification Data = %#v, want non-empty string", note.Data)
	}
	if !strings.Contains(data, "tool add_collaborator") || !strings.Contains(data, "outcome=error") {
		t.Errorf("notification Data = %q, want tool name and outcome", data)
	}
}

// TestToolCallLogsOutcomePanic pins the panic path: one Info line with
// outcome=panic and the printable panic value, plus a separate Error line
// carrying a non-empty stack (the multi-line dump stays off the per-call
// line dashboards read). The panic value and stack must stay out of the
// tool response the model reads — that contract is TestToolPanicBecomesToolError.
func TestToolCallLogsOutcomePanic(t *testing.T) {
	capt := &captureLogger{}
	p := panickingProvider{fakeProvider{caps: provider.CapabilitySet{}}}
	sess := connect(t, p, Options{Logger: capt})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_repo",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v (panic escaped the handler wrap)", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError tool result after panic, got success-shaped: %v", res.Content)
	}

	events := capt.eventsOf("info")
	if len(events) != 1 {
		t.Fatalf("want exactly one Info event per call, got %d: %+v", len(events), capt.all())
	}
	e := events[0]
	if got := e.get("outcome"); got != outcomePanic {
		t.Errorf("outcome = %v, want %q", got, outcomePanic)
	}
	if got, _ := e.get("err").(string); got != "boom: platform response parser exploded" {
		t.Errorf("err = %q, want the printable panic value", got)
	}

	errEvents := capt.eventsOf("error")
	if len(errEvents) != 1 {
		t.Fatalf("want exactly one Error line for the stack, got %d", len(errEvents))
	}
	stack, _ := errEvents[0].get("stack").(string)
	if stack == "" {
		t.Fatal("Error line must carry a non-empty stack")
	}
}

// TestToolCallPanicNotificationSanitized pins issue #287: the panic value
// must not reach clients through the protocol log notification. The tool
// result stays generic (TestToolPanicBecomesToolError) and the printable
// panic value remains confined to the server ops log (the Info err kv here);
// the client-facing notification carries only tool name + outcome.
func TestToolCallPanicNotificationSanitized(t *testing.T) {
	capt := &captureLogger{}
	p := panickingProvider{fakeProvider{caps: provider.CapabilitySet{}}}

	logCh := make(chan *mcp.LoggingMessageParams, 4) //nolint:staticcheck // deprecated (SEP-2577) channel — exercising it is the point
	clientOpts := &mcp.ClientOptions{
		LoggingMessageHandler: func(ctx context.Context, req *mcp.LoggingMessageRequest) { //nolint:staticcheck // see above
			logCh <- req.Params
		},
	}
	sess := connectWithClient(t, p, Options{Logger: capt}, clientOpts)

	params := &mcp.CallToolParams{
		Name:      "get_repo",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}
	params.SetMeta(map[string]any{mcp.MetaKeyLogLevel: "warning"}) //nolint:staticcheck // see above

	res, err := sess.CallTool(context.Background(), params)
	if err != nil {
		t.Fatalf("CallTool: %v (panic escaped the handler wrap)", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError tool result after panic, got success-shaped: %v", res.Content)
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && strings.Contains(tc.Text, "boom") {
			t.Fatalf("panic value leaked into the tool result: %q", tc.Text)
		}
	}

	note := waitLogMessage(t, logCh)
	if note.Level != "error" {
		t.Errorf("notification level = %q, want error", note.Level)
	}
	data, ok := note.Data.(string)
	if !ok || data == "" {
		t.Fatalf("notification Data = %#v, want non-empty string", note.Data)
	}
	if data != "tool get_repo outcome="+outcomePanic {
		t.Errorf("notification Data = %q, want %q (sanitized, no panic value)", data, "tool get_repo outcome="+outcomePanic)
	}
	if strings.Contains(data, "boom") {
		t.Errorf("panic value leaked into the protocol log notification: %q", data)
	}

	// The ops log keeps the printable panic value for operators.
	events := capt.eventsOf("info")
	if len(events) != 1 {
		t.Fatalf("want exactly one Info event per call, got %d: %+v", len(events), capt.all())
	}
	if got, _ := events[0].get("err").(string); got != "boom: platform response parser exploded" {
		t.Errorf("ops log err = %q, want the printable panic value", got)
	}
}

// TestMountedToolsetsContainsSelected pins the startup-log helper's positive
// semantics: a selected toolset appears in MountedToolsets once a server
// over it was built. (The underlying registry is process-global and
// monotonic — exact for the deployable's single NewServer call, superset
// only under multi-server test processes, so only containment is pinned.)
func TestMountedToolsetsContainsSelected(t *testing.T) {
	p := fakeProvider{caps: provider.CapabilitySet{Issues: true}}
	if _, err := NewServer(p, Options{Toolsets: []string{"issues"}}); err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	mounted := MountedToolsets()
	if !slices.Contains(mounted, "issues") {
		t.Errorf("issues toolset missing from MountedToolsets(): %v", mounted)
	}
	for _, ts := range mounted {
		if !knownToolsets[ts] {
			t.Errorf("unknown toolset %q in MountedToolsets(): %v", ts, mounted)
		}
	}
}
