// Command agent-workflow is a runnable example of the provider-level loop an
// autonomous reviewer/agent runs: read the open change requests, read their
// CI statuses, post a verdict comment and — only when the policy explicitly
// allows it — merge. It uses an in-memory fake platform so it runs in CI
// without credentials; swap newFakePlatform for a real provider built with
// provider.NewProvider to run it against a platform.
//
//	go run ./examples/agent-workflow -read-only=false -allow-merge=true
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/oekit/pkg/stringx"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// Config is the agent's authorization policy. Merge is a high-risk action:
// it requires an explicit opt-in on top of write access. ReadOnly wins over
// every write, matching the MCP server's default posture.
type Config struct {
	Owner      string
	Repo       string
	ReadOnly   bool
	AllowMerge bool
}

// Result is what the workflow decided and did, for logging/tests.
type Result struct {
	CR        string
	Statuses  int
	Verdict   string
	Commented bool
	Merged    bool
}

// workflowPlatform is the provider surface this example needs. A real
// *provider.Provider satisfies all three interfaces on platforms that
// implement them (GitHub, GitLab, Gitea, Forgejo, Gitee, GitCode).
type workflowPlatform interface {
	provider.ChangeRequestManager
	provider.CommitStatusManager
	provider.DiffManager
}

func main() {
	var (
		owner      = flag.String("owner", "example-org", "repository owner")
		repo       = flag.String("repo", "example-repo", "repository name")
		readOnly   = flag.Bool("read-only", true, "observe and report decisions without writing")
		allowMerge = flag.Bool("allow-merge", false, "allow the high-risk merge step (requires -read-only=false)")
	)
	flag.Parse()

	cfg := Config{Owner: *owner, Repo: *repo, ReadOnly: *readOnly, AllowMerge: *allowMerge}
	res, err := run(context.Background(), newFakePlatform(), cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-workflow:", err)
		os.Exit(1)
	}
	fmt.Printf("cr=%s statuses=%d verdict=%s commented=%v merged=%v\n",
		res.CR, res.Statuses, res.Verdict, res.Commented, res.Merged)
}

// run is the whole agent loop: pick an open CR, combine its CI statuses,
// post a verdict comment (write path) and merge only when the policy allows.
func run(ctx context.Context, p workflowPlatform, cfg Config) (Result, error) {
	crs, _, err := p.ListCRs(ctx, provider.ListCROptions{
		Owner: cfg.Owner, Repo: cfg.Repo, Page: 1, PerPage: 10,
	})
	if err != nil {
		return Result{}, oekiterrors.Wrapf(err, "list change requests")
	}
	cr := firstOpen(crs)
	if cr == nil {
		return Result{}, errors.New("no open change request")
	}
	res := Result{CR: cr.Number}

	statuses, err := p.ListCommitStatuses(ctx, cfg.Owner, cfg.Repo, cr.HeadSHA)
	if err != nil {
		return res, oekiterrors.Newf("list commit statuses for %s: %w", cr.HeadSHA, err)
	}
	res.Statuses = len(statuses)

	verdict := combine(statuses)
	res.Verdict = verdict
	switch verdict {
	case "pending":
		fmt.Println("CI is still running; no action")
		return res, nil
	case "red":
		res.Commented, err = comment(ctx, p, cfg, cr, "CI is red:\n"+statusSummary(statuses))
		return res, err
	case "no-status":
		res.Commented, err = comment(ctx, p, cfg, cr, "No CI status is reported for the head commit; holding.")
		return res, err
	}

	// Green: the comment is an additive write; the merge is high-risk and
	// needs the explicit policy opt-in. ReadOnly suppresses both.
	res.Commented, err = comment(ctx, p, cfg, cr, "CI is green; ready to merge.")
	if err != nil {
		return res, err
	}
	if cfg.ReadOnly {
		fmt.Println("read-only policy: merge withheld")
		return res, nil
	}
	if !cfg.AllowMerge {
		fmt.Println("merge is high-risk and not explicitly allowed; withheld")
		return res, nil
	}
	merged, err := p.MergeCR(ctx, cfg.Owner, cfg.Repo, cr.Number, provider.MergeCROptions{Squash: true})
	if err != nil {
		return res, oekiterrors.Newf("merge %s: %w", cr.Number, err)
	}
	res.Merged = merged.State == model.CRStateMerged
	fmt.Printf("merged %s (state %s)\n", cr.Number, merged.State)
	return res, nil
}

func comment(ctx context.Context, p workflowPlatform, cfg Config, cr *model.ChangeRequest, body string) (bool, error) {
	if cfg.ReadOnly {
		fmt.Printf("read-only policy: would comment on %s: %s\n", cr.Number, stringx.FirstLine(body))
		return false, nil
	}
	if _, err := p.CreateNote(ctx, cfg.Owner, cfg.Repo, cr.Number, body); err != nil {
		return false, oekiterrors.Newf("comment on %s: %w", cr.Number, err)
	}
	fmt.Printf("commented on %s: %s\n", cr.Number, stringx.FirstLine(body))
	return true, nil
}

func firstOpen(crs []*model.ChangeRequest) *model.ChangeRequest {
	for _, cr := range crs {
		if cr != nil && cr.State == model.CRStateOpened {
			return cr
		}
	}
	return nil
}

// combine collapses the per-context statuses into a verdict:
// any failure/error/canceled => red; any pending/running => pending; all
// success => green; no statuses => no-status.
func combine(statuses []model.CommitStatus) string {
	if len(statuses) == 0 {
		return "no-status"
	}
	pending := false
	for _, st := range statuses {
		switch st.State {
		case model.CommitStatusSuccess:
		case model.CommitStatusPending, model.CommitStatusRunning:
			pending = true
		default:
			return "red"
		}
	}
	if pending {
		return "pending"
	}
	return "green"
}

func statusSummary(statuses []model.CommitStatus) string {
	var lines []string
	for _, st := range statuses {
		lines = append(lines, fmt.Sprintf("- %s: %s", st.Context, st.State))
	}
	return strings.Join(lines, "\n")
}

// --- in-memory fake platform (runs without credentials) ---

type fakePlatform struct {
	provider.ChangeRequestManager
	provider.CommitStatusManager
	provider.DiffManager

	statuses []model.CommitStatus
	comments []string
	merged   bool
}

func newFakePlatform() *fakePlatform {
	return &fakePlatform{
		statuses: []model.CommitStatus{
			{State: model.CommitStatusSuccess, Context: "ci/build"},
			{State: model.CommitStatusSuccess, Context: "ci/test"},
		},
	}
}

func (f *fakePlatform) ListCRs(_ context.Context, _ provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	total := 1
	return []*model.ChangeRequest{{
		Number: "7", Title: "Add feature", State: model.CRStateOpened,
		SourceBranch: "feature", TargetBranch: "main", HeadSHA: "0123456789abcdef",
	}}, &total, nil
}

func (f *fakePlatform) ListCommitStatuses(_ context.Context, _, _, _ string) ([]model.CommitStatus, error) {
	return f.statuses, nil
}

func (f *fakePlatform) CreateNote(_ context.Context, _, _, _, body string) (string, error) {
	f.comments = append(f.comments, body)
	return fmt.Sprintf("note-%d", len(f.comments)), nil
}

func (f *fakePlatform) MergeCR(_ context.Context, _, _, number string, _ provider.MergeCROptions) (*model.ChangeRequest, error) {
	f.merged = true
	return &model.ChangeRequest{Number: number, State: model.CRStateMerged}, nil
}
