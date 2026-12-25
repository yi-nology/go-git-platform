package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/model/projection"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- core: repos, branches, files, CR reads ---

type ownerRepo struct {
	Owner string `json:"owner" jsonschema:"repository owner (organization or user)"`
	Repo  string `json:"repo" jsonschema:"repository name"`
}

type getRepoOut struct {
	Repo *model.PlatformRepo `json:"repo"`
}

type listReposIn struct {
	Owner   string `json:"owner" jsonschema:"list repositories owned by this account"`
	Page    int    `json:"page,omitempty" jsonschema:"1-based page number"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
}

type getFileIn struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Path  string `json:"path" jsonschema:"file path inside the repository"`
	Ref   string `json:"ref,omitempty" jsonschema:"branch, tag or sha; empty = default branch"`
}

type getFileOut struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type listBranchesIn ownerRepo

type listBranchesOut struct {
	Branches []*model.PlatformBranch `json:"branches"`
}

type listCRsIn struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	State   string `json:"state,omitempty" jsonschema:"open|opened|closed|merged|all; open = opened; empty = no filter (all states)"`
	Page    int    `json:"page,omitempty"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	// Fields trims every CR to the selected projection paths (e.g.
	// ["number","title","head.ref"]); empty returns full CRs. Use this
	// to keep large listings inside your context budget.
	Fields []string `json:"fields,omitempty"`
}

type listCRsOut struct {
	Total int                    `json:"total"`
	CRs   []*model.ChangeRequest `json:"crs,omitempty"`
	// Projected carries the trimmed documents when fields was given.
	Projected []map[string]any `json:"projected,omitempty"`
}

// getCRIn addresses one change request (and doubles as the issue getter's
// input shape).
type getCRIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number string `json:"number" jsonschema:"change request number"`
}

type getCommitIn struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	SHA   string `json:"sha"`
}

type listCommitsIn struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	// Branch restricts the listing to one branch; empty = default branch.
	Branch  string `json:"branch,omitempty"`
	Page    int    `json:"page,omitempty"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
}

// validCRStates gates the list filter at the tool boundary so a typo
// surfaces as a readable tool error instead of a platform-side 4xx.
// "open" is accepted as an alias of the unified model.CRStateOpened
// ("opened"); normalizeCRState maps it before ListCROptions is built.
var validCRStates = map[string]bool{
	"open": true, "opened": true, "closed": true, "merged": true, "all": true,
}

// normalizeCRState maps the tool's accepted state vocabulary onto the unified
// model.CRState tokens the backends filter on. "open" normalizes to
// model.CRStateOpened: storing the raw "open" made GitLab/工蜂 send an
// unknown token and GitHub/Gitea/Gitee/GitCode drop the filter entirely, so
// an open-only listing returned closed/merged CRs (issue #280). "all" passes
// through unchanged — backends without an explicit all token treat it as no
// filter, which is the same result set.
func normalizeCRState(s string) model.CRState {
	if s == "open" {
		return model.CRStateOpened
	}
	return model.CRState(s)
}

func registerCore(s *mcp.Server, st *state) {
	add(s, st, "get_repo", "Get repository", "Fetch one repository's metadata.", false, func(ctx context.Context, in ownerRepo) (getRepoOut, error) {
		repo, err := st.p.GetRepo(ctx, in.Owner, in.Repo)
		return getRepoOut{Repo: repo}, err
	})

	add(s, st, "list_repos", "List repositories", "List the repositories owned by an account.", false, func(ctx context.Context, in listReposIn) ([]*model.PlatformRepo, error) {
		return st.p.ListRepos(ctx, provider.ListRepoOptions{Owner: in.Owner, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)})
	})

	add(s, st, "get_file", "Get file content", "Read one file from the repository at a ref (empty = default branch).", false, func(ctx context.Context, in getFileIn) (getFileOut, error) {
		content, err := st.p.GetFileContent(ctx, in.Owner, in.Repo, in.Path, in.Ref)
		return getFileOut{Path: in.Path, Content: content}, err
	})

	add(s, st, "list_branches", "List branches", "List the branches of a repository.", false, func(ctx context.Context, in listBranchesIn) (listBranchesOut, error) {
		branches, err := st.p.ListBranches(ctx, in.Owner, in.Repo)
		return listBranchesOut{Branches: branches}, err
	})

	add(s, st, "list_crs", "List change requests", "List pull/merge requests of a repository, optionally trimmed to the given fields to save context.", false, func(ctx context.Context, in listCRsIn) (listCRsOut, error) {
		if in.State != "" && !validCRStates[in.State] {
			return listCRsOut{}, oekiterrors.Newf("invalid state %q (open|opened|closed|merged|all)", in.State)
		}
		opts := provider.ListCROptions{Owner: in.Owner, Repo: in.Repo, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)}
		if in.State != "" {
			opts.State = normalizeCRState(in.State)
		}
		crs, total, err := st.p.ListCRs(ctx, opts)
		if err != nil {
			return listCRsOut{}, err
		}
		// total is nil when the platform reported no authoritative count;
		// the tool surface renders that as 0 (combined with len(crs) the
		// model can tell a full page from an unknown total).
		totalCount := 0
		if total != nil {
			totalCount = *total
		}
		if len(in.Fields) == 0 {
			return listCRsOut{Total: totalCount, CRs: crs}, nil
		}
		trimmed, err := projection.ProjectList(crs, in.Fields...)
		if err != nil {
			return listCRsOut{}, err
		}
		return listCRsOut{Total: totalCount, Projected: trimmed}, nil
	})

	add(s, st, "get_cr", "Get change request", "Fetch one pull/merge request with its full metadata.", false, func(ctx context.Context, in getCRIn) (*model.ChangeRequest, error) {
		return st.p.GetCR(ctx, in.Owner, in.Repo, in.Number)
	})

	add(s, st, "get_cr_files", "Get change request files", "List the files changed by a pull/merge request with patch text.", false, func(ctx context.Context, in getCRIn) ([]*model.ChangedFile, error) {
		return st.p.GetCRFiles(ctx, in.Owner, in.Repo, in.Number)
	})

	add(s, st, "get_commit", "Get commit", "Fetch one commit's metadata, message, and files.", false, func(ctx context.Context, in getCommitIn) (*model.CommitInfo, error) {
		return st.p.GetCommit(ctx, in.Owner, in.Repo, in.SHA)
	})

	add(s, st, "list_commits", "List commits", "List a repository's commits (newest first), optionally on one branch.", false, func(ctx context.Context, in listCommitsIn) ([]*model.CommitInfo, error) {
		return st.p.ListCommits(ctx, in.Owner, in.Repo, provider.ListCommitsOptions{Branch: in.Branch, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)})
	})
}
