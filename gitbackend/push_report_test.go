package gitbackend

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	shaA = "1111111111111111111111111111111111111111"
	shaB = "2222222222222222222222222222222222222222"
	shaC = "3333333333333333333333333333333333333333"
)

func TestParsePushPorcelain(t *testing.T) {
	out := "To ../origin.git\n" +
		"*\trefs/heads/feat:refs/heads/other\t[new branch]\n" +
		"=\trefs/heads/main:refs/heads/main\t[up to date]\n" +
		"!\trefs/heads/main:refs/heads/main\t[rejected] (stale info)\n" +
		"-\t:refs/heads/tmp\t[deleted]\n" +
		" \trefs/heads/main:refs/heads/main\t1e67013..0b9ea40\n" +
		"Done\n"
	got := parsePushPorcelain(out)
	want := []pushPorcelainLine{
		{flag: '*', src: "refs/heads/feat", dst: "refs/heads/other", reason: "new branch"},
		{flag: '=', src: "refs/heads/main", dst: "refs/heads/main", reason: "up to date"},
		{flag: '!', src: "refs/heads/main", dst: "refs/heads/main", reason: "stale info"},
		{flag: '-', src: "", dst: "refs/heads/tmp", reason: "deleted"},
		{flag: ' ', src: "refs/heads/main", dst: "refs/heads/main", reason: ""},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parsePushPorcelain = %+v, want %+v", got, want)
	}
	if parsePushPorcelain("fatal: authentication failed\n") != nil {
		t.Fatal("non-porcelain output must yield nil")
	}
}

func TestStatusFromPorcelain(t *testing.T) {
	cases := []struct {
		flag   byte
		reason string
		want   PushStatus
	}{
		{'=', "up to date", PushStatusUpToDate},
		{'!', "stale info", PushStatusConflict},
		{'!', "fetch first", PushStatusConflict},
		{'!', "non-fast-forward", PushStatusConflict},
		{'!', "atomic push failed", PushStatusRejected},
		{'!', "hook declined", PushStatusRejected},
		{' ', "", PushStatusSucceeded},
		{'+', "forced update", PushStatusSucceeded},
		{'*', "new branch", PushStatusSucceeded},
		{'-', "deleted", PushStatusSucceeded},
		{'?', "", PushStatusUnknown},
	}
	for _, c := range cases {
		if got := statusFromPorcelain(c.flag, c.reason); got != c.want {
			t.Errorf("statusFromPorcelain(%q, %q) = %q, want %q", c.flag, c.reason, got, c.want)
		}
	}
}

func TestBuildNativePushReport(t *testing.T) {
	refs := map[string]string{
		"refs/heads/main":          shaA,
		"refs/heads/other":         shaC,
		"refs/remotes/origin/main": shaB,
		"HEAD":                     shaA,
	}
	lines := []pushPorcelainLine{
		{flag: '*', src: "refs/heads/other", dst: "refs/heads/other", reason: "new branch"},
		{flag: '=', src: "refs/heads/main", dst: "refs/heads/main", reason: "up to date"},
		{flag: '!', src: "refs/heads/main", dst: "refs/heads/main", reason: "stale info"},
		{flag: '-', src: "", dst: "refs/heads/tmp", reason: "deleted"},
	}
	report, pushed, errs := buildNativePushReport(PushOptions{}, "origin", lines, refs, false)
	if report == nil || len(report.Results) != 4 {
		t.Fatalf("report = %+v", report)
	}
	if got := report.Results[0]; got.Status != PushStatusSucceeded || got.NewSHA != shaC || got.OldSHA != "" {
		t.Errorf("new branch row = %+v", got)
	}
	if got := report.Results[1]; got.Status != PushStatusUpToDate || got.OldSHA != shaA || got.NewSHA != shaA {
		t.Errorf("up-to-date row = %+v", got)
	}
	if got := report.Results[2]; got.Status != PushStatusConflict || got.OldSHA != shaB || got.Reason != "stale info" {
		t.Errorf("conflict row = %+v", got)
	}
	if got := report.Results[3]; got.Status != PushStatusSucceeded || got.NewSHA != "" || got.Reason != "deleted" {
		t.Errorf("delete row = %+v", got)
	}
	if !slices.Equal(pushed, []string{"other", "tmp"}) {
		t.Errorf("pushed = %v", pushed)
	}
	if !slices.Equal(errs, []string{"! main (stale info)"}) {
		t.Errorf("errs = %v", errs)
	}
}

func TestBuildNativePushReportFillsAtomicOmissions(t *testing.T) {
	refs := map[string]string{
		"refs/heads/main":          shaA,
		"refs/remotes/origin/main": shaB,
	}
	opts := PushOptions{
		Atomic:   true,
		RefSpecs: []string{"refs/heads/main:refs/heads/main", "refs/heads/side:refs/heads/side"},
	}
	// Gitea/Forgejo report only the ref whose rejection tripped the group.
	lines := []pushPorcelainLine{
		{flag: '!', src: "refs/heads/side", dst: "refs/heads/side", reason: "fetch first"},
	}
	report, _, errs := buildNativePushReport(opts, "origin", lines, refs, true)
	if report == nil || !report.Atomic {
		t.Fatalf("report = %+v", report)
	}
	main := reportRow(t, report, "refs/heads/main")
	if main.Status != PushStatusRejected || main.Reason != "atomic push failed" || main.OldSHA != shaB {
		t.Fatalf("synthesized main row = %+v", main)
	}
	if !slices.Contains(errs, "! main (atomic push failed)") {
		t.Fatalf("errs = %v, want the synthesized main rejection", errs)
	}
}

func reportRow(t *testing.T, report *PushReport, ref string) RefPushResult {
	t.Helper()
	if report == nil {
		t.Fatalf("nil report, want a row for %s", ref)
	}
	for _, row := range report.Results {
		if row.Ref == ref {
			return row
		}
	}
	t.Fatalf("no report row for %s (rows: %+v)", ref, report.Results)
	return RefPushResult{}
}

func TestNative_PushReportSuccessAndUpToDate(t *testing.T) {
	b := newTestNativeBackend(t)
	ctx := context.Background()
	_, clone := setupAtomicPush(t)
	wantNew := gitOutput(t, clone, "rev-parse", "refs/heads/good")

	res, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good"},
	})
	if err != nil {
		t.Fatalf("push good: %v", err)
	}
	row := reportRow(t, res.Report, "refs/heads/good")
	if row.Status != PushStatusSucceeded || row.NewSHA != wantNew {
		t.Fatalf("success row = %+v, want new=%s", row, wantNew)
	}
	if !slices.Contains(res.PushedRefs, "good") {
		t.Fatalf("PushedRefs = %v, want good", res.PushedRefs)
	}

	res, err = b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good"},
	})
	if err != nil {
		t.Fatalf("second push: %v", err)
	}
	row = reportRow(t, res.Report, "refs/heads/good")
	if row.Status != PushStatusUpToDate {
		t.Fatalf("second push row = %+v, want up-to-date", row)
	}
	if row.OldSHA != wantNew || row.NewSHA != wantNew {
		t.Fatalf("up-to-date SHAs = %s..%s, want %s..%s", row.OldSHA, row.NewSHA, wantNew, wantNew)
	}
	if len(res.PushedRefs) != 0 {
		t.Fatalf("up-to-date PushedRefs = %v, want empty", res.PushedRefs)
	}
}

func TestNative_PushReportDryRun(t *testing.T) {
	b := newTestNativeBackend(t)
	origin, clone := setupAtomicPush(t)
	before := gitOutput(t, origin, "rev-parse", "refs/heads/good")
	wantNew := gitOutput(t, clone, "rev-parse", "refs/heads/good")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin", DryRun: true,
		RefSpecs: []string{"refs/heads/good:refs/heads/good"},
	})
	if err != nil {
		t.Fatalf("dry-run push: %v", err)
	}
	if res == nil || res.Report == nil || !res.Report.DryRun {
		t.Fatalf("dry-run report = %+v", res)
	}
	row := reportRow(t, res.Report, "refs/heads/good")
	if row.Status != PushStatusSucceeded || row.NewSHA != wantNew {
		t.Fatalf("dry-run row = %+v, want new=%s", row, wantNew)
	}
	if !slices.Contains(res.PushedRefs, "good") {
		t.Fatalf("dry-run PushedRefs = %v, want the ref it would update", res.PushedRefs)
	}
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/good"); got != before {
		t.Fatalf("dry-run changed the remote: before=%s after=%s", before, got)
	}
}

func TestNative_PushReportLeaseConflict(t *testing.T) {
	b := newTestNativeBackend(t)
	origin, seed, clone, expected := leaseSetup(t)
	commitFile(t, seed, "concurrent.txt", "x", "concurrent update")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	advanced := gitOutput(t, origin, "rev-parse", "refs/heads/main")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": expected},
	})
	if err == nil {
		t.Fatal("expected lease rejection")
	}
	row := reportRow(t, res.Report, "refs/heads/main")
	if row.Status != PushStatusConflict || row.Reason != "stale info" {
		t.Fatalf("lease row = %+v, want conflict/stale info", row)
	}
	if len(res.PushedRefs) != 0 {
		t.Fatalf("lease rejection PushedRefs = %v, want empty", res.PushedRefs)
	}
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != advanced {
		t.Fatalf("remote must stay at %s, got %s", advanced, got)
	}
}

func TestNative_PushReportAtomicAndPartial(t *testing.T) {
	b := newTestNativeBackend(t)
	ctx := context.Background()
	specs := []string{"refs/heads/good:refs/heads/good", "refs/heads/main:refs/heads/main"}

	t.Run("atomic", func(t *testing.T) {
		_, clone := setupAtomicPush(t)
		res, err := b.Push(ctx, PushOptions{RepoPath: clone, Remote: "origin", Atomic: true, RefSpecs: specs})
		if err == nil {
			t.Fatal("expected atomic rejection")
		}
		if res == nil || res.Report == nil || !res.Report.Atomic {
			t.Fatalf("atomic report = %+v", res)
		}
		good := reportRow(t, res.Report, "refs/heads/good")
		if good.Status != PushStatusRejected || !strings.Contains(good.Reason, "atomic push failed") {
			t.Errorf("atomic good row = %+v", good)
		}
		main := reportRow(t, res.Report, "refs/heads/main")
		if main.Status != PushStatusConflict && main.Status != PushStatusRejected {
			t.Errorf("atomic main row = %+v", main)
		}
		if len(res.PushedRefs) != 0 {
			t.Errorf("atomic PushedRefs = %v, want empty", res.PushedRefs)
		}
	})

	t.Run("non-atomic partial", func(t *testing.T) {
		_, clone := setupAtomicPush(t)
		res, err := b.Push(ctx, PushOptions{RepoPath: clone, Remote: "origin", RefSpecs: specs})
		if err == nil {
			t.Fatal("expected rejection of main")
		}
		if res == nil || res.Report == nil || res.Report.Atomic {
			t.Fatalf("partial report = %+v", res)
		}
		if good := reportRow(t, res.Report, "refs/heads/good"); good.Status != PushStatusSucceeded {
			t.Errorf("partial good row = %+v", good)
		}
		if main := reportRow(t, res.Report, "refs/heads/main"); main.Status != PushStatusConflict {
			t.Errorf("partial main row = %+v", main)
		}
		if !slices.Contains(res.PushedRefs, "good") {
			t.Errorf("partial PushedRefs = %v, want good", res.PushedRefs)
		}
		if len(res.Errors) == 0 {
			t.Error("partial Errors must carry the rejection")
		}
	})
}

func TestGoGit_PushReportSuccessAndUpToDate(t *testing.T) {
	b := newTestGoGitBackend(t)
	ctx := context.Background()
	_, clone := setupAtomicPush(t)
	wantNew := gitOutput(t, clone, "rev-parse", "refs/heads/good")

	res, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good"},
	})
	if err != nil {
		t.Fatalf("gogit push good: %v", err)
	}
	row := reportRow(t, res.Report, "refs/heads/good")
	if row.Status != PushStatusSucceeded || row.NewSHA != wantNew || row.OldSHA == "" {
		t.Fatalf("gogit success row = %+v, want old known and new=%s", row, wantNew)
	}

	res, err = b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good"},
	})
	if err != nil {
		t.Fatalf("gogit second push: %v", err)
	}
	if row := reportRow(t, res.Report, "refs/heads/good"); row.Status != PushStatusUpToDate {
		t.Fatalf("gogit up-to-date row = %+v", row)
	}
}

func TestGoGit_PushReportLeaseConflict(t *testing.T) {
	b := newTestGoGitBackend(t)
	origin, seed, clone, expected := leaseSetup(t)
	commitFile(t, seed, "concurrent.txt", "x", "concurrent update")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	advanced := gitOutput(t, origin, "rev-parse", "refs/heads/main")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": expected},
	})
	if err == nil {
		t.Fatal("expected gogit lease rejection")
	}
	row := reportRow(t, res.Report, "refs/heads/main")
	if row.Status != PushStatusConflict || row.Reason != "stale info" {
		t.Fatalf("gogit lease row = %+v, want conflict/stale info", row)
	}
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != advanced {
		t.Fatalf("remote must stay at %s, got %s", advanced, got)
	}
}

func TestPushDryRunUnsupportedByGoGit(t *testing.T) {
	b := newTestGoGitBackend(t)
	_, err := b.Push(context.Background(), PushOptions{RepoPath: t.TempDir(), DryRun: true})
	if !errors.Is(err, ErrDryRunUnsupported) {
		t.Fatalf("gogit DryRun error = %v, want ErrDryRunUnsupported", err)
	}
}

func TestGoGit_PushReportEmptyRemote(t *testing.T) {
	b := newTestGoGitBackend(t)
	origin := bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")

	clone := t.TempDir()
	cloneRepo(t, origin, clone)
	empty := bareOrigin(t)
	gitOutput(t, clone, "remote", "add", "empty", empty)
	want := gitOutput(t, clone, "rev-parse", "refs/heads/main")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "empty",
		RefSpecs: []string{"refs/heads/main:refs/heads/main"},
	})
	if err != nil {
		t.Fatalf("gogit first push to empty remote: %v", err)
	}
	row := reportRow(t, res.Report, "refs/heads/main")
	if row.Status != PushStatusSucceeded || row.OldSHA != "" || row.NewSHA != want {
		t.Fatalf("empty-remote row = %+v, want succeeded new=%s", row, want)
	}
	if !slices.Contains(res.PushedRefs, "main") {
		t.Fatalf("PushedRefs = %v, want main", res.PushedRefs)
	}
}
