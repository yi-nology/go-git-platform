package gitbackend

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// 本文件是 issue #222–#229 的跨后端（native / gogit）回归测试：以契约注释与
// native 后的 git 行为为真值，把同一夹具分别喂给两个后端并断言一致。

// --- #222：ForceWithLease 只保护被 lease 的 ref ---

// leaseSiblingSetup 构造「origin 有 a、b 两分支；本地两侧都改成非快进，只对
// a 持有 lease，而远端 b 又被别人推进过」的现场。remoteA 是 a 的远端 SHA（未
// 变，lease 有效），remoteB 是 b 被推进后的远端 SHA（未 lease，禁止覆盖）。
func leaseSiblingSetup(t *testing.T) (origin, clone, remoteA, remoteB string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")

	gitOutput(t, seed, "checkout", "-q", "-b", "a")
	commitFile(t, seed, "a.txt", "a v1", "a v1")
	gitOutput(t, seed, "push", "-q", "origin", "a")
	remoteA = gitOutput(t, seed, "rev-parse", "a")

	gitOutput(t, seed, "checkout", "-q", "-b", "b", "main")
	commitFile(t, seed, "b.txt", "b v1", "b v1")
	gitOutput(t, seed, "push", "-q", "origin", "b")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)

	// 远端 b 被另一处推进：本地 b 的改写（--amend）因此是非快进。
	gitOutput(t, seed, "checkout", "-q", "b")
	commitFile(t, seed, "b.txt", "b remote", "remote advance b")
	gitOutput(t, seed, "push", "-q", "origin", "b")
	remoteB = gitOutput(t, seed, "rev-parse", "b")

	// 本地把 a、b 都改写成非快进版本。
	gitOutput(t, clone, "checkout", "-q", "-b", "a", "origin/a")
	gitOutput(t, clone, "commit", "--amend", "-q", "-m", "rewritten a")
	gitOutput(t, clone, "checkout", "-q", "-b", "b", "origin/b")
	gitOutput(t, clone, "commit", "--amend", "-q", "-m", "rewritten b")
	return origin, clone, remoteA, remoteB
}

func TestParity_PushForceWithLeaseProtectsUnleasedRefs(t *testing.T) {
	ctx := context.Background()
	type backend struct {
		name string
		push func(PushOptions) (*PushResult, error)
	}
	backends := []backend{
		{"native", func(o PushOptions) (*PushResult, error) { return newTestNativeBackend(t).Push(ctx, o) }},
		{"gogit", func(o PushOptions) (*PushResult, error) { return newTestGoGitBackend(t).Push(ctx, o) }},
	}
	for _, be := range backends {
		t.Run(be.name, func(t *testing.T) {
			origin, clone, remoteA, remoteB := leaseSiblingSetup(t)
			_, err := be.push(PushOptions{
				RepoPath:       clone,
				Remote:         "origin",
				RefSpecs:       []string{"refs/heads/a:refs/heads/a", "refs/heads/b:refs/heads/b"},
				ForceWithLease: map[string]string{"refs/heads/a": remoteA},
			})
			if err == nil {
				t.Fatalf("push must fail: unleased ref b is non-fast-forward on the remote")
			}
			// 安全不变量：未 lease 的兄弟 ref 不能被覆盖（旧 gogit 因全局 Force
			// 把远端 b 强推覆盖并报成功）。
			if got := gitOutput(t, origin, "rev-parse", "refs/heads/b"); got != remoteB {
				t.Fatalf("unleased ref b was overwritten: remote b = %s, want %s", got, remoteB)
			}
			if be.name == "native" {
				// lease 有效的 a 仍应按期望更新（条件强推语义未被削弱）。
				if got, want := gitOutput(t, origin, "rev-parse", "refs/heads/a"), gitOutput(t, clone, "rev-parse", "refs/heads/a"); got != want {
					t.Fatalf("leased ref a = %s, want force-updated %s", got, want)
				}
			}
		})
	}
}

// --- #223：CreateBranch 空 ref 契约 = HEAD ---

func TestParity_CreateBranchEmptyRefDefaultsToHEAD(t *testing.T) {
	ctx := context.Background()
	for name, b := range map[string]BranchOps{
		"native": newTestNativeBackend(t),
		"gogit":  newTestGoGitBackend(t),
	} {
		t.Run(name, func(t *testing.T) {
			repo := createTestRepo(t)
			tip := headHash(t, repo)
			if err := b.CreateBranch(ctx, repo, "feature", ""); err != nil {
				t.Fatalf("CreateBranch with empty ref: %v", err)
			}
			if got := gitOutput(t, repo, "rev-parse", "refs/heads/feature"); got != tip {
				t.Fatalf("feature = %s, want HEAD %s", got, tip)
			}
		})
	}
}

// --- #224：merge 历史下的范围遍历与 ahead/behind ---

// mergeHistoryFixture 构造 A → (main) Y、A → (feature) X、M = merge(Y, X) 的
// 历史，并让 origin/main 停在 Y。返回仓库路径、A 与 M 的 SHA。
func mergeHistoryFixture(t *testing.T) (repo, aHash, mHash string) {
	t.Helper()
	origin := bareOrigin(t)
	repo = t.TempDir()
	gitOutput(t, repo, "init", "--initial-branch=main")
	gitOutput(t, repo, "config", "user.email", "test@test.com")
	gitOutput(t, repo, "config", "user.name", "Test")
	gitOutput(t, repo, "remote", "add", "origin", origin)
	aHash = commitFile(t, repo, "base.txt", "base", "base")
	commitFile(t, repo, "y.txt", "y", "main work")
	gitOutput(t, repo, "push", "-q", "-u", "origin", "main")

	gitOutput(t, repo, "checkout", "-q", "-b", "feature", aHash)
	commitFile(t, repo, "x.txt", "x", "feature work")
	gitOutput(t, repo, "checkout", "-q", "main")
	gitOutput(t, repo, "merge", "-q", "--no-ff", "feature", "-m", "merge feature")
	mHash = headHash(t, repo)
	return repo, aHash, mHash
}

func TestParity_GetCommitsBetween_MergeHistory(t *testing.T) {
	ctx := context.Background()
	repo, aHash, mHash := mergeHistoryFixture(t)
	xHash := gitOutput(t, repo, "rev-parse", "main^2")
	yHash := gitOutput(t, repo, "rev-parse", "main^1")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nc, err := native.GetCommitsBetween(ctx, repo, aHash, mHash)
	if err != nil {
		t.Fatalf("native: %v", err)
	}
	gc, err := gogit.GetCommitsBetween(ctx, repo, aHash, mHash)
	if err != nil {
		t.Fatalf("gogit: %v", err)
	}
	// git log A..M 必须包含 merge 与其并侧提交（旧 gogit 在首个 merge-base 上
	// 返回 io.EOF，丢掉并侧的 X）。
	want := []string{mHash, xHash, yHash}
	for name, got := range map[string][]CommitInfo{"native": nc, "gogit": gc} {
		if len(got) != len(want) {
			t.Fatalf("%s: got %d commits, want %d: %+v", name, len(got), len(want), got)
		}
		hashes := make([]string, 0, len(got))
		for _, ci := range got {
			hashes = append(hashes, ci.Hash)
		}
		slices.Sort(hashes)
		wantSorted := slices.Clone(want)
		slices.Sort(wantSorted)
		if !slices.Equal(hashes, wantSorted) {
			t.Fatalf("%s: commits = %v, want %v", name, hashes, wantSorted)
		}
		for _, ci := range got {
			if ci.Hash == aHash {
				t.Fatalf("%s: merge-base %s must be excluded", name, aHash)
			}
		}
	}
}

func TestParity_AheadBehind_MergeHistory(t *testing.T) {
	ctx := context.Background()
	repo, _, _ := mergeHistoryFixture(t)
	// main 比 origin/main 多 M 与并侧的 X：rev-list --left-right --count = "2	0"。
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)

	na, nb, err := native.GetBranchSyncInfo(ctx, repo, "main", "origin/main")
	if err != nil {
		t.Fatalf("native GetBranchSyncInfo: %v", err)
	}
	ga, gb, err := gogit.GetBranchSyncInfo(ctx, repo, "main", "origin/main")
	if err != nil {
		t.Fatalf("gogit GetBranchSyncInfo: %v", err)
	}
	if na != 2 || nb != 0 {
		t.Fatalf("native ahead/behind = %d/%d, want 2/0", na, nb)
	}
	if ga != na || gb != nb {
		t.Fatalf("gogit ahead/behind = %d/%d, native = %d/%d — cross-backend split", ga, gb, na, nb)
	}

	ns, err := native.GetStatus(ctx, repo)
	if err != nil {
		t.Fatalf("native GetStatus: %v", err)
	}
	gs, err := gogit.GetStatus(ctx, repo)
	if err != nil {
		t.Fatalf("gogit GetStatus: %v", err)
	}
	if ns.Ahead != 2 || gs.Ahead != 2 || gs.Behind != ns.Behind {
		t.Fatalf("GetStatus ahead/behind split: native=%d/%d gogit=%d/%d, want ahead 2", ns.Ahead, ns.Behind, gs.Ahead, gs.Behind)
	}
}

// TestParity_Rebase_MergeHistoryPlayback：topic 上合并了 main 后 rebase 到
// main。native git rebase 默认丢弃 merge 提交、只回放范围内的普通提交（X）；
// 旧 gogit 要么漏掉并侧提交、要么把 merge 当单亲 diff 回放而与 native 分裂。
func TestParity_Rebase_MergeHistoryPlayback(t *testing.T) {
	ctx := context.Background()
	for name, b := range map[string]CommitOps{
		"native": newTestNativeBackend(t),
		"gogit":  newTestGoGitBackend(t),
	} {
		t.Run(name, func(t *testing.T) {
			repo := createTestRepo(t) // base commit
			main := currentBranch(t, repo)
			gitOutput(t, repo, "checkout", "-q", "-b", "topic")
			commitFile(t, repo, "topic.txt", "topic work", "topic work")
			gitOutput(t, repo, "checkout", "-q", main)
			commitFile(t, repo, "main.txt", "main work", "main work")
			mainTip := headHash(t, repo)
			gitOutput(t, repo, "checkout", "-q", "topic")
			gitOutput(t, repo, "merge", "-q", "--no-ff", main, "-m", "merge main into topic")

			if err := b.Rebase(ctx, repo, main); err != nil {
				t.Fatalf("Rebase: %v", err)
			}
			if got := gitOutput(t, repo, "rev-list", "--count", mainTip+"..HEAD"); got != "1" {
				t.Fatalf("expected 1 replayed commit on top of main, got %s", got)
			}
			if got := gitOutput(t, repo, "log", "-1", "--pretty=%s"); got != "topic work" {
				t.Fatalf("HEAD message = %q, want topic work", got)
			}
			if parents := gitOutput(t, repo, "log", "-1", "--pretty=%P"); parents != mainTip {
				t.Fatalf("replayed commit parent = %q, want main tip %s", parents, mainTip)
			}
			for _, file := range []string{"topic.txt", "main.txt"} {
				if _, err := os.Stat(filepath.Join(repo, file)); err != nil {
					t.Fatalf("expected %s present after rebase: %v", file, err)
				}
			}
		})
	}
}

// --- #225：SSH 指纹钉扎覆盖 pushurl 与同主机多端口 ---

func TestSSHPin_PushResolvesPushURL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires ssh-keyscan and POSIX sh")
	}
	if _, err := net.LookupHost("127.0.0.1"); err != nil {
		t.Skip("no loopback network")
	}
	addrA, fpA := startTestSSHServer(t)
	addrB, fpB := startTestSSHServer(t)
	_, portA, _ := net.SplitHostPort(addrA)
	_, portB, _ := net.SplitHostPort(addrB)

	repo := createTestRepo(t)
	gitOutput(t, repo, "remote", "add", "origin", "ssh://git@"+addrA+"/o/r.git")
	gitOutput(t, repo, "remote", "set-url", "--push", "origin", "ssh://git@"+addrB+"/o/r.git")
	ctx := context.Background()
	b := &NativeGitBackend{gitPath: "git", logger: NewNoopLogger()}

	t.Run("push pins the pushurl endpoint", func(t *testing.T) {
		out, cleanup, err := b.resolveSSHPin(ctx, repo, []string{"push", "origin"},
			AuthConfig{Type: AuthSSH, HostKeyFingerprint: fpB})
		if err != nil {
			t.Fatalf("push must pin the pushurl host: %v", err)
		}
		defer cleanup()
		data, err := os.ReadFile(out.KnownHostsPath)
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if !strings.Contains(content, "[127.0.0.1]:"+portB+" ") {
			t.Fatalf("known_hosts missing pushurl endpoint port %s: %q", portB, content)
		}
		if strings.Contains(content, "[127.0.0.1]:"+portA+" ") {
			t.Fatalf("push must not trust the fetch-only endpoint port %s: %q", portA, content)
		}
		if args := sshHostKeyArgs(out); !strings.Contains(args, "StrictHostKeyChecking=yes") {
			t.Fatalf("pin-derived known_hosts must be fail-closed, got %q", args)
		}
	})

	t.Run("push rejects a pin that only matches the fetch url", func(t *testing.T) {
		if _, _, err := b.resolveSSHPin(ctx, repo, []string{"push", "origin"},
			AuthConfig{Type: AuthSSH, HostKeyFingerprint: fpA}); err == nil {
			t.Fatal("push to pushurl host must fail when its key does not match the pin")
		}
	})

	t.Run("fetch still pins the fetch url", func(t *testing.T) {
		out, cleanup, err := b.resolveSSHPin(ctx, repo, []string{"fetch", "origin"},
			AuthConfig{Type: AuthSSH, HostKeyFingerprint: fpA})
		if err != nil {
			t.Fatalf("fetch pins the fetch url: %v", err)
		}
		defer cleanup()
		data, _ := os.ReadFile(out.KnownHostsPath)
		if !strings.Contains(string(data), "[127.0.0.1]:"+portA+" ") {
			t.Fatalf("known_hosts missing fetch endpoint port %s: %q", portA, data)
		}
	})
}

func TestSSHPin_SameHostMultiPortBothPinned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires ssh-keyscan and POSIX sh")
	}
	if _, err := net.LookupHost("127.0.0.1"); err != nil {
		t.Skip("no loopback network")
	}
	signer, err := genHostKey()
	if err != nil {
		t.Fatal(err)
	}
	addrA := startTestSSHServerWithSigner(t, signer)
	addrB := startTestSSHServerWithSigner(t, signer)
	_, portA, _ := net.SplitHostPort(addrA)
	_, portB, _ := net.SplitHostPort(addrB)
	fp := ssh.FingerprintSHA256(signer.PublicKey())

	repo := createTestRepo(t)
	gitOutput(t, repo, "remote", "add", "origin", "ssh://git@"+addrA+"/o/r.git")
	gitOutput(t, repo, "remote", "add", "mirror", "ssh://git@"+addrB+"/o/r.git")

	b := &NativeGitBackend{gitPath: "git", logger: NewNoopLogger()}
	out, cleanup, err := b.resolveSSHPin(context.Background(), repo, []string{"fetch", "--all"},
		AuthConfig{Type: AuthSSH, HostKeyFingerprint: fp})
	if err != nil {
		t.Fatalf("resolveSSHPin: %v", err)
	}
	defer cleanup()
	data, err := os.ReadFile(out.KnownHostsPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, port := range []string{portA, portB} {
		if !strings.Contains(content, "[127.0.0.1]:"+port+" ") {
			t.Fatalf("known_hosts missing same-host endpoint port %s (host-only dedup drops it): %q", port, content)
		}
	}
}

// --- #227：ListRemoteBranches 不误删名称含 HEAD 的分支 ---

func TestParity_ListRemoteBranches_HeadInName(t *testing.T) {
	ctx := context.Background()
	origin := bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	names := []string{"HEADER", "feature-HEAD-x", "alpha", "mango", "zebra"}
	for _, name := range names {
		gitOutput(t, seed, "checkout", "-q", "-b", name, "main")
		commitFile(t, seed, name+".txt", name, "branch "+name)
		gitOutput(t, seed, "push", "-q", "origin", name)
	}
	clone := t.TempDir()
	cloneRepo(t, origin, clone)

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nb, err := native.ListRemoteBranches(ctx, clone, "origin")
	if err != nil {
		t.Fatalf("native: %v", err)
	}
	gb, err := gogit.ListRemoteBranches(ctx, clone, "origin")
	if err != nil {
		t.Fatalf("gogit: %v", err)
	}
	want := append([]string{"main"}, names...)
	slices.Sort(want)
	for backendName, got := range map[string][]string{"native": nb, "gogit": gb} {
		sorted := slices.Clone(got)
		slices.Sort(sorted)
		if !slices.Equal(sorted, want) {
			t.Fatalf("%s: branches = %v, want %v", backendName, sorted, want)
		}
		for _, b := range got {
			if b == "HEAD" {
				t.Fatalf("%s: symbolic HEAD must not be listed: %v", backendName, got)
			}
		}
	}
}

// --- #228：Diff 的 DiffOptions.Paths 在两端都生效 ---

func TestParity_Diff_PathsFilter(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	base := headHash(t, repo)
	commitFile(t, repo, "f", "f v1", "add f")
	gitOutput(t, repo, "checkout", "-q", "-b", "side")
	if err := os.WriteFile(filepath.Join(repo, "f"), []byte("f v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "newfile"), []byte("newfile"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "f", "newfile")
	gitOutput(t, repo, "commit", "-q", "-m", "side changes")
	side := headHash(t, repo)
	gitOutput(t, repo, "checkout", "-q", "-")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)

	for name, b := range map[string]StatusDiffOps{"native": native, "gogit": gogit} {
		t.Run("commit/"+name, func(t *testing.T) {
			patch, err := b.Diff(ctx, repo, DiffOptions{From: base, To: side, Paths: []string{"f"}})
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if !strings.Contains(patch, "f") {
				t.Fatalf("patch must contain f: %q", patch)
			}
			if strings.Contains(patch, "newfile") {
				t.Fatalf("patch must be scoped to Paths=[f], got:\n%s", patch)
			}
		})
	}

	// 工作区 vs HEAD 同样按 Paths 收窄。
	repo2 := createTestRepo(t)
	commitFile(t, repo2, "a.txt", "a v1", "add a")
	commitFile(t, repo2, "b.txt", "b v1", "add b")
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(repo2, name), []byte(name+" v2"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range map[string]StatusDiffOps{"native": native, "gogit": gogit} {
		t.Run("worktree/"+name, func(t *testing.T) {
			patch, err := b.Diff(ctx, repo2, DiffOptions{Paths: []string{"a.txt"}})
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if !strings.Contains(patch, "a.txt") {
				t.Fatalf("patch must contain a.txt: %q", patch)
			}
			if strings.Contains(patch, "b.txt") {
				t.Fatalf("worktree diff must be scoped to Paths=[a.txt], got:\n%s", patch)
			}
		})
	}
}

// --- #229：GetTree 跨后端形状一致（Path 前缀 / Size / Mode / Name） ---

func TestParity_GetTree_RecursiveShape(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "docs", "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "guide.md"), []byte("guide"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "sub", "deep.md"), []byte("deep content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, "docs", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", ".")
	gitOutput(t, repo, "commit", "-q", "-m", "add docs")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	cases := []struct {
		name      string
		dirPath   string
		recursive bool
	}{
		{"recursive-root", "", true},
		{"recursive-docs", "docs", true},
		{"flat-root", "", false},
		{"flat-docs", "docs", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ne, err := native.GetTree(ctx, repo, "HEAD", tc.dirPath, tc.recursive)
			if err != nil {
				t.Fatalf("native: %v", err)
			}
			ge, err := gogit.GetTree(ctx, repo, "HEAD", tc.dirPath, tc.recursive)
			if err != nil {
				t.Fatalf("gogit: %v", err)
			}
			if len(ne) != len(ge) {
				t.Fatalf("entry count split: native=%d gogit=%d\n native=%+v\n gogit=%+v", len(ne), len(ge), ne, ge)
			}
			byPath := make(map[string]TreeEntry, len(ne))
			for _, e := range ne {
				byPath[e.Path] = e
			}
			for _, g := range ge {
				n, ok := byPath[g.Path]
				if !ok {
					t.Fatalf("gogit path %q missing from native %v", g.Path, byPath)
				}
				if n.Name != g.Name || n.Type != g.Type || n.Mode != g.Mode || n.Size != g.Size {
					t.Fatalf("entry split for %q:\n native=%+v\n gogit =%+v", g.Path, n, g)
				}
			}
			if tc.recursive {
				for _, e := range ge {
					if e.Type != TreeEntryFile {
						t.Fatalf("recursive listing must contain files only, got %+v", e)
					}
					if e.Size <= 0 {
						t.Fatalf("recursive listing must populate Size, got %+v", e)
					}
					if !strings.HasPrefix(e.Path, tc.dirPath+"/") && tc.dirPath != "" {
						t.Fatalf("Path %q must carry the dirPath prefix %q", e.Path, tc.dirPath)
					}
					if e.Name != filepath.Base(e.Path) {
						t.Fatalf("Name %q must be the base name of %q", e.Name, e.Path)
					}
				}
			}
		})
	}

	// 关键条目的显式形状（契约文档示例）：docs 递归 + 根递归。
	ge, err := gogit.GetTree(ctx, repo, "HEAD", "docs", true)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]TreeEntry{}
	for _, e := range ge {
		byPath[e.Path] = e
	}
	guide, ok := byPath["docs/guide.md"]
	if !ok {
		t.Fatalf("missing docs/guide.md: %+v", ge)
	}
	if guide.Name != "guide.md" || guide.Mode != "100644" || guide.Size != int64(len("guide")) {
		t.Fatalf("docs/guide.md = %+v", guide)
	}
	deep, ok := byPath["docs/sub/deep.md"]
	if !ok {
		t.Fatalf("missing docs/sub/deep.md: %+v", ge)
	}
	if deep.Name != "deep.md" || deep.Mode != "100644" || deep.Size != int64(len("deep content")) {
		t.Fatalf("docs/sub/deep.md = %+v", deep)
	}
	run, ok := byPath["docs/run.sh"]
	if !ok || run.Mode != "100755" || run.Name != "run.sh" {
		t.Fatalf("docs/run.sh = %+v", run)
	}
}
