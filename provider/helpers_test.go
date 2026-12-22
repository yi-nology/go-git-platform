package provider

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
)

type capFake struct {
	opFake
	IssueManager
	SearchManager
	ArchiveManager
}

func TestDeriveCapabilities(t *testing.T) {
	got := DeriveCapabilities(&capFake{})
	if !got.Issues || !got.Search || !got.Archive {
		t.Fatalf("expected Issues/Search/Archive capabilities, got %+v", got)
	}
	if got.Labels || got.Reviews || got.Collaborators || got.WebhookConfig {
		t.Fatalf("unexpected optional capabilities derived: %+v", got)
	}
	none := DeriveCapabilities(&opFake{})
	if none != (CapabilitySet{}) {
		t.Fatalf("bare provider must derive the zero CapabilitySet, got %+v", none)
	}
}

func TestErrorPredicates(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want func(error) bool
	}{
		{"authentication", oekiterrors.Wrap(ErrAuthentication, "auth"), IsAuthentication},
		{"conflict", oekiterrors.Wrap(ErrConflict, "conflict"), IsConflict},
		{"not implemented", oekiterrors.Wrap(ErrNotImplemented, "missing"), IsNotImplemented},
		{"webhook validation", oekiterrors.Wrap(ErrWebhookValidation, "bad sig"), IsWebhookValidation},
		{"platform not supported", oekiterrors.Wrap(ErrPlatformNotSupported, "nope"), IsPlatformNotSupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.want(tc.err) {
				t.Errorf("%s predicate did not match its wrapped sentinel", tc.name)
			}
			if tc.want(errors.New("unrelated")) {
				t.Errorf("%s predicate matched an unrelated error", tc.name)
			}
		})
	}
}

func TestUpdateOptionResolveWrappers(t *testing.T) {
	issue := UpdateIssueOptions{
		Body:      "body",
		Assignees: []string{"alice"},
		Labels:    []string{"bug"},
		Milestone: "7",
	}
	if v, ok := issue.ResolveBody(); !ok || v != "body" {
		t.Errorf("ResolveBody = (%q,%v), want (body,true)", v, ok)
	}
	if v, ok := issue.ResolveAssignees(); !ok || len(v) != 1 || v[0] != "alice" {
		t.Errorf("ResolveAssignees = (%v,%v)", v, ok)
	}
	if v, ok := issue.ResolveLabels(); !ok || len(v) != 1 || v[0] != "bug" {
		t.Errorf("ResolveLabels = (%v,%v)", v, ok)
	}
	if v, ok := issue.ResolveMilestone(); !ok || v != "7" {
		t.Errorf("ResolveMilestone = (%q,%v)", v, ok)
	}
	empty := ""
	issueCleared := UpdateIssueOptions{BodyPatch: &empty, Body: "legacy"}
	if v, ok := issueCleared.ResolveBody(); !ok || v != "" {
		t.Errorf("patched clear ResolveBody = (%q,%v), want (\"\",true)", v, ok)
	}
	cr := UpdateCROptions{Description: "desc", Assignees: []string{"bob"}}
	if v, ok := cr.ResolveDescription(); !ok || v != "desc" {
		t.Errorf("ResolveDescription = (%q,%v)", v, ok)
	}
	if v, ok := cr.ResolveAssignees(); !ok || len(v) != 1 || v[0] != "bob" {
		t.Errorf("CR ResolveAssignees = (%v,%v)", v, ok)
	}
	if _, ok := (UpdateIssueOptions{}).ResolveBody(); ok {
		t.Error("zero UpdateIssueOptions must not report a body change")
	}
	if _, ok := (UpdateCROptions{}).ResolveDescription(); ok {
		t.Error("zero UpdateCROptions must not report a description change")
	}
}

func TestHooksAppend(t *testing.T) {
	var h Hooks
	reqCalls := 0
	h.AddRequestHook(func(ctx context.Context, _ *http.Request) context.Context {
		reqCalls++
		return ctx
	})
	h.AddResponseHook(func(context.Context, *http.Request, *http.Response, time.Duration, error) {})
	if len(h.Request) != 1 || len(h.Response) != 1 {
		t.Fatalf("hooks lengths = (%d,%d), want (1,1)", len(h.Request), len(h.Response))
	}
	_ = h.Request[0](context.Background(), nil)
	if reqCalls != 1 {
		t.Fatalf("request hook called %d times, want 1", reqCalls)
	}
}

func TestNoopLoggerAndDefaults(t *testing.T) {
	l := NewNoopLogger()
	l.Debug("d", "k", "v")
	l.Info("i", "k", "v")
	l.Warn("w", "k", "v")
	l.Error("e", "k", "v")

	cfg := DefaultRetryConfig()
	if cfg.MaxRetries != 3 || cfg.BaseDelay != 500*time.Millisecond ||
		cfg.MaxDelay != 30*time.Second || len(cfg.RetryOn) != 0 {
		t.Fatalf("DefaultRetryConfig = %+v", cfg)
	}
	tok, err := StaticTokenSource("tok").Token(context.Background())
	if err != nil || tok != "tok" {
		t.Fatalf("StaticTokenSource.Token = (%q,%v)", tok, err)
	}
	if Version() == "" {
		t.Fatal("Version() must not be empty")
	}
}
