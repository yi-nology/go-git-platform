package gitbackend

import (
	"context"
	"fmt"
	"strings"
)

// --- Branch operations ---

func (b *NativeGitBackend) ListRemoteBranches(ctx context.Context, repoPath, remote string) ([]string, error) {
	if err := checkNameArg("ListRemoteBranches", remote); err != nil {
		return nil, err
	}
	// Fail loud on a missing remote config, aligned with the gogit backend's
	// ErrRemoteNotFound contract: a silent empty list on a typo'd remote name
	// hides the mistake (对齐轮 2026-11-18——旧行为返回空列表零报错).
	if _, stderr, err := b.runGit(ctx, repoPath, []string{"remote", "get-url", remote}, AuthConfig{}); err != nil {
		return nil, newGitError("ListRemoteBranches", repoPath, stderr, ErrRemoteNotFound)
	}
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{"branch", "-r", "--list", remote + "/*"}, AuthConfig{})
	if err != nil {
		return nil, newGitError("ListRemoteBranches", repoPath, stderr, err)
	}

	var branches []string
	prefix := remote + "/"
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimPrefix(line, prefix)
		// 只跳过符号引用 `<remote>/HEAD -> <remote>/<default>`（去掉前缀后
		// 是 "HEAD" 或 "HEAD -> ..."）。旧实现用 strings.Contains(line,
		// "HEAD") 过滤，把 HEADER / feature-HEAD-x 这类正常分支也误删
		// （gogit 只排除 /HEAD 后缀）——#227。
		if line == "" || line == "HEAD" || strings.HasPrefix(line, "HEAD ->") {
			continue
		}
		branches = append(branches, line)
	}
	return branches, nil
}

func (b *NativeGitBackend) CreateBranch(ctx context.Context, repoPath, branch, ref string) error {
	if err := checkNameArgs("CreateBranch", branch, ref); err != nil {
		return err
	}
	// `--` 让 branch/ref 按位置解析：CreateBranch("-D", victim) 旧实现会
	// 把 -D 当删除 flag 真删掉 victim 分支并报成功（issue #109）。
	// 空 ref 契约 = HEAD（iface.go）：不能把空串作为 argv 元素传给 git
	// （`git branch -- feature ''` 报 not a valid object name），省掉它即
	// 「以 HEAD 为起点」，与 gogit 后端一致（#223）。
	args := []string{"branch", "--", branch}
	if ref != "" {
		args = append(args, ref)
	}
	_, stderr, err := b.runGit(ctx, repoPath, args, AuthConfig{})
	if err != nil {
		if strings.Contains(stderr, "already exists") {
			return newGitError("CreateBranch", repoPath, stderr, ErrBranchExists)
		}
		return newGitError("CreateBranch", repoPath, stderr, err)
	}
	return nil
}

func (b *NativeGitBackend) DeleteBranch(ctx context.Context, repoPath, branch string) error {
	if err := checkNameArg("DeleteBranch", branch); err != nil {
		return err
	}
	// Refuse the checked-out branch before shelling out: git's stderr for
	// that case ("Cannot delete branch 'x' checked out at ...") contains
	// "branch", which the old `contains "branch" ⇒ not-found` classifier
	// mislabelled. rev-parse runs locale-independent.
	if cur, _, cerr := b.runGit(ctx, repoPath, []string{"rev-parse", "--abbrev-ref", "HEAD"}, AuthConfig{}); cerr == nil {
		if strings.TrimSpace(cur) == branch {
			return newGitError("DeleteBranch", repoPath, "", ErrBranchInUse)
		}
	}
	_, stderr, err := b.runGit(ctx, repoPath, []string{"branch", "-D", "--", branch}, AuthConfig{})
	if err != nil {
		switch {
		case strings.Contains(stderr, "not found"):
			return newGitError("DeleteBranch", repoPath, stderr, ErrBranchNotFound)
		case strings.Contains(stderr, "checked out"), strings.Contains(stderr, "used by worktree"):
			// Checked out in another worktree. Git >= 2.30 says "used by
			// worktree at ..."; older releases say "checked out at ...".
			// Both spellings map to the same sentinel (#259).
			return newGitError("DeleteBranch", repoPath, stderr, ErrBranchInUse)
		default:
			return newGitError("DeleteBranch", repoPath, stderr, err)
		}
	}
	return nil
}

func (b *NativeGitBackend) RenameBranch(ctx context.Context, repoPath, oldName, newName string) error {
	if err := checkNameArgs("RenameBranch", oldName, newName); err != nil {
		return err
	}
	_, stderr, err := b.runGit(ctx, repoPath, []string{"branch", "-m", "--", oldName, newName}, AuthConfig{})
	if err != nil {
		return newGitError("RenameBranch", repoPath, stderr, err)
	}
	return nil
}

func (b *NativeGitBackend) Checkout(ctx context.Context, repoPath, branch string) error {
	// checkout 不支持 `--` 分隔（`git checkout -- x` 是 path 语义），靠
	// 名字校验挡语义反转：branch="-b evil" 旧实现会变成建分支
	if err := checkNameArg("Checkout", branch); err != nil {
		return err
	}
	_, stderr, err := b.runGit(ctx, repoPath, []string{"checkout", branch}, AuthConfig{})
	if err != nil {
		return newGitError("Checkout", repoPath, stderr, err)
	}
	return nil
}

func (b *NativeGitBackend) GetCurrentBranch(ctx context.Context, repoPath string) (string, error) {
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{"rev-parse", "--abbrev-ref", "HEAD"}, AuthConfig{})
	if err != nil {
		return "", newGitError("GetCurrentBranch", repoPath, stderr, err)
	}
	return strings.TrimSpace(stdout), nil
}

// --- Extended branch operations ---

func (b *NativeGitBackend) ListLocalBranches(ctx context.Context, repoPath string) ([]string, error) {
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{"branch", "--format=%(refname:short)"}, AuthConfig{})
	if err != nil {
		return nil, newGitError("ListLocalBranches", repoPath, stderr, err)
	}
	var branches []string
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			branches = append(branches, line)
		}
	}
	return branches, nil
}

func (b *NativeGitBackend) ListBranches(ctx context.Context, repoPath string) ([]BranchDetail, error) {
	// The leading %(refname) column carries the full ref because
	// %(refname:short) drops the refs/remotes/ prefix under --format, which
	// would make remote-ness undetectable.
	// 字段分隔用 TAB，subject 置于末位吸收其内可能出现的分隔符（同
	// GetTagList；refname/hash/date 等字段按 git 规则不含 TAB）。
	// Hash 取全量 %(objectname)（40 位），Email 取 %(authoremail:trim)
	// 去掉尖括号——与 gogit 后端同口径（#257；旧实现短 hash + 带尖括号
	// Email 造成跨后端字段分裂）。
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{
		"branch", "-a",
		"--format=%(refname)\t%(refname:short)\t%(objectname)\t%(HEAD)\t%(upstream:short)\t%(authorname)\t%(authoremail:trim)\t%(authordate:iso-strict)\t%(subject)",
	}, AuthConfig{})
	if err != nil {
		return nil, newGitError("ListBranches", repoPath, stderr, err)
	}

	var branches []BranchDetail
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 9)
		if len(parts) < 9 {
			continue
		}
		isRemote := strings.HasPrefix(parts[0], "refs/remotes/")
		name := parts[1]
		isCurrent := parts[3] == "*"
		remote := ""
		if isRemote {
			if p := strings.SplitN(name, "/", 2); len(p) == 2 {
				remote = p[0]
			}
		}
		branches = append(branches, BranchDetail{
			Name:      name,
			Hash:      parts[2],
			IsCurrent: isCurrent,
			IsRemote:  isRemote,
			Remote:    remote,
			Upstream:  parts[4],
			Author:    parts[5],
			Email:     parts[6],
			Date:      parts[7],
			Message:   parts[8],
		})
	}
	return branches, nil
}

func (b *NativeGitBackend) GetBranchSyncInfo(ctx context.Context, repoPath, branch, upstream string) (int, int, error) {
	aRef := "refs/heads/" + branch
	bRef := "refs/remotes/" + upstream
	stdout, stderr, err := b.runGit(ctx, repoPath, []string{
		"rev-list", "--left-right", "--count", aRef + "..." + bRef,
	}, AuthConfig{})
	if err != nil {
		return 0, 0, newGitError("GetBranchSyncInfo", repoPath, stderr, err)
	}
	parts := strings.Fields(strings.TrimSpace(stdout))
	if len(parts) != 2 {
		return 0, 0, nil
	}
	var ahead, behind int
	_, _ = fmt.Sscanf(parts[0], "%d", &ahead)
	_, _ = fmt.Sscanf(parts[1], "%d", &behind)
	return ahead, behind, nil
}
