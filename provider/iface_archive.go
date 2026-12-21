package provider

import "context"

// ArchiveManager archives a repository (making it read-only on platforms
// that support project archiving, e.g. GitLab) and can reverse it.
//
// Optional capability: gate on Provider.Capabilities().Archive or a type
// assertion before use, same convention as the other optional interfaces.
type ArchiveManager interface {
	ArchiveRepo(ctx context.Context, owner, repo string) error
	UnarchiveRepo(ctx context.Context, owner, repo string) error
}
