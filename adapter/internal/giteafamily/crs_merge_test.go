package giteafamily

import (
	"context"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

type fakePRPort struct {
	mergeStatus int
	mergeErr    error
	pr          *FamilyPullRequest
	list        []*FamilyPullRequest
	editOpts    FamilyEditPullRequestOption
}

func (f *fakePRPort) CreatePullRequest(context.Context, string, string, FamilyCreatePullRequestOption) (*FamilyPullRequest, error) {
	return f.pr, nil
}
func (f *fakePRPort) GetPullRequest(context.Context, string, string, int64) (*FamilyPullRequest, error) {
	return f.pr, nil
}
func (f *fakePRPort) ListPullRequests(context.Context, string, string, FamilyListPullRequestsOptions) ([]*FamilyPullRequest, *int, error) {
	total := len(f.list)
	return f.list, &total, nil
}
func (f *fakePRPort) MergePullRequest(context.Context, string, string, int64, FamilyMergePullRequestOption) (int, error) {
	return f.mergeStatus, f.mergeErr
}
func (f *fakePRPort) EditPullRequest(_ context.Context, _ string, _ string, _ int64, opt FamilyEditPullRequestOption) (*FamilyPullRequest, error) {
	f.editOpts = opt
	return f.pr, nil
}
func (f *fakePRPort) ListPullRequestCommits(context.Context, string, string, int64, ListOptions) ([]*Commit, error) {
	return nil, nil
}

func TestMergeCR_Non2xxWithoutErrorIsFailure(t *testing.T) {
	// go-gitea 对空 diff PR 的 405 不置 err——若只看 err 会把"未合并"当成功，
	// 上层状态机谎报 MERGED（实测 bug）。非 2xx 必须转错误。
	fam := &Family{Platform: model.PlatformGitea}
	port := &fakePRPort{
		mergeStatus: 405,
		mergeErr:    nil,
		pr:          &FamilyPullRequest{Index: 1, State: "open"},
	}
	cr, err := MergeCR(context.Background(), *fam, port, "o", "r", "1", provider.MergeCROptions{})
	if err == nil {
		t.Fatalf("expected error for HTTP 405 merge, got success cr=%+v", cr)
	}
}

func TestMergeCR_405AlreadyMergedRecovers(t *testing.T) {
	fam := &Family{Platform: model.PlatformGitea}
	port := &fakePRPort{
		mergeStatus: 405,
		mergeErr:    nil,
		pr:          &FamilyPullRequest{Index: 1, State: "closed", HasMerged: true},
	}
	cr, err := MergeCR(context.Background(), *fam, port, "o", "r", "1", provider.MergeCROptions{})
	if err != nil {
		t.Fatalf("405 on already-merged PR should recover, got err=%v", err)
	}
	if cr == nil {
		t.Fatal("expected CR on recovery")
	}
}

func TestMergeCR_2xxSucceeds(t *testing.T) {
	fam := &Family{Platform: model.PlatformGitea}
	port := &fakePRPort{
		mergeStatus: 200,
		pr:          &FamilyPullRequest{Index: 1, State: "closed", HasMerged: true},
	}
	if _, err := MergeCR(context.Background(), *fam, port, "o", "r", "1", provider.MergeCROptions{}); err != nil {
		t.Fatalf("200 merge should succeed, got %v", err)
	}
}

// TestUpdateCR_AssigneesPassThrough locks the family engine's assignee
// plumbing: opts.Assignees lands on the PR edit body verbatim, and the
// empty/nil case must not reach the port at all (UpdateCROptions semantics:
// empty = unchanged).
func TestUpdateCR_AssigneesPassThrough(t *testing.T) {
	fam := &Family{Platform: model.PlatformGitea}
	port := &fakePRPort{pr: &FamilyPullRequest{Index: 1, State: "open"}}

	if _, err := UpdateCR(context.Background(), *fam, port, "o", "r", "1",
		provider.UpdateCROptions{Assignees: []string{"alice", "bob"}}); err != nil {
		t.Fatalf("UpdateCR: %v", err)
	}
	if len(port.editOpts.Assignees) != 2 || port.editOpts.Assignees[0] != "alice" || port.editOpts.Assignees[1] != "bob" {
		t.Fatalf("edit opts assignees = %v, want [alice bob]", port.editOpts.Assignees)
	}

	port.editOpts = FamilyEditPullRequestOption{}
	if _, err := UpdateCR(context.Background(), *fam, port, "o", "r", "1",
		provider.UpdateCROptions{}); err != nil {
		t.Fatalf("UpdateCR empty: %v", err)
	}
	if len(port.editOpts.Assignees) > 0 {
		t.Fatalf("empty opts.Assignees must not reach the port, got %v", port.editOpts.Assignees)
	}
}

// TestListCRs_PostFiltersBranches pins the unified branch filters: the family
// list endpoint has no head-ref filter, and the adapter used to ignore both
// options entirely, silently widening the caller's scope.
func TestListCRs_PostFiltersBranches(t *testing.T) {
	fam := &Family{Platform: model.PlatformGitea}
	port := &fakePRPort{list: []*FamilyPullRequest{
		{Index: 1, State: "open", Head: &FamilyPRBranchInfo{Ref: "feature"}, Base: &FamilyPRBranchInfo{Ref: "main"}},
		{Index: 2, State: "open", Head: &FamilyPRBranchInfo{Ref: "other"}, Base: &FamilyPRBranchInfo{Ref: "main"}},
		{Index: 3, State: "open", Head: &FamilyPRBranchInfo{Ref: "feature"}, Base: &FamilyPRBranchInfo{Ref: "dev"}},
	}}

	numbers := func(crs []*model.ChangeRequest) []string {
		out := make([]string, 0, len(crs))
		for _, cr := range crs {
			out = append(out, cr.Number)
		}
		return out
	}

	crs, _, err := ListCRs(context.Background(), *fam, port, provider.ListCROptions{
		Owner: "o", Repo: "r", SourceBranch: "feature",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(crs); len(got) != 2 || got[0] != "1" || got[1] != "3" {
		t.Fatalf("SourceBranch=feature -> %v, want [1 3]", got)
	}

	crs, _, err = ListCRs(context.Background(), *fam, port, provider.ListCROptions{
		Owner: "o", Repo: "r", TargetBranch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(crs); len(got) != 2 || got[0] != "1" || got[1] != "2" {
		t.Fatalf("TargetBranch=main -> %v, want [1 2]", got)
	}

	crs, _, err = ListCRs(context.Background(), *fam, port, provider.ListCROptions{
		Owner: "o", Repo: "r", SourceBranch: "feature", TargetBranch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(crs); len(got) != 1 || got[0] != "1" {
		t.Fatalf("Source+Target -> %v, want [1]", got)
	}
}
