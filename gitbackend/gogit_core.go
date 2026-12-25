package gitbackend

import (
	"context"
	"errors"
	"slices"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
)

// --- Core operations ---

func (b *GoGitBackend) Fetch(ctx context.Context, opts FetchOptions) (*FetchResult, error) {
	repo, err := openRepo("Fetch", opts.RepoPath)
	if err != nil {
		return nil, err
	}

	remote := opts.Remote
	if remote == "" {
		remote = "origin"
	}
	// The defaulted name must reach the refspecs too: building them from
	// opts.Remote while it is empty maps refs onto refs/remotes//*, which
	// escapes the reference storage and fails the fetch outright.
	opts.Remote = remote

	// Snapshot the refs a fetch can move before running it.
	before := make(map[string]plumbing.Hash)
	if err := collectFetchRefs(repo, remote, before); err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}

	am, err := buildTransportAuth(opts.Auth)
	if err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}

	fetchOpts := &git.FetchOptions{
		RemoteName:      remote,
		RefSpecs:        buildFetchRefSpecs(opts),
		Auth:            am,
		Progress:        opts.Progress,
		Tags:            git.NoTags,
		Prune:           opts.Prune,
		Depth:           opts.Depth,
		InsecureSkipTLS: opts.InsecureSkipTLS || opts.Auth.InsecureSkipTLS,
	}
	if opts.Tags {
		fetchOpts.Tags = git.AllTags
	}

	err = repo.FetchContext(ctx, fetchOpts)
	if err != nil && err != git.NoErrAlreadyUpToDate {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}

	// Snapshot the refs after the fetch.
	after := make(map[string]plumbing.Hash)
	if err := collectFetchRefs(repo, remote, after); err != nil {
		return nil, newGitError("Fetch", opts.RepoPath, "", err)
	}

	// Diff before/after through the shared classifier (one implementation
	// for both backends). The fetch refspecs map refs/heads/* onto
	// refs/remotes/<remote>/* (see buildFetchRefSpecs) and AllTags writes
	// refs/tags/*, so branch and tag classification key off those two
	// namespaces.
	return diffFetchRefs(remote, hashRefMap(before), hashRefMap(after)), nil
}

// hashRefMap converts a plumbing.Hash ref snapshot into its string-hash form,
// the shape the shared diffFetchRefs classifier consumes.
func hashRefMap(m map[string]plumbing.Hash) map[string]string {
	out := make(map[string]string, len(m))
	for ref, h := range m {
		out[ref] = h.String()
	}
	return out
}

// collectRemoteRefs populates the target map with all remote-tracking refs
// (refs/remotes/<remote>/*) and their current hashes.
func collectRemoteRefs(repo *git.Repository, remote string, target map[string]plumbing.Hash) error {
	prefix := "refs/remotes/" + remote + "/"
	iter, err := repo.References()
	if err != nil {
		return err
	}
	return iter.ForEach(func(ref *plumbing.Reference) error {
		name := ref.Name().String()
		if strings.HasPrefix(name, prefix) {
			target[name] = ref.Hash()
		}
		return nil
	})
}

// collectFetchRefs snapshots the refs a fetch can move: the remote's
// remote-tracking refs and refs/tags/* (AllTags writes there).
func collectFetchRefs(repo *git.Repository, remote string, target map[string]plumbing.Hash) error {
	if err := collectRemoteRefs(repo, remote, target); err != nil {
		return err
	}
	iter, err := repo.Tags()
	if err != nil {
		return err
	}
	return iter.ForEach(func(ref *plumbing.Reference) error {
		target[ref.Name().String()] = ref.Hash()
		return nil
	})
}

// SupportsAtomicPush reports whether the backend can guarantee atomic push.
// gogit cannot: go-git only sets the atomic capability when the server
// advertises it and silently omits it otherwise, so a multi-ref push could
// degrade to partial success without the caller noticing — fail-closed.
func (b *GoGitBackend) SupportsAtomicPush() bool { return false }

// SupportsMultiRefForceWithLease gogit 通过 go-git 的 RequireRemoteRefs
// (旧值期望列表)支持多 ref 逐 ref 条件推送;仅 SHA-1(go-git 限制)。
func (b *GoGitBackend) SupportsMultiRefForceWithLease() bool { return true }

func (b *GoGitBackend) Push(ctx context.Context, opts PushOptions) (*PushResult, error) {
	if opts.Atomic {
		// See SupportsAtomicPush: no guarantee, so fail closed instead of
		// silently degrading to per-ref updates. Wrapped in *GitError like
		// every other operation error (callers use errors.As/errors.Is).
		return nil, newGitError("Push", opts.RepoPath, "", ErrAtomicPushUnsupported)
	}
	if opts.DryRun {
		// go-git v5 has no dry-run mode. Fail closed: a preview request must
		// never execute the real push.
		return nil, newGitError("Push", opts.RepoPath, "", ErrDryRunUnsupported)
	}
	if verr := validateForceWithLease(opts); verr != nil {
		return nil, newGitError("Push", opts.RepoPath, "", verr)
	}
	for _, sha := range opts.ForceWithLease {
		if len(sha) != 40 {
			// go-git 仅 SHA-1;64 位期望值无法表达 ⇒ fail-closed,
			// 不能静默丢掉 lease 变成无条件强推。
			return nil, newGitError("Push", opts.RepoPath, "", ErrForceWithLeaseInvalid)
		}
	}
	repo, err := openRepo("Push", opts.RepoPath)
	if err != nil {
		return nil, err
	}

	remoteName := opts.Remote
	if remoteName == "" {
		remoteName = "origin"
	}

	refSpecs := opts.RefSpecs
	if opts.Mirror {
		refSpecs = []string{"+refs/*:refs/*"}
	}
	if len(refSpecs) == 0 {
		// `git push <remote>` follows push.default (the current branch);
		// the previous refs/heads/* wildcard published every local branch,
		// diverging from the native backend.
		head, herr := repo.Head()
		if herr != nil {
			return nil, newGitError("Push", opts.RepoPath, "", herr)
		}
		if !head.Name().IsBranch() {
			return nil, newGitError("Push", opts.RepoPath, "", oekiterrors.Newf("cannot push from a detached HEAD without explicit refspecs"))
		}
		branch := head.Name().Short()
		refSpecs = []string{"refs/heads/" + branch + ":refs/heads/" + branch}
	}

	// Snapshot local refs before lease expansion: wildcard / destination-less
	// refspecs are expanded against them below and the report attributes
	// SHAs from the same snapshot.
	localRefs, lerr := localHashRefs(repo)
	if lerr != nil {
		return nil, newGitError("Push", opts.RepoPath, "", lerr)
	}

	// ForceWithLease is per-ref: only the leased refspecs may overwrite the
	// remote non-fast-forward. Setting go-git's global Force (which prefixes
	// every refspec with "+") also force-pushed sibling refs that carry no
	// lease — silently destroying remote commits. Lease coverage is expressed
	// as a "+" on the matching refspecs instead (#222).
	//
	// A wildcard refspec (refs/heads/*:refs/heads/*) or one with an implicit
	// destination (refs/heads/a) cannot be matched against a single leased
	// destination as-is, which used to leave the leased ref fast-forward-only
	// while native force-updated it (#312). Expand those specs against the
	// local refs first, so applyLeaseForce sees explicit per-ref specs and
	// only the leased destinations get "+".
	if len(opts.ForceWithLease) > 0 {
		refSpecs = expandLeaseRefSpecs(refSpecs, localRefs)
	}
	refSpecs = applyLeaseForce(refSpecs, opts.ForceWithLease)
	rs := make([]config.RefSpec, 0, len(refSpecs))
	for _, s := range refSpecs {
		rs = append(rs, config.RefSpec(s))
	}

	am, err := buildTransportAuth(opts.Auth)
	if err != nil {
		return nil, newGitError("Push", opts.RepoPath, "", err)
	}
	insecure := opts.InsecureSkipTLS || opts.Auth.InsecureSkipTLS

	// Pre-push remote snapshot: go-git exposes no per-ref push report, so a
	// ref is reported only when its remote value actually changes. A failed
	// list leaves the snapshot unknown (nil) — reporting nothing is better
	// than fabricating refs (the old code listed requested/up-to-date refs
	// and even the wildcard itself as accepted).
	var before map[string]plumbing.Hash
	var listErr error
	if rem, rerr := repo.Remote(remoteName); rerr == nil && rem != nil {
		refs, lerr := rem.List(&git.ListOptions{Auth: am, InsecureSkipTLS: insecure})
		switch {
		case lerr == nil:
			before = make(map[string]plumbing.Hash, len(refs))
			for _, r := range refs {
				before[r.Name().String()] = r.Hash()
			}
		case errors.Is(lerr, transport.ErrEmptyRemoteRepository):
			// First push to an empty repository: the snapshot is empty, not
			// unknown. This lets the structured report classify every
			// requested ref as a new success instead of "unknown".
			before = make(map[string]plumbing.Hash)
		default:
			listErr = lerr
		}
	} else if rerr != nil {
		listErr = rerr
	}

	headHash := plumbing.ZeroHash
	if head, herr := repo.Head(); herr == nil && head != nil {
		headHash = head.Hash()
	}
	var reqs []pushRefRequest
	if !opts.Mirror {
		reqs = requestedPushRefs(refSpecs, func(name string) bool {
			_, ok := localRefs[name]
			return ok
		})
	}
	// Mirror parity: go-git's own Prune with a refs/* wildcard miscomputes the
	// source set and tries to delete the remote's current branch. Compute the
	// stale refs ourselves and append explicit delete refspecs to the same
	// push instead; leaving them behind would silently break mirror semantics.
	if opts.Mirror {
		if listErr != nil || before == nil {
			return nil, newGitError("Push", opts.RepoPath, "", oekiterrors.Wrap(listErr, "mirror prune requires listing the remote refs"))
		}
		for name := range before {
			if !strings.HasPrefix(name, "refs/") {
				continue
			}
			if _, ok := localRefs[name]; !ok {
				rs = append(rs, config.RefSpec(":"+name))
			}
		}
	}

	pushOpts := &git.PushOptions{
		RemoteName: remoteName,
		RefSpecs:   rs,
		Auth:       am,
		Progress:   opts.Progress,
		// Force is the caller's explicit global force only. The per-ref lease
		// force lives on the refspecs themselves (applyLeaseForce): blanket
		// Force here would also overwrite refs that have no lease (#222).
		Force:             opts.Force,
		RequireRemoteRefs: requireRemoteRefs(opts.ForceWithLease),
		InsecureSkipTLS:   insecure,
	}

	err = repo.PushContext(ctx, pushOpts)
	if err != nil {
		// "already up-to-date" 表示远端已与本地一致(无变化),是幂等成功,
		// 不是错误;否则重复同步同一 commit 会被误判为失败。
		if errors.Is(err, git.NoErrAlreadyUpToDate) {
			report := buildGoGitPushReport(opts, reqs, before, localRefs, headHash, git.NoErrAlreadyUpToDate)
			return &PushResult{Report: report}, nil
		}
		if opts.Mirror {
			// Mirror failure: reqs is nil, so the plain report builder would
			// return an empty report and the server-named failed ref would
			// be dropped entirely (2026-12-11 audit: mirror failures lost
			// the whole report where the native backend kept every porcelain
			// row). Report the named ref as a single honest row instead.
			report := buildGoGitMirrorErrorReport(before, err)
			return pushReportOrNil(report), newGitError("Push", opts.RepoPath, "", err)
		}
		report := buildGoGitPushReport(opts, reqs, before, localRefs, headHash, err)
		return pushReportOrNil(report), newGitError("Push", opts.RepoPath, "", err)
	}
	if opts.Mirror {
		return &PushResult{
			PushedRefs: mirrorPushedRefs(localRefs, before),
			Report:     buildGoGitMirrorReport(before, localRefs),
		}, nil
	}
	return &PushResult{
		PushedRefs: pushedRefsAfter(repo, before, rs),
		Report:     buildGoGitPushReport(opts, reqs, before, localRefs, headHash, nil),
	}, nil
}

// pushReportOrNil preserves the historical nil-on-error shape unless the
// report actually carries a per-ref verdict (lease conflict or a rejection
// attributed by go-git). All-Unknown rows (auth/network failures) are not
// enough to fabricate a partial result. Rejection lines are mirrored into
// Errors so the aggregate view stays consistent with the native backend.
func pushReportOrNil(report *PushReport) *PushResult {
	if report == nil {
		return nil
	}
	res := &PushResult{Report: report}
	hasVerdict := false
	for _, row := range report.Results {
		if row.Status == PushStatusUnknown {
			continue
		}
		hasVerdict = true
		if row.Status == PushStatusRejected || row.Status == PushStatusConflict {
			res.Errors = append(res.Errors, rejectionLine(row.Ref, row.Reason))
		}
	}
	if !hasVerdict {
		return nil
	}
	return res
}

// localHashRefs snapshots the repository's hash references by full name.
// Errors are returned, not swallowed (2026-12-11 audit): a silently-empty or
// partial snapshot fed the mirror prune (which fabricates delete refspecs
// for "remote refs missing locally" — a wrong snapshot deletes live remote
// branches) and the report's SHA attribution. Fail fast instead.
func localHashRefs(repo *git.Repository) (map[string]plumbing.Hash, error) {
	out := map[string]plumbing.Hash{}
	refs, err := repo.References()
	if err != nil {
		return nil, oekiterrors.Wrap(err, "snapshot local refs")
	}
	ferr := refs.ForEach(func(r *plumbing.Reference) error {
		if r.Type() == plumbing.HashReference && strings.HasPrefix(r.Name().String(), "refs/") {
			out[r.Name().String()] = r.Hash()
		}
		return nil
	})
	if ferr != nil {
		return nil, oekiterrors.Wrap(ferr, "iterate local refs")
	}
	return out, nil
}

// mirrorPushedRefs reports the destination short names that a mirror push
// created, updated or deleted (remote snapshot vs local refs).
func mirrorPushedRefs(local, before map[string]plumbing.Hash) []string {
	var out []string
	seen := map[string]bool{}
	add := func(full string) {
		short := strings.TrimPrefix(full, "refs/heads/")
		short = strings.TrimPrefix(short, "refs/tags/")
		if !seen[short] {
			seen[short] = true
			out = append(out, short)
		}
	}
	for name, hash := range local {
		if before[name] != hash {
			add(name)
		}
	}
	for name := range before {
		if _, ok := local[name]; !ok {
			add(name) // deleted by the mirror
		}
	}
	// Deterministic order (#260): local/before are maps, so the loop above
	// visits refs in a random order on every call.
	slices.Sort(out)
	return out
}

// pushedRefsAfter reports destination short names whose remote value changed.
// Wildcard refspecs (mirror) have no per-ref report through go-git and are
// omitted rather than emitted as a fabricated wildcard entry.
func pushedRefsAfter(repo *git.Repository, before map[string]plumbing.Hash, specs []config.RefSpec) []string {
	if before == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, spec := range specs {
		s := strings.TrimPrefix(spec.String(), "+")
		src, dst, ok := strings.Cut(s, ":")
		if !ok || src == "" || dst == "" || strings.Contains(src, "*") || strings.Contains(dst, "*") {
			continue
		}
		hash, rerr := repo.ResolveRevision(plumbing.Revision(src))
		if rerr != nil || hash == nil {
			continue
		}
		if prev, exists := before[dst]; exists && prev == *hash {
			continue // already up to date
		}
		short := strings.TrimPrefix(dst, "refs/heads/")
		short = strings.TrimPrefix(short, "refs/tags/")
		if !seen[short] {
			seen[short] = true
			out = append(out, short)
		}
	}
	return out
}

func (b *GoGitBackend) Clone(ctx context.Context, opts CloneOptions) error {
	// issue #148 前置校验与 native 同口径（无效路径/非法组合同形报错）。
	if err := validateCloneReference(opts); err != nil {
		return newGitError("Clone", opts.Path, "", err)
	}
	if opts.Reference != "" {
		// gogit 边界：go-git v5 的 CloneOptions 没有 --reference（跨仓借用
		// 对象库）能力——它只有 Shared，且借用对象来自被 clone 的本地 URL
		// 自身（形态不同）；克隆完成后补写 objects/info/alternates 也不等价
		// （省网络的关键是协商期就声明「我已有这些对象」，事后写文件只会
		// 全量照旧再加一个误导性文件）。按 #148 验收口径 fail-fast，
		// Clone Cache 等消费方走 native。
		return newGitError("Clone", opts.Path, "",
			oekiterrors.Wrap(ErrReferenceUnsupported, "CloneOptions.Reference is native-only", "reference", opts.Reference))
	}
	am, err := buildTransportAuth(opts.Auth)
	if err != nil {
		return newGitError("Clone", opts.Path, "", err)
	}
	cloneOpts := &git.CloneOptions{
		URL:             opts.URL,
		ReferenceName:   plumbing.ReferenceName(opts.Branch),
		Progress:        opts.Progress,
		Auth:            am,
		NoCheckout:      opts.NoCheckout,
		SingleBranch:    opts.SingleBranch,
		InsecureSkipTLS: opts.InsecureSkipTLS || opts.Auth.InsecureSkipTLS,
	}
	if opts.Depth > 0 {
		cloneOpts.Depth = opts.Depth
	}
	// **子模块**:以前 gogit 完全忽略 opts.Submodules ⇒ 生产的 gogit 后端下
	// "递归同步子模块"这个开关**静默无效**(克隆出来的仓库里 submodule 目录是空的,
	// 而 .gitmodules 在)。native 走 --recurse-submodules。
	if opts.Submodules {
		cloneOpts.RecurseSubmodules = git.DefaultSubmoduleRecursionDepth
	}

	_, err = git.PlainCloneContext(ctx, opts.Path, false, cloneOpts)
	if err != nil {
		return newGitError("Clone", opts.Path, "", err)
	}
	return nil
}

func (b *GoGitBackend) Init(ctx context.Context, repoPath string) error {
	_, err := git.PlainInit(repoPath, false)
	if err != nil {
		return newGitError("Init", repoPath, "", err)
	}
	return nil
}

// --- Extended core operations ---

func (b *GoGitBackend) FetchAll(ctx context.Context, repoPath string, auth AuthConfig) error {
	repo, err := openRepo("FetchAll", repoPath)
	if err != nil {
		return err
	}
	remotes, err := repo.Remotes()
	if err != nil {
		return newGitError("FetchAll", repoPath, "", err)
	}
	for _, r := range remotes {
		am, err := buildTransportAuth(auth)
		if err != nil {
			return newGitError("FetchAll", repoPath, "", err)
		}
		err = repo.FetchContext(ctx, &git.FetchOptions{
			RemoteName:      r.Config().Name,
			Auth:            am,
			Tags:            git.AllTags,
			InsecureSkipTLS: auth.InsecureSkipTLS,
		})
		if err != nil && err != git.NoErrAlreadyUpToDate {
			return newGitError("FetchAll", repoPath, "", err)
		}
	}
	return nil
}

func (b *GoGitBackend) Pull(ctx context.Context, repoPath, remote, branch string, auth AuthConfig) error {
	repo, err := openRepo("Pull", repoPath)
	if err != nil {
		return err
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("Pull", repoPath, "", err)
	}
	am, err := buildTransportAuth(auth)
	if err != nil {
		return newGitError("Pull", repoPath, "", err)
	}
	err = wt.PullContext(ctx, &git.PullOptions{
		RemoteName:      remote,
		ReferenceName:   plumbing.ReferenceName("refs/heads/" + branch),
		Auth:            am,
		InsecureSkipTLS: auth.InsecureSkipTLS,
	})
	if err != nil && err != git.NoErrAlreadyUpToDate {
		return newGitError("Pull", repoPath, "", err)
	}
	return nil
}

// RunRaw is not supported by the pure-Go (gogit) backend because go-git does
// not shell out to the git binary. This method exists to satisfy the
// GitBackend interface; callers that need arbitrary git commands should use
// the native backend instead.
func (b *GoGitBackend) RunRaw(ctx context.Context, repoPath string, args []string) (string, string, error) {
	if _, err := openRepo("RunRaw", repoPath); err != nil {
		return "", "", err
	}
	return "", "", newGitError("RunRaw", repoPath, "", oekiterrors.Newf("RunRaw not supported in gogit backend (pure-Go); use native backend for arbitrary git commands"))
}

func (b *GoGitBackend) TestConnection(ctx context.Context, url string, auth AuthConfig) error {
	remote := git.NewRemote(nil, &config.RemoteConfig{
		Name: "test",
		URLs: []string{url},
	})
	am, err := buildTransportAuth(auth)
	if err != nil {
		return newGitError("TestConnection", "", "", err)
	}
	_, err = remote.List(&git.ListOptions{
		Auth:            am,
		InsecureSkipTLS: auth.InsecureSkipTLS,
	})
	if err != nil {
		return newGitError("TestConnection", "", "", err)
	}
	return nil
}

// expandLeaseRefSpecs rewrites refspecs that lease coverage cannot address
// one destination at a time into explicit per-ref specs before
// applyLeaseForce:
//   - wildcard specs (refs/heads/*:refs/heads/*) expand against the local
//     refs snapshot into <src>:<dst> pairs (the wildcard capture is
//     substituted into dst);
//   - a spec with an empty destination (refs/heads/a or refs/heads/a:) is
//     completed to src:dst, resolving short names against the local snapshot
//     (src:src, git's push DWIM).
//
// A leading "+" is preserved on every expanded spec. A spec that matches no
// local ref, a deletion (:dst) or a malformed wildcard is kept unchanged so
// go-git reports its own error / no-op. Without this expansion a lease on
// refs/heads/b under a wildcard push left b fast-forward-only and native
// force-updated it (#312).
func expandLeaseRefSpecs(refSpecs []string, localRefs map[string]plumbing.Hash) []string {
	names := make([]string, 0, len(localRefs))
	for name := range localRefs {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]string, 0, len(refSpecs))
	for _, raw := range refSpecs {
		force := strings.HasPrefix(raw, "+")
		body := strings.TrimPrefix(raw, "+")
		src, dst, hasColon := strings.Cut(body, ":")
		if src == "" {
			// Deletion (`:dst`) or an empty spec: there is no source ref to
			// lease-force; keep the original form.
			out = append(out, raw)
			continue
		}
		if !hasColon || dst == "" {
			// Implicit destination: git defaults it to the source name. A
			// wildcard source keeps its pattern as the destination (each match
			// maps to itself below); a literal source is resolved against the
			// local snapshot so go-git (which matches refs by full name) and
			// lease coverage see the same destination.
			if !strings.Contains(src, "*") {
				full, ok := resolveLocalRefName(src, localRefs)
				if !ok {
					out = append(out, raw)
					continue
				}
				spec := full + ":" + full
				if force {
					spec = "+" + spec
				}
				out = append(out, spec)
				continue
			}
			dst = src
		}
		if !strings.Contains(src, "*") && !strings.Contains(dst, "*") {
			out = append(out, raw)
			continue
		}
		if strings.Count(src, "*") != 1 || strings.Count(dst, "*") != 1 {
			out = append(out, raw)
			continue
		}
		rs := config.RefSpec(src + ":" + dst)
		matched := false
		for _, name := range names {
			if !rs.Match(plumbing.ReferenceName(name)) {
				continue
			}
			matched = true
			spec := name + ":" + string(rs.Dst(plumbing.ReferenceName(name)))
			if force {
				spec = "+" + spec
			}
			out = append(out, spec)
		}
		if !matched {
			out = append(out, raw)
		}
	}
	return out
}

// resolveLocalRefName resolves a refspec source against the local snapshot:
// an exact full ref wins, otherwise the refs/heads/ and refs/tags/ DWIM
// namespaces are tried (matching git push's short-name resolution).
func resolveLocalRefName(src string, localRefs map[string]plumbing.Hash) (string, bool) {
	if _, ok := localRefs[src]; ok {
		return src, true
	}
	for _, cand := range []string{"refs/heads/" + src, "refs/tags/" + src} {
		if _, ok := localRefs[cand]; ok {
			return cand, true
		}
	}
	return "", false
}

// applyLeaseForce prefixes "+" on refspecs whose destination is explicitly
// covered by a ForceWithLease entry (same force semantics as native per-ref
// --force-with-lease=<ref>:<sha>). Refspecs for unleased destinations keep
// their fast-forward rule. Wildcard/empty-destination specs are expanded into
// explicit per-ref specs by expandLeaseRefSpecs before this runs, so a lease
// on one ref never grants force over every sibling the wildcard matches
// (#222, #312).
func applyLeaseForce(refSpecs []string, lease map[string]string) []string {
	if len(lease) == 0 {
		return refSpecs
	}
	out := make([]string, 0, len(refSpecs))
	for _, raw := range refSpecs {
		spec := strings.TrimPrefix(raw, "+")
		if leaseCoversRefSpec(spec, lease) {
			out = append(out, "+"+spec)
			continue
		}
		out = append(out, raw)
	}
	return out
}

// leaseCoversRefSpec reports whether spec's destination ref is a key of lease.
// Deletions (:dst) and wildcard specs are never lease-forced here (wildcards
// are expanded by expandLeaseRefSpecs first when a lease is set, so this
// guard only protects direct callers). Short destinations are matched against
// the refs/heads/ and refs/tags/ namespaces (lease keys are always full
// refs/ names).
func leaseCoversRefSpec(spec string, lease map[string]string) bool {
	if spec == "" || strings.Contains(spec, "*") {
		return false
	}
	src, dst, ok := strings.Cut(spec, ":")
	if !ok {
		src, dst = spec, spec
	}
	if src == "" || dst == "" {
		return false
	}
	for _, cand := range []string{dst, "refs/heads/" + dst, "refs/tags/" + dst} {
		if _, leased := lease[cand]; leased {
			return true
		}
	}
	return false
}

// requireRemoteRefs 把「远端 ref → 期望 SHA」转成 go-git 的
// RequireRemoteRefs(<sha>:<ref>)。go-git 在推送前对通告 refs 逐一比对,
// 任一不符即拒绝整次推送;更新命令的 old-oid 由服务端再校验 ⇒ 目标端 CAS。
// 调用方已校验 ref 全名 + SHA 形态;go-git 仅 SHA-1(40 位)已在前置拦下。
func requireRemoteRefs(lease map[string]string) []config.RefSpec {
	if len(lease) == 0 {
		return nil
	}
	refs := make([]config.RefSpec, 0, len(lease))
	for ref, sha := range lease {
		refs = append(refs, config.RefSpec(sha+":"+ref))
	}
	return refs
}
