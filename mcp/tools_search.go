package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- search ---

type searchReposIn struct {
	Query   string `json:"query" jsonschema:"platform search query"`
	Page    int    `json:"page,omitempty"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
}

type searchReposOut struct {
	Total int                       `json:"total"`
	Repos []*model.SearchRepoResult `json:"repos"`
}

type searchIssuesIn struct {
	Query   string `json:"query" jsonschema:"platform search query"`
	Page    int    `json:"page,omitempty"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
}

type searchIssuesOut struct {
	Total  int                        `json:"total"`
	Issues []*model.SearchIssueResult `json:"issues"`
}

type searchUsersIn struct {
	Query   string `json:"query" jsonschema:"platform search query"`
	Page    int    `json:"page,omitempty"`
	PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
}

type searchUsersOut struct {
	Total int                       `json:"total"`
	Users []*model.SearchUserResult `json:"users"`
}

func registerSearch(s *mcp.Server, st *state) {
	sm, ok := st.p.(provider.SearchManager)
	if !ok {
		return
	}

	add(s, st, "search_repositories", "Search repositories", "Search repositories by query.", false, func(ctx context.Context, in searchReposIn) (searchReposOut, error) {
		repos, total, err := sm.SearchRepos(ctx, provider.SearchReposOptions{Query: in.Query, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)})
		if err != nil {
			return searchReposOut{}, err
		}
		t := 0
		if total != nil {
			t = *total
		}
		return searchReposOut{Total: t, Repos: repos}, nil
	})

	add(s, st, "search_issues", "Search issues", "Search issues and pull/merge requests across repositories by query.", false, func(ctx context.Context, in searchIssuesIn) (searchIssuesOut, error) {
		issues, total, err := sm.SearchIssues(ctx, provider.SearchIssuesOptions{Query: in.Query, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)})
		if err != nil {
			return searchIssuesOut{}, err
		}
		t := 0
		if total != nil {
			t = *total
		}
		return searchIssuesOut{Total: t, Issues: issues}, nil
	})

	add(s, st, "search_users", "Search users", "Search users and organizations by query.", false, func(ctx context.Context, in searchUsersIn) (searchUsersOut, error) {
		users, total, err := sm.SearchUsers(ctx, provider.SearchUsersOptions{Query: in.Query, Page: pageNum(in.Page), PerPage: perPage(in.PerPage)})
		if err != nil {
			return searchUsersOut{}, err
		}
		t := 0
		if total != nil {
			t = *total
		}
		return searchUsersOut{Total: t, Users: users}, nil
	})
}
