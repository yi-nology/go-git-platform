//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/gitbackend"
)

// TestSandboxPushReport is the issue #196 sandbox matrix: per-ref push
// reporting, lease conflicts, atomic all-or-nothing and dry-run previews
// against a real Gitea/Forgejo receive-pack (not a local bare repo).
func TestSandboxPushReport(t *testing.T) {
	t.Run("gitea", func(t *testing.T) { runPushReport(t, giteaSpec) })
	t.Run("forgejo", func(t *testing.T) { runPushReport(t, forgejoSpec) })
}

func runPushReport(t *testing.T, spec platformSpec) {
	t.Helper()
	baseURL, token, container := startPlatform(t, spec)
	if container != "" {
		t.Logf("%s venue: one-shot container %s at %s", spec.kind, container, baseURL)
	} else {
		t.Logf("%s venue: reused external endpoint %s", spec.kind, baseURL)
	}
	p, _ := newProvider(t, spec, baseURL, token)
	auth := gitbackend.AuthConfig{Type: gitbackend.AuthHTTPToken, Token: token}

	for _, backendName := range []string{"native", "gogit"} {
		t.Run(backendName, func(t *testing.T) {
			b := pushTestBackend(t, backendName)
			runPushScenario := func(name string, fn func(t *testing.T, url string)) {
				t.Run(name, func(t *testing.T) {
					repo := fmt.Sprintf("e2e-push-%s-%s-%d", backendName, name, time.Now().UnixNano())
					owner := createRepoForTest(t, p, "", repo)
					fn(t, baseURL+"/"+owner+"/"+repo+".git")
				})
			}
			runPushScenario("success", func(t *testing.T, url string) {
				e2ePushSuccess(t, b, url, auth)
			})
			runPushScenario("lease", func(t *testing.T, url string) {
				e2ePushLease(t, b, url, auth)
			})
			runPushScenario("atomic", func(t *testing.T, url string) {
				e2ePushAtomic(t, b, url, auth)
			})
		})
	}
}

func pushTestBackend(t *testing.T, name string) gitbackend.GitBackend {
	t.Helper()
	switch name {
	case "native":
		b, err := gitbackend.NewNativeGitBackend(gitbackend.Options{})
		if err != nil {
			t.Fatalf("new native backend: %v", err)
		}
		return b
	case "gogit":
		return gitbackend.NewGoGitBackend(gitbackend.Options{})
	default:
		t.Fatalf("unknown backend %q", name)
		return nil
	}
}

// e2ePushSuccess covers a real update, an up-to-date repeat and dry-run
// (native previews; gogit fails closed with ErrDryRunUnsupported).
func e2ePushSuccess(t *testing.T, b gitbackend.GitBackend, url string, auth gitbackend.AuthConfig) {
	t.Helper()
	clone := e2eClone(t, b, url, auth)
	e2eCommit(t, clone, "one.txt", "one", "one")
	wantNew := e2eGit(t, clone, "rev-parse", "HEAD")

	res := e2ePushOne(t, b, clone, auth)
	row := e2eReportRow(t, res.Report, "refs/heads/main")
	if row.Status != gitbackend.PushStatusSucceeded || row.NewSHA != wantNew {
		t.Fatalf("first push row = %+v, want succeeded new=%s", row, wantNew)
	}

	res = e2ePushOne(t, b, clone, auth)
	row = e2eReportRow(t, res.Report, "refs/heads/main")
	if row.Status != gitbackend.PushStatusUpToDate {
		t.Fatalf("second push row = %+v, want up-to-date", row)
	}
	if len(res.PushedRefs) != 0 {
		t.Fatalf("up-to-date PushedRefs = %v, want empty", res.PushedRefs)
	}

	e2eCommit(t, clone, "two.txt", "two", "two")
	if _, isGoGit := b.(*gitbackend.GoGitBackend); isGoGit {
		_, err := b.Push(t.Context(), gitbackend.PushOptions{
			RepoPath: clone, Remote: "origin", DryRun: true,
			RefSpecs: []string{"refs/heads/main:refs/heads/main"}, Auth: auth,
		})
		if !errors.Is(err, gitbackend.ErrDryRunUnsupported) {
			t.Fatalf("gogit dry-run error = %v, want ErrDryRunUnsupported", err)
		}
		return
	}

	res, err := b.Push(t.Context(), gitbackend.PushOptions{
		RepoPath: clone, Remote: "origin", DryRun: true,
		RefSpecs: []string{"refs/heads/main:refs/heads/main"}, Auth: auth,
	})
	if err != nil {
		t.Fatalf("native dry-run: %v", err)
	}
	if res == nil || res.Report == nil || !res.Report.DryRun {
		t.Fatalf("dry-run report = %+v", res)
	}
	if row := e2eReportRow(t, res.Report, "refs/heads/main"); row.Status != gitbackend.PushStatusSucceeded {
		t.Fatalf("dry-run row = %+v, want succeeded", row)
	}
	if got := e2eRemoteRef(t, b, url, auth, "origin/main"); got != wantNew {
		t.Fatalf("dry-run must not update the remote: got %s, want %s", got, wantNew)
	}
}

// e2ePushLease races two clients: A advances the remote, B's stale lease must
// be rejected without overwriting A's commit.
func e2ePushLease(t *testing.T, b gitbackend.GitBackend, url string, auth gitbackend.AuthConfig) {
	t.Helper()
	clientA := e2eClone(t, b, url, auth)
	clientB := e2eClone(t, b, url, auth)

	e2eCommit(t, clientA, "a.txt", "a", "a")
	advanced := e2eGit(t, clientA, "rev-parse", "HEAD")
	e2ePushOne(t, b, clientA, auth)

	stale := e2eGit(t, clientB, "rev-parse", "HEAD")
	if stale == advanced {
		t.Fatal("test setup: B must be behind A")
	}
	e2eCommit(t, clientB, "b.txt", "b", "b")

	res, err := b.Push(t.Context(), gitbackend.PushOptions{
		RepoPath: clientB, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": stale},
		Auth:           auth,
	})
	if err == nil {
		t.Fatal("expected stale lease rejection")
	}
	row := e2eReportRow(t, res.Report, "refs/heads/main")
	if row.Status != gitbackend.PushStatusConflict || row.Reason != "stale info" {
		t.Fatalf("lease row = %+v, want conflict/stale info", row)
	}
	if got := e2eRemoteRef(t, b, url, auth, "origin/main"); got != advanced {
		t.Fatalf("remote main moved: got %s, want A's %s", got, advanced)
	}
}

// e2ePushAtomic sets up a fast-forwardable main and a rejected side ref:
// native --atomic must leave both untouched; non-atomic must update main and
// reject side; gogit fails closed on Atomic.
func e2ePushAtomic(t *testing.T, b gitbackend.GitBackend, url string, auth gitbackend.AuthConfig) {
	t.Helper()
	clientA := e2eClone(t, b, url, auth)

	// A creates and publishes side.
	e2eGit(t, clientA, "checkout", "-b", "side")
	e2eCommit(t, clientA, "side1.txt", "s1", "side 1")
	e2ePushSpec(t, b, clientA, auth, "refs/heads/side:refs/heads/side")

	// B advances the remote side.
	clientB := e2eClone(t, b, url, auth)
	e2eGit(t, clientB, "checkout", "-b", "side", "origin/side")
	e2eCommit(t, clientB, "side2.txt", "s2", "side 2")
	e2ePushSpec(t, b, clientB, auth, "refs/heads/side:refs/heads/side")

	// A's main is a clean fast-forward; A's side is now behind B.
	e2eGit(t, clientA, "checkout", "main")
	e2eCommit(t, clientA, "main1.txt", "m1", "main 1")
	mainBefore := e2eRemoteRef(t, b, url, auth, "origin/main")
	sideBefore := e2eRemoteRef(t, b, url, auth, "origin/side")
	mainWant := e2eGit(t, clientA, "rev-parse", "HEAD")

	specs := []string{"refs/heads/main:refs/heads/main", "refs/heads/side:refs/heads/side"}
	if _, isGoGit := b.(*gitbackend.GoGitBackend); isGoGit {
		_, err := b.Push(t.Context(), gitbackend.PushOptions{
			RepoPath: clientA, Remote: "origin", Atomic: true, RefSpecs: specs, Auth: auth,
		})
		if !errors.Is(err, gitbackend.ErrAtomicPushUnsupported) {
			t.Fatalf("gogit atomic error = %v, want ErrAtomicPushUnsupported", err)
		}
		return
	}

	res, err := b.Push(t.Context(), gitbackend.PushOptions{
		RepoPath: clientA, Remote: "origin", Atomic: true, RefSpecs: specs, Auth: auth,
	})
	if err == nil {
		t.Fatal("expected atomic rejection")
	}
	if res == nil || res.Report == nil || !res.Report.Atomic {
		t.Fatalf("atomic report = %+v", res)
	}
	mainRow := e2eReportRow(t, res.Report, "refs/heads/main")
	if mainRow.Status != gitbackend.PushStatusRejected || !strings.Contains(mainRow.Reason, "atomic push failed") {
		t.Fatalf("atomic main row = %+v", mainRow)
	}
	if got := e2eRemoteRef(t, b, url, auth, "origin/main"); got != mainBefore {
		t.Fatalf("atomic push updated main: got %s, want %s", got, mainBefore)
	}
	if got := e2eRemoteRef(t, b, url, auth, "origin/side"); got != sideBefore {
		t.Fatalf("atomic push updated side: got %s, want %s", got, sideBefore)
	}

	// Non-atomic: main is accepted, side is rejected, both verdicts visible.
	res, err = b.Push(t.Context(), gitbackend.PushOptions{
		RepoPath: clientA, Remote: "origin", RefSpecs: specs, Auth: auth,
	})
	if err == nil {
		t.Fatal("expected side rejection in the non-atomic push")
	}
	if row := e2eReportRow(t, res.Report, "refs/heads/main"); row.Status != gitbackend.PushStatusSucceeded {
		t.Fatalf("non-atomic main row = %+v", row)
	}
	if row := e2eReportRow(t, res.Report, "refs/heads/side"); row.Status != gitbackend.PushStatusConflict {
		t.Fatalf("non-atomic side row = %+v", row)
	}
	if got := e2eRemoteRef(t, b, url, auth, "origin/main"); got != mainWant {
		t.Fatalf("non-atomic main = %s, want %s", got, mainWant)
	}
}

// --- helpers ---

func e2eClone(t *testing.T, b gitbackend.GitBackend, url string, auth gitbackend.AuthConfig) string {
	t.Helper()
	dir := t.TempDir()
	if err := b.Clone(t.Context(), gitbackend.CloneOptions{URL: url, Path: dir, Auth: auth}); err != nil {
		t.Fatalf("clone %s: %v", url, err)
	}
	e2eGit(t, dir, "config", "user.email", "e2e@example.local")
	e2eGit(t, dir, "config", "user.name", "e2e")
	return dir
}

func e2eGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@test.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func e2eCommit(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	e2eGit(t, dir, "add", name)
	e2eGit(t, dir, "commit", "-m", msg)
}

func e2ePushOne(t *testing.T, b gitbackend.GitBackend, dir string, auth gitbackend.AuthConfig) *gitbackend.PushResult {
	t.Helper()
	return e2ePushSpec(t, b, dir, auth, "refs/heads/main:refs/heads/main")
}

func e2ePushSpec(t *testing.T, b gitbackend.GitBackend, dir string, auth gitbackend.AuthConfig, spec string) *gitbackend.PushResult {
	t.Helper()
	res, err := b.Push(t.Context(), gitbackend.PushOptions{
		RepoPath: dir, Remote: "origin",
		RefSpecs: []string{spec},
		Auth:     auth,
	})
	if err != nil {
		t.Fatalf("push %s: %v", spec, err)
	}
	return res
}

func e2eReportRow(t *testing.T, report *gitbackend.PushReport, ref string) gitbackend.RefPushResult {
	t.Helper()
	if report == nil {
		t.Fatalf("nil push report, want a row for %s", ref)
	}
	for _, row := range report.Results {
		if row.Ref == ref {
			return row
		}
	}
	t.Fatalf("no report row for %s (rows: %+v)", ref, report.Results)
	return gitbackend.RefPushResult{}
}

// e2eRemoteRef reads a remote ref through a fresh SDK clone (the test's git
// CLI calls do not carry the SDK credential session).
func e2eRemoteRef(t *testing.T, b gitbackend.GitBackend, url string, auth gitbackend.AuthConfig, ref string) string {
	t.Helper()
	dir := e2eClone(t, b, url, auth)
	return e2eGit(t, dir, "rev-parse", ref)
}
