package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// listToolObjects returns the mounted tools keyed by name, including their
// annotations. The README reconciliation test only needs names; the risk-policy
// tests also need the hints, so this helper keeps them separate.
func listToolObjects(t *testing.T, sess *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	resp, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	out := make(map[string]*mcp.Tool, len(resp.Tools))
	for _, tl := range resp.Tools {
		out[tl.Name] = tl
	}
	return out
}

// TestHighRiskToolsDenied pins the second gate: merge/delete/revoke/
// access-grant/force-sync tools disappear under DenyHighRisk while ordinary
// reads and additive writes stay mounted.
func TestHighRiskToolsDenied(t *testing.T) {
	all := listToolObjects(t, connect(t, fakeAllProvider{}, Options{}))
	denied := listToolObjects(t, connect(t, fakeAllProvider{}, Options{DenyHighRisk: true}))

	for name := range highRiskTools {
		if all[name] == nil {
			t.Fatalf("high-risk policy names %q, but it is not a registered tool — stale policy entry", name)
		}
		if denied[name] != nil {
			t.Errorf("high-risk tool %q mounted under DenyHighRisk", name)
		}
	}
	for _, want := range []string{"get_repo", "create_cr", "add_cr_comment", "create_issue"} {
		if denied[want] == nil {
			t.Errorf("non-high-risk tool %q missing under DenyHighRisk", want)
		}
	}
}

// TestHighRiskTableMatchesRegistry forbids policy drift in both directions:
// a table entry naming a nonexistent tool, and a destructively named tool
// that landed without a high-risk decision.
func TestHighRiskTableMatchesRegistry(t *testing.T) {
	tools := listToolObjects(t, connect(t, fakeAllProvider{}, Options{}))

	for name := range highRiskTools {
		if tools[name] == nil {
			t.Errorf("highRiskTools entry %q is not a registered tool", name)
		}
	}
	for name := range destructiveTools {
		if !highRiskTools[name] {
			t.Errorf("destructiveTools entry %q must also be high-risk", name)
		}
	}
	for name := range idempotentTools {
		if tools[name] == nil {
			t.Errorf("idempotentTools entry %q is not a registered tool", name)
		}
	}
	for name := range tools {
		if strings.HasPrefix(name, "delete_") || strings.HasPrefix(name, "remove_") || strings.HasPrefix(name, "merge_") {
			if !highRiskTools[name] {
				t.Errorf("tool %q has a destructive name prefix but is not in highRiskTools", name)
			}
		}
	}
}

// TestToolAnnotationsCarryRiskHints pins the hints the model/client sees:
// reads are read-only+idempotent, writes are neither, and DestructiveHint
// matches the explicit destructive subset exactly.
func TestToolAnnotationsCarryRiskHints(t *testing.T) {
	tools := listToolObjects(t, connect(t, fakeAllProvider{}, Options{}))
	for name, tl := range tools {
		a := tl.Annotations
		if a == nil {
			t.Errorf("tool %q has no annotations", name)
			continue
		}
		if a.ReadOnlyHint {
			if a.DestructiveHint == nil || *a.DestructiveHint {
				t.Errorf("read tool %q must set DestructiveHint=false", name)
			}
			if !a.IdempotentHint {
				t.Errorf("read tool %q must be marked idempotent", name)
			}
			continue
		}
		// Write tool: DestructiveHint must match the policy table exactly.
		wantDestructive := destructiveTools[name]
		if a.DestructiveHint == nil {
			t.Errorf("write tool %q must set DestructiveHint explicitly", name)
		} else if *a.DestructiveHint != wantDestructive {
			t.Errorf("write tool %q DestructiveHint=%v, want %v", name, *a.DestructiveHint, wantDestructive)
		}
		if wantDestructive && a.IdempotentHint {
			t.Errorf("destructive tool %q must not be marked idempotent", name)
		}
		if a.OpenWorldHint == nil || !*a.OpenWorldHint {
			t.Errorf("tool %q must declare an open-world domain (platform API)", name)
		}
	}
}

// TestEnsureBranchProtectionIsIdempotent pins the one explicitly idempotent
// write: converging the same rule repeatedly must not be classified like a
// create/delete.
func TestEnsureBranchProtectionIsIdempotent(t *testing.T) {
	tools := listToolObjects(t, connect(t, fakeAllProvider{}, Options{}))
	tl := tools["ensure_branch_protection"]
	if tl == nil || tl.Annotations == nil {
		t.Fatal("ensure_branch_protection must be registered with annotations")
	}
	if !tl.Annotations.IdempotentHint {
		t.Error("ensure_branch_protection must be marked idempotent")
	}
	if tl.Annotations.ReadOnlyHint {
		t.Error("ensure_branch_protection writes and must not be marked read-only")
	}
}
