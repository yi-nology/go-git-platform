package giteafamily

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// commentStatusPort 是只驱动评论写路径的 DiffPort：CreateIssueComment 返回
// 预置的 (comment, status, err)，其余方法最小实现。
type commentStatusPort struct {
	status int
	err    error
	body   string
}

func (p *commentStatusPort) GetPullRequestDiff(context.Context, string, string, int64) ([]byte, error) {
	return nil, nil
}

func (p *commentStatusPort) ListPullRequestFiles(context.Context, string, string, int64, ListPullRequestFilesOptions) ([]*FamilyChangedFile, error) {
	return nil, nil
}

func (p *commentStatusPort) CreateIssueComment(_ context.Context, _, _ string, _ int64, opt CreateIssueCommentOption) (*FamilyComment, int, error) {
	p.body = opt.Body
	return nil, p.status, p.err
}

func (p *commentStatusPort) DeleteIssueComment(context.Context, string, string, int64) (int, error) {
	return 0, nil
}

// TestCreateIssueCommentClassifiesStatus pins the write-path status
// classification: the family SDK error type carries no HTTP status, so the
// port's status return must feed familyError. Dropping it made a 404 look
// like an opaque transport failure.
func TestCreateIssueCommentClassifiesStatus(t *testing.T) {
	fam := Family{Platform: model.PlatformGitea}
	port := &commentStatusPort{status: 404, err: errors.New("not found")}
	_, err := CreateIssueComment(context.Background(), fam, port, "owner", "repo", "7", "hi")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("error = %v, want errors.Is(ErrNotFound) from status 404", err)
	}
}

// TestDiscussionBodyFoldsAnchor pins the documented collapse: the family has
// no structured line-comment surface, so the anchor rides a `path:line`
// prefix instead of being silently dropped; an unanchored body is untouched.
func TestDiscussionBodyFoldsAnchor(t *testing.T) {
	tests := []struct {
		name string
		opts provider.DiscussionOptions
		want string
	}{
		{
			name: "unanchored",
			opts: provider.DiscussionOptions{Body: "top level"},
			want: "top level",
		},
		{
			name: "single new line",
			opts: provider.DiscussionOptions{Body: "inline", FilePath: "a.go", NewLine: 42},
			want: "`a.go:42` — inline",
		},
		{
			name: "multiline range",
			opts: provider.DiscussionOptions{Body: "inline", FilePath: "a.go", NewLine: 44, StartNewLine: 42},
			want: "`a.go:42-44` — inline",
		},
		{
			name: "old line only",
			opts: provider.DiscussionOptions{Body: "inline", FilePath: "a.go", OldLine: 7},
			want: "`a.go:7` — inline",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := discussionBody(tt.opts); got != tt.want {
				t.Fatalf("discussionBody = %q, want %q", got, tt.want)
			}
		})
	}
}
