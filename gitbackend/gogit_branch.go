package gitbackend

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// --- Branch operations ---

func (b *GoGitBackend) ListRemoteBranches(ctx context.Context, repoPath, remote string) ([]string, error) {
	repo, err := openRepo("ListRemoteBranches", repoPath)
	if err != nil {
		return nil, err
	}

	// Remote 存在性校验保持 fail-loud（ErrRemoteNotFound）。LISTING 语义对齐
	// native（`git branch -r`）：读本地 remote-tracking refs 快照（离线可用
	// ——旧行为走 remoteObj.List() 的 live ls-remote 网络调用，离线直接报错；
	// 且顺序为服务端 map 序不可复现）。探针实证 2026-11-18。
	if _, err := repo.Remote(remote); err != nil {
		return nil, newGitError("ListRemoteBranches", repoPath, "", ErrRemoteNotFound)
	}

	prefix := "refs/remotes/" + remote + "/"
	iter, err := repo.References()
	if err != nil {
		return nil, newGitError("ListRemoteBranches", repoPath, "", err)
	}

	var result []string
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		name := ref.Name().String()
		if !strings.HasPrefix(name, prefix) || strings.HasSuffix(name, "/HEAD") {
			return nil
		}
		result = append(result, strings.TrimPrefix(name, prefix))
		return nil
	})
	if err != nil {
		return nil, newGitError("ListRemoteBranches", repoPath, "", err)
	}
	slices.Sort(result)
	return result, nil
}

func (b *GoGitBackend) CreateBranch(ctx context.Context, repoPath, branch, ref string) error {
	repo, err := openRepo("CreateBranch", repoPath)
	if err != nil {
		return err
	}

	// Resolve the start point: ref may be a branch/tag name, HEAD, or a raw
	// hash. When empty the branch starts at HEAD. resolveRev rejects anything
	// it cannot resolve, so a branch-name ref can no longer fall through the
	// zero-hash probe and silently start at HEAD instead.
	var hash plumbing.Hash
	if ref == "" {
		head, err := repo.Head()
		if err != nil {
			return newGitError("CreateBranch", repoPath, "", err)
		}
		hash = head.Hash()
	} else {
		hash, err = resolveRev(repo, ref)
		if err != nil {
			return newGitError("CreateBranch", repoPath, "", err)
		}
	}

	newRefName := plumbing.ReferenceName("refs/heads/" + branch)

	// Refuse to clobber: SetReference would silently MOVE an existing branch
	// pointer, so probe for the ref first and fail with the same sentinel the
	// native backend reports.
	if _, err := repo.Reference(newRefName, true); err == nil {
		return newGitError("CreateBranch", repoPath, "", ErrBranchExists)
	}

	newRef := plumbing.NewHashReference(newRefName, hash)
	err = repo.Storer.SetReference(newRef)
	if err != nil {
		return newGitError("CreateBranch", repoPath, "", err)
	}
	return nil
}

func (b *GoGitBackend) DeleteBranch(ctx context.Context, repoPath, branch string) error {
	repo, err := openRepo("DeleteBranch", repoPath)
	if err != nil {
		return err
	}

	// **不能删当前分支**:删掉后 HEAD 悬空 ⇒ 仓库直接不可用
	// (native 报 "cannot delete branch 'main' used by worktree")。
	if head, herr := repo.Head(); herr == nil &&
		head.Name() == plumbing.NewBranchReferenceName(branch) {
		return newGitError("DeleteBranch", repoPath, "", ErrBranchInUse)
	}

	err = repo.Storer.RemoveReference(plumbing.ReferenceName("refs/heads/" + branch))
	if err != nil {
		return newGitError("DeleteBranch", repoPath, "", ErrBranchNotFound)
	}
	return nil
}

func (b *GoGitBackend) RenameBranch(ctx context.Context, repoPath, oldName, newName string) error {
	repo, err := openRepo("RenameBranch", repoPath)
	if err != nil {
		return err
	}

	oldRefName := plumbing.ReferenceName("refs/heads/" + oldName)
	newRefName := plumbing.ReferenceName("refs/heads/" + newName)

	ref, err := repo.Reference(oldRefName, true)
	if err != nil {
		return newGitError("RenameBranch", repoPath, "", ErrBranchNotFound)
	}

	// **目标名已存在 ⇒ 拒绝**:否则会静默把别人的分支指针改掉
	// (native 报 "already exists")。
	if _, rerr := repo.Reference(newRefName, true); rerr == nil {
		return newGitError("RenameBranch", repoPath, "", ErrBranchExists)
	}

	err = repo.Storer.SetReference(plumbing.NewHashReference(newRefName, ref.Hash()))
	if err != nil {
		return newGitError("RenameBranch", repoPath, "", err)
	}

	// **改的是当前分支 ⇒ HEAD 的符号引用要跟着改**:否则 HEAD 指向已删除的
	// refs/heads/<old> ⇒ 仓库不可用(`git rev-parse HEAD` 直接失败)。
	if head, herr := repo.Head(); herr == nil && head.Name() == oldRefName {
		if serr := repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, newRefName)); serr != nil {
			return newGitError("RenameBranch", repoPath, "", serr)
		}
	}

	return repo.Storer.RemoveReference(oldRefName)
}

func (b *GoGitBackend) Checkout(ctx context.Context, repoPath, branch string) error {
	repo, err := openRepo("Checkout", repoPath)
	if err != nil {
		return err
	}

	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("Checkout", repoPath, "", err)
	}

	// **脏工作区不许切**:go-git 的 Checkout 先把 HEAD 切到目标分支、再 Reset
	// 工作区 ⇒ 工作区脏时 Reset 失败,但 **HEAD 已经切走** ⇒ 调用方拿到错误
	// 却面对"半切换"的仓库(HEAD=新分支、文件还是旧分支的内容)⇒
	// 后续 Commit 会把旧分支的内容提交到新分支。
	// ⇒ 先自查脏,脏就**不切**。
	if st, serr := wt.Status(); serr == nil && !st.IsClean() {
		return newGitError("Checkout", repoPath, "", ErrDirtyWorktree)
	}

	err = wt.Checkout(&git.CheckoutOptions{
		Branch: plumbing.ReferenceName("refs/heads/" + branch),
	})
	if err != nil {
		return newGitError("Checkout", repoPath, "", err)
	}
	return nil
}

func (b *GoGitBackend) GetCurrentBranch(ctx context.Context, repoPath string) (string, error) {
	repo, err := openRepo("GetCurrentBranch", repoPath)
	if err != nil {
		return "", err
	}

	head, err := repo.Head()
	if err != nil {
		return "", newGitError("GetCurrentBranch", repoPath, "", err)
	}

	name := head.Name().String()
	if strings.HasPrefix(name, "refs/heads/") {
		return strings.TrimPrefix(name, "refs/heads/"), nil
	}
	return name, nil
}

// --- Extended branch operations ---

func (b *GoGitBackend) ListLocalBranches(ctx context.Context, repoPath string) ([]string, error) {
	repo, err := openRepo("ListLocalBranches", repoPath)
	if err != nil {
		return nil, err
	}
	iter, err := repo.Branches()
	if err != nil {
		return nil, newGitError("ListLocalBranches", repoPath, "", err)
	}
	var branches []string
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		branches = append(branches, ref.Name().Short())
		return nil
	})
	if err != nil {
		return nil, newGitError("ListLocalBranches", repoPath, "", err)
	}
	return branches, nil
}

func (b *GoGitBackend) ListBranches(ctx context.Context, repoPath string) ([]BranchDetail, error) {
	repo, err := openRepo("ListBranches", repoPath)
	if err != nil {
		return nil, err
	}

	// IsCurrent 只看 HEAD 指向的符号引用名（refs/heads/<name>），不能拿
	// tip hash 比对：同 tip 的多个分支会被全部标成 current，游离 HEAD 时
	// repo.Head() 仍返回 hash，同样误标（#257）。游离 HEAD 下 headRef.Name()
	// 是 "HEAD"（IsBranch()==false）⇒ 没有分支被标 current。
	headRef, headErr := repo.Head()

	cfg, err := repo.Config()
	if err != nil {
		return nil, newGitError("ListBranches", repoPath, "", err)
	}

	iter, err := repo.References()
	if err != nil {
		return nil, newGitError("ListBranches", repoPath, "", err)
	}

	var branches []BranchDetail
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		isBranch := ref.Name().IsBranch()
		isRemote := ref.Name().IsRemote()
		if !isBranch && !isRemote {
			return nil
		}

		hash := ref.Hash()
		bd := BranchDetail{
			Name:     ref.Name().Short(),
			Hash:     hash.String(),
			IsRemote: isRemote,
		}

		if isBranch && headErr == nil && headRef != nil &&
			headRef.Name().IsBranch() && headRef.Name().Short() == ref.Name().Short() {
			bd.IsCurrent = true
		}

		if isRemote {
			fullName := ref.Name().String()
			parts := strings.SplitN(strings.TrimPrefix(fullName, "refs/remotes/"), "/", 2)
			if len(parts) == 2 {
				bd.Remote = parts[0]
			}
		}

		if isBranch {
			name := ref.Name().Short()
			if branchCfg, ok := cfg.Branches[name]; ok {
				if branchCfg.Remote != "" && branchCfg.Merge != "" {
					bd.Upstream = fmt.Sprintf("%s/%s", branchCfg.Remote, branchCfg.Merge.Short())
				}
			}
		}

		commit, commitErr := repo.CommitObject(hash)
		if commitErr == nil {
			bd.Author = commit.Author.Name
			bd.Email = commit.Author.Email
			bd.Date = commit.Author.When.Format(time.RFC3339)
			bd.Message = strings.TrimSpace(strings.Split(commit.Message, "\n")[0])
		}

		branches = append(branches, bd)
		return nil
	})
	if err != nil {
		return nil, newGitError("ListBranches", repoPath, "", err)
	}
	return branches, nil
}

func (b *GoGitBackend) GetBranchSyncInfo(ctx context.Context, repoPath, branch, upstream string) (int, int, error) {
	repo, err := openRepo("GetBranchSyncInfo", repoPath)
	if err != nil {
		return 0, 0, err
	}

	branchRef, err := repo.Reference(plumbing.ReferenceName("refs/heads/"+branch), true)
	if err != nil {
		return 0, 0, newGitError("GetBranchSyncInfo", repoPath, "", ErrBranchNotFound)
	}
	upstreamRef, err := repo.Reference(plumbing.ReferenceName("refs/remotes/"+upstream), true)
	if err != nil {
		return 0, 0, newGitError("GetBranchSyncInfo", repoPath, "", err)
	}

	ahead, behind, err := aheadBehindOf(repo, branchRef.Hash(), upstreamRef.Hash())
	if err != nil {
		return 0, 0, newGitError("GetBranchSyncInfo", repoPath, "", err)
	}
	return ahead, behind, nil
}

// aheadBehindOf 统计两个提交各自独有的提交数（ahead = a 侧独有，behind =
// b 侧独有），等价 git 的 `rev-list --left-right --count A...B`。
// GetBranchSyncInfo 与 GetStatus（issue #102）共用这一个计数实现，
// 保证两处的口径永不漂移。
//
// 计数口径是集合差——ahead =「a 可达且 b 不可达」的提交数，behind 反之。
// 旧实现在首个 merge-base 上返回 io.EOF 中止遍历：merge 历史里排在它之后的
// 并侧提交被漏计（少算 ahead/behind，漂移检测可能误判已同步，#224）；无共同
// 祖先时也由同一集合差自然覆盖（对侧可达集与己侧不相交）。
func aheadBehindOf(repo *git.Repository, aHash, bHash plumbing.Hash) (int, int, error) {
	aCommit, err := repo.CommitObject(aHash)
	if err != nil {
		return 0, 0, err
	}
	bCommit, err := repo.CommitObject(bHash)
	if err != nil {
		return 0, 0, err
	}

	bReachable, err := reachableCommitSet(repo, bHash)
	if err != nil {
		return 0, 0, err
	}
	ahead, err := countCommitsExcluding(aCommit, bReachable)
	if err != nil {
		return 0, 0, err
	}

	aReachable, err := reachableCommitSet(repo, aHash)
	if err != nil {
		return 0, 0, err
	}
	behind, err := countCommitsExcluding(bCommit, aReachable)
	if err != nil {
		return 0, 0, err
	}
	return ahead, behind, nil
}

// countCommitsExcluding 统计从 start 可达且不在 exclude 中的提交数。go-git 的
// preorder 迭代器跳过 exclude 里的提交且不再沿其父链下探，等价
// `rev-list start ^exclude`。
func countCommitsExcluding(start *object.Commit, exclude map[plumbing.Hash]bool) (int, error) {
	count := 0
	iter := object.NewCommitPreorderIter(start, exclude, nil)
	err := iter.ForEach(func(*object.Commit) error {
		count++
		return nil
	})
	return count, err
}
