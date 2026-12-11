package gitbackend

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// The reason texts the gogit report shares with the native backend.
func TestCommandErrorRef(t *testing.T) {
	cases := []struct {
		name       string
		err        string
		wantRef    string
		wantReason string
	}{
		{
			name:       "服务端拒绝:command error on <ref>: <status>",
			err:        "command error on refs/heads/main: reference already exists",
			wantRef:    "refs/heads/main",
			wantReason: "reference already exists",
		},
		{
			name:       "客户端非快进:non-fast-forward update: <ref>",
			err:        "non-fast-forward update: refs/heads/main",
			wantRef:    "refs/heads/main",
			wantReason: "non-fast-forward",
		},
		{
			name: "无法归属的错误",
			err:  "authentication required",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref, reason, serverSide := commandErrorRef(errors.New(c.err))
			if ref != c.wantRef || reason != c.wantReason {
				t.Fatalf("commandErrorRef(%q) = (%q, %q, %v), want ref=%q reason=%q",
					c.err, ref, reason, serverSide, c.wantRef, c.wantReason)
			}
			if wantSide := strings.Contains(c.err, "command error on "); serverSide != wantSide {
				t.Fatalf("commandErrorRef(%q) serverSide = %v, want %v", c.err, serverSide, wantSide)
			}
		})
	}
}

// TestRefusedRows_AttributesTheFailingRef pins the fix for the hole the
// v1.11.0 report had: a client-side fast-forward refusal names the ref it
// refused ("non-fast-forward update: <ref>"), and the report must attribute
// the refusal to that ref instead of degrading every row to Unknown.
func TestRefusedRows_AttributesTheFailingRef(t *testing.T) {
	reqs := []pushRefRequest{
		{src: "refs/heads/main", dst: "refs/heads/main"},
		{src: "refs/heads/b", dst: "refs/heads/b"},
	}
	// The remote holds main=old (the local value differs ⇒ not up to date)
	// and b=same (the local value matches ⇒ up to date).
	before := map[string]plumbing.Hash{
		"refs/heads/main": plumbing.NewHash("1111111111111111111111111111111111111111"),
		"refs/heads/b":    plumbing.NewHash("2222222222222222222222222222222222222222"),
	}
	local := map[string]plumbing.Hash{
		"refs/heads/main": plumbing.NewHash("3333333333333333333333333333333333333333"),
		"refs/heads/b":    plumbing.NewHash("2222222222222222222222222222222222222222"),
	}

	rows := refusedRows(reqs, before, local, plumbing.ZeroHash,
		errors.New("non-fast-forward update: refs/heads/main"))
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if rows[0].Ref != "refs/heads/main" || rows[0].Status != PushStatusConflict {
		t.Errorf("main row = %+v, want conflict", rows[0])
	}
	if rows[0].Reason != "non-fast-forward" {
		t.Errorf("main reason = %q, want %q", rows[0].Reason, "non-fast-forward")
	}
	if rows[1].Ref != "refs/heads/b" || rows[1].Status != PushStatusUpToDate {
		t.Errorf("b row = %+v, want up-to-date", rows[1])
	}
	if rows[1].Reason == "" {
		t.Error("b row has no reason: every row must carry one")
	}
}

// TestRefusedRows_UnattributableFailureStaysUnknown pins that a failure
// naming no ref says nothing about any ref: the rows stay Unknown rather
// than claiming a refusal that was never attributed.
func TestRefusedRows_UnattributableFailureStaysUnknown(t *testing.T) {
	reqs := []pushRefRequest{{src: "refs/heads/main", dst: "refs/heads/main"}}
	rows := refusedRows(reqs, nil, nil, plumbing.ZeroHash, errors.New("authentication required"))
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if rows[0].Status != PushStatusUnknown {
		t.Errorf("status = %q, want %q", rows[0].Status, PushStatusUnknown)
	}
	if rows[0].Reason == "" {
		t.Error("the row has no reason")
	}
}
