package mcpserver

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// captureProvider embeds the shared fake and records the options reaching
// the provider layer for the audit-fix regression tests.
type captureProvider struct {
	fakeProvider

	mu      sync.Mutex
	commits provider.ListCommitsOptions
	crs     provider.ListCROptions
	cr      provider.UpdateCROptions
	tm      provider.CreateRepoFromTemplateOptions
	cur     *model.BranchProtection
	creates int
	updates int
}

func (c *captureProvider) ListCommits(_ context.Context, _, _ string, opts provider.ListCommitsOptions) ([]*model.CommitInfo, error) {
	c.mu.Lock()
	c.commits = opts
	c.mu.Unlock()
	return []*model.CommitInfo{{SHA: "abc123"}}, nil
}

func (c *captureProvider) ListCRs(_ context.Context, opts provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	c.mu.Lock()
	c.crs = opts
	c.mu.Unlock()
	n := 1
	return []*model.ChangeRequest{{Number: "1", State: model.CRStateOpened}}, &n, nil
}

func (c *captureProvider) UpdateCR(_ context.Context, _, _, number string, opts provider.UpdateCROptions) (*model.ChangeRequest, error) {
	c.mu.Lock()
	c.cr = opts
	c.mu.Unlock()
	return &model.ChangeRequest{Number: number}, nil
}

func (c *captureProvider) CreateRepoFromTemplate(_ context.Context, _, _ string, opts provider.CreateRepoFromTemplateOptions) (*model.PlatformRepo, error) {
	c.mu.Lock()
	c.tm = opts
	c.mu.Unlock()
	return &model.PlatformRepo{Name: opts.Name, Private: opts.Private}, nil
}

func (c *captureProvider) GetBranchProtection(_ context.Context, _, _, branch string) (*model.BranchProtection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return nil, provider.ErrNotFound
	}
	cp := *c.cur
	cp.BranchName = branch
	return &cp, nil
}

func (c *captureProvider) CreateBranchProtection(_ context.Context, _, _ string, opts provider.CreateBranchProtectionOptions) (*model.BranchProtection, error) {
	c.mu.Lock()
	c.creates++
	c.mu.Unlock()
	return &model.BranchProtection{BranchName: opts.BranchName}, nil
}

func (c *captureProvider) UpdateBranchProtection(_ context.Context, _, _, branch string, _ provider.UpdateBranchProtectionOptions) (*model.BranchProtection, error) {
	c.mu.Lock()
	c.updates++
	c.mu.Unlock()
	return &model.BranchProtection{BranchName: branch}, nil
}

func (c *captureProvider) DeleteBranchProtection(context.Context, string, string, string) error {
	return nil
}

func structuredMap(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	m, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("StructuredContent = %T (%v), want a JSON object", res.StructuredContent, res.StructuredContent)
	}
	return m
}

// TestListCommits_OmittedPageNormalized pins the page-default fix: page 0
// means "walk every page" on several backends, so the MCP layer must send 1.
func TestListCommits_OmittedPageNormalized(t *testing.T) {
	p := &captureProvider{}
	sess := connect(t, p, Options{})
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_commits",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.commits.Page != 1 {
		t.Fatalf("ListCommits Page = %d, want 1 (omitted must not mean exhaustive walk)", p.commits.Page)
	}
	if p.commits.PerPage != defaultPerPage {
		t.Fatalf("ListCommits PerPage = %d, want %d", p.commits.PerPage, defaultPerPage)
	}
}

// TestListCRs_StateNormalized pins issue #280: the tool schema documents
// state="open" but the unified constant is model.CRStateOpened ("opened").
// The raw token used to reach the backends, so GitLab/工蜂 sent an unknown
// vocabulary word and GitHub/Gitea/Gitee/GitCode fell through to their
// default (an unfiltered list, leaking closed/merged CRs into open-only
// results). Both spellings must reach ListCROptions as CRStateOpened; the
// other vocabulary words pass through unchanged.
func TestListCRs_StateNormalized(t *testing.T) {
	cases := []struct {
		in   string
		want model.CRState
	}{
		{"open", model.CRStateOpened},
		{"opened", model.CRStateOpened},
		{"closed", model.CRStateClosed},
		{"merged", model.CRStateMerged},
		{"all", model.CRState("all")},
	}
	for _, tc := range cases {
		p := &captureProvider{}
		sess := connect(t, p, Options{})
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "list_crs",
			Arguments: map[string]any{"owner": "o", "repo": "r", "state": tc.in},
		})
		if err != nil {
			t.Fatalf("state=%q: CallTool: %v", tc.in, err)
		}
		if res.IsError {
			t.Fatalf("state=%q: unexpected tool error: %v", tc.in, res.Content)
		}
		p.mu.Lock()
		got := p.crs.State
		p.mu.Unlock()
		if got != tc.want {
			t.Errorf("ListCROptions.State for %q = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Omitted state must stay empty at the tool boundary — the SDK contract
	// is "empty = no filter (all states)" — not an accidental CRStateOpened.
	p := &captureProvider{}
	sess := connect(t, p, Options{})
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_crs",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil {
		t.Fatalf("omitted state: CallTool: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.crs.State != "" {
		t.Errorf("ListCROptions.State with omitted state = %q, want empty (no filter)", p.crs.State)
	}
}

// TestUpdateCR_ClearSemantics pins the tri-state mapping: explicit ""/[]
// must reach DescriptionPatch/AssigneesPatch (clearing), not be dropped as
// "unchanged".
func TestUpdateCR_ClearSemantics(t *testing.T) {
	p := &captureProvider{}
	sess := connect(t, p, Options{})
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "update_cr",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "number": "7",
			"description": "", "assignees": []string{},
		},
	}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cr.DescriptionPatch == nil || *p.cr.DescriptionPatch != "" {
		t.Fatalf("DescriptionPatch = %v, want pointer to empty string (clear)", p.cr.DescriptionPatch)
	}
	if p.cr.AssigneesPatch == nil || len(*p.cr.AssigneesPatch) != 0 {
		t.Fatalf("AssigneesPatch = %v, want pointer to empty slice (clear)", p.cr.AssigneesPatch)
	}
}

// TestEnsureBranchProtection_OmittedKnobsKeepCurrent pins the security
// default: a call naming only owner/repo/branch must not strip an existing
// rule's reviews/status checks.
func TestEnsureBranchProtection_OmittedKnobsKeepCurrent(t *testing.T) {
	p := &captureProvider{cur: &model.BranchProtection{
		BranchName:               "main",
		RequiredApprovingReviews: 2,
		RequiredStatusChecks:     true,
		AllowForcePushes:         true,
		AllowDeletions:           true,
	}}
	sess := connect(t, p, Options{})
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "ensure_branch_protection",
		Arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main"},
	}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.creates != 0 || p.updates != 0 {
		t.Fatalf("omitted knobs mutated the protection rule (creates=%d updates=%d)", p.creates, p.updates)
	}
}

// TestCreateRepoFromTemplate_DefaultsPrivate pins the visibility default:
// omitting `private` must not publish a private template's contents.
func TestCreateRepoFromTemplate_DefaultsPrivate(t *testing.T) {
	p := &captureProvider{}
	sess := connect(t, p, Options{})
	args := map[string]any{
		"template_owner": "o", "template_repo": "tpl", "name": "new",
	}
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "create_repo_from_template", Arguments: args,
	}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	if !p.tm.Private {
		p.mu.Unlock()
		t.Fatal("omitted private must default to true")
	}
	p.mu.Unlock()

	args["private"] = false
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "create_repo_from_template", Arguments: args,
	}); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tm.Private {
		t.Fatal("explicit private=false must be honored")
	}
}

// TestListIssues_OutputCountNotTotal pins the honest naming: the provider
// return is the served-page length, not a platform total.
func TestListIssues_OutputCountNotTotal(t *testing.T) {
	p := &captureProvider{}
	sess := connect(t, p, Options{})
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_issues",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := structuredMap(t, res)
	if _, hasTotal := out["total"]; hasTotal {
		t.Fatalf("list_issues output still exposes total: %v", out)
	}
	if got := fmt.Sprint(out["count"]); got != "1" {
		t.Fatalf("list_issues count = %v, want 1 (page length)", out["count"])
	}
}
