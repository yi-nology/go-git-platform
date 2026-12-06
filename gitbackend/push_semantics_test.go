package gitbackend

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestNative_PushDefaultsRemoteToOrigin pins the cross-backend default:
// gogit already resolves an empty remote to origin; native used to pass ""
// straight to git ("” does not appear to be a git repository").
func TestNative_PushDefaultsRemoteToOrigin(t *testing.T) {
	b := newTestNativeBackend(t)
	origin := bareOrigin(t)
	repo := t.TempDir()
	gitOutput(t, repo, "init", "--initial-branch=main")
	gitOutput(t, repo, "config", "user.email", "test@test.com")
	gitOutput(t, repo, "config", "user.name", "Test")
	gitOutput(t, repo, "remote", "add", "origin", origin)
	commitFile(t, repo, "a.txt", "a", "a")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: repo,
		RefSpecs: []string{"refs/heads/main:refs/heads/main"},
	})
	if err != nil {
		t.Fatalf("Push without Remote: %v", err)
	}
	want := gitOutput(t, repo, "rev-parse", "refs/heads/main")
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != want {
		t.Fatalf("origin main = %s, want %s", got, want)
	}
	if res == nil || !slices.Contains(res.PushedRefs, "main") {
		t.Fatalf("PushResult = %+v, want PushedRefs containing main", res)
	}
}

// TestGoGit_PushDefaultPushesCurrentBranchOnly pins push.default alignment:
// an empty RefSpecs must publish the current branch, not every local branch
// (the old refs/heads/*:* wildcard published them all).
func TestGoGit_PushDefaultPushesCurrentBranchOnly(t *testing.T) {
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
	commitFile(t, clone, "main.txt", "v2", "main v2")
	gitOutput(t, clone, "checkout", "-b", "other")
	commitFile(t, clone, "other.txt", "x", "other work")
	gitOutput(t, clone, "checkout", "main")

	res, err := b.Push(context.Background(), PushOptions{RepoPath: clone})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	want := gitOutput(t, clone, "rev-parse", "refs/heads/main")
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != want {
		t.Fatalf("origin main = %s, want %s", got, want)
	}
	if err := exec.Command("git", "-C", origin, "show-ref", "--verify", "--quiet", "refs/heads/other").Run(); err == nil {
		t.Fatal("default push must not publish unrelated local branch other")
	}
	if res == nil || !slices.Contains(res.PushedRefs, "main") || slices.Contains(res.PushedRefs, "other") {
		t.Fatalf("PushResult = %+v, want only main", res)
	}
}

// TestGoGit_PushMirrorPrunesStaleRefs pins --mirror parity: native deletes
// remote-only refs, so gogit must pass Prune instead of leaving them behind.
func TestGoGit_PushMirrorPrunesStaleRefs(t *testing.T) {
	b := newTestGoGitBackend(t)
	origin := bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	gitOutput(t, seed, "checkout", "-b", "stale")
	commitFile(t, seed, "stale.txt", "stale", "stale work")
	gitOutput(t, seed, "push", "-q", "origin", "stale")
	gitOutput(t, seed, "checkout", "main")

	clone := t.TempDir()
	cloneRepo(t, origin, clone)
	// The bare origin's HEAD may not point at main; make the clone's local
	// main explicit so refs/heads/main is part of the mirror source set.
	gitOutput(t, clone, "checkout", "-B", "main", "origin/main")
	if err := exec.Command("git", "-C", origin, "show-ref", "--verify", "--quiet", "refs/heads/stale").Run(); err != nil {
		t.Fatalf("setup: origin has no stale ref: %v", err)
	}

	if _, err := b.Push(context.Background(), PushOptions{RepoPath: clone, Remote: "origin", Mirror: true}); err != nil {
		t.Fatalf("mirror push: %v", err)
	}
	if err := exec.Command("git", "-C", origin, "show-ref", "--verify", "--quiet", "refs/heads/stale").Run(); err == nil {
		t.Fatal("mirror push must prune the remote-only stale ref")
	}
}

// TestNative_CommitWithIdentity_MultilineMessage pins the argv guard fix:
// multi-line messages are legitimate (git supports them); only non-text
// control characters stay rejected.
func TestNative_CommitWithIdentity_MultilineMessage(t *testing.T) {
	b := newTestNativeBackend(t)
	repo := createTestRepo(t)
	msg := "subject\n\nbody line"
	if err := b.CommitWithIdentity(context.Background(), repo, "Test", "test@test.com", msg); err != nil {
		t.Fatalf("CommitWithIdentity: %v", err)
	}
	got := strings.TrimSpace(gitOutput(t, repo, "log", "-1", "--format=%B"))
	if got != msg {
		t.Fatalf("commit message = %q, want %q", got, msg)
	}
}

// TestConfigureAuth_SSHAgentModeKeepsHostKeyPolicy pins the agent-mode fix:
// when a host-key policy is configured (a resolved fingerprint materializes
// KnownHostsPath, an explicit insecure switch, or a caller-supplied
// known_hosts), GIT_SSH_COMMAND must carry it even without key material —
// otherwise the pin never reaches the real ssh session. Plain agent auth
// keeps the user's ambient ssh configuration untouched.
func TestConfigureAuth_SSHAgentModeKeepsHostKeyPolicy(t *testing.T) {
	b := newTestNativeBackend(t)

	// No policy: ambient config wins (we must not force accept-new over a
	// stricter ~/.ssh/config).
	cmd := exec.Command("git", "--version")
	cleanup, err := b.configureAuth(cmd, AuthConfig{Type: AuthSSH}, nil)
	if err != nil {
		t.Fatalf("configureAuth: %v", err)
	}
	cleanup()
	if joined := strings.Join(cmd.Env, "\n"); strings.Contains(joined, "GIT_SSH_COMMAND=") {
		t.Fatalf("plain agent auth must keep ambient ssh config; env=%s", joined)
	}

	// A resolved pin: KnownHostsPath must reach the real session.
	cmd = exec.Command("git", "--version")
	cleanup, err = b.configureAuth(cmd, AuthConfig{Type: AuthSSH, KnownHostsPath: "/tmp/kh known"}, nil)
	if err != nil {
		t.Fatalf("configureAuth with known_hosts: %v", err)
	}
	cleanup()
	joined := strings.Join(cmd.Env, "\n")
	if !strings.Contains(joined, "GIT_SSH_COMMAND=") ||
		!strings.Contains(joined, "StrictHostKeyChecking=accept-new") ||
		!strings.Contains(joined, "'/tmp/kh known'") {
		t.Fatalf("agent-mode pin must carry known_hosts in GIT_SSH_COMMAND; env=%s", joined)
	}

	// Explicit insecure switch is honored for agent auth too.
	cmd = exec.Command("git", "--version")
	cleanup, err = b.configureAuth(cmd, AuthConfig{Type: AuthSSH, InsecureSkipTLS: true}, nil)
	if err != nil {
		t.Fatalf("configureAuth insecure: %v", err)
	}
	cleanup()
	joined = strings.Join(cmd.Env, "\n")
	if !strings.Contains(joined, "StrictHostKeyChecking=no") {
		t.Fatalf("agent-mode insecure switch must be honored; env=%s", joined)
	}

	cmd = exec.Command("git", "--version")
	cleanup, err = b.configureAuth(cmd, AuthConfig{Type: AuthSSH, SSHKey: "/tmp/key with space"}, nil)
	if err != nil {
		t.Fatalf("configureAuth with key: %v", err)
	}
	cleanup()
	joined = strings.Join(cmd.Env, "\n")
	if !strings.Contains(joined, "ssh -i '/tmp/key with space'") {
		t.Fatalf("key path must be shell-quoted in GIT_SSH_COMMAND; env=%s", joined)
	}
}

// TestTransportAuth_SSHAgentFailClosed pins the gogit side: agent auth used
// to fall through to anonymous; without a reachable agent it must fail with
// ErrAuthFailed instead.
func TestTransportAuth_SSHAgentFailClosed(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(t.TempDir(), "missing.sock"))
	am, err := TransportAuth(AuthConfig{Type: AuthSSH})
	if am != nil || err == nil {
		t.Fatalf("TransportAuth(agent, no socket) = (%v, %v), want nil + error", am, err)
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("error = %v, want errors.Is(ErrAuthFailed)", err)
	}
}
