package gitlab

import (
	"context"

	gitlab "gitlab.com/gitlab-org/api/client-go/v3"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// ArchiveRepo implements provider.ArchiveManager.
func (p *Provider) ArchiveRepo(ctx context.Context, owner, repo string) error {
	if _, _, err := p.client.Projects.ArchiveProject(pidOf(owner, repo), gitlab.WithContext(ctx)); err != nil {
		return provider.Wrap(model.PlatformGitLab, "ArchiveRepo", err)
	}
	return nil
}

// UnarchiveRepo implements provider.ArchiveManager.
func (p *Provider) UnarchiveRepo(ctx context.Context, owner, repo string) error {
	if _, _, err := p.client.Projects.UnarchiveProject(pidOf(owner, repo), gitlab.WithContext(ctx)); err != nil {
		return provider.Wrap(model.PlatformGitLab, "UnarchiveRepo", err)
	}
	return nil
}

var _ provider.ArchiveManager = (*Provider)(nil)
