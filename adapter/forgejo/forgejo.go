// Package forgejo implements the Forgejo Provider for the go-git-platform.
//
// It builds on top of the official codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3 SDK and adds
// transport-layer cross-cutting behavior (auth, retry, hooks, logging)
// provided by the parent project's transport package. All Provider methods
// are split across the per-responsibility files in this package:
//
//   - forgejo.go:  constructor + identity (Platform, TestConnection, Capabilities)
//   - init.go:     provider registration with the global registry
//   - repos.go:    ListRepos, GetRepo, CreateRepo, DeleteRepo, UpdateRepo, ForkRepo
//   - crs.go:      Change requests (PRs): Create/Get/List/Merge/Close/Reopen/Update/UpdateLabels/Comments/Commits
//   - webhooks.go: webhook CRUD + signature validation + event parsing
//   - branches.go: ListBranches, CreateBranch, DeleteBranch
//   - diffs.go:    GetCRDiff, GetCRFiles, CreateNote/DeleteNote, CreateDiscussion
//   - commits.go:  GetCommit, ListCommits, CompareCommits, CreateCommitStatus
//   - files.go:    GetFileContent, CreateFile, UpdateFile, DeleteFile
//   - releases.go: ListTags, ListReleases, CreateRelease, GetArchive
//   - labels.go:   repository label CRUD (LabelManager)
//   - issues.go:   issue CRUD, comments, and issue labels (IssueManager)
//   - reviews.go:  pull-request code reviews (ReviewManager)
//   - milestones.go: repository milestone CRUD (MilestoneManager)
//   - search.go:    global repo/issue/user search (SearchManager)
//   - types.go:    internal Forgejo-API types and conversion helpers
package forgejo

import (
	"context"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"

	forgejo "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v3"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/adapter/internal/giteafamily"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/transport"
)

// Provider is the Forgejo implementation of provider.Provider.
type Provider struct {
	client   *forgejo.Client
	logger   provider.Logger
	labelIDs *backendutil.IDCache
	// family/ports feed the shared Gitea-family engine (giteafamily): the
	// declarative per-platform bits and the SDK adapter implementing the
	// family ports for the capabilities already migrated.
	family giteafamily.Family
	ports  sdkPorts
}

// listPageSize is the per-page size used by AllPages-driven list fetches in
// this backend. Forgejo's API clamps responses to the server's
// MAX_RESPONSE_ITEMS setting (stock default 50), so requesting more is
// silently trimmed; AllPages terminates on the first empty page either way.
const listPageSize = 50

// New builds a Forgejo Provider from the given config.
func New(cfg provider.Config) (provider.Provider, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = provider.NewNoopLogger()
	}

	baseURL := backendutil.NormalizeBaseURL(backendutil.DefaultBaseURL(cfg.BaseURL, "https://codeberg.org"))

	transportClient := backendutil.NewTransportClient(cfg, baseURL, transport.AuthStyleToken)
	httpClient := backendutil.SDKHTTPClient(transportClient, cfg.SkipTLS)

	client, err := forgejo.NewClient(baseURL, forgejo.SetToken(cfg.Token), forgejo.SetHTTPClient(httpClient))
	if err != nil {
		return nil, oekiterrors.Wrap(err, "forgejo: failed to create client")
	}
	return &Provider{
		client:   client,
		logger:   logger,
		labelIDs: backendutil.NewIDCache(5 * time.Minute),
		family: giteafamily.Family{Platform: model.PlatformForgejo, EventIDPrefix: "gt",
			// 双头回退（issue #99）：签名验证器对旧 Gitea 品牌头已双头容忍
			// （ForgejoWebhookValidator 的 X-Gitea-Signature fallback）——事件
			// 头与投递 ID 头若不接受同品牌回退，旧 fork 投递会出现「验签通过
			// 但事件名/投递 ID 读不到」的静默空事件（Type="" + 不可去重）。
			EventHeaders:         []string{"X-Forgejo-Event", "X-Gitea-Event"},
			EventDeliveryHeaders: []string{"X-Forgejo-Delivery", "X-Gitea-Delivery"},
			PageSize:             listPageSize},
		ports: sdkPorts{c: client, baseURL: baseURL, httpClient: httpClient},
	}, nil
}

// Platform implements provider.Provider.
func (p *Provider) Platform() model.Platform { return model.PlatformForgejo }

// Capabilities implements provider.Provider. Forgejo implements the optional
// LabelManager (see labels.go), IssueManager (see issues.go),
// ReviewManager (see reviews.go), and SearchManager (see search.go)
// interfaces.
func (p *Provider) Capabilities() provider.CapabilitySet {
	return provider.DeriveCapabilities(p)
}

// TestConnection implements provider.Provider.
func (p *Provider) TestConnection(ctx context.Context) (*model.TestConnectionResult, error) {
	user, _, err := p.client.GetMyUserInfo()
	if err != nil {
		return &model.TestConnectionResult{Connected: false, Message: err.Error()}, nil
	}
	result := &model.TestConnectionResult{
		Connected: true,
		Platform:  string(p.Platform()),
		UserName:  user.UserName,
	}
	_, err = p.ListRepos(ctx, provider.ListRepoOptions{Page: 1, PerPage: 1})
	result.CanListRepos = err == nil
	result.CanReadCR = result.CanListRepos
	result.CanWriteCR = result.CanListRepos
	result.CanWebhook = result.CanListRepos
	return result, nil
}
