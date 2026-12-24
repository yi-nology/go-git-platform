package gitlab

import (
	"context"
	"strings"

	gitlab "gitlab.com/gitlab-org/api/client-go/v3"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// ListBranchProtections implements provider.BranchProtectionManager.
func (p *Provider) ListBranchProtections(ctx context.Context, owner, repo string) ([]*model.BranchProtection, error) {
	branches, err := backendutil.AllPages(func(page int) ([]*gitlab.ProtectedBranch, error) {
		list, _, err := p.client.ProtectedBranches.ListProtectedBranches(pidOf(owner, repo), &gitlab.ListProtectedBranchesOptions{ListOptions: gitlab.ListOptions{Page: int64(page), PerPage: 100}}, gitlab.WithContext(ctx))
		return list, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "ListBranchProtections", err)
	}
	result := make([]*model.BranchProtection, 0, len(branches))
	for _, b := range branches {
		result = append(result, convertProtectedBranch(b))
	}
	return result, nil
}

// GetBranchProtection implements provider.BranchProtectionManager.
func (p *Provider) GetBranchProtection(ctx context.Context, owner, repo, branch string) (*model.BranchProtection, error) {
	b, _, err := p.client.ProtectedBranches.GetProtectedBranch(pidOf(owner, repo), branch, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "GetBranchProtection", err)
	}
	return convertProtectedBranch(b), nil
}

// CreateBranchProtection implements provider.BranchProtectionManager.
//
// The unified approval-count, required-status-check and allow-deletions
// protections have no GitLab protect-branch face; a truthy request fails
// loud with ErrNotImplemented instead of silently creating a weaker rule
// (issue #251; registered DivergenceIgnore).
func (p *Provider) CreateBranchProtection(ctx context.Context, owner, repo string, opts provider.CreateBranchProtectionOptions) (*model.BranchProtection, error) {
	if fields := unsupportedProtectFields(opts.RequiredApprovingReviews, opts.RequiredStatusChecks, opts.AllowDeletions); len(fields) > 0 {
		return nil, unsupportedProtectionError("CreateBranchProtection", fields)
	}
	protectOpts := &gitlab.ProtectRepositoryBranchesOptions{
		Name:           new(opts.BranchName),
		AllowForcePush: new(opts.AllowForcePushes),
		// The SDK and wire expose code_owner_approval_required; dropping it
		// silently created a protection without the code-owner gate.
		CodeOwnerApprovalRequired: opts.RequireCodeOwnerReviews,
	}
	b, _, err := p.client.ProtectedBranches.ProtectRepositoryBranches(pidOf(owner, repo), protectOpts, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "CreateBranchProtection", err)
	}
	return convertProtectedBranch(b), nil
}

// UpdateBranchProtection implements provider.BranchProtectionManager.
//
// Nil fields leave the platform value untouched, so only an explicit
// non-zero/true desire for the three unsupported protections fails loud
// (issue #251).
func (p *Provider) UpdateBranchProtection(ctx context.Context, owner, repo, branch string, opts provider.UpdateBranchProtectionOptions) (*model.BranchProtection, error) {
	var approvals int
	if opts.RequiredApprovingReviews != nil {
		approvals = *opts.RequiredApprovingReviews
	}
	var statusChecks, allowDeletions bool
	if opts.RequiredStatusChecks != nil {
		statusChecks = *opts.RequiredStatusChecks
	}
	if opts.AllowDeletions != nil {
		allowDeletions = *opts.AllowDeletions
	}
	if fields := unsupportedProtectFields(approvals, statusChecks, allowDeletions); len(fields) > 0 {
		return nil, unsupportedProtectionError("UpdateBranchProtection", fields)
	}
	updateOpts := &gitlab.UpdateProtectedBranchOptions{}
	if opts.AllowForcePushes != nil {
		updateOpts.AllowForcePush = opts.AllowForcePushes
	}
	if opts.RequireCodeOwnerReviews != nil {
		updateOpts.CodeOwnerApprovalRequired = opts.RequireCodeOwnerReviews
	}
	b, _, err := p.client.ProtectedBranches.UpdateProtectedBranch(pidOf(owner, repo), branch, updateOpts, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "UpdateBranchProtection", err)
	}
	return convertProtectedBranch(b), nil
}

// DeleteBranchProtection implements provider.BranchProtectionManager.
func (p *Provider) DeleteBranchProtection(ctx context.Context, owner, repo, branch string) error {
	if _, err := p.client.ProtectedBranches.UnprotectRepositoryBranches(pidOf(owner, repo), branch, gitlab.WithContext(ctx)); err != nil {
		return provider.Wrap(model.PlatformGitLab, "DeleteBranchProtection", err)
	}
	return nil
}

// unsupportedProtectFields lists the requested protections GitLab's
// protected-branch API cannot express (issue #251): approval counts and
// required status checks live on separate GitLab approval-rule and project
// merge-settings APIs, and a protected branch cannot be deleted while it is
// protected (so AllowDeletions=true has no protect-branch knob). A zero or
// false desire already matches GitLab's protected-branch semantics and is
// not reported.
func unsupportedProtectFields(approvals int, requiredStatusChecks, allowDeletions bool) []string {
	var fields []string
	if approvals > 0 {
		fields = append(fields, "RequiredApprovingReviews")
	}
	if requiredStatusChecks {
		fields = append(fields, "RequiredStatusChecks")
	}
	if allowDeletions {
		fields = append(fields, "AllowDeletions")
	}
	return fields
}

// unsupportedProtectionError surfaces the dropped protections loudly rather
// than silently producing a rule weaker than requested (issue #251).
func unsupportedProtectionError(op string, fields []string) error {
	return provider.Wrapf(model.PlatformGitLab, op,
		"%w: GitLab's protected-branch API cannot enforce %s (approval counts and required status checks use separate GitLab approval-rule and project-settings APIs, and a protected branch is never deletable while protected); drop the unsupported field or configure it through the dedicated GitLab API",
		provider.ErrNotImplemented, strings.Join(fields, ", "))
}

// convertProtectedBranch maps a gitlab.ProtectedBranch to a
// model.BranchProtection. GitLab's protected-branch payload has no face for
// the unified approval count, required status checks or allow-deletions, so
// those read back as their zero values (registered DivergenceIgnore, issue
// #251); AllowDeletions=false matches GitLab's rule that a protected branch
// cannot be deleted while protected.
func convertProtectedBranch(b *gitlab.ProtectedBranch) *model.BranchProtection {
	return &model.BranchProtection{
		BranchName:       b.Name,
		AllowForcePushes: b.AllowForcePush,
		// The platform always reports the boolean; the pointer keeps the
		// unified "platform says false" vs "platform omitted" distinction.
		RequireCodeOwnerReviews: &b.CodeOwnerApprovalRequired,
	}
}

var _ provider.BranchProtectionManager = (*Provider)(nil)
