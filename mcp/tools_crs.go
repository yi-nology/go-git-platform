package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- crs: CR lifecycle writes ---

type createCRIn struct {
	Owner        string   `json:"owner"`
	Repo         string   `json:"repo"`
	Title        string   `json:"title"`
	SourceBranch string   `json:"source_branch"`
	TargetBranch string   `json:"target_branch"`
	Description  string   `json:"description,omitempty"`
	Labels       []string `json:"labels,omitempty"`
}

type mergeCRIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number string `json:"number"`
	Squash bool   `json:"squash,omitempty" jsonschema:"squash commits into one on merge"`
}

type addCRCommentIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number string `json:"number"`
	Body   string `json:"body"`
}

type updateCRIn struct {
	Owner        string    `json:"owner"`
	Repo         string    `json:"repo"`
	Number       string    `json:"number"`
	Title        string    `json:"title,omitempty"`
	Description  *string   `json:"description,omitempty" jsonschema:"replace the description; an empty string clears it; omit to leave unchanged"`
	TargetBranch string    `json:"target_branch,omitempty"`
	Assignees    *[]string `json:"assignees,omitempty" jsonschema:"replace the assignee set (logins); an empty array clears it; omit to leave unchanged"`
}

func registerCRs(s *mcp.Server, st *state) {
	add(s, st, "create_cr", "Create change request", "Open a pull/merge request from source_branch into target_branch.", true, func(ctx context.Context, in createCRIn) (*model.ChangeRequest, error) {
		return st.p.CreateCR(ctx, provider.CreateCROptions{
			Owner: in.Owner, Repo: in.Repo, Title: in.Title,
			Description: in.Description, SourceBranch: in.SourceBranch,
			TargetBranch: in.TargetBranch, Labels: in.Labels,
		})
	})

	add(s, st, "merge_cr", "Merge change request", "Merge a pull/merge request.", true, func(ctx context.Context, in mergeCRIn) (*model.ChangeRequest, error) {
		return st.p.MergeCR(ctx, in.Owner, in.Repo, in.Number, provider.MergeCROptions{Squash: in.Squash})
	})

	// update_cr edits title/description/target-branch and can replace the
	// assignee set (per-platform expressiveness is registered in each
	// backend's divergence ledger: GitHub/GitLab/Gitea/Forgejo replace,
	// Gitee converges via read-modify-write, Tencent applies the first,
	// GitCode ignores the field).
	add(s, st, "update_cr", "Update change request", "Edit a pull/merge request's title, description, target branch, or assignees. Description/assignees are replace-or-clear: an empty string/array clears them; omit to leave unchanged.", true, func(ctx context.Context, in updateCRIn) (*model.ChangeRequest, error) {
		opts := provider.UpdateCROptions{Title: in.Title, TargetBranch: in.TargetBranch}
		if in.Description != nil {
			opts.DescriptionPatch = in.Description
		}
		if in.Assignees != nil {
			opts.AssigneesPatch = in.Assignees
		}
		return st.p.UpdateCR(ctx, in.Owner, in.Repo, in.Number, opts)
	})

	add(s, st, "add_cr_comment", "Comment on change request", "Add a note/comment to a pull/merge request.", true, func(ctx context.Context, in addCRCommentIn) (map[string]any, error) {
		id, err := st.p.CreateNote(ctx, in.Owner, in.Repo, in.Number, in.Body)
		return map[string]any{"note_id": id}, err
	})

	// CR-note read/edit ride NoteManager when the backend implements it
	// (GitLab-family platforms: MR notes are a separate iid namespace, so
	// the issue-comment tools never reach them).
	nm, ok := st.p.(provider.NoteManager)
	if !ok {
		return
	}
	add(s, st, "list_cr_comments", "List CR comments", "List every comment on a pull/merge request, oldest first.", false, func(ctx context.Context, in struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Number string `json:"number"`
	}) ([]*model.IssueComment, error) {
		return nm.ListNotes(ctx, in.Owner, in.Repo, in.Number)
	})
	add(s, st, "update_cr_comment", "Edit CR comment", "Rewrite the body of one comment on a pull/merge request.", true, func(ctx context.Context, in struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Number string `json:"number"`
		NoteID string `json:"note_id"`
		Body   string `json:"body"`
	}) (*model.IssueComment, error) {
		return nm.UpdateNote(ctx, in.Owner, in.Repo, in.Number, in.NoteID, in.Body)
	})
}
