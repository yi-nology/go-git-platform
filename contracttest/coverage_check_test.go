package contracttest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// coverage_check_test.go is the machine check behind issue #63's
// "coverage matrix" expectation: the Run() suite list and the manager-family
// coverage table must agree in both directions — a suite mounted without a
// table row, or a table row whose suite is not mounted, fails here. The
// optional-capability families that still carry only CapabilitySet
// declaration checks are listed as explicitly uncovered so the gap stays
// machine-visible instead of silently implied; that list held Gists/Starred
// (2C T1), Migrations/ReleaseAssets (2C T2), Deployments/ForkSync (2C T3),
// TeamReviews (2C T4) and emptied in 2C T5 — all seven optional families of
// roadmap §2.4 have wire suites — before ArchiveManager (GitLab-only, pinned
// in adapter/gitlab/archive_test.go) registered as the current gap. The third-way
// check (TestCapabilityFamiliesAllRegistered) pins every CapabilitySet
// field into one of the two registries.
// coveredFamilies maps each manager family to the suite that carries its
// behavior assertions. Core families must all be present here; an optional
// capability family with no shared suite yet goes in uncoveredFamilies below.
var coveredFamilies = map[string]string{
	"LabelManager":            "LabelsSuite",
	"IssueManager":            "IssuesSuite",
	"ReviewManager":           "ReviewsSuite",
	"MilestoneManager":        "MilestonesSuite",
	"SearchManager":           "SearchSuite",
	"ReleaseManager":          "ReleaseSuite",
	"CommitStatusManager":     "CommitStatusSuite",
	"NotificationManager":     "NotificationsSuite",
	"ReactionManager":         "ReactionsSuite",
	"BranchProtectionManager": "BranchProtectionsSuite",
	"CollaboratorManager":     "CollaboratorsSuite",
	"WebhookConfigManager":    "WebhookConfigSuite",
	"NoteManager":             "NotesSuite",
	"DeployKeyManager":        "DeployKeysSuite",
	"RepoStatsManager":        "RepoStatsSuite",
	"UserManager":             "UsersSuite",
	"CILogManager":            "CILogsSuite",
	"RepoTemplateManager":     "RepoTemplatesSuite",
	"ChangeRequestManager":    "CRSuite",
	"BranchManager":           "BranchSuite",
	"CommitManager":           "CommitSuite",
	"DiffManager":             "DiffSuite",
	"FileManager":             "FileSuite",
	"GistManager":             "GistsSuite",
	"StarredManager":          "StarredSuite",
	"MigrationManager":        "MigrationsSuite",
	"ReleaseAssetManager":     "ReleaseAssetsSuite",
	"DeploymentManager":       "DeploymentsSuite",
	"ForkSyncManager":         "ForkSyncSuite",
	"TeamReviewManager":       "TeamReviewsSuite",
}

// nonFamilySuites are cross-cutting suites mounted by Run() that do not
// correspond to a manager family in coveredFamilies.
var nonFamilySuites = map[string]bool{
	"DivergenceSuite":  true, // checks the divergence ledgers themselves
	"ErrorClassSuite":  true, // error-classification matrix (401/403/409/429/5xx)
	"OperationSuite":   true, // operation-level capability tri-state
	"EnsureIssueSuite": true, // mutation/ensure semantics (not a manager family)
}

func TestRunCoverageMatrix(t *testing.T) {
	// mountedSuites is parsed from Run()'s actual t.Run calls, not a
	// hand-maintained copy: deleting a suite from Run() while leaving the
	// tables intact must turn this test red.
	mountedSuites := mountedRunSubtests(t)

	// Direction 1: every table row's suite must be mounted in Run().
	for family, suite := range coveredFamilies {
		if !mountedSuites[suite] {
			t.Errorf("family %s claims coverage by %q, but Run() mounts no such suite — wire it or fix the table", family, suite)
		}
	}

	// Direction 2: every mounted *Suite subtest must carry a table row (the
	// Platform-level subtests are not family suites).
	for suite := range mountedSuites {
		claimed := false
		for _, suiteName := range coveredFamilies {
			if suiteName == suite {
				claimed = true
				break
			}
		}
		// Cross-cutting suites (ledger/error-class/operation/ensure) check
		// contracts that are not manager families.
		if !claimed && !nonFamilySuites[suite] && len(suite) > 5 && suite[len(suite)-5:] == "Suite" {
			t.Errorf("Run() mounts %q but no manager family claims its coverage — add the family to coveredFamilies (or register the gap here)", suite)
		}
	}
}

// mountedRunSubtests parses contracttest.go and returns the name argument of
// every t.Run(...) call inside the package-level Run function.
func mountedRunSubtests(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "contracttest.go", nil, 0)
	if err != nil {
		t.Fatalf("parse contracttest.go: %v", err)
	}
	var runFn *ast.FuncDecl
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if ok && fd.Recv == nil && fd.Name.Name == "Run" {
			runFn = fd
			break
		}
	}
	if runFn == nil {
		t.Fatal("package-level Run function not found in contracttest.go")
	}
	out := make(map[string]bool)
	ast.Inspect(runFn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Run" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "t" {
			return true
		}
		if len(call.Args) == 0 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Fatalf("t.Run with non-literal name in Run(): %v", call.Args[0])
		}
		name, uerr := strconv.Unquote(lit.Value)
		if uerr != nil {
			t.Fatalf("unquote t.Run name %s: %v", lit.Value, uerr)
		}
		out[name] = true
		return true
	})
	if len(out) == 0 {
		t.Fatal("no t.Run subtests parsed from Run()")
	}
	return out
}

// uncoveredFamilies 历史缺口已清零 2C，新可选族先入 coveredFamilies——
// 保留注册表以维持 TestCapabilityFamiliesAllRegistered 的 covered∪uncovered
// 语义（翻转守卫 TestOptionalCapabilityFamiliesUncovered 已随 T5 删除：
// 空循环断言不了任何东西，缺口可见性由本注册表与 AllRegistered 承接）。
// ArchiveManager 目前无共享 wire 套件（仅 GitLab，行为由 adapter/gitlab/
// archive_test.go 钉住），登记在此保持机器可见。
var uncoveredFamilies = map[string]string{
	"ArchiveManager": "",
}

// capFieldToFamily maps every CapabilitySet field to its manager family —
// the third direction of the coverage matrix (issue #123): the two original
// directions (suite↔table) cannot see a NEW capability that enters neither
// registry. This map + reflection over CapabilitySet closes the hole: a new
// CapabilitySet field with no row in either registry fails here.
var capFieldToFamily = map[string]string{
	"Issues":            "IssueManager",
	"Search":            "SearchManager",
	"Labels":            "LabelManager",
	"Milestones":        "MilestoneManager",
	"Reviews":           "ReviewManager",
	"CommitStatuses":    "CommitStatusManager",
	"Notifications":     "NotificationManager",
	"Reactions":         "ReactionManager",
	"BranchProtections": "BranchProtectionManager",
	"Collaborators":     "CollaboratorManager",
	"WebhookConfig":     "WebhookConfigManager",
	"DeployKeys":        "DeployKeyManager",
	"RepoStats":         "RepoStatsManager",
	"Users":             "UserManager",
	"Gists":             "GistManager",
	"Starred":           "StarredManager",
	"Migrations":        "MigrationManager",
	"ReleaseAssets":     "ReleaseAssetManager",
	"CILogs":            "CILogManager",
	"Deployments":       "DeploymentManager",
	"RepoTemplates":     "RepoTemplateManager",
	"ForkSync":          "ForkSyncManager",
	"TeamReviews":       "TeamReviewManager",
	"Archive":           "ArchiveManager",
}

// TestCapabilityFamiliesAllRegistered is the third-way assertion (issue
// #123): every CapabilitySet field maps to a manager family, and every such
// family is registered in coveredFamilies ∪ uncoveredFamilies. A new
// optional capability that enters neither registry (the TeamReviews escape
// that motivated this) now fails here instead of silently vanishing from
// the machine-visible coverage record.
func TestCapabilityFamiliesAllRegistered(t *testing.T) {
	typ := reflect.TypeOf(provider.CapabilitySet{})
	registered := func(family string) bool {
		if _, ok := coveredFamilies[family]; ok {
			return true
		}
		_, ok := uncoveredFamilies[family]
		return ok
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		family, ok := capFieldToFamily[field.Name]
		if !ok {
			t.Errorf("CapabilitySet field %q has no manager-family row in capFieldToFamily — register it (and put it in coveredFamilies or uncoveredFamilies)", field.Name)
			continue
		}
		if !registered(family) {
			t.Errorf("family %s (CapabilitySet.%s) is in neither coveredFamilies nor uncoveredFamilies — the coverage record is incomplete", family, field.Name)
		}
	}
	// And the converse: no stale family names lingering in the static map.
	for field, family := range capFieldToFamily {
		if _, ok := typ.FieldByName(field); !ok {
			t.Errorf("capFieldToFamily maps %q to %q, but CapabilitySet has no such field — drop the stale row", field, family)
		}
	}
}
