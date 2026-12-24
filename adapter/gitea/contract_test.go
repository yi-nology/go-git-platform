package gitea_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/adapter/gitea"
	"github.com/yi-nology/go-git-platform/contracttest"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func TestGitea_Contract(t *testing.T) {
	contracttest.Run(t, contracttest.Harness{
		Name:     "Gitea",
		Platform: model.PlatformGitea,
		NewProvider: func(t *testing.T, cfg provider.Config) provider.Provider {
			// The Gitea SDK requires /api/v1/version on client init. Wrap the
			// mock server so the version endpoint is intercepted and every
			// other request is reverse-proxied through.
			wrapper := contracttest.VersionProxy(cfg.BaseURL, `{"version":"1.26.0"}`)
			t.Cleanup(wrapper.Close)
			cfg.BaseURL = wrapper.URL
			p, err := gitea.New(cfg)
			if err != nil {
				t.Fatalf("gitea.New: %v", err)
			}
			return p
		},
		EmptyListResponse:    "[]",
		NonEmptyListResponse: `[{"id":1,"full_name":"owner/repo","name":"repo","owner":{"username":"owner"},"default_branch":"main"}]`,
		Labels: &contracttest.LabelsHarnessConfig{
			ListResponse:   `[{"id":1,"name":"bug","color":"#4cc917","description":"something broke"}]`,
			MutateResponse: `{"id":1,"name":"bug","color":"#4cc917","description":"something broke"}`,
		},
		// Gitea-shaped fixtures: github-like keys (number/user/state/html_url)
		// except the milestone, which gitea keys by id, not number.
		Issues: &contracttest.IssuesHarnessConfig{
			ListResponse:     `[{"number":1,"title":"bug","state":"open","user":{"login":"dev"},"milestone":{"id":1,"title":"v1"},"labels":[{"id":1,"name":"bug","color":"#4cc917"}],"html_url":"https://example.com/1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`,
			GetResponse:      `{"number":1,"title":"bug","state":"open","user":{"login":"dev"},"milestone":{"id":1,"title":"v1"},"html_url":"https://example.com/1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
			MutateResponse:   `{"number":1,"title":"bug","state":"open","user":{"login":"dev"},"milestone":{"id":1,"title":"v1"},"html_url":"https://example.com/1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
			CommentsResponse: `[{"id":1,"body":"a comment","user":{"login":"dev"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`,
			LabelsResponse:   `[{"id":1,"name":"bug","color":"#4cc917","description":"something broke"}]`,
			// 2A 三态能力矩阵：Gitea/Forgejo 四字段全 A 级——正文/指派人/
			// 里程碑落 EditIssueOption wire（""/[]/0），labels 走
			// ReplaceIssueLabels 侧端点 PUT {"labels":[]}。
			IssueClear: map[string]contracttest.ClearExpect{
				"body":      {BodyField: "body"},
				"assignees": {BodyField: "assignees"},
				"labels":    {Method: http.MethodPut, BodyField: "labels", PathContains: "labels"}, // 侧端点
				"milestone": {BodyField: "milestone"},                                              // 0 在场
			},
		},
		// Gitea PullReview shape: github-like keys with UPPERCASE wire
		// states ("APPROVED"/"REQUEST_CHANGES"/"COMMENT"/"PENDING").
		Reviews: &contracttest.ReviewsHarnessConfig{
			ListResponse:   `[{"id":1,"user":{"id":7,"login":"dev"},"state":"APPROVED","body":"looks good","submitted_at":"2026-01-01T00:00:00Z","html_url":"https://example.com/pull/1#review-1"}]`,
			GetResponse:    `{"id":1,"user":{"id":7,"login":"dev"},"state":"APPROVED","body":"looks good","submitted_at":"2026-01-01T00:00:00Z","html_url":"https://example.com/pull/1#review-1"}`,
			MutateResponse: `{"id":1,"user":{"id":7,"login":"dev"},"state":"APPROVED","body":"looks good","submitted_at":"2026-01-01T00:00:00Z","html_url":"https://example.com/pull/1#review-1"}`,
			// CreateReview maps the APPROVE verdict to the gitea SDK's
			// ReviewStateApproved ("APPROVED"), posted under the "event" key
			// (CreatePullReviewOptions.State json tag).
			CreateEvent: "APPROVED",
		},
		// Gitea milestone shape: keyed by id (milestones are ID-addressed),
		// github-like state/due_on keys.
		Milestones: &contracttest.MilestonesHarnessConfig{
			ListResponse:   `[{"id":1,"title":"v1","state":"open","description":"first","due_on":"2026-01-01T00:00:00Z"}]`,
			GetResponse:    `{"id":1,"title":"v1","state":"open","description":"first","due_on":"2026-01-01T00:00:00Z"}`,
			MutateResponse: `{"id":1,"title":"v1","state":"open","description":"first","due_on":"2026-01-01T00:00:00Z"}`,
		},
		// Gitea release shape: github-like keys (tag_name/name/body/draft/
		// prerelease), url for the release page.
		RepoTemplates: &contracttest.RepoTemplatesHarnessConfig{
			GenerateResponse: `{"id":7,"name":"new-repo","full_name":"owner/new-repo","owner":{"login":"owner","id":1},"private":false}`,
		},
		CILogs: &contracttest.CILogsHarnessConfig{
			GreenResponse:  `{"total_count":0,"workflow_runs":[]}`,
			FailedResponse: `{"total_count":1,"workflow_runs":[{"id":1,"path":".gitea/workflows/ci.yml","head_sha":"abc"}],"jobs":[{"id":9,"name":"build","conclusion":"failure","html_url":"https://x/9"}]}`,
		},
		// Family suites (issue #63): gitea-family wire shapes. The files
		// endpoint carries no hunk text (filename/status/additions only) and
		// the content endpoint returns raw bytes.
		Branches: &contracttest.BranchHarnessConfig{
			ListResponse:   `[{"name":"main","commit":{"id":"abc123"}}]`,
			MutateResponse: `{"name":"feature-y","commit":{"id":"abc123"}}`,
		},
		Commits: &contracttest.CommitHarnessConfig{
			GetResponse:     `{"sha":"abc123","commit":{"message":"commit msg","author":{"name":"dev","date":"2026-01-01T00:00:00Z"}}}`,
			ListResponse:    `[{"sha":"abc123","commit":{"message":"commit msg","author":{"name":"dev","date":"2026-01-01T00:00:00Z"}}}]`,
			CompareResponse: `{"total_commits":1,"commits":[{"sha":"abc123","commit":{"message":"commit msg","author":{"name":"dev","date":"2026-01-01T00:00:00Z"}}}]}`,
		},
		Diffs: &contracttest.DiffHarnessConfig{
			FilesResponse:     `[{"filename":"a.txt","status":"changed","additions":1,"deletions":0}]`,
			DiffRaw:           "diff --git a/a.txt b/a.txt\n@@ -1,1 +1,1 @@\n+hello",
			FilesWithoutHunks: true,
		},
		Files: &contracttest.FileHarnessConfig{
			GetResponse:         "hello world",
			ContentIsRaw:        true,
			ContentWireEncoding: "base64", // gitea.dev/sdk: "content must be base64 encoded"
		},
		// CR suite fixtures (issue #63): Gitea PR shape — index-addressed,
		// head/base branch info objects.
		CRs: &contracttest.CRHarnessConfig{
			ListResponse:   `[{"id":1,"index":1,"number":1,"title":"fix bug","state":"open","body":"desc","user":{"id":1,"login":"dev"},"head":{"label":"owner:feature-x","ref":"feature-x","sha":"abc123"},"base":{"label":"main","ref":"main","sha":"def456"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`,
			GetResponse:    `{"id":1,"index":1,"number":1,"title":"fix bug","state":"open","body":"desc","user":{"id":1,"login":"dev"},"head":{"label":"owner:feature-x","ref":"feature-x","sha":"abc123"},"base":{"label":"main","ref":"main","sha":"def456"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
			MutateResponse: `{"id":1,"index":1,"number":1,"title":"fix bug","state":"open","body":"desc","user":{"id":1,"login":"dev"},"head":{"label":"owner:feature-x","ref":"feature-x","sha":"abc123"},"base":{"label":"main","ref":"main","sha":"def456"},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`,
			// #160：gitea.dev/sdk 创建面无 draft 参数——Draft=true 显式拒绝。
			CreateDraftUnsupported: true,
			// 2A 三态：PR wire 的描述字段名是 body；assignees 走 PR edit
			// 本体（清空发 "assignees":[]）。
			CRClear: map[string]contracttest.ClearExpect{
				"description": {BodyField: "body"},
				"assignees":   {BodyField: "assignees"},
			},
		},
		Releases: &contracttest.ReleasesHarnessConfig{
			ByTagResponse:    `{"id":1,"tag_name":"v1.0.0","name":"v1.0.0","body":"release notes","draft":false,"prerelease":false,"url":"https://gitea.example.com/owner/repo/releases/tag/v1.0.0","created_at":"2026-01-01T00:00:00Z","published_at":"2026-01-01T00:00:00Z"}`,
			UpdateResponse:   `{"id":1,"tag_name":"v1.0.0","name":"v1.0.0-renamed","body":"updated notes","draft":false,"prerelease":false,"url":"https://gitea.example.com/owner/repo/releases/tag/v1.0.0","created_at":"2026-01-01T00:00:00Z","published_at":"2026-01-01T00:00:00Z"}`,
			TagsListResponse: `[{"name":"v1","message":"tag msg","commit":{"sha":"abc123def456","url":"https://x/commits/abc"}}]`,
		},
		// Gitea search: repo and user results wrap items in {"data":[..]}
		// (the /repos/search and /users/search envelopes); issue search
		// (/repos/issues/search) is a bare array keyed by number.
		Search: &contracttest.SearchHarnessConfig{
			// Gitea reports the search total in X-Total-Count (issue #237);
			// the suite asserts SearchRepos surfaces it.
			ReposTotalCount: 1,
			ReposResponse:   `{"ok":true,"data":[{"id":1,"full_name":"owner/repo","description":"search hit","html_url":"https://gitea.example.com/owner/repo","stars_count":5,"forks_count":2,"default_branch":"main","private":false,"owner":{"login":"owner"}}]}`,
			IssuesResponse:  `[{"number":1,"title":"found","state":"open","body":"b","html_url":"https://gitea.example.com/owner/repo/issues/1","labels":[{"name":"bug"}],"comments":2,"created_at":"2026-01-01T00:00:00Z","repository":{"full_name":"owner/repo"}}]`,
			UsersResponse:   `{"ok":true,"data":[{"login":"dev","full_name":"Dev","avatar_url":"https://gitea.example.com/avatars/1","html_url":"https://gitea.example.com/dev"}]}`,
		},
		// Commit status fixtures: gitea's commit-status shape
		// (GET /repos/{o}/{r}/commits/{ref}/statuses), a bare array where
		// the state verb rides the "status" key.
		CommitStatus: &contracttest.CommitStatusHarnessConfig{
			ListResponse: `[{"id":1,"status":"success","context":"ci/lint","description":"lint passed","target_url":"https://ci.example.com/1","url":"https://gitea.example.com/api/v1/repos/owner/repo/statuses/1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:10Z"},{"id":2,"status":"pending","context":"ci/test","description":"tests running","target_url":"https://ci.example.com/2","url":"https://gitea.example.com/api/v1/repos/owner/repo/statuses/2","created_at":"2026-01-01T00:00:05Z","updated_at":"2026-01-01T00:00:05Z"}]`,
		},
		Notifications: &contracttest.NotificationsHarnessConfig{
			ListResponse: `[{"id":1,"unread":true,"subject":{"title":"Bug report","type":"Issue","url":"https://gitea.com/api/v1/repos/owner/repo/issues/1"},"repository":{"id":1,"full_name":"owner/repo"},"updated_at":"2026-01-01T00:00:00Z"}]`,
		},
		Reactions: &contracttest.ReactionsHarnessConfig{
			ListResponse:   `[{"content":"+1","user":{"id":1,"login":"dev"}}]`,
			CreateResponse: `{"content":"heart","user":{"id":1,"login":"dev"}}`,
		},
		// 真实 Gitea wire 键形（issue #130）：branch_name/required_approvals/
		// enable_status_check/enable_push/enable_force_push/
		// block_on_rejected_reviews——旧夹具的 GitHub 形键
		// (allow_force_pushes/allow_deletions/required_approving_reviews/
		// required_status_checks)在真实 wire 上不存在,SDK 解析时全部丢弃,
		// 断言等于没断言。
		BranchProtections: &contracttest.BranchProtectionsHarnessConfig{
			ListResponse:   `[{"branch_name":"main","required_approvals":1,"enable_status_check":true,"enable_push":false,"enable_force_push":false,"block_on_rejected_reviews":false}]`,
			MutateResponse: `{"branch_name":"main","required_approvals":1,"enable_status_check":true,"enable_push":false,"enable_force_push":false,"block_on_rejected_reviews":false}`,
			GetResponse:    `{"branch_name":"main","required_approvals":1,"enable_status_check":true,"enable_push":false,"enable_force_push":false,"block_on_rejected_reviews":false}`,
		},
		Collaborators: &contracttest.CollaboratorsHarnessConfig{
			ListResponse: `[{"id":1,"login":"dev","permission":"write"}]`,
		},
		WebhookConfig: &contracttest.WebhookConfigHarnessConfig{
			GetResponse: `{"id":42,"config":{"url":"https://hooks.example/ci"},"events":["push","pull_request"]}`,
		},
		DeployKeys: &contracttest.DeployKeysHarnessConfig{
			ListResponse:   `[{"id":1,"title":"CI","key":"ssh-rsa AAAA","read_only":true}]`,
			CreateResponse: `{"id":1,"title":"CI","key":"ssh-rsa AAAA","read_only":true}`,
		},
		RepoStats: &contracttest.RepoStatsHarnessConfig{
			ForksResponse:      `[{"id":1,"full_name":"fork/repo","name":"repo","owner":{"login":"fork"}}]`,
			StargazersResponse: `[{"id":1,"login":"star"}]`,
		},
		TeamReviews: &contracttest.TeamReviewsHarnessConfig{
			// gitea.dev/sdk PullReviewRequestOptions 同时带 reviewers 与
			// team_reviewers 两键（均无 omitempty）——套件按平台无关的
			// 「body 数组携带全部 team 值」断言。
			Teams: []string{"platform-team", "release-eng"},
		},
	})
}

func TestGitea_WebhookCorpus(t *testing.T) {
	// The webhook parser now reads the family descriptor set at construction
	// (platform, event header), so the corpus runs against a real provider
	// rather than a zero-value struct.
	p := newTestProvider(t, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})))
	contracttest.RunWebhookCorpus(t, model.PlatformGitea, p, "testdata/webhooks")
}
