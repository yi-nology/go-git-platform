package gitea

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	gitea "gitea.dev/sdk"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/adapter/internal/giteafamily"
	"github.com/yi-nology/go-git-platform/provider"
)

// withStatus threads the HTTP status the SDK response carries into err so
// the family engine's provider.Wrap can classify sentinels
// (IsNotFound/IsRateLimited/IsConflict...). The gitea SDK flattens every
// non-2xx into a plain-text error (client.go statusCodeToErr), so the
// response object is the only status source; adapters must not discard it
// (issue #55). A nil resp / nil err passes through unchanged.
func withStatus(err error, resp *gitea.Response) error {
	if err == nil || resp == nil || resp.Response == nil {
		return err
	}
	return provider.WrapStatusError(err, resp.Response.StatusCode)
}

// sdkPorts adapts the gitea SDK to the family engine's ports. The gitea SDK
// is the family's upstream vocabulary, so the adapters are direct
// delegation apart from trimming the unused *Response returns and projecting
// the few wire fields the engine consumes. baseURL/httpClient mirror the
// SDK's own wiring for the few endpoints whose SDK body cannot express the
// wire contract (e.g. milestone edits that must omit unspecified fields —
// issue #230); requests sent through httpClient still ride the shared
// auth/retry/redirect pipeline.
type sdkPorts struct {
	c          *gitea.Client
	baseURL    string
	httpClient *http.Client
}

// --- giteafamily.HookPort ---

func (s sdkPorts) CreateRepoHook(ctx context.Context, owner, repo string, opt giteafamily.CreateHookOption) (*giteafamily.Hook, error) {
	h, resp, err := s.c.Hooks.CreateRepoHook(ctx, owner, repo, gitea.CreateHookOption{
		Type:   gitea.HookType(opt.Type),
		Config: opt.Config,
		Events: opt.Events,
		Active: opt.Active,
	})
	return familyHook(h), withStatus(err, resp)
}

func (s sdkPorts) DeleteRepoHook(ctx context.Context, owner, repo string, id int64) error {
	resp, err := s.c.Hooks.DeleteRepoHook(ctx, owner, repo, id)
	return withStatus(err, resp)
}

func (s sdkPorts) ListRepoHooks(ctx context.Context, owner, repo string, opt giteafamily.ListHooksOptions) ([]*giteafamily.Hook, error) {
	list, resp, err := s.c.Hooks.ListRepoHooks(ctx, owner, repo, gitea.ListHooksOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyHooks(list), withStatus(err, resp)
}

func (s sdkPorts) GetRepoHook(ctx context.Context, owner, repo string, id int64) (*giteafamily.Hook, int, error) {
	h, resp, err := s.c.Hooks.GetRepoHook(ctx, owner, repo, id)
	return familyHook(h), responseStatus(resp), err
}

// responseStatus threads the HTTP status out of the family SDK response for
// the ports that classify on it (404 fallbacks, familyError).
func responseStatus(resp *gitea.Response) int {
	if resp == nil || resp.Response == nil {
		return 0
	}
	return resp.Response.StatusCode
}

func (s sdkPorts) EditRepoHook(ctx context.Context, owner, repo string, id int64, opt giteafamily.EditHookOption) (*giteafamily.Hook, error) {
	// The gitea SDK's edit returns no body either; the engine hydrates the
	// updated hook with a follow-up GetRepoHook.
	resp, err := s.c.Hooks.EditRepoHook(ctx, owner, repo, id, gitea.EditHookOption{
		Config: opt.Config,
		Events: opt.Events,
	})
	return nil, withStatus(err, resp)
}

func familyHook(h *gitea.Hook) *giteafamily.Hook {
	if h == nil {
		return nil
	}
	return &giteafamily.Hook{ID: h.ID, Config: h.Config, Events: h.Events}
}

func familyHooks(list []*gitea.Hook) []*giteafamily.Hook {
	out := make([]*giteafamily.Hook, 0, len(list))
	for _, h := range list {
		out = append(out, familyHook(h))
	}
	return out
}

// --- giteafamily.DeployKeyPort ---

func (s sdkPorts) ListDeployKeys(ctx context.Context, owner, repo string, opt giteafamily.ListDeployKeysOptions) ([]*giteafamily.DeployKey, error) {
	list, resp, err := s.c.Repositories.ListDeployKeys(ctx, owner, repo, gitea.ListDeployKeysOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyDeployKeys(list), withStatus(err, resp)
}

func (s sdkPorts) CreateDeployKey(ctx context.Context, owner, repo string, opt giteafamily.CreateKeyOption) (*giteafamily.DeployKey, error) {
	k, resp, err := s.c.Repositories.CreateDeployKey(ctx, owner, repo, gitea.CreateKeyOption{
		Title:    opt.Title,
		Key:      opt.Key,
		ReadOnly: opt.ReadOnly,
	})
	return familyDeployKey(k), withStatus(err, resp)
}

func (s sdkPorts) DeleteDeployKey(ctx context.Context, owner, repo string, keyID int64) error {
	resp, err := s.c.Repositories.DeleteDeployKey(ctx, owner, repo, keyID)
	return withStatus(err, resp)
}

func familyDeployKey(k *gitea.DeployKey) *giteafamily.DeployKey {
	if k == nil {
		return nil
	}
	return &giteafamily.DeployKey{ID: k.ID, Title: k.Title, Key: k.Key, ReadOnly: k.ReadOnly}
}

func familyDeployKeys(list []*gitea.DeployKey) []*giteafamily.DeployKey {
	out := make([]*giteafamily.DeployKey, 0, len(list))
	for _, k := range list {
		out = append(out, familyDeployKey(k))
	}
	return out
}

// --- giteafamily.MilestonePort ---

func (s sdkPorts) ListMilestones(ctx context.Context, owner, repo string, opt giteafamily.ListMilestoneOption) ([]*giteafamily.Milestone, error) {
	listOpts := gitea.ListMilestoneOption{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		State:       gitea.StateType(opt.State),
	}
	list, resp, err := s.c.Repositories.ListMilestones(ctx, owner, repo, listOpts)
	return familyMilestones(list), withStatus(err, resp)
}

func (s sdkPorts) GetMilestone(ctx context.Context, owner, repo string, id int64) (*giteafamily.Milestone, error) {
	m, resp, err := s.c.Repositories.GetMilestone(ctx, owner, repo, id)
	return familyMilestone(m), withStatus(err, resp)
}

func (s sdkPorts) CreateMilestone(ctx context.Context, owner, repo string, opt giteafamily.CreateMilestoneOption) (*giteafamily.Milestone, error) {
	m, resp, err := s.c.Repositories.CreateMilestone(ctx, owner, repo, gitea.CreateMilestoneOption{
		Title:       opt.Title,
		Description: opt.Description,
		Deadline:    opt.Deadline,
	})
	return familyMilestone(m), withStatus(err, resp)
}

// EditMilestone edits a milestone through an explicit-field raw PATCH.
//
// The SDK's EditMilestoneOption carries no omitempty on any field, so a nil
// Deadline marshals to "due_on":null and Gitea ≥1.23 parses due_on
// unconditionally — a title-only update wipes the existing deadline
// (issue #230, data loss). Sending only the fields the caller set keeps
// unspecified keys off the wire entirely; the request rides the same
// httpClient (auth/retry/redirect pipeline) the SDK uses.
func (s sdkPorts) EditMilestone(ctx context.Context, owner, repo string, id int64, opt giteafamily.EditMilestoneOption) (*giteafamily.Milestone, error) {
	payload := map[string]any{}
	if opt.Title != "" {
		payload["title"] = opt.Title
	}
	if opt.Description != nil {
		payload["description"] = *opt.Description
	}
	if opt.State != nil {
		payload["state"] = *opt.State
	}
	if opt.Deadline != nil {
		payload["due_on"] = *opt.Deadline
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "gitea: marshal milestone edit")
	}
	u := s.baseURL + "/api/v1/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/milestones/" + strconv.FormatInt(id, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, provider.WrapStatusError(
			oekiterrors.Newf("gitea milestone edit: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail))),
			resp.StatusCode)
	}
	var m gitea.Milestone
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, provider.WrapStatusError(oekiterrors.Wrap(err, "gitea: decode milestone edit response"), resp.StatusCode)
	}
	return familyMilestone(&m), nil
}

func (s sdkPorts) DeleteMilestone(ctx context.Context, owner, repo string, id int64) error {
	resp, err := s.c.Repositories.DeleteMilestone(ctx, owner, repo, id)
	return withStatus(err, resp)
}

func familyMilestone(m *gitea.Milestone) *giteafamily.Milestone {
	if m == nil {
		return nil
	}
	return &giteafamily.Milestone{
		ID:          m.ID,
		Title:       m.Title,
		Description: m.Description,
		State:       string(m.State),
		Deadline:    m.Deadline,
	}
}

func familyMilestones(list []*gitea.Milestone) []*giteafamily.Milestone {
	out := make([]*giteafamily.Milestone, 0, len(list))
	for _, m := range list {
		out = append(out, familyMilestone(m))
	}
	return out
}

// --- giteafamily.LabelPort ---

func (s sdkPorts) ListRepoLabels(ctx context.Context, owner, repo string, opt giteafamily.ListLabelsOptions) ([]*giteafamily.Label, error) {
	list, resp, err := s.c.Repositories.ListRepoLabels(ctx, owner, repo, gitea.ListLabelsOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyLabels(list), withStatus(err, resp)
}

func (s sdkPorts) CreateLabel(ctx context.Context, owner, repo string, opt giteafamily.CreateLabelOption) (*giteafamily.Label, error) {
	l, resp, err := s.c.Repositories.CreateLabel(ctx, owner, repo, gitea.CreateLabelOption{
		Name:        opt.Name,
		Color:       opt.Color,
		Description: opt.Description,
	})
	return familyLabel(l), withStatus(err, resp)
}

func (s sdkPorts) EditLabel(ctx context.Context, owner, repo string, id int64, opt giteafamily.EditLabelOption) (*giteafamily.Label, error) {
	l, resp, err := s.c.Repositories.EditLabel(ctx, owner, repo, id, gitea.EditLabelOption{
		Name:        opt.Name,
		Color:       opt.Color,
		Description: opt.Description,
	})
	return familyLabel(l), withStatus(err, resp)
}

func (s sdkPorts) DeleteLabel(ctx context.Context, owner, repo string, id int64) error {
	resp, err := s.c.Repositories.DeleteLabel(ctx, owner, repo, id)
	return withStatus(err, resp)
}

func familyLabel(l *gitea.Label) *giteafamily.Label {
	if l == nil {
		return nil
	}
	return &giteafamily.Label{ID: l.ID, Name: l.Name, Color: l.Color, Description: l.Description}
}

func familyLabels(list []*gitea.Label) []*giteafamily.Label {
	out := make([]*giteafamily.Label, 0, len(list))
	for _, l := range list {
		out = append(out, familyLabel(l))
	}
	return out
}

// --- giteafamily.BranchPort ---

func (s sdkPorts) ListRepoBranches(ctx context.Context, owner, repo string, opt giteafamily.ListRepoBranchesOptions) ([]*giteafamily.Branch, error) {
	list, resp, err := s.c.Repositories.ListRepoBranches(ctx, owner, repo, gitea.ListRepoBranchesOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	out := make([]*giteafamily.Branch, 0, len(list))
	for _, b := range list {
		if b != nil {
			out = append(out, &giteafamily.Branch{Name: b.Name})
		}
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) CreateBranch(ctx context.Context, owner, repo string, opt giteafamily.CreateBranchOption) (*giteafamily.Branch, error) {
	b, resp, err := s.c.Repositories.CreateBranch(ctx, owner, repo, gitea.CreateBranchOption{
		BranchName:    opt.BranchName,
		OldBranchName: opt.OldBranchName,
	})
	if b == nil {
		return nil, withStatus(err, resp)
	}
	return &giteafamily.Branch{Name: b.Name}, withStatus(err, resp)
}

func (s sdkPorts) DeleteRepoBranch(ctx context.Context, owner, repo, branch string) error {
	_, resp, err := s.c.Repositories.DeleteRepoBranch(ctx, owner, repo, branch)
	return withStatus(err, resp)
}

// --- giteafamily.CollaboratorPort ---

func (s sdkPorts) ListCollaborators(ctx context.Context, owner, repo string, opt giteafamily.ListCollaboratorsOptions) ([]*giteafamily.User, error) {
	list, resp, err := s.c.Repositories.ListCollaborators(ctx, owner, repo, gitea.ListCollaboratorsOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyUsers(list), withStatus(err, resp)
}

func (s sdkPorts) CollaboratorPermission(ctx context.Context, owner, repo, username string) (string, error) {
	perm, resp, err := s.c.Repositories.CollaboratorPermission(ctx, owner, repo, username)
	if perm == nil {
		return "", withStatus(err, resp)
	}
	return string(perm.Permission), withStatus(err, resp)
}

func (s sdkPorts) AddCollaborator(ctx context.Context, owner, repo, username string, opt giteafamily.AddCollaboratorOption) error {
	aco := gitea.AddCollaboratorOption{}
	if opt.Permission != nil {
		perm := gitea.AccessMode(*opt.Permission)
		aco.Permission = &perm
	}
	resp, err := s.c.Repositories.AddCollaborator(ctx, owner, repo, username, aco)
	return withStatus(err, resp)
}

func (s sdkPorts) DeleteCollaborator(ctx context.Context, owner, repo, username string) error {
	resp, err := s.c.Repositories.DeleteCollaborator(ctx, owner, repo, username)
	return withStatus(err, resp)
}

func familyUsers(list []*gitea.User) []*giteafamily.User {
	out := make([]*giteafamily.User, 0, len(list))
	for _, u := range list {
		if u != nil {
			out = append(out, familyUser(u))
		}
	}
	return out
}

func familyUser(u *gitea.User) *giteafamily.User {
	if u == nil {
		return nil
	}
	return &giteafamily.User{ID: u.ID, UserName: u.UserName, FullName: u.FullName, AvatarURL: u.AvatarURL}
}

// --- giteafamily.RepoStatsPort ---

func (s sdkPorts) ListForks(ctx context.Context, owner, repo string, opt giteafamily.ListForksOptions) ([]*giteafamily.Repo, error) {
	list, resp, err := s.c.Repositories.ListForks(ctx, owner, repo, gitea.ListForksOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyRepos(list), withStatus(err, resp)
}

func (s sdkPorts) ListRepoStargazers(ctx context.Context, owner, repo string, opt giteafamily.ListStargazersOptions) ([]*giteafamily.User, error) {
	list, resp, err := s.c.Repositories.ListRepoStargazers(ctx, owner, repo, gitea.ListStargazersOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyUsers(list), withStatus(err, resp)
}

func familyRepo(r *gitea.Repository) *giteafamily.Repo {
	if r == nil {
		return nil
	}
	owner := ""
	if r.Owner != nil {
		owner = r.Owner.UserName
	}
	return &giteafamily.Repo{
		ID:            r.ID,
		FullName:      r.FullName,
		Name:          r.Name,
		OwnerUserName: owner,
		Description:   r.Description,
		CloneURL:      r.CloneURL,
		SSHURL:        r.SSHURL,
		DefaultBranch: r.DefaultBranch,
		Private:       r.Private,
		Archived:      r.Archived,
		Fork:          r.Fork,
		Stars:         r.Stars,
		Language:      r.Language,
		HTMLURL:       r.HTMLURL,
		Forks:         r.Forks,
	}
}

func familyRepos(list []*gitea.Repository) []*giteafamily.Repo {
	out := make([]*giteafamily.Repo, 0, len(list))
	for _, r := range list {
		out = append(out, familyRepo(r))
	}
	return out
}

// --- giteafamily.NotificationPort ---

func (s sdkPorts) ListNotifications(ctx context.Context, opt giteafamily.ListNotificationOptions) ([]*giteafamily.NotificationThread, error) {
	list, resp, err := s.c.Notifications.List(ctx, giteaNotificationListOpt(opt))
	return familyThreads(list), withStatus(err, resp)
}

func (s sdkPorts) ListRepoNotifications(ctx context.Context, owner, repo string, opt giteafamily.ListNotificationOptions) ([]*giteafamily.NotificationThread, error) {
	list, resp, err := s.c.Notifications.ListByRepo(ctx, owner, repo, giteaNotificationListOpt(opt))
	return familyThreads(list), withStatus(err, resp)
}

func (s sdkPorts) MarkNotificationReadByID(ctx context.Context, id int64) error {
	_, resp, err := s.c.Notifications.MarkReadByID(ctx, id)
	return withStatus(err, resp)
}

func (s sdkPorts) MarkNotificationsRead(ctx context.Context, opt giteafamily.MarkNotificationOptions) error {
	_, resp, err := s.c.Notifications.MarkRead(ctx, gitea.MarkNotificationOptions{LastReadAt: opt.LastReadAt})
	return withStatus(err, resp)
}

func (s sdkPorts) MarkRepoNotificationsRead(ctx context.Context, owner, repo string, opt giteafamily.MarkNotificationOptions) error {
	_, resp, err := s.c.Notifications.MarkReadByRepo(ctx, owner, repo, gitea.MarkNotificationOptions{LastReadAt: opt.LastReadAt})
	return withStatus(err, resp)
}

func giteaNotificationListOpt(opt giteafamily.ListNotificationOptions) gitea.ListNotificationOptions {
	lo := gitea.ListNotificationOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		Since:       opt.Since,
	}
	if len(opt.Status) > 0 {
		lo.Status = make([]gitea.NotificationStatus, 0, len(opt.Status))
		for _, st := range opt.Status {
			lo.Status = append(lo.Status, gitea.NotificationStatus(st))
		}
	}
	return lo
}

func familyThread(t *gitea.NotificationThread) *giteafamily.NotificationThread {
	if t == nil {
		return nil
	}
	out := &giteafamily.NotificationThread{ID: t.ID, Unread: t.Unread, UpdatedAt: t.UpdatedAt}
	if t.Repository != nil {
		out.RepoID = t.Repository.ID
		out.RepoFullName = t.Repository.FullName
	}
	if t.Subject != nil {
		out.SubjectTitle = t.Subject.Title
		out.SubjectType = string(t.Subject.Type)
		out.SubjectURL = t.Subject.URL
	}
	return out
}

func familyThreads(list []*gitea.NotificationThread) []*giteafamily.NotificationThread {
	out := make([]*giteafamily.NotificationThread, 0, len(list))
	for _, t := range list {
		out = append(out, familyThread(t))
	}
	return out
}

// --- giteafamily.CommitPort ---

func (s sdkPorts) GetSingleCommit(ctx context.Context, owner, repo, sha string) (*giteafamily.Commit, error) {
	c, resp, err := s.c.Repositories.GetSingleCommit(ctx, owner, repo, sha)
	return familyCommit(c), withStatus(err, resp)
}

func (s sdkPorts) ListRepoCommits(ctx context.Context, owner, repo string, opt giteafamily.ListCommitOptions) ([]*giteafamily.Commit, error) {
	list, resp, err := s.c.Repositories.ListRepoCommits(ctx, owner, repo, gitea.ListCommitOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		SHA:         opt.Branch, // branch/ref filter (issue #231)
	})
	out := make([]*giteafamily.Commit, 0, len(list))
	for _, c := range list {
		out = append(out, familyCommit(c))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) CompareCommits(ctx context.Context, owner, repo, base, head string) (*giteafamily.CompareResult, error) {
	cmp, resp, err := s.c.Repositories.CompareCommits(ctx, owner, repo, base, head)
	if cmp == nil {
		return nil, withStatus(err, resp)
	}
	out := &giteafamily.CompareResult{TotalCommits: cmp.TotalCommits}
	for _, c := range cmp.Commits {
		out.Commits = append(out.Commits, familyCommit(c))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) CreateStatus(ctx context.Context, owner, repo, sha string, opt giteafamily.CreateStatusOption) error {
	_, resp, err := s.c.Repositories.CreateStatus(ctx, owner, repo, sha, gitea.CreateStatusOption{
		State:       gitea.StatusState(opt.State),
		Context:     opt.Context,
		Description: opt.Description,
		TargetURL:   opt.TargetURL,
	})
	return withStatus(err, resp)
}

func familyCommit(c *gitea.Commit) *giteafamily.Commit {
	if c == nil {
		return nil
	}
	out := &giteafamily.Commit{}
	if c.CommitMeta != nil {
		out.SHA = c.CommitMeta.SHA
		out.Created = c.CommitMeta.Created
	}
	if c.RepoCommit != nil {
		out.Message = c.RepoCommit.Message
		if c.RepoCommit.Author != nil {
			out.AuthorName = c.RepoCommit.Author.Name
		}
	}
	return out
}

// --- giteafamily.SearchPort ---

// searchTotal extracts the authoritative result total the platform sends in
// the X-Total-Count / X-Total response header (issue #237). Returns nil when
// the header is absent (or unparsable) and a pointer to the count — including
// 0 — when present.
func searchTotal(resp *gitea.Response) *int {
	if resp == nil || resp.Response == nil {
		return nil
	}
	if t := provider.ParseTotalCountHeader(resp.Header, -1); t >= 0 {
		return &t
	}
	return nil
}

func (s sdkPorts) ListIssuesWithTotal(ctx context.Context, opt giteafamily.FamilyIssueListOption) ([]*giteafamily.Issue, *int, error) {
	list, resp, err := s.c.Issues.ListIssues(ctx, gitea.ListIssueOption{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		KeyWord:     opt.KeyWord,
		State:       gitea.StateType(opt.State),
		AssignedBy:  opt.Assignee,
		Labels:      stringx.SplitCSVNonEmpty(opt.Labels),
		Type:        gitea.IssueType(opt.Type),
	})
	return familyIssues(list), searchTotal(resp), withStatus(err, resp)
}

// ListIssues is the total-less view of ListIssuesWithTotal (SearchPort's
// total-bearing entry point is the WithTotal method, #237).
func (s sdkPorts) ListIssues(ctx context.Context, opt giteafamily.FamilyIssueListOption) ([]*giteafamily.Issue, error) {
	list, _, err := s.ListIssuesWithTotal(ctx, opt)
	return list, err
}

func (s sdkPorts) SearchUsersWithTotal(ctx context.Context, opt giteafamily.SearchUserOptions) ([]*giteafamily.User, *int, error) {
	list, resp, err := s.c.Users.SearchUsers(ctx, gitea.SearchUsersOption{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		KeyWord:     opt.Keyword,
	})
	return familyUsers(list), searchTotal(resp), withStatus(err, resp)
}

func (s sdkPorts) SearchUsers(ctx context.Context, opt giteafamily.SearchUserOptions) ([]*giteafamily.User, error) {
	list, _, err := s.SearchUsersWithTotal(ctx, opt)
	return list, err
}

func familyIssue(i *gitea.Issue) *giteafamily.Issue {
	if i == nil {
		return nil
	}
	out := &giteafamily.Issue{
		ID:       i.ID,
		Index:    i.Index,
		Title:    i.Title,
		Body:     i.Body,
		State:    string(i.State),
		HTMLURL:  i.HTMLURL,
		Created:  i.Created,
		Updated:  i.Updated,
		Closed:   i.Closed,
		Comments: i.Comments,
	}
	if i.Poster != nil {
		out.Poster = familyUser(i.Poster)
	}
	for _, l := range i.Labels {
		out.Labels = append(out.Labels, familyLabel(l))
	}
	for _, a := range i.Assignees {
		out.Assignees = append(out.Assignees, familyUser(a))
	}
	if i.Milestone != nil {
		out.Milestone = &giteafamily.MilestoneRef{ID: i.Milestone.ID, Title: i.Milestone.Title}
	}
	return out
}

func familyIssues(list []*gitea.Issue) []*giteafamily.Issue {
	out := make([]*giteafamily.Issue, 0, len(list))
	for _, i := range list {
		out = append(out, familyIssue(i))
	}
	return out
}

func (s sdkPorts) ListStatuses(ctx context.Context, owner, repo, sha string, opt giteafamily.ListStatusesOption) ([]*giteafamily.Status, error) {
	list, resp, err := s.c.Repositories.ListStatuses(ctx, owner, repo, sha, gitea.ListStatusesOption{ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize}})
	out := make([]*giteafamily.Status, 0, len(list))
	for _, st := range list {
		if st != nil {
			out = append(out, &giteafamily.Status{State: string(st.State), Context: st.Context, Description: st.Description, TargetURL: st.TargetURL})
		}
	}
	return out, withStatus(err, resp)
}

// --- giteafamily.ReviewPort ---

func (s sdkPorts) ListPullReviews(ctx context.Context, owner, repo string, index int64, opt giteafamily.ListPullReviewsOptions) ([]*giteafamily.PullReview, error) {
	list, resp, err := s.c.PullRequests.ListPullReviews(ctx, owner, repo, index, gitea.ListPullReviewsOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	out := make([]*giteafamily.PullReview, 0, len(list))
	for _, r := range list {
		out = append(out, familyReview(r))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) GetPullReview(ctx context.Context, owner, repo string, index, reviewID int64) (*giteafamily.PullReview, error) {
	r, resp, err := s.c.PullRequests.GetPullReview(ctx, owner, repo, index, reviewID)
	return familyReview(r), withStatus(err, resp)
}

func (s sdkPorts) CreatePullReview(ctx context.Context, owner, repo string, index int64, opt giteafamily.CreatePullReviewOption) (*giteafamily.PullReview, error) {
	rc := gitea.CreatePullReviewOptions{
		State:    gitea.ReviewStateType(opt.State),
		Body:     opt.Body,
		CommitID: opt.CommitID,
	}
	for _, c := range opt.Comments {
		rc.Comments = append(rc.Comments, gitea.CreatePullReviewComment{
			Path:       c.Path,
			Body:       c.Body,
			OldLineNum: c.OldLineNum,
			NewLineNum: c.NewLineNum,
		})
	}
	r, resp, err := s.c.PullRequests.CreatePullReview(ctx, owner, repo, index, rc)
	return familyReview(r), withStatus(err, resp)
}

func (s sdkPorts) CreateReviewRequests(ctx context.Context, owner, repo string, index int64, opt giteafamily.PullReviewRequestOptions) error {
	resp, err := s.c.PullRequests.CreateReviewRequests(ctx, owner, repo, index, gitea.PullReviewRequestOptions{Reviewers: opt.Reviewers, TeamReviewers: opt.TeamReviewers})
	return withStatus(err, resp)
}

func (s sdkPorts) DismissPullReview(ctx context.Context, owner, repo string, index, reviewID int64, opt giteafamily.DismissPullReviewOptions) error {
	resp, err := s.c.PullRequests.DismissPullReview(ctx, owner, repo, index, reviewID, gitea.DismissPullReviewOptions{Message: opt.Message})
	return withStatus(err, resp)
}

func familyReview(r *gitea.PullReview) *giteafamily.PullReview {
	if r == nil {
		return nil
	}
	out := &giteafamily.PullReview{
		ID:          r.ID,
		State:       string(r.State),
		Body:        r.Body,
		HTMLURL:     r.HTMLURL,
		SubmittedAt: r.Submitted,
	}
	if r.Reviewer != nil {
		out.Reviewer = familyUser(r.Reviewer)
	}
	return out
}

// --- giteafamily.DiffPort ---

func (s sdkPorts) GetPullRequestDiff(ctx context.Context, owner, repo string, index int64) ([]byte, error) {
	data, resp, err := s.c.PullRequests.GetPullRequestDiff(ctx, owner, repo, index, gitea.PullRequestDiffOptions{})
	return data, withStatus(err, resp)
}

func (s sdkPorts) ListPullRequestFiles(ctx context.Context, owner, repo string, index int64, opt giteafamily.ListPullRequestFilesOptions) ([]*giteafamily.FamilyChangedFile, error) {
	list, resp, err := s.c.PullRequests.ListPullRequestFiles(ctx, owner, repo, index, gitea.ListPullRequestFilesOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	out := make([]*giteafamily.FamilyChangedFile, 0, len(list))
	for _, cf := range list {
		out = append(out, familyChangedFile(cf))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) CreateIssueComment(ctx context.Context, owner, repo string, index int64, opt giteafamily.CreateIssueCommentOption) (*giteafamily.FamilyComment, int, error) {
	c, resp, err := s.c.Issues.CreateIssueComment(ctx, owner, repo, index, gitea.CreateIssueCommentOption{Body: opt.Body})
	status := 0
	if resp != nil && resp.Response != nil {
		status = resp.Response.StatusCode
	}
	return familyComment(c), status, err
}

func (s sdkPorts) DeleteIssueComment(ctx context.Context, owner, repo string, id int64) (int, error) {
	resp, err := s.c.Issues.DeleteIssueComment(ctx, owner, repo, id)
	status := 0
	if resp != nil && resp.Response != nil {
		status = resp.Response.StatusCode
	}
	return status, err
}

func familyChangedFile(cf *gitea.ChangedFile) *giteafamily.FamilyChangedFile {
	if cf == nil {
		return nil
	}
	return &giteafamily.FamilyChangedFile{
		Filename:         cf.Filename,
		PreviousFilename: cf.PreviousFilename,
		Status:           cf.Status,
		Additions:        cf.Additions,
		Deletions:        cf.Deletions,
	}
}

func familyComment(c *gitea.Comment) *giteafamily.FamilyComment {
	if c == nil {
		return nil
	}
	out := &giteafamily.FamilyComment{ID: c.ID, Body: c.Body, CreatedAt: c.Created, UpdatedAt: c.Updated}
	if c.Poster != nil {
		out.Poster = familyUser(c.Poster)
	}
	return out
}

// --- giteafamily.FilePort ---

func (s sdkPorts) GetFile(ctx context.Context, owner, repo, ref, path string) ([]byte, int, error) {
	data, resp, err := s.c.Repositories.GetFile(ctx, owner, repo, ref, path)
	status := 0
	if resp != nil && resp.Response != nil {
		status = resp.Response.StatusCode
	}
	return data, status, err
}

func (s sdkPorts) CreateFile(ctx context.Context, owner, repo, path string, opt giteafamily.FamilyFileOptions) (*giteafamily.FamilyFileResult, int, error) {
	res, resp, err := s.c.Repositories.CreateFile(ctx, owner, repo, path, gitea.CreateFileOptions{
		FileOptions: gitea.FileOptions{Message: opt.Message, BranchName: opt.Branch, Author: gitea.GitIdentity{Name: opt.Author, Email: opt.Email}},
		Content:     opt.Content,
	})
	return familyFileResult(res, responseStatus(resp), err)
}

func (s sdkPorts) UpdateFile(ctx context.Context, owner, repo, path string, opt giteafamily.FamilyFileOptions) (*giteafamily.FamilyFileResult, int, error) {
	res, resp, err := s.c.Repositories.UpdateFile(ctx, owner, repo, path, gitea.UpdateFileOptions{
		FileOptions: gitea.FileOptions{Message: opt.Message, BranchName: opt.Branch, Author: gitea.GitIdentity{Name: opt.Author, Email: opt.Email}},
		SHA:         opt.SHA,
		Content:     opt.Content,
	})
	return familyFileResult(res, responseStatus(resp), err)
}

func (s sdkPorts) DeleteFile(ctx context.Context, owner, repo, path string, opt giteafamily.FamilyFileOptions) (*giteafamily.FamilyFileResult, int, error) {
	resp, err := s.c.Repositories.DeleteFile(ctx, owner, repo, path, gitea.DeleteFileOptions{
		FileOptions: gitea.FileOptions{Message: opt.Message, BranchName: opt.Branch, Author: gitea.GitIdentity{Name: opt.Author, Email: opt.Email}},
		SHA:         opt.SHA,
	})
	status := 0
	sha := ""
	if resp != nil {
		if resp.Response != nil {
			status = resp.Response.StatusCode
		}
		sha = resp.Header.Get("X-Commit-Sha")
	}
	return &giteafamily.FamilyFileResult{CommitSHA: sha}, status, err
}

func familyFileResult(res *gitea.FileResponse, status int, err error) (*giteafamily.FamilyFileResult, int, error) {
	sha := ""
	if res != nil && res.Commit != nil {
		sha = res.Commit.SHA
	}
	return &giteafamily.FamilyFileResult{CommitSHA: sha}, status, err
}

// --- giteafamily.RepoPort ---

func (s sdkPorts) SearchReposWithTotal(ctx context.Context, opt giteafamily.SearchRepoOptions) ([]*giteafamily.Repo, *int, error) {
	list, resp, err := s.c.Repositories.SearchRepos(ctx, gitea.SearchRepoOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		Keyword:     opt.Keyword,
		Sort:        opt.Sort,
		Order:       opt.Order,
	})
	return familyRepos(list), searchTotal(resp), withStatus(err, resp)
}

func (s sdkPorts) SearchRepos(ctx context.Context, opt giteafamily.SearchRepoOptions) ([]*giteafamily.Repo, error) {
	list, _, err := s.SearchReposWithTotal(ctx, opt)
	return list, err
}

func (s sdkPorts) ListMyRepos(ctx context.Context, opt giteafamily.FamilyListReposOptions) ([]*giteafamily.Repo, error) {
	list, resp, err := s.c.Repositories.ListMyRepos(ctx, gitea.ListReposOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyRepos(list), withStatus(err, resp)
}

func (s sdkPorts) ListOrgRepos(ctx context.Context, org string, opt giteafamily.FamilyListReposOptions) ([]*giteafamily.Repo, int, error) {
	list, resp, err := s.c.Repositories.ListOrgRepos(ctx, org, gitea.ListOrgReposOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyRepos(list), responseStatus(resp), err
}

func (s sdkPorts) ListUserRepos(ctx context.Context, user string, opt giteafamily.FamilyListReposOptions) ([]*giteafamily.Repo, int, error) {
	list, resp, err := s.c.Repositories.ListUserRepos(ctx, user, gitea.ListReposOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	return familyRepos(list), responseStatus(resp), err
}

func (s sdkPorts) GetRepo(ctx context.Context, owner, repo string) (*giteafamily.Repo, int, error) {
	r, resp, err := s.c.Repositories.GetRepo(ctx, owner, repo)
	status := 0
	if resp != nil && resp.Response != nil {
		status = resp.Response.StatusCode
	}
	return familyRepo(r), status, err
}

func (s sdkPorts) CreateRepo(ctx context.Context, opt giteafamily.FamilyCreateRepoOption) (*giteafamily.Repo, error) {
	r, resp, err := s.c.Repositories.CreateRepo(ctx, gitea.CreateRepoOption{
		Name:          opt.Name,
		Description:   opt.Description,
		Private:       opt.Private,
		AutoInit:      opt.AutoInit,
		DefaultBranch: opt.DefaultBranch,
	})
	return familyRepo(r), withStatus(err, resp)
}

func (s sdkPorts) CreateOrgRepo(ctx context.Context, org string, opt giteafamily.FamilyCreateRepoOption) (*giteafamily.Repo, error) {
	r, resp, err := s.c.Repositories.CreateOrgRepo(ctx, org, gitea.CreateRepoOption{
		Name:          opt.Name,
		Description:   opt.Description,
		Private:       opt.Private,
		AutoInit:      opt.AutoInit,
		DefaultBranch: opt.DefaultBranch,
	})
	return familyRepo(r), withStatus(err, resp)
}

func (s sdkPorts) CreateFork(ctx context.Context, owner, repo string, opt giteafamily.FamilyForkRepoOption) (*giteafamily.Repo, error) {
	r, resp, err := s.c.Repositories.CreateFork(ctx, owner, repo, gitea.CreateForkOption{
		Organization: opt.Organization,
		Name:         opt.Name,
	})
	return familyRepo(r), withStatus(err, resp)
}

func (s sdkPorts) DeleteRepo(ctx context.Context, owner, repo string) error {
	resp, err := s.c.Repositories.DeleteRepo(ctx, owner, repo)
	return withStatus(err, resp)
}

func (s sdkPorts) EditRepo(ctx context.Context, owner, repo string, opt giteafamily.FamilyEditRepoOption) (*giteafamily.Repo, error) {
	r, resp, err := s.c.Repositories.EditRepo(ctx, owner, repo, gitea.EditRepoOption{
		Name:          opt.Name,
		Description:   opt.Description,
		DefaultBranch: opt.DefaultBranch,
		Private:       opt.Private,
	})
	return familyRepo(r), withStatus(err, resp)
}

// --- giteafamily.IssuePort ---

func (s sdkPorts) ListRepoIssuesWithTotal(ctx context.Context, owner, repo string, opt giteafamily.FamilyIssueListOption) ([]*giteafamily.Issue, *int, error) {
	list, resp, err := s.c.Issues.ListRepoIssues(ctx, owner, repo, gitea.ListIssueOption{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
		KeyWord:     opt.KeyWord,
		State:       gitea.StateType(opt.State),
		AssignedBy:  opt.Assignee,
		Labels:      stringx.SplitCSVNonEmpty(opt.Labels),
		Type:        gitea.IssueType(opt.Type),
	})
	return familyIssues(list), searchTotal(resp), withStatus(err, resp)
}

func (s sdkPorts) ListRepoIssues(ctx context.Context, owner, repo string, opt giteafamily.FamilyIssueListOption) ([]*giteafamily.Issue, error) {
	list, _, err := s.ListRepoIssuesWithTotal(ctx, owner, repo, opt)
	return list, err
}

func (s sdkPorts) GetIssue(ctx context.Context, owner, repo string, index int64) (*giteafamily.Issue, error) {
	i, resp, err := s.c.Issues.GetIssue(ctx, owner, repo, index)
	return familyIssue(i), withStatus(err, resp)
}

func (s sdkPorts) CreateIssue(ctx context.Context, owner, repo string, opt giteafamily.FamilyCreateIssueOption) (*giteafamily.Issue, error) {
	i, resp, err := s.c.Issues.CreateIssue(ctx, owner, repo, gitea.CreateIssueOption{
		Title:     opt.Title,
		Body:      opt.Body,
		Assignees: opt.Assignees,
		Milestone: opt.Milestone,
		Labels:    opt.Labels,
	})
	return familyIssue(i), withStatus(err, resp)
}

func (s sdkPorts) EditIssue(ctx context.Context, owner, repo string, index int64, opt giteafamily.FamilyEditIssueOption) (*giteafamily.Issue, error) {
	edit := gitea.EditIssueOption{Title: opt.Title}
	if opt.Body != nil {
		edit.Body = opt.Body
	}
	if opt.State != nil {
		st := gitea.StateType(*opt.State)
		edit.State = &st
	}
	edit.Assignees = opt.Assignees
	if opt.Milestone != nil {
		edit.Milestone = opt.Milestone
	}
	i, resp, err := s.c.Issues.EditIssue(ctx, owner, repo, index, edit)
	return familyIssue(i), withStatus(err, resp)
}

func (s sdkPorts) ReplaceIssueLabels(ctx context.Context, owner, repo string, index int64, opt giteafamily.IssueLabelsOption) error {
	_, resp, err := s.c.Issues.ReplaceIssueLabels(ctx, owner, repo, index, gitea.IssueLabelsOption{Labels: opt.Labels})
	return withStatus(err, resp)
}

func (s sdkPorts) AddIssueLabels(ctx context.Context, owner, repo string, index int64, opt giteafamily.IssueLabelsOption) error {
	_, resp, err := s.c.Issues.AddIssueLabels(ctx, owner, repo, index, gitea.IssueLabelsOption{Labels: opt.Labels})
	return withStatus(err, resp)
}

func (s sdkPorts) DeleteIssueLabel(ctx context.Context, owner, repo string, index, labelID int64) error {
	resp, err := s.c.Issues.DeleteIssueLabel(ctx, owner, repo, index, labelID)
	return withStatus(err, resp)
}

func (s sdkPorts) ListIssueComments(ctx context.Context, owner, repo string, index int64, opt giteafamily.ListIssueCommentsOptions) ([]*giteafamily.FamilyComment, error) {
	list, resp, err := s.c.Issues.ListIssueComments(ctx, owner, repo, index, gitea.ListIssueCommentOptions{
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	out := make([]*giteafamily.FamilyComment, 0, len(list))
	for _, c := range list {
		out = append(out, familyComment(c))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) EditIssueComment(ctx context.Context, owner, repo string, commentID int64, opt giteafamily.EditIssueCommentOption) (*giteafamily.FamilyComment, error) {
	c, resp, err := s.c.Issues.EditIssueComment(ctx, owner, repo, commentID, gitea.EditIssueCommentOption{Body: opt.Body})
	return familyComment(c), withStatus(err, resp)
}

// --- giteafamily.PRPort ---

func (s sdkPorts) CreatePullRequest(ctx context.Context, owner, repo string, opt giteafamily.FamilyCreatePullRequestOption) (*giteafamily.FamilyPullRequest, error) {
	pr, resp, err := s.c.PullRequests.CreatePullRequest(ctx, owner, repo, gitea.CreatePullRequestOption{
		Head:   opt.Head,
		Base:   opt.Base,
		Title:  opt.Title,
		Body:   opt.Body,
		Labels: opt.Labels, // resolved label IDs (issue #233)
	})
	return familyPR(pr), withStatus(err, resp)
}

func (s sdkPorts) GetPullRequest(ctx context.Context, owner, repo string, index int64) (*giteafamily.FamilyPullRequest, error) {
	pr, resp, err := s.c.PullRequests.GetPullRequest(ctx, owner, repo, index)
	return familyPR(pr), withStatus(err, resp)
}

func (s sdkPorts) ListPullRequests(ctx context.Context, owner, repo string, opt giteafamily.FamilyListPullRequestsOptions) ([]*giteafamily.FamilyPullRequest, int, error) {
	prs, resp, err := s.c.PullRequests.ListRepoPullRequests(ctx, owner, repo, gitea.ListPullRequestsOptions{
		State:       gitea.StateType(opt.State),
		ListOptions: gitea.ListOptions{Page: opt.ListOptions.Page, PageSize: opt.ListOptions.PageSize},
	})
	out := make([]*giteafamily.FamilyPullRequest, 0, len(prs))
	for _, pr := range prs {
		out = append(out, familyPR(pr))
	}
	total := 0
	if resp != nil {
		total = provider.ParseTotalCountHeader(resp.Header, 0)
	}
	return out, total, withStatus(err, resp)
}

func (s sdkPorts) MergePullRequest(ctx context.Context, owner, repo string, index int64, opt giteafamily.FamilyMergePullRequestOption) (int, error) {
	_, resp, err := s.c.PullRequests.MergePullRequest(ctx, owner, repo, index, gitea.MergePullRequestOption{
		Style:                  gitea.MergeStyle(opt.Style),
		Title:                  opt.Title,
		DeleteBranchAfterMerge: opt.DeleteBranchAfterMerge,
	})
	status := 0
	if resp != nil && resp.Response != nil {
		status = resp.Response.StatusCode
	}
	return status, err
}

func (s sdkPorts) EditPullRequest(ctx context.Context, owner, repo string, index int64, opt giteafamily.FamilyEditPullRequestOption) (*giteafamily.FamilyPullRequest, error) {
	edit := gitea.EditPullRequestOption{
		Title: opt.Title,
		Body:  opt.Body,
		Base:  opt.Base,
	}
	if opt.State != nil {
		st := gitea.StateType(*opt.State)
		edit.State = &st
	}
	edit.Assignees = opt.Assignees
	pr, resp, err := s.c.PullRequests.EditPullRequest(ctx, owner, repo, index, edit)
	return familyPR(pr), withStatus(err, resp)
}

// familyPR is the field-by-field projection of the SDK's PullRequest onto
// the engine's wire shape. Gitea carries RequestedReviewers and Draft;
// Forgejo does not (the dialect parameters pick the live subset).
func familyPR(pr *gitea.PullRequest) *giteafamily.FamilyPullRequest {
	if pr == nil {
		return nil
	}
	out := &giteafamily.FamilyPullRequest{
		ID:        pr.ID,
		Index:     pr.Index,
		Title:     pr.Title,
		Body:      pr.Body,
		State:     string(pr.State),
		HTMLURL:   pr.HTMLURL,
		HasMerged: pr.HasMerged,
		Draft:     pr.Draft,
		Merged:    pr.Merged,
		MergeBase: pr.MergeBase,
		Created:   pr.Created,
		Updated:   pr.Updated,
		Closed:    pr.Closed,
	}
	if pr.Poster != nil {
		out.Poster = familyUser(pr.Poster)
	}
	for _, l := range pr.Labels {
		out.Labels = append(out.Labels, familyLabel(l))
	}
	for _, a := range pr.Assignees {
		out.Assignees = append(out.Assignees, familyUser(a))
	}
	for _, r := range pr.RequestedReviewers {
		out.RequestedReviewers = append(out.RequestedReviewers, familyUser(r))
	}
	if pr.Head != nil {
		out.Head = &giteafamily.FamilyPRBranchInfo{Ref: pr.Head.Ref, Sha: pr.Head.Sha}
	}
	if pr.Base != nil {
		out.Base = &giteafamily.FamilyPRBranchInfo{Ref: pr.Base.Ref, Sha: pr.Base.Sha}
	}
	return out
}

func (s sdkPorts) ListPullRequestCommits(ctx context.Context, owner, repo string, index int64, opt giteafamily.ListOptions) ([]*giteafamily.Commit, error) {
	list, resp, err := s.c.PullRequests.ListPullRequestCommits(ctx, owner, repo, index, gitea.ListPullRequestCommitsOptions{ListOptions: gitea.ListOptions{Page: opt.Page, PageSize: opt.PageSize}})
	out := make([]*giteafamily.Commit, 0, len(list))
	for _, c := range list {
		out = append(out, familyCommit(c))
	}
	return out, withStatus(err, resp)
}

// --- giteafamily.ReleasePort ---

func (s sdkPorts) ListRepoTags(ctx context.Context, owner, repo string, opt giteafamily.ListOptions) ([]*giteafamily.FamilyTag, error) {
	list, resp, err := s.c.Repositories.ListRepoTags(ctx, owner, repo, gitea.ListRepoTagsOptions{
		ListOptions: gitea.ListOptions{Page: opt.Page, PageSize: opt.PageSize},
	})
	out := make([]*giteafamily.FamilyTag, 0, len(list))
	for _, t := range list {
		ft := &giteafamily.FamilyTag{Name: t.Name}
		if t.Commit != nil {
			ft.CommitSHA = t.Commit.SHA
		}
		out = append(out, ft)
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) ListReleases(ctx context.Context, owner, repo string, opt giteafamily.ListOptions) ([]*giteafamily.FamilyRelease, error) {
	list, resp, err := s.c.Releases.ListReleases(ctx, owner, repo, gitea.ListReleasesOptions{
		ListOptions: gitea.ListOptions{Page: opt.Page, PageSize: opt.PageSize},
	})
	return familyReleases(list), withStatus(err, resp)
}

func (s sdkPorts) CreateRelease(ctx context.Context, owner, repo string, opt giteafamily.FamilyCreateReleaseOption) (*giteafamily.FamilyRelease, error) {
	r, resp, err := s.c.Releases.CreateRelease(ctx, owner, repo, gitea.CreateReleaseOption{
		TagName:      opt.TagName,
		Target:       opt.Target,
		Title:        opt.Title,
		Note:         opt.Note,
		IsDraft:      opt.IsDraft,
		IsPrerelease: opt.IsPrerelease,
	})
	return familyRelease(r), withStatus(err, resp)
}

func (s sdkPorts) GetReleaseByTag(ctx context.Context, owner, repo, tag string) (*giteafamily.FamilyRelease, error) {
	r, resp, err := s.c.Releases.GetReleaseByTag(ctx, owner, repo, tag)
	return familyRelease(r), withStatus(err, resp)
}

func (s sdkPorts) EditRelease(ctx context.Context, owner, repo string, id int64, opt giteafamily.FamilyEditReleaseOption) (*giteafamily.FamilyRelease, error) {
	r, resp, err := s.c.Releases.EditRelease(ctx, owner, repo, id, gitea.EditReleaseOption{
		TagName:      opt.TagName,
		Title:        opt.Title,
		Note:         opt.Note,
		IsDraft:      opt.IsDraft,
		IsPrerelease: opt.IsPrerelease,
	})
	return familyRelease(r), withStatus(err, resp)
}

func (s sdkPorts) DeleteReleaseByTag(ctx context.Context, owner, repo, tag string) error {
	resp, err := s.c.Releases.DeleteReleaseByTag(ctx, owner, repo, tag)
	return withStatus(err, resp)
}

func (s sdkPorts) GetArchive(ctx context.Context, owner, repo, ref, format string) ([]byte, error) {
	kind := gitea.TarGZArchive
	if format == "zip" {
		kind = gitea.ZipArchive
	}
	data, resp, err := s.c.Repositories.GetArchive(ctx, owner, repo, ref, kind)
	return data, withStatus(err, resp)
}

func familyRelease(r *gitea.Release) *giteafamily.FamilyRelease {
	if r == nil {
		return nil
	}
	return &giteafamily.FamilyRelease{
		ID:           r.ID,
		TagName:      r.TagName,
		Title:        r.Title,
		Note:         r.Note,
		URL:          r.URL,
		IsDraft:      r.IsDraft,
		IsPrerelease: r.IsPrerelease,
		CreatedAt:    r.CreatedAt,
		PublishedAt:  r.PublishedAt,
	}
}

func familyReleases(list []*gitea.Release) []*giteafamily.FamilyRelease {
	out := make([]*giteafamily.FamilyRelease, 0, len(list))
	for _, r := range list {
		out = append(out, familyRelease(r))
	}
	return out
}

// --- giteafamily.ReactionPort ---

// ListIssueReactions returns the FULL reaction list by walking the gitea
// SDK's paginated endpoint (the port's contract is "all reactions"; forgejo
// serves the same list unpaginated).
func (s sdkPorts) ListIssueReactions(ctx context.Context, owner, repo string, index int64) ([]*giteafamily.FamilyReaction, error) {
	list, err := backendutil.AllPages(func(page int) ([]*gitea.Reaction, error) {
		page1, resp, err := s.c.Issues.ListIssueReactions(ctx, owner, repo, index, gitea.ListIssueReactionsOptions{
			ListOptions: gitea.ListOptions{Page: page, PageSize: backendutil.LabelPageSize},
		})
		return page1, withStatus(err, resp)
	})
	// 错误已在闭包内过 withStatus(状态随链保留),外层不再包。
	return familyReactions(list), err
}

func (s sdkPorts) PostIssueReaction(ctx context.Context, owner, repo string, index int64, emoji string) (*giteafamily.FamilyReaction, error) {
	r, resp, err := s.c.Issues.PostIssueReaction(ctx, owner, repo, index, emoji)
	return familyReaction(r), withStatus(err, resp)
}

func (s sdkPorts) DeleteIssueReaction(ctx context.Context, owner, repo string, index int64, content string) error {
	resp, err := s.c.Issues.DeleteIssueReaction(ctx, owner, repo, index, content)
	return withStatus(err, resp)
}

func (s sdkPorts) GetIssueCommentReactions(ctx context.Context, owner, repo string, commentID int64) ([]*giteafamily.FamilyReaction, error) {
	list, resp, err := s.c.Issues.GetIssueCommentReactions(ctx, owner, repo, commentID)
	return familyReactions(list), withStatus(err, resp)
}

func (s sdkPorts) PostIssueCommentReaction(ctx context.Context, owner, repo string, commentID int64, emoji string) (*giteafamily.FamilyReaction, error) {
	r, resp, err := s.c.Issues.PostIssueCommentReaction(ctx, owner, repo, commentID, emoji)
	return familyReaction(r), withStatus(err, resp)
}

func (s sdkPorts) DeleteIssueCommentReaction(ctx context.Context, owner, repo string, commentID int64, content string) error {
	resp, err := s.c.Issues.DeleteIssueCommentReaction(ctx, owner, repo, commentID, content)
	return withStatus(err, resp)
}

func familyReaction(r *gitea.Reaction) *giteafamily.FamilyReaction {
	if r == nil {
		return nil
	}
	out := &giteafamily.FamilyReaction{Reaction: r.Reaction}
	if r.User != nil {
		out.UserID = r.User.ID
		out.Username = r.User.UserName
	}
	return out
}

func familyReactions(list []*gitea.Reaction) []*giteafamily.FamilyReaction {
	out := make([]*giteafamily.FamilyReaction, 0, len(list))
	for _, r := range list {
		out = append(out, familyReaction(r))
	}
	return out
}

// --- giteafamily.BranchProtectionPort ---

func (s sdkPorts) ListBranchProtections(ctx context.Context, owner, repo string, opt giteafamily.ListOptions) ([]*giteafamily.FamilyBranchProtection, error) {
	list, resp, err := s.c.Repositories.ListBranchProtections(ctx, owner, repo, gitea.ListBranchProtectionsOptions{
		ListOptions: gitea.ListOptions{Page: opt.Page, PageSize: opt.PageSize},
	})
	out := make([]*giteafamily.FamilyBranchProtection, 0, len(list))
	for _, bp := range list {
		out = append(out, familyBranchProtection(bp))
	}
	return out, withStatus(err, resp)
}

func (s sdkPorts) GetBranchProtection(ctx context.Context, owner, repo, branch string) (*giteafamily.FamilyBranchProtection, error) {
	bp, resp, err := s.c.Repositories.GetBranchProtection(ctx, owner, repo, branch)
	return familyBranchProtection(bp), withStatus(err, resp)
}

func (s sdkPorts) CreateBranchProtection(ctx context.Context, owner, repo string, opt giteafamily.FamilyCreateBranchProtectionOption) (*giteafamily.FamilyBranchProtection, error) {
	// 2026-12-06 扩展批次：直推/白名单/上下文/签名/文件模式都是 gitea wire
	// 的真实键（gitea.dev/sdk v1.5.1 建模），逐个直通；EnforceAdmins 落到
	// block_admin_merge_override（语义最接近的 admin 不可绕过开关）。
	bp, resp, err := s.c.Repositories.CreateBranchProtection(ctx, owner, repo, gitea.CreateBranchProtectionOption{
		BranchName:          opt.BranchName,
		RuleName:            opt.RuleName,
		RequiredApprovals:   opt.RequiredApprovals,
		EnableStatusCheck:   opt.EnableStatusCheck,
		StatusCheckContexts: opt.StatusCheckContexts,
		// 真键映射（issue #130）：gitea wire 的 enable_force_push 是
		// force-push 的语义开关（SDK v1.5.1 建模），AllowForcePushes 映到它；
		// 旧映射骑 enable_push（允许任意直推）是另一个开关。
		EnableForcePush:         opt.ForcePushes,
		EnableDeletion:          opt.EnableDeletion, // issue #236 (enable_deletion)
		EnablePush:              opt.EnablePush,
		EnablePushWhitelist:     opt.EnablePushWhitelist,
		PushWhitelistUsernames:  opt.PushWhitelistUsernames,
		PushWhitelistTeams:      opt.PushWhitelistTeams,
		PushWhitelistDeployKeys: opt.PushWhitelistDeployKeys,
		RequireSignedCommits:    opt.RequireSignedCommits,
		ProtectedFilePatterns:   opt.ProtectedFilePatterns,
		BlockAdminMergeOverride: opt.EnforceAdmins != nil && *opt.EnforceAdmins,
	})
	return familyBranchProtection(bp), withStatus(err, resp)
}

func (s sdkPorts) EditBranchProtection(ctx context.Context, owner, repo, branch string, opt giteafamily.FamilyEditBranchProtectionOption) (*giteafamily.FamilyBranchProtection, error) {
	edit := gitea.EditBranchProtectionOption{
		RequiredApprovals:       opt.RequiredApprovals,
		EnableStatusCheck:       opt.EnableStatusCheck,
		EnableForcePush:         opt.ForcePushes,
		EnableDeletion:          opt.EnableDeletion, // issue #236 (enable_deletion)
		StatusCheckContexts:     opt.StatusCheckContexts,
		EnablePush:              opt.EnablePush,
		EnablePushWhitelist:     opt.EnablePushWhitelist,
		PushWhitelistUsernames:  opt.PushWhitelistUsernames,
		PushWhitelistTeams:      opt.PushWhitelistTeams,
		PushWhitelistDeployKeys: opt.PushWhitelistDeployKeys,
		RequireSignedCommits:    opt.RequireSignedCommits,
		ProtectedFilePatterns:   opt.ProtectedFilePatterns,
		BlockAdminMergeOverride: opt.EnforceAdmins,
	}
	bp, resp, err := s.c.Repositories.EditBranchProtection(ctx, owner, repo, branch, edit)
	return familyBranchProtection(bp), withStatus(err, resp)
}

func (s sdkPorts) DeleteBranchProtection(ctx context.Context, owner, repo, branch string) error {
	resp, err := s.c.Repositories.DeleteBranchProtection(ctx, owner, repo, branch)
	return withStatus(err, resp)
}

func familyBranchProtection(bp *gitea.BranchProtection) *giteafamily.FamilyBranchProtection {
	if bp == nil {
		return nil
	}
	return &giteafamily.FamilyBranchProtection{
		BranchName:              bp.BranchName,
		RuleName:                bp.RuleName,
		RequiredApprovals:       bp.RequiredApprovals,
		EnableStatusCheck:       bp.EnableStatusCheck,
		StatusCheckContexts:     bp.StatusCheckContexts,
		ForcePushes:             bp.EnableForcePush,
		EnableDeletion:          bp.EnableDeletion, // issue #236
		EnablePush:              bp.EnablePush,
		EnablePushWhitelist:     bp.EnablePushWhitelist,
		PushWhitelistUsernames:  bp.PushWhitelistUsernames,
		PushWhitelistTeams:      bp.PushWhitelistTeams,
		PushWhitelistDeployKeys: bp.PushWhitelistDeployKeys,
		RequireSignedCommits:    bp.RequireSignedCommits,
		ProtectedFilePatterns:   bp.ProtectedFilePatterns,
		EnforceAdmins:           &bp.BlockAdminMergeOverride,
		Created:                 bp.Created,
		Updated:                 bp.Updated,
	}
}

// compile-time anchors: the adapter must keep satisfying every family port.
var (
	_ giteafamily.HookPort             = sdkPorts{}
	_ giteafamily.DeployKeyPort        = sdkPorts{}
	_ giteafamily.MilestonePort        = sdkPorts{}
	_ giteafamily.LabelPort            = sdkPorts{}
	_ giteafamily.BranchPort           = sdkPorts{}
	_ giteafamily.CollaboratorPort     = sdkPorts{}
	_ giteafamily.RepoStatsPort        = sdkPorts{}
	_ giteafamily.NotificationPort     = sdkPorts{}
	_ giteafamily.CommitPort           = sdkPorts{}
	_ giteafamily.SearchPort           = sdkPorts{}
	_ giteafamily.ReviewPort           = sdkPorts{}
	_ giteafamily.DiffPort             = sdkPorts{}
	_ giteafamily.FilePort             = sdkPorts{}
	_ giteafamily.RepoPort             = sdkPorts{}
	_ giteafamily.IssuePort            = sdkPorts{}
	_ giteafamily.PRPort               = sdkPorts{}
	_ giteafamily.ReleasePort          = sdkPorts{}
	_ giteafamily.ReactionPort         = sdkPorts{}
	_ giteafamily.BranchProtectionPort = sdkPorts{}
)
