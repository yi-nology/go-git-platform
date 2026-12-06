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
	// ErrAtomicPushUnsupported 原子推送(--atomic)是 native 独有能力:
	// go-git v5 的 PushOptions 没有跨 ref 事务,多 ref 只能逐条更新;请求
	// Atomic 时 gogit 后端 fail-fast,不静默退化为部分成功(可靠性场景
	// 「要么全成功要么全失败」不能被悄悄降级)。
	ErrAtomicPushUnsupported = oekiterrors.New("atomic push requires the native git backend")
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
