// Command gitferry is a runnable per-ref mirror sync scenario built on the
// SDK's GitBackend and the structured PushReport. It uses local bare repos,
// so it runs in CI without credentials:
//
//	go run ./examples/gitferry -backend native -dry-run
//
// The scenario: seed a source repository (main + release + tag), preview the
// first mirror push, push it for real, repeat it (up-to-date), then race a
// second writer to show a stale-lease conflict with an explicit per-ref
// verdict.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/gitbackend"
)

func main() {
	var (
		backendName = flag.String("backend", "native", "git backend: native|gogit")
		workdir     = flag.String("workdir", "", "work directory (default: a temp dir)")
		keep        = flag.Bool("keep", false, "keep the work directory")
		dryRun      = flag.Bool("dry-run", false, "preview the first mirror push")
	)
	flag.Parse()
	if err := run(*backendName, *workdir, *keep, *dryRun); err != nil {
		fmt.Fprintln(os.Stderr, "gitferry:", err)
		os.Exit(1)
	}
}

func run(backendName, workdir string, keep, dryRun bool) error {
	ctx := context.Background()
	b, err := newBackend(backendName)
	if err != nil {
		return err
	}

	if workdir == "" {
		workdir, err = os.MkdirTemp("", "gitferry-*")
		if err != nil {
			return err
		}
		if !keep {
			defer func() { _ = os.RemoveAll(workdir) }()
		}
	} else if err := os.MkdirAll(workdir, 0o750); err != nil {
		return err
	}

	work, mirror, err := prepareWorkspace(b, workdir)
	if err != nil {
		return err
	}
	refs := []string{
		"refs/heads/main:refs/heads/main",
		"refs/heads/release:refs/heads/release",
		"refs/tags/v1:refs/tags/v1",
	}

	if err := preview(ctx, b, work, refs); err != nil {
		return err
	}
	if dryRun {
		fmt.Println("dry-run: no refs were changed")
		return nil
	}
	if err := pushTwice(ctx, b, work, refs); err != nil {
		return err
	}
	return conflict(ctx, b, work, mirror, workdir)
}

// prepareWorkspace seeds the source and mirror bare repos, clones the source
// through the SDK and materializes the local branches the mirror refspecs use.
func prepareWorkspace(b gitbackend.GitBackend, workdir string) (work, mirror string, err error) {
	source := filepath.Join(workdir, "source.git")
	mirror = filepath.Join(workdir, "mirror.git")
	seed := filepath.Join(workdir, "seed")
	work = filepath.Join(workdir, "work")

	for _, dir := range []string{source, mirror} {
		if _, err := runGit("", "init", "--bare", dir); err != nil {
			return "", "", err
		}
	}
	if _, err := runGit("", "init", "--initial-branch=main", seed); err != nil {
		return "", "", err
	}
	if err := seedSource(seed, source); err != nil {
		return "", "", err
	}

	// Clone through the SDK: the example exercises the same code path a real
	// sync worker uses (credential wiring included).
	if err := b.Clone(context.Background(), gitbackend.CloneOptions{URL: source, Path: work, Branch: "main"}); err != nil {
		return "", "", oekiterrors.Wrapf(err, "clone source")
	}
	if _, err := runGit(work, "remote", "add", "mirror", mirror); err != nil {
		return "", "", err
	}
	// The clone only creates a local branch for the checked-out default;
	// materialize the other remote branch so the mirror refspecs have a
	// local source (a real worker would push refs/remotes/origin/* directly).
	if _, err := runGit(work, "checkout", "-b", "release", "origin/release"); err != nil {
		return "", "", err
	}
	if _, err := runGit(work, "checkout", "main"); err != nil {
		return "", "", err
	}
	return work, mirror, nil
}

func preview(ctx context.Context, b gitbackend.GitBackend, work string, refs []string) error {
	fmt.Println("== preview ==")
	res, err := b.Push(ctx, gitbackend.PushOptions{
		RepoPath: work, Remote: "mirror", RefSpecs: refs, DryRun: true,
	})
	switch {
	case errors.Is(err, gitbackend.ErrDryRunUnsupported):
		fmt.Println("backend has no dry-run mode; skipping the preview")
		return nil
	case err != nil:
		return oekiterrors.Wrapf(err, "preview push")
	}
	printReport(res.Report)
	return nil
}

func pushTwice(ctx context.Context, b gitbackend.GitBackend, work string, refs []string) error {
	fmt.Println("\n== first push ==")
	first, err := b.Push(ctx, gitbackend.PushOptions{RepoPath: work, Remote: "mirror", RefSpecs: refs})
	if err != nil {
		return oekiterrors.Wrapf(err, "first push")
	}
	printReport(first.Report)

	fmt.Println("\n== repeat (idempotent) ==")
	second, err := b.Push(ctx, gitbackend.PushOptions{RepoPath: work, Remote: "mirror", RefSpecs: refs})
	if err != nil {
		return oekiterrors.Wrapf(err, "second push")
	}
	printReport(second.Report)
	return nil
}

// conflict simulates a second writer moving the mirror's main, then shows a
// stale-lease rejection with its per-ref verdict.
func conflict(ctx context.Context, b gitbackend.GitBackend, work, mirror, workdir string) error {
	fmt.Println("\n== concurrent writer: stale lease ==")
	if err := advanceMirror(mirror, workdir); err != nil {
		return err
	}
	stale, err := runGit(work, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if err := commitFile(work, "local.txt", "local divergence", "local divergence"); err != nil {
		return err
	}
	res, err := b.Push(ctx, gitbackend.PushOptions{
		RepoPath: work, Remote: "mirror",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": stale},
	})
	if err == nil {
		return errors.New("expected the stale lease to be rejected")
	}
	printReport(res.Report)
	fmt.Println("(a rejected/conflict verdict is the expected outcome here)")
	return nil
}

func newBackend(name string) (gitbackend.GitBackend, error) {
	switch name {
	case "native":
		return gitbackend.NewNativeGitBackend(gitbackend.Options{})
	case "gogit":
		return gitbackend.NewGoGitBackend(gitbackend.Options{}), nil
	default:
		return nil, oekiterrors.Newf("unknown backend %q (native|gogit)", name)
	}
}

func seedSource(seed, source string) error {
	if err := commitFile(seed, "README.md", "# source", "initial"); err != nil {
		return err
	}
	if err := commitFile(seed, "main.txt", "main v2", "main v2"); err != nil {
		return err
	}
	if _, err := runGit(seed, "checkout", "-b", "release"); err != nil {
		return err
	}
	if err := commitFile(seed, "release.txt", "release", "release"); err != nil {
		return err
	}
	if _, err := runGit(seed, "tag", "v1"); err != nil {
		return err
	}
	if _, err := runGit(seed, "remote", "add", "origin", source); err != nil {
		return err
	}
	_, err := runGit(seed, "push", "origin", "main", "release", "v1")
	return err
}

// advanceMirror simulates a second writer: it clones the mirror, commits on
// main and pushes, moving the remote ref behind the first client's back.
func advanceMirror(mirror, workdir string) error {
	dir := filepath.Join(workdir, "advance")
	if _, err := runGit("", "clone", "-b", "main", mirror, dir); err != nil {
		return err
	}
	if err := commitFile(dir, "remote.txt", "remote advance", "remote advance"); err != nil {
		return err
	}
	_, err := runGit(dir, "push", "origin", "main")
	return err
}

func commitFile(dir, name, content, msg string) error {
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o600); err != nil {
		return err
	}
	if _, err := runGit(dir, "add", name); err != nil {
		return err
	}
	_, err := runGit(dir, "commit", "-m", msg)
	return err
}

func runGit(dir string, args ...string) (string, error) {
	cmdArgs := args
	if dir != "" {
		cmdArgs = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", cmdArgs...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=gitferry", "GIT_AUTHOR_EMAIL=gitferry@example.local",
		"GIT_COMMITTER_NAME=gitferry", "GIT_COMMITTER_EMAIL=gitferry@example.local",
		// AGENTS 规则四：真 git 夹具不得依赖宿主全局身份/配置（gpgsign、
		// hooksPath、templateDir 等会侵入并使 CI 在配置过的机器上必败）。
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err != nil {
		return text, oekiterrors.Newf("git %v: %w\n%s", args, err, text)
	}
	return text, nil
}

func printReport(r *gitbackend.PushReport) {
	if r == nil {
		fmt.Println("(backend produced no per-ref report)")
		return
	}
	fmt.Printf("%-28s %-12s %-10s %-10s %s\n", "ref", "status", "old", "new", "reason")
	for _, row := range r.Results {
		fmt.Printf("%-28s %-12s %-10s %-10s %s\n",
			row.Ref, row.Status, short(row.OldSHA), short(row.NewSHA), row.Reason)
	}
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
