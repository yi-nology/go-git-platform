package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/model/projection"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- issues ---

type listIssuesIn struct {
	Owner   string   `json:"owner"`
	Repo    string   `json:"repo"`
	State   string   `json:"state,omitempty" jsonschema:"open|closed|all; empty = no filter (all states)"`
	Page    int      `json:"page,omitempty"`
	PerPage int      `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	Fields  []string `json:"fields,omitempty" jsonschema:"projection paths (e.g. [\"number\",\"title\"]) to trim each issue"`
}

type listIssuesOut struct {
	// Count is the number of issues in THIS page (the provider contract
	// returns len(issues) for the served page, not a platform total). Do
	// not read it as an authoritative total: continue until a short page.
	Count     int              `json:"count"`
	Issues    []*model.Issue   `json:"issues,omitempty"`
	Projected []map[string]any `json:"projected,omitempty"`
}

type createIssueIn struct {
	Owner  string   `json:"owner"`
	Repo   string   `json:"repo"`
	Title  string   `json:"title"`
	Body   string   `json:"body,omitempty"`
	Labels []string `json:"labels,omitempty"`
}

type addIssueCommentIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number string `json:"number"`
	Body   string `json:"body"`
}

type deleteIssueCommentIn struct {
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    string `json:"number"`
	CommentID int64  `json:"comment_id"`
}

type deleteIssueCommentOut struct {
	Deleted bool `json:"deleted"`
}

type closeIssueIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number string `json:"number"`
}

// validIssueStates gates the list filter at the tool boundary so a typo
// surfaces as a readable tool error instead of a platform-side 4xx.
var validIssueStates = map[string]bool{
	"open": true, "closed": true, "all": true,
}

func registerIssues(s *mcp.Server, st *state) {
	im, ok := st.p.(provider.IssueManager)
	if !ok {
		return
	}

	add(s, st, "list_issues", "List issues", "List issues of a repository, optionally trimmed to the given fields.", false, func(ctx context.Context, in listIssuesIn) (listIssuesOut, error) {
		if in.State != "" && !validIssueStates[in.State] {
			return listIssuesOut{}, oekiterrors.Newf("invalid state %q (open|closed|all)", in.State)
		}
		opts := provider.ListIssuesOptions{Owner: in.Owner, Repo: in.Repo, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)}
		if in.State != "" {
			opts.State = model.IssueState(in.State)
		}
		issues, count, err := im.ListIssues(ctx, opts)
		if err != nil {
			return listIssuesOut{}, err
		}
		if len(in.Fields) == 0 {
			return listIssuesOut{Count: count, Issues: issues}, nil
		}
		trimmed, err := projection.ProjectList(issues, in.Fields...)
		if err != nil {
			return listIssuesOut{}, err
		}
		return listIssuesOut{Count: count, Projected: trimmed}, nil
	})

	add(s, st, "get_issue", "Get issue", "Fetch one issue with its full metadata.", false, func(ctx context.Context, in getCRIn) (*model.Issue, error) {
		return im.GetIssue(ctx, in.Owner, in.Repo, in.Number)
	})

	add(s, st, "create_issue", "Create issue", "Open a new issue.", true, func(ctx context.Context, in createIssueIn) (*model.Issue, error) {
		return im.CreateIssue(ctx, provider.CreateIssueOptions{
			Owner: in.Owner, Repo: in.Repo, Title: in.Title, Body: in.Body, Labels: in.Labels,
		})
	})

	add(s, st, "add_issue_comment", "Comment on issue", "Add a comment to an issue.", true, func(ctx context.Context, in addIssueCommentIn) (*model.IssueComment, error) {
		return im.CreateIssueComment(ctx, in.Owner, in.Repo, in.Number, in.Body)
	})

	add(s, st, "delete_issue_comment", "Delete issue comment", "Delete one comment by its ID (permanent; the platform only lets the comment's author delete).", true, func(ctx context.Context, in deleteIssueCommentIn) (deleteIssueCommentOut, error) {
		if err := im.DeleteIssueComment(ctx, in.Owner, in.Repo, in.Number, in.CommentID); err != nil {
			return deleteIssueCommentOut{}, err
		}
		return deleteIssueCommentOut{Deleted: true}, nil
	})

	add(s, st, "close_issue", "Close issue", "Close an issue.", true, func(ctx context.Context, in closeIssueIn) (*model.Issue, error) {
		return im.CloseIssue(ctx, in.Owner, in.Repo, in.Number)
	})
}
