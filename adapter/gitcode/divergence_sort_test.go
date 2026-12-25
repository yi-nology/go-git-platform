package gitcode_test

// Issue #318 residual: the GitCode ledger must narrow ListIssues opts.Sort to
// the documented created/updated vocabulary and register the other values
// (e.g. comments) as unverified/unsupported.

import (
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/adapter/gitcode"
	"github.com/yi-nology/go-git-platform/provider"
)

func TestGitCode_DivergenceLedger_ListIssuesSortNarrowed(t *testing.T) {
	for _, d := range gitcode.Divergences() {
		if d.Capability != "IssueManager" || d.Method != "ListIssues" {
			continue
		}
		if !strings.Contains(d.Field, "opts.Sort") || !strings.Contains(d.Field, "comments") {
			continue
		}
		if d.Kind != provider.DivergenceMapping {
			t.Fatalf("Sort ledger entry Kind = %s, want mapping", d.Kind)
		}
		if !strings.Contains(strings.ToLower(d.Reason), "created") || !strings.Contains(strings.ToLower(d.Reason), "updated") {
			t.Fatalf("Sort ledger reason must state the documented created/updated vocabulary, got %q", d.Reason)
		}
		return
	}
	t.Fatal("GitCode divergence ledger has no narrowed ListIssues opts.Sort entry (issue #318)")
}
