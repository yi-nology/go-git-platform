package gitbackend

import (
	"fmt"

	oekiterrors "github.com/oekit/pkg/errors"
)

var (
	ErrGitNotFound       = oekiterrors.New("git binary not found")
	ErrRepoNotFound      = oekiterrors.New("repository not found")
	ErrBranchExists      = oekiterrors.New("branch already exists")
	ErrBranchNotFound    = oekiterrors.New("branch not found")
	ErrMergeConflict     = oekiterrors.New("merge conflict")
	ErrNothingToMerge    = oekiterrors.New("nothing to merge")
	ErrDirtyWorktree     = oekiterrors.New("dirty worktree")
	ErrRemoteNotFound    = oekiterrors.New("remote not found")
	ErrTagExists         = oekiterrors.New("tag already exists")
	ErrFileNotFound      = oekiterrors.New("file not found at revision")
	ErrAuthFailed        = oekiterrors.New("authentication failed")
	ErrAlreadyUpToDate   = oekiterrors.New("already up to date")
	ErrNotAGitRepo       = oekiterrors.New("not a git repository")
	ErrInvalidGitArg     = oekiterrors.New("invalid git argument")
	ErrConfigKeyNotFound = oekiterrors.New("config key not found")
	ErrStashUnsupported  = oekiterrors.New("stash requires the native git backend")
	// ErrBranchInUse 当前分支被占用(删/改它会让 HEAD 悬空 ⇒ 仓库不可用)。
	ErrBranchInUse = oekiterrors.New("branch is currently checked out")
	// ErrReferenceUnsupported 与 ErrStashUnsupported 同形态：reference clone
	// （--reference/--dissociate，issue #148）是 native 独有能力——go-git v5
	// 的 CloneOptions 没有跨仓借用对象库的能力，gogit 后端 fail-fast。
	ErrReferenceUnsupported = oekiterrors.New("reference clone requires the native git backend")
	// ErrAtomicPushUnsupported 原子推送(--atomic)的可用性信号：
	//   - gogit 后端不保证原子性：go-git 只在服务端通告 atomic 能力时才
	//     设置该选项，未通告时静默省略（多 ref 会退化成部分成功），因此
	//     Atomic=true 时 fail-closed 返回本哨兵；
	//   - native 后端在服务端拒绝 --atomic 时同样返回本哨兵，调用方可以
	//     降级为普通推送（git 的稳定报错文本判据）。
	ErrAtomicPushUnsupported = oekiterrors.New("atomic push is not supported by the selected backend or remote")
	// ErrForceAndLeaseConflict Force 与 ForceWithLease 同时设置:无条件覆盖
	// 会绕过 lease 检查,语义冲突,fail-fast 而不是让后端自行取舍。
	ErrForceAndLeaseConflict = oekiterrors.New("Force and ForceWithLease are mutually exclusive")
	// ErrForceWithLeaseMultiUnsupported 是 gogit 单 ref lease 时代的兼容
	// 哨兵。v1.9.0 起 gogit 经 go-git RequireRemoteRefs 支持多 ref,本哨兵
	// 不再被任何代码路径返回,仅保留导出符号避免破坏既有 errors.Is 代码。
	//
	// Deprecated: gogit 已支持多 ref;用 SupportsMultiRefForceWithLease 探测。
	ErrForceWithLeaseMultiUnsupported = oekiterrors.New("force-with-lease supports one ref on the gogit backend")
	// ErrForceWithLeaseInvalid 期望 ref/SHA 形态非法,或与 --mirror 组合。
	ErrForceWithLeaseInvalid = oekiterrors.New("invalid force-with-lease expectation")
	// ErrDryRunUnsupported gogit 无法在不更新远端的前提下模拟推送:
	// go-git v5 的 PushOptions 没有 dry-run 能力。fail-closed,绝不把
	// DryRun 请求静默执行成真实推送。
	ErrDryRunUnsupported = oekiterrors.New("dry-run push is not supported by the gogit backend")
	// ErrPathspecUnsupported gogit 的 Diff 只能求值字面路径与目录前缀子集:
	// 含 pathspec magic（前导 ":"）或 glob 元字符（"*"、"?"、"["）的
	// DiffOptions.Paths 无法在 go-git 的树 diff 上等价求值。native 后端把
	// Paths 直接交给 `git diff -- <paths>` 按真实 pathspec 匹配;gogit
	// fail-closed 返回本哨兵（而不是静默空 patch 伪报「无变更」，#313），
	// 需要 glob/magic pathspec 时请改用 native 后端。
	ErrPathspecUnsupported = oekiterrors.New("pathspec requires the native git backend (gogit supports literal paths and directory prefixes only)")
)

// GitError is a structured error from a git operation.
type GitError struct {
	Op      string // operation name, e.g., "Fetch"
	Path    string // repo path
	Command string // git command that failed
	Stderr  string // stderr output
	Err     error  // underlying error
}

func (e *GitError) Error() string {
	if e.Stderr != "" {
		return fmt.Sprintf("gitbackend: %s: %s: %s: %v", e.Op, e.Path, e.Stderr, e.Err)
	}
	return fmt.Sprintf("gitbackend: %s: %s: %v", e.Op, e.Path, e.Err)
}

func (e *GitError) Unwrap() error {
	return e.Err
}

func (e *GitError) Is(target error) bool {
	return oekiterrors.Is(e.Err, target)
}

// newGitError creates a GitError.
func newGitError(op, path, stderr string, err error) *GitError {
	return &GitError{
		Op:     op,
		Path:   path,
		Stderr: stderr,
		Err:    err,
	}
}

// IsNotFound checks if an error is a not-found error. oekiterrors.In walks
// the chain once for all four sentinels instead of four separate walks.
func IsNotFound(err error) bool {
	return oekiterrors.In(err, ErrRepoNotFound, ErrBranchNotFound, ErrRemoteNotFound, ErrFileNotFound)
}

// IsAuthFailed checks if an error is an authentication error.
func IsAuthFailed(err error) bool {
	return oekiterrors.Is(err, ErrAuthFailed)
}

// IsMergeConflict checks if an error is a merge conflict.
func IsMergeConflict(err error) bool {
	return oekiterrors.Is(err, ErrMergeConflict)
}
