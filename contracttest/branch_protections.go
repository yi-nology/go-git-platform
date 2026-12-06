package contracttest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// BranchProtectionsHarnessConfig carries fixtures for the branch-protection
// suite. All fields are required.
type BranchProtectionsHarnessConfig struct {
	ListResponse   string
	MutateResponse string
	// GetResponse is the JSON object for a single-protection GET (same
	// shape as MutateResponse). Empty = harness not wired yet: the Get
	// subtest skips, the rest of the suite is affected by the
	// List/GetUnsupported flags below.
	GetResponse string
	// ListUnsupported/GetUnsupported declare the platform's documented
	// "no such endpoint" stubs (registered as DivergenceStub in the
	// backend's divergence ledger): the corresponding subtests skip instead
	// of failing on the nil,nil contract. Mirrors UpdateSendsDescriptionOnly.
	ListUnsupported bool
	GetUnsupported  bool
	// ExtendedGetResponse 是携带三扩展字段(Contexts /
	// RequireCodeOwnerReviews / EnforceAdmins)的单件 GET fixture,驱动
	// GetBranchProtection_ExtendedFields 的读侧回填断言。空 = 该后端
	// 未映射扩展字段(登记为 field-scoped DivergenceIgnore),子测试
	// 跳过——按能力声明降维(issue #171)。
	ExtendedGetResponse string
}

func testBranchProtectionsSuite(t *testing.T, h Harness) {
	srv := httptest.NewServer(stubHandler(h))
	defer srv.Close()
	p := h.NewProvider(t, baseCfg(h, srv.URL))
	declared := p.Capabilities().BranchProtections
	switch {
	case h.BranchProtections == nil && !declared:
		t.Skipf("%s declares no BranchProtections capability", h.Name)
	case h.BranchProtections == nil:
		t.Errorf("%s declares Capabilities().BranchProtections but Harness provides no config", h.Name)
	case !declared:
		t.Errorf("%s Harness provides BranchProtections config but platform does not declare capability", h.Name)
	default:
		RunBranchProtectionsSuite(t, BranchProtectionsHarness{
			Name: h.Name, Platform: h.Platform, NewProvider: h.NewProvider,
			ListResponse: h.BranchProtections.ListResponse, MutateResponse: h.BranchProtections.MutateResponse,
			GetResponse:     h.BranchProtections.GetResponse,
			ListUnsupported: h.BranchProtections.ListUnsupported, GetUnsupported: h.BranchProtections.GetUnsupported,
			ExtendedGetResponse: h.BranchProtections.ExtendedGetResponse,
		})
	}
}

// BranchProtectionsHarness bundles inputs for the branch-protection suite.
type BranchProtectionsHarness struct {
	Name                string
	Platform            model.Platform
	NewProvider         func(t *testing.T, cfg provider.Config) provider.Provider
	ListResponse        string
	MutateResponse      string
	GetResponse         string
	ListUnsupported     bool
	GetUnsupported      bool
	ExtendedGetResponse string
}

// RunBranchProtectionsSuite tests branch-protection CRUD operations.
func RunBranchProtectionsSuite(t *testing.T, h BranchProtectionsHarness) {
	newBPM := func(t *testing.T) provider.BranchProtectionManager {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.Method {
			case http.MethodGet:
				// Page-aware: AllPages-driven backends probe page 2; serve an
				// empty terminal page so the loop stops.
				if beyondFirstPage(r) {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				// 单件取（GetBranchProtection）：路径携带分支名的 GET 返回
				// 单件对象而非列表数组。
				if h.GetResponse != "" && strings.Contains(r.URL.Path, "main") {
					_, _ = w.Write([]byte(h.GetResponse))
					return
				}
				_, _ = w.Write([]byte(h.ListResponse))
			case http.MethodPost:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(h.MutateResponse))
			case http.MethodPatch, http.MethodPut:
				_, _ = w.Write([]byte(h.MutateResponse))
			case http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		t.Cleanup(srv.Close)
		p := h.NewProvider(t, provider.Config{Platform: h.Platform, BaseURL: srv.URL, Token: "test"})
		bpm, ok := p.(provider.BranchProtectionManager)
		if !ok {
			t.Fatalf("%s does not implement provider.BranchProtectionManager", h.Name)
		}
		return bpm
	}

	t.Run("ListBranchProtections", func(t *testing.T) {
		assertBPList(t, h, newBPM(t))
	})

	t.Run("CreateBranchProtection", func(t *testing.T) {
		assertBPCreate(t, newBPM(t))
	})

	t.Run("DeleteBranchProtection", func(t *testing.T) {
		bpm := newBPM(t)
		if err := bpm.DeleteBranchProtection(context.Background(), "owner", "repo", "main"); err != nil {
			t.Fatalf("DeleteBranchProtection: %v", err)
		}
	})

	t.Run("GetBranchProtection_Shape", func(t *testing.T) {
		assertBPGetShape(t, h, newBPM(t))
	})

	t.Run("GetBranchProtection_ExtendedFields", func(t *testing.T) {
		assertBPGetExtendedFields(t, h)
	})

	t.Run("GetBranchProtection_NotFound", func(t *testing.T) {
		assertBPGetNotFound(t, h)
	})

	t.Run("UpdateBranchProtection_AcceptsMutation", func(t *testing.T) {
		assertBPUpdateAcceptsMutation(t, newBPM(t))
	})
}

// assertBPGetNotFound pins the Get 契约的 wire 面（#161）：全 404 的
// httptest 下，Get 必须返回 (nil, ErrNotFound)——绝不 (nil, nil)。
// 自带 404 服务器（stubHandler 不能改状态码）。GetUnsupported 平台跳过。
func assertBPGetNotFound(t *testing.T, h BranchProtectionsHarness) {
	t.Helper()
	if h.GetUnsupported {
		t.Skipf("%s has no get endpoint (DivergenceStub)", h.Name)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	p := h.NewProvider(t, provider.Config{Platform: h.Platform, BaseURL: srv.URL, Token: "test"})
	bpm, ok := p.(provider.BranchProtectionManager)
	if !ok {
		t.Fatalf("%s does not implement provider.BranchProtectionManager", h.Name)
	}
	bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("unprotected branch: want ErrNotFound in chain, got %v", err)
	}
	if bp != nil {
		t.Fatalf("want nil entity alongside ErrNotFound, got %+v", bp)
	}
}

// assertBPGetShape asserts the single-protection GET parses to a
// BranchProtection carrying the requested branch. Skips on the platform's
// documented no-get stub (DivergenceStub) or an unwired fixture.
func assertBPGetShape(t *testing.T, h BranchProtectionsHarness, bpm provider.BranchProtectionManager) {
	t.Helper()
	if h.GetUnsupported {
		t.Skipf("%s has no get endpoint (DivergenceStub)", h.Name)
	}
	if h.GetResponse == "" {
		t.Skipf("%s harness wires no GetResponse fixture", h.Name)
	}
	bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if err != nil {
		t.Fatalf("GetBranchProtection: %v", err)
	}
	if bp == nil {
		t.Fatal("expected a branch protection, got nil")
	}
	if bp.BranchName != "main" {
		t.Errorf("expected BranchName %q, got %q", "main", bp.BranchName)
	}
}

// assertBPGetExtendedFields 钉 issue #171 三扩展字段的读侧回填:fixture
// 携带 contexts ["ci/build","ci/test"]、require_code_owner_reviews=true、
// enforce_admins.enabled=true,后端必须原样映射;指针字段非 nil。
// Harness 未接线(未映射扩展字段的后端)按能力声明降维跳过。
func assertBPGetExtendedFields(t *testing.T, h BranchProtectionsHarness) {
	t.Helper()
	if h.GetUnsupported {
		t.Skipf("%s has no get endpoint (DivergenceStub)", h.Name)
	}
	if h.ExtendedGetResponse == "" {
		t.Skipf("%s maps no extended branch-protection fields (field-scoped DivergenceIgnore)", h.Name)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(h.ExtendedGetResponse))
	}))
	t.Cleanup(srv.Close)
	p := h.NewProvider(t, provider.Config{Platform: h.Platform, BaseURL: srv.URL, Token: "test"})
	bpm, ok := p.(provider.BranchProtectionManager)
	if !ok {
		t.Fatalf("%s does not implement provider.BranchProtectionManager", h.Name)
	}
	bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if err != nil {
		t.Fatalf("GetBranchProtection: %v", err)
	}
	if bp == nil {
		t.Fatal("expected a branch protection, got nil")
	}
	wantCtx := []string{"ci/build", "ci/test"}
	if !slices.Equal(bp.Contexts, wantCtx) {
		t.Errorf("Contexts = %v, want %v (读侧必须回填 required_status_checks.contexts)", bp.Contexts, wantCtx)
	}
	if bp.RequireCodeOwnerReviews == nil {
		t.Error("RequireCodeOwnerReviews = nil, want *true (指针承载「平台未返回 vs false」的区分)")
	} else if !*bp.RequireCodeOwnerReviews {
		t.Error("RequireCodeOwnerReviews = *false, want *true")
	}
	if bp.EnforceAdmins == nil {
		t.Error("EnforceAdmins = nil, want *true (指针承载「平台未返回 vs false」的区分)")
	} else if !*bp.EnforceAdmins {
		t.Error("EnforceAdmins = *false, want *true")
	}
}

// assertBPList pins the list contract: only a documented DivergenceStub may
// skip. A wired fixture must yield at least one row — the old
// error-then-skip path was green while asserting nothing.
func assertBPList(t *testing.T, h BranchProtectionsHarness, bpm provider.BranchProtectionManager) {
	t.Helper()
	if h.ListUnsupported {
		t.Skipf("%s has no list endpoint (DivergenceStub)", h.Name)
	}
	protections, err := bpm.ListBranchProtections(context.Background(), "owner", "repo")
	if err != nil {
		if errors.Is(err, provider.ErrNotImplemented) {
			t.Skipf("%s has no list endpoint (DivergenceStub)", h.Name)
		}
		t.Fatalf("ListBranchProtections: %v (a declared capability must not fail with a transport/fixture error)", err)
	}
	if len(protections) == 0 {
		t.Fatal("ListBranchProtections returned zero rows from a wired fixture — the suite would assert nothing")
	}
}

// assertBPCreate pins the create contract: only a documented DivergenceStub
// may skip; any other error is a failure.
func assertBPCreate(t *testing.T, bpm provider.BranchProtectionManager) {
	t.Helper()
	bp, err := bpm.CreateBranchProtection(context.Background(), "owner", "repo", provider.CreateBranchProtectionOptions{
		BranchName: "main",
	})
	if err != nil {
		if errors.Is(err, provider.ErrNotImplemented) {
			t.Skipf("CreateBranchProtection: %v (DivergenceStub)", err)
		}
		t.Fatalf("CreateBranchProtection: %v", err)
	}
	if bp == nil {
		t.Fatal("expected a branch protection, got nil")
	}
}

// assertBPUpdateAcceptsMutation asserts UpdateBranchProtection accepts a
// mutation and returns a protection. Only a documented DivergenceStub
// (ErrNotImplemented) may skip; any other error fails the suite instead of
// passing it silently.
func assertBPUpdateAcceptsMutation(t *testing.T, bpm provider.BranchProtectionManager) {
	t.Helper()
	two := 2
	bp, err := bpm.UpdateBranchProtection(context.Background(), "owner", "repo", "main", provider.UpdateBranchProtectionOptions{
		RequiredApprovingReviews: &two,
	})
	if err != nil {
		if errors.Is(err, provider.ErrNotImplemented) {
			t.Skipf("UpdateBranchProtection: %v (DivergenceStub)", err)
		}
		t.Fatalf("UpdateBranchProtection: %v", err)
	}
	if bp == nil {
		t.Fatal("expected a branch protection, got nil")
	}
}
