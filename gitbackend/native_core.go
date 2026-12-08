package gitbackend

import (
	"context"
	"fmt"
	"sort"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"
)

// --- Core operations ---

func (b *NativeGitBackend) Fetch(ctx context.Context, opts FetchOptions) (*FetchResult, error) {
	remote := opts.Remote
	if remote == "" {
		remote = "origin"
	}
	if err := checkNameArg("Fetch", remote); err != nil {
		return nil, err
	}

	// Snapshot the refs a fetch can move before running it, so the result can
	// be derived from a before/after diff exactly like the gogit backend.
	before, err := b.snapshotFetchRefs(ctx, opts.RepoPath, remote)
	if err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}

	// --prune is always passed so DeletedBranch is actually reachable: without
	// pruning, a branch deleted on the remote leaves its remote-tracking ref
	// in place and the before/after diff shows no deletion.
	args := []string{"fetch", "--prune", remote}
	if opts.Tags {
		args = append(args, "--tags")
	} else {
		args = append(args, "--no-tags")
	}
	if opts.Depth > 0 {
		args = append(args, "--depth", fmt.Sprintf("%d", opts.Depth))
	}
	if len(opts.Branches) > 0 {
		// Expand branches into explicit refspecs instead of passing them as
		// bare args. A bare "git fetch origin main" only writes FETCH_HEAD
		// (remote-tracking refs stay stale, so the before/after diff here
		// sees nothing) and is refused outright when the fetched branch is
		// the one checked out in this non-bare clone. Explicit refspecs
		// never touch the checked-out branch and update refs/remotes/, which
		// restores parity with the gogit backend's buildFetchRefSpecs.
		args = append(args, buildNativeFetchRefSpecs(remote, opts.Branches)...)
	}

	auth := mergeInsecure(opts.Auth, opts.InsecureSkipTLS)
	_, stderr, err := b.runGit(ctx, opts.RepoPath, args, auth)
	if err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, stderr, err)
	}

	after, err := b.snapshotFetchRefs(ctx, opts.RepoPath, remote)
	if err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}
	return diffFetchRefs(remote, before, after), nil
}

// buildNativeFetchRefSpecs mirrors the gogit backend's buildFetchRefSpecs so
// both backends fetch branches identically: branch names expand to
// +refs/heads/<b>:refs/remotes/<remote>/<b>, SHA hashes are dropped (they
// can't be used as refspecs), and refs/-prefixed names keep their path below
// refs/heads/. If nothing usable remains, fall back to the full wildcard
// refspec so the fetch still updates remote-tracking refs.
func buildNativeFetchRefSpecs(remote string, branches []string) []string {
	specs := make([]string, 0, len(branches))
	for _, branch := range branches {
		if isCommitSHA(branch) {
			continue
		}
		// ':' 是 git refspec 的 src:dst 分隔符：含 ':' 的条目是调用方
		// 手写的完整 refspec（如 pull/1/head:refs/heads/pr-1），原样透传
		// ——分支名展开只适用于纯分支名。v0.116.0 收紧 Branches 语义时
		// 曾把这类条目也展开成 refs/heads/<refspec> 而炸掉旧调用方。
		if strings.Contains(branch, ":") {
			specs = append(specs, branch)
			continue
		}
		if strings.HasPrefix(branch, "refs/") {
			branchName := strings.TrimPrefix(branch, "refs/heads/")
			specs = append(specs, fmt.Sprintf("+%s:refs/remotes/%s/%s", branch, remote, branchName))
		} else {
			specs = append(specs, fmt.Sprintf("+refs/heads/%s:refs/remotes/%s/%s", branch, remote, branch))
		}
	}
	if len(specs) == 0 {
		return []string{fmt.Sprintf("+refs/heads/*:refs/remotes/%s/*", remote)}
	}
	return specs
}

// snapshotFetchRefs snapshots the refs a fetch can move — the remote's
// remote-tracking refs and all tags — as refname→hash. It mirrors the gogit
// backend's collectFetchRefs.
func (b *NativeGitBackend) snapshotFetchRefs(ctx context.Context, repoPath, remote string) (map[string]string, error) {
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{
		"for-each-ref", "--format=%(refname) %(objectname)",
		"refs/remotes/" + remote + "/", "refs/tags/",
	}, AuthConfig{})
	if err != nil {
		return nil, oekiterrors.Wrap(err, "git for-each-ref", "stderr", strings.TrimSpace(stderr))
	}
	refs := make(map[string]string)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Format is "%(refname) %(objectname)": refnames cannot contain
		// spaces, so everything before the last space is the refname.
		idx := strings.LastIndexByte(line, ' ')
		if idx <= 0 {
			continue
		}
		refs[line[:idx]] = line[idx+1:]
	}
	return refs, nil
}

// SupportsAtomicPush native 后端支持 git push --atomic。
func (b *NativeGitBackend) SupportsAtomicPush() bool { return true }

// SupportsMultiRefForceWithLease native 的 --force-with-lease 可按 ref 重复
// 传入,支持多 ref 逐 ref 期望值(gogit 经 go-git RequireRemoteRefs 同样支持
// 多 ref;见 GoGitBackend.SupportsMultiRefForceWithLease)。
func (b *NativeGitBackend) SupportsMultiRefForceWithLease() bool { return true }

func (b *NativeGitBackend) Push(ctx context.Context, opts PushOptions) (*PushResult, error) {
	if err := checkNameArg("Push", opts.Remote); err != nil {
		return nil, err
	}
	if err := checkNameArgs("Push", opts.RefSpecs...); err != nil {
		return nil, err
	}
	if verr := validateForceWithLease(opts); verr != nil {
		return nil, newGitError("Push", opts.RepoPath, "", verr)
	}
	// 空 Remote 与 gogit/其他操作同口径：默认 origin（此前 native 把 ""
	// 直接交给 git，报「'' does not appear to be a git repository」，与
	// gogit 自动回退 origin 的行为分叉）。
	remote := opts.Remote
	if remote == "" {
		remote = "origin"
	}
	args := nativePushArgs(opts, remote)
	// Pre-push local/remote-tracking snapshot for OldSHA/NewSHA in the
	// structured report. Best-effort: a failed snapshot leaves SHAs empty.
	refs := b.refSHA1s(ctx, opts.RepoPath)

	auth := mergeInsecure(opts.Auth, opts.InsecureSkipTLS)
	stdout, stderr, err := b.runGit(ctx, opts.RepoPath, args, auth)
	out := stdout + stderr
	// The push report is meaningful even on a non-zero exit: a non-atomic
	// multi-ref push can accept some refs and reject others. Parse it in both
	// outcomes so callers can see the partial result and per-ref errors.
	var report *PushReport
	var pushed, perRefErrors []string
	if lines := parsePushPorcelain(out); len(lines) > 0 {
		report, pushed, perRefErrors = buildNativePushReport(opts, remote, lines, refs, err != nil)
	} else {
		// Failure before git emitted a machine-readable report (auth/connect
		// errors): keep the historical human-format fallback.
		pushed = parsePushRefs(out)
		perRefErrors = parsePushErrors(out)
	}
	if err != nil {
		return pushFailure(opts, opts.RepoPath, stderr, err, out, pushed, perRefErrors, report)
	}
	// 解析不出任何 ref 且远端确实更新了（非 up-to-date）时，回填请求的
	// refspecs（归一成 dst 短名，与解析口径一致）。porcelain 报告存在时
	// 绝不走回填：`=` 行表示 up-to-date，回填会把未变化的 ref 误报成已推送。
	if report == nil && len(pushed) == 0 && !strings.Contains(out, "Everything up-to-date") &&
		len(opts.RefSpecs) > 0 && !opts.Mirror {
		pushed = pushedRefsFromRefSpecs(opts.RefSpecs)
	}
	return &PushResult{PushedRefs: pushed, Errors: perRefErrors, Report: report}, nil
}

// nativePushArgs builds the `git push` argv (flags, force-with-lease pairs,
// then either --mirror or remote+refspecs). --porcelain is always on: it is
// the machine-readable report the structured PushReport is built from; the
// human-format parsers remain only as a pre-report failure fallback.
func nativePushArgs(opts PushOptions, remote string) []string {
	args := []string{"push", "--porcelain"}
	if opts.Force {
		args = append(args, "--force")
	}
	if opts.Atomic {
		args = append(args, "--atomic")
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	args = append(args, forceWithLeaseArgs(opts.ForceWithLease)...)
	if opts.Mirror {
		return append(args, "--mirror", remote)
	}
	args = append(args, remote)
	return append(args, opts.RefSpecs...)
}

// forceWithLeaseArgs renders the per-ref lease pairs in deterministic order
// (sorted refs keep argv/logs stable).
func forceWithLeaseArgs(lease map[string]string) []string {
	if len(lease) == 0 {
		return nil
	}
	refs := make([]string, 0, len(lease))
	for ref := range lease {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	args := make([]string, 0, len(refs))
	for _, ref := range refs {
		args = append(args, "--force-with-lease="+ref+":"+lease[ref])
	}
	return args
}

// pushFailure classifies a failed push: an atomic capability refusal is the
// recoverable ErrAtomicPushUnsupported signal (caller may fall back), every
// other failure keeps its cause. The partial result (including the structured
// report) is preserved.
func pushFailure(opts PushOptions, repoPath, stderr string, cause error, out string, pushed, perRefErrors []string, report *PushReport) (*PushResult, error) {
	if opts.Atomic && pushAtomicUnsupported(out) {
		return pushResultOrNil(pushed, perRefErrors, report), newGitError("Push", repoPath, stderr, ErrAtomicPushUnsupported)
	}
	return pushResultOrNil(pushed, perRefErrors, report), newGitError("Push", repoPath, stderr, cause)
}

// pushResultOrNil returns a partial PushResult only when the report carried
// anything; otherwise the historical nil-on-error shape is preserved.
func pushResultOrNil(pushed, perRefErrors []string, report *PushReport) *PushResult {
	if len(pushed) == 0 && len(perRefErrors) == 0 && (report == nil || len(report.Results) == 0) {
		return nil
	}
	return &PushResult{PushedRefs: pushed, Errors: perRefErrors, Report: report}
}

// pushAtomicUnsupported reports git's stable capability refusal for a
// remote that does not implement --atomic push.
func pushAtomicUnsupported(output string) bool {
	return strings.Contains(output, "does not support --atomic push")
}

// parsePushErrors collects the rejected/failed ref lines from git push's
// report (everything git prefixes with "! ").
func parsePushErrors(output string) []string {
	var out []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "! ") {
			out = append(out, line)
		}
	}
	return out
}

func (b *NativeGitBackend) Clone(ctx context.Context, opts CloneOptions) error {
	if err := checkNameArgs("Clone", opts.URL, opts.Path); err != nil {
		return err
	}
	args := []string{"clone"}
	if opts.Branch != "" {
		args = append(args, "--branch", opts.Branch)
	}
	if opts.Depth > 0 {
		args = append(args, "--depth", fmt.Sprintf("%d", opts.Depth))
	}
	if opts.NoCheckout {
		args = append(args, "--no-checkout")
	}
	if opts.SingleBranch {
		args = append(args, "--single-branch")
	}
	// 部分克隆:blob:none / tree:0,显著降冷备/首次同步体积
	if f := strings.TrimSpace(opts.Filter); f != "" {
		args = append(args, "--filter", f)
	}
	if opts.Submodules {
		args = append(args, "--recurse-submodules")
	}
	// Reference clone（issue #148）：--reference <path> 让 git 经 alternates
	// 借用共享仓对象库（网络只拉差异、磁盘只增元数据），--dissociate 克隆后
	// 复制对象断开借用。参数直通 git；前置校验走 validateCloneReference
	// （无效路径 fail-fast，不静默退化成普通克隆）。
	if err := validateCloneReference(opts); err != nil {
		// newGitError 契约(backend.go):两后端错误同形——native 校验失败
		// 也要可 errors.As(*GitError),不能裸 Wrap(#152)。
		return newGitError("Clone", opts.Path, "", err)
	}
	if opts.Reference != "" {
		args = append(args, "--reference", opts.Reference)
		if opts.Dissociate {
			args = append(args, "--dissociate")
		}
	}
	args = append(args, opts.URL, opts.Path)

	auth := mergeInsecure(opts.Auth, opts.InsecureSkipTLS)
	_, stderr, err := b.runGit(ctx, "", args, auth)
	if err != nil {
		return newGitError("Clone", opts.Path, stderr, err)
	}
	return nil
}

func (b *NativeGitBackend) Init(ctx context.Context, repoPath string) error {
	_, stderr, err := b.runGit(ctx, repoPath, []string{"init"}, AuthConfig{})
	if err != nil {
		return newGitError("Init", repoPath, stderr, err)
	}
	return nil
}

// --- Extended core operations ---

func (b *NativeGitBackend) FetchAll(ctx context.Context, repoPath string, auth AuthConfig) error {
	// 逐 remote 单独 fetch（`git fetch --all` 的内部语义就是按序遍历），
	// 而不是单条 `git fetch --all`：后者一次调用会向多个 remote 各自的
	// 主机请求凭据，而凭证会话只能钉一个信任域——多 remote 混合信任域时
	// 为 A 准备的令牌会被发给 B（issue #106）。逐 remote 调用让每次的
	// credentialHostsFor 都能解析出当前 remote 自己的主机。
	remotes, err := b.GetRemotes(ctx, repoPath)
	if err != nil {
		return err
	}
	for _, remote := range remotes {
		_, stderr, err := b.runGit(ctx, repoPath, []string{"fetch", "--prune", "--tags", remote}, auth)
		if err != nil {
			return newGitError("FetchAll", repoPath, stderr, err)
		}
	}
	return nil
}

func (b *NativeGitBackend) Pull(ctx context.Context, repoPath, remote, branch string, auth AuthConfig) error {
	if err := checkNameArgs("Pull", remote, branch); err != nil {
		return err
	}
	args := []string{"pull", remote}
	if branch != "" {
		args = append(args, branch)
	}
	_, stderr, err := b.runGit(ctx, repoPath, args, auth)
	if err != nil {
		return newGitError("Pull", repoPath, stderr, err)
	}
	return nil
}

func (b *NativeGitBackend) RunRaw(ctx context.Context, repoPath string, args []string) (string, string, error) {
	return b.runGit(ctx, repoPath, args, AuthConfig{})
}

func (b *NativeGitBackend) TestConnection(ctx context.Context, url string, auth AuthConfig) error {
	if err := checkNameArg("TestConnection", url); err != nil {
		return err
	}
	_, stderr, err := b.runGit(ctx, "", []string{"ls-remote", "--heads", url}, auth)
	if err != nil {
		return newGitError("TestConnection", "", stderr, err)
	}
	return nil
}
