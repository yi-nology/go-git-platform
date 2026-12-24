package gitbackend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// --- File operations ---

func (b *GoGitBackend) GetFileAtRevision(ctx context.Context, repoPath, path, ref string) ([]byte, error) {
	repo, err := openRepo("GetFileAtRevision", repoPath)
	if err != nil {
		return nil, err
	}

	// 空 ref = HEAD（契约口径，与 native 一致）；其余 ref 一律走 resolveRev
	// （分支/标签/短 hash/rev 表达式统一解析）。旧实现对非空 ref 直接
	// plumbing.NewHash 盲 hex 解码——"main"/"v1.0"/短 hash 全部解出零/垃圾
	// hash 后报错，而同文件 GetTree/GetBlob 都走 ResolveRevision（issue #108）
	var hash plumbing.Hash
	if ref == "" || ref == "HEAD" {
		head, err := repo.Head()
		if err != nil {
			return nil, newGitError("GetFileAtRevision", repoPath, "", err)
		}
		hash = head.Hash()
	} else {
		hash, err = resolveRev(repo, ref)
		if err != nil {
			return nil, newGitError("GetFileAtRevision", repoPath, "", err)
		}
	}

	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, newGitError("GetFileAtRevision", repoPath, "", err)
	}

	tree, err := commit.Tree()
	if err != nil {
		return nil, newGitError("GetFileAtRevision", repoPath, "", err)
	}

	file, err := tree.File(path)
	if err != nil {
		return nil, newGitError("GetFileAtRevision", repoPath, "", ErrFileNotFound)
	}

	content, err := file.Contents()
	if err != nil {
		return nil, newGitError("GetFileAtRevision", repoPath, "", err)
	}
	return []byte(content), nil
}

func (b *GoGitBackend) GetFileHistory(ctx context.Context, repoPath, path string, limit int) ([]CommitInfo, error) {
	repo, err := openRepo("GetFileHistory", repoPath)
	if err != nil {
		return nil, err
	}

	head, err := repo.Head()
	if err != nil {
		return nil, newGitError("GetFileHistory", repoPath, "", err)
	}

	commitIter, err := repo.Log(&git.LogOptions{
		From:     head.Hash(),
		FileName: &path,
	})
	if err != nil {
		return nil, newGitError("GetFileHistory", repoPath, "", err)
	}
	defer commitIter.Close()

	var commits []CommitInfo
	count := 0
	err = commitIter.ForEach(func(c *object.Commit) error {
		if limit > 0 && count >= limit {
			return io.EOF
		}
		commits = append(commits, CommitInfo{
			Hash:    c.Hash.String(),
			Message: strings.TrimRight(c.Message, "\n"),
			Author:  c.Author.Name,
			Date:    c.Author.When.Format(time.RFC3339),
		})
		count++
		return nil
	})
	if err != nil && err != io.EOF {
		return nil, newGitError("GetFileHistory", repoPath, "", err)
	}
	return commits, nil
}

// --- Tree and blob queries ---

// formatTreeMode renders a go-git filemode in git's ls-tree 6-digit octal form
// ("100644", "100755", "120000", "040000") so TreeEntry.Mode is identical on
// both backends (go-git's FileMode.String() yields the 7-digit "0100644", #229).
func formatTreeMode(m filemode.FileMode) string {
	return fmt.Sprintf("%06o", uint32(m))
}

func (b *GoGitBackend) GetTree(ctx context.Context, repoPath, ref, dirPath string, recursive bool) ([]TreeEntry, error) {
	repo, err := openRepo("GetTree", repoPath)
	if err != nil {
		return nil, err
	}

	var hash plumbing.Hash
	if ref == "" || ref == "HEAD" {
		head, err := repo.Head()
		if err != nil {
			return nil, newGitError("GetTree", repoPath, "", err)
		}
		hash = head.Hash()
	} else {
		resolved, err := repo.ResolveRevision(plumbing.Revision(ref))
		if err != nil {
			return nil, newGitError("GetTree", repoPath, "", err)
		}
		hash = *resolved
	}

	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, newGitError("GetTree", repoPath, "", err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, newGitError("GetTree", repoPath, "", err)
	}

	dirPath = strings.TrimSpace(dirPath)
	if dirPath == "." || dirPath == "" {
		dirPath = ""
	}
	if dirPath != "" && dirPath != "/" {
		dirPath = strings.TrimPrefix(dirPath, "/")
		tree, err = tree.Tree(dirPath)
		if err != nil {
			return nil, newGitError("GetTree", repoPath, "", err)
		}
	}

	var entries []TreeEntry
	if recursive {
		// 回调恒返 nil（仅收集条目），回调侧无错误可传播；ForEach 的 error
		// 只可能来自底层对象遍历读取——此处有意 best-effort：读取失败时返回
		// 已收集条目，不因此否定整个列举。
		_ = tree.Files().ForEach(func(f *object.File) error {
			// f.Name is relative to the subtree at dirPath; the contract Path
			// is repo-root-relative, so the dirPath prefix must be restored
			// (#229). Name is the entry's base name, Size is the blob size and
			// Mode uses git's 6-digit octal form — matching the native backend.
			entries = append(entries, TreeEntry{
				Name: filepath.Base(f.Name),
				Path: joinTreePath(dirPath, f.Name),
				Type: TreeEntryFile,
				Size: f.Size,
				Mode: formatTreeMode(f.Mode),
				Hash: f.Hash.String(),
			})
			return nil
		})
	} else {
		for _, entry := range tree.Entries {
			entryType := TreeEntryFile
			if entry.Mode == filemode.Dir {
				entryType = TreeEntryDir
			}
			entries = append(entries, TreeEntry{
				Name: entry.Name,
				Path: joinTreePath(dirPath, entry.Name),
				Type: entryType,
				Mode: formatTreeMode(entry.Mode),
				Hash: entry.Hash.String(),
			})
		}
	}
	return entries, nil
}

func (b *GoGitBackend) GetBlob(ctx context.Context, repoPath, ref, filePath string) (*BlobContent, error) {
	repo, err := openRepo("GetBlob", repoPath)
	if err != nil {
		return nil, err
	}

	var hash plumbing.Hash
	if ref == "" || ref == "HEAD" {
		head, err := repo.Head()
		if err != nil {
			return nil, newGitError("GetBlob", repoPath, "", err)
		}
		hash = head.Hash()
	} else {
		resolved, err := repo.ResolveRevision(plumbing.Revision(ref))
		if err != nil {
			return nil, newGitError("GetBlob", repoPath, "", err)
		}
		hash = *resolved
	}

	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, newGitError("GetBlob", repoPath, "", err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, newGitError("GetBlob", repoPath, "", err)
	}
	file, err := tree.File(filePath)
	if err != nil {
		return nil, newGitError("GetBlob", repoPath, "", ErrFileNotFound)
	}
	content, err := file.Contents()
	if err != nil {
		return nil, newGitError("GetBlob", repoPath, "", err)
	}

	data := []byte(content)
	isBinary := !utf8.Valid(data) || containsNullByte(data)
	result := &BlobContent{
		Size:     int64(len(data)),
		IsBinary: isBinary,
	}
	if isBinary {
		result.Content = base64.StdEncoding.EncodeToString(data)
		result.Encoding = EncodingBase64
	} else {
		result.Content = content
		result.Encoding = EncodingUTF8
	}
	return result, nil
}

// --- Checkout helpers ---

// worktreeFileMode maps a git entry mode onto the permission bits the
// working-tree file should carry. Git only tracks the executable bit:
// executables get 0o755, everything else 0o644.
func worktreeFileMode(mode filemode.FileMode) os.FileMode {
	if mode == filemode.Executable {
		return 0o755
	}
	return 0o644
}

// ensureSafeWorktreePath rejects repository-relative paths that escape the
// worktree or traverse a symlinked ancestor. The final component may itself
// be a symlink (the callers intentionally replace it before writing), but
// every parent must be a real directory: os.MkdirAll/os.OpenFile/os.Remove
// all follow symlinked ancestors, so a tracked symlink at "link" would turn
// a tree entry "link/file" into an arbitrary write/delete outside the repo.
func ensureSafeWorktreePath(repoPath, relPath string) error {
	clean := filepath.Clean(relPath)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return oekiterrors.Newf("worktree path escapes repository: %q", relPath)
	}
	dir := filepath.Dir(clean)
	if dir == "." {
		return nil
	}
	cur := repoPath
	for _, part := range strings.Split(dir, string(os.PathSeparator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			// The rest of the chain does not exist yet; MkdirAll creates
			// real directories from here.
			return nil
		}
		if err != nil {
			return oekiterrors.Wrap(err, "lstat worktree parent", "path", cur)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return oekiterrors.Newf("refusing to write through symlinked worktree parent %q", cur)
		}
		if !fi.IsDir() {
			return oekiterrors.Newf("worktree parent %q is not a directory", cur)
		}
	}
	return nil
}

// writeWorktreeFile writes blob content to the working tree at relPath with
// the entry's mode applied. Copy and close errors are returned instead of
// swallowed: a silently truncated write used to end up staged and committed
// as if it were complete. Symlink entries are recreated as links rather than
// clobbered into plain files holding the target path.
func writeWorktreeFile(repoPath, relPath string, blob *object.Blob, mode filemode.FileMode) (err error) {
	if err := ensureSafeWorktreePath(repoPath, relPath); err != nil {
		return err
	}
	fullPath := filepath.Join(repoPath, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o750); err != nil {
		return oekiterrors.Wrap(err, "mkdir", "path", relPath)
	}

	reader, err := blob.Reader()
	if err != nil {
		return oekiterrors.Wrap(err, "open blob reader", "path", relPath)
	}
	defer func() {
		if cerr := reader.Close(); cerr != nil && err == nil {
			err = oekiterrors.Wrap(cerr, "close blob reader", "path", relPath)
		}
	}()

	if mode == filemode.Symlink {
		target, err := io.ReadAll(reader)
		if err != nil {
			return oekiterrors.Wrap(err, "read symlink target", "path", relPath)
		}
		// 重建符号链接前的旧链接清理：非「不存在」的失败必须显式上报
		// （否则 Symlink 会以 EEXIST 失败并遮蔽真实根因）。
		if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
			return oekiterrors.Wrap(err, "remove old symlink", "path", relPath)
		}
		if err := os.Symlink(string(target), fullPath); err != nil {
			return oekiterrors.Wrap(err, "create symlink", "path", relPath)
		}
		return nil
	}

	perm := worktreeFileMode(mode)
	// Replace an existing symlink instead of following it: a tracked link
	// being restored as a regular file must not write through to its target
	// (git checkout swaps the entry). Without this, a malicious commit that
	// turns a symlink into a file becomes an arbitrary-file-write primitive
	// over whatever the link points at.
	if fi, lerr := os.Lstat(fullPath); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		if rerr := os.Remove(fullPath); rerr != nil {
			return oekiterrors.Wrap(rerr, "remove old symlink", "path", relPath)
		}
	}
	// os.OpenFile with the final permission bits so freshly created files
	// never sit at the wrong mode mid-write.
	f, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return oekiterrors.Wrap(err, "create file", "path", relPath)
	}
	if _, err := io.Copy(f, reader); err != nil {
		_ = f.Close() // 写错误优先上报；close 失败不遮蔽主因（清理类刻意忽略）
		return oekiterrors.Wrap(err, "write file", "path", relPath)
	}
	if err := f.Close(); err != nil {
		return oekiterrors.Wrap(err, "close file", "path", relPath)
	}
	// The process umask strips bits from OpenFile's mode parameter; chmod
	// restores the exact entry mode so the executable bit survives.
	if err := os.Chmod(fullPath, perm); err != nil {
		return oekiterrors.Wrap(err, "chmod", "path", relPath)
	}
	return nil
}

// CheckoutRef force-checks out ref. A ref that names a local branch (bare
// name or refs/heads/... form) is checked out ATTACHED — HEAD follows the
// branch, matching the native backend and `git checkout <branch>`. Anything
// else that resolves to a bare commit (raw hash, tag, HEAD~n) is checked out
// detached. CheckoutRef used to detach unconditionally, silently drifting
// from the native backend's attached semantics for branch names.
func (b *GoGitBackend) CheckoutRef(ctx context.Context, repoPath, ref string) error {
	repo, err := openRepo("CheckoutRef", repoPath)
	if err != nil {
		return err
	}
	hash, err := resolveRev(repo, ref)
	if err != nil {
		return newGitError("CheckoutRef", repoPath, "", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("CheckoutRef", repoPath, "", err)
	}

	branch := plumbing.ReferenceName(ref)
	if !branch.IsBranch() {
		branch = plumbing.ReferenceName("refs/heads/" + ref)
	}
	if _, err := repo.Reference(branch, true); err == nil {
		return wt.Checkout(&git.CheckoutOptions{Branch: branch, Force: true})
	}
	return wt.Checkout(&git.CheckoutOptions{Hash: hash, Force: true})
}

// CheckoutDetached force-checks out ref in detached HEAD state, even when the
// ref names a branch. Use it when the caller explicitly wants to pin HEAD to
// a commit rather than follow a branch (CheckoutRef attaches for branches).
func (b *GoGitBackend) CheckoutDetached(ctx context.Context, repoPath, ref string) error {
	repo, err := openRepo("CheckoutDetached", repoPath)
	if err != nil {
		return err
	}
	hash, err := resolveRev(repo, ref)
	if err != nil {
		return newGitError("CheckoutDetached", repoPath, "", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("CheckoutDetached", repoPath, "", err)
	}
	return wt.Checkout(&git.CheckoutOptions{Hash: hash, Force: true})
}

func (b *GoGitBackend) CheckoutFiles(ctx context.Context, repoPath, ref string, files []string) error {
	repo, err := openRepo("CheckoutFiles", repoPath)
	if err != nil {
		return err
	}
	hash, err := repo.ResolveRevision(plumbing.Revision(ref))
	if err != nil {
		return newGitError("CheckoutFiles", repoPath, "", err)
	}
	commitObj, err := repo.CommitObject(*hash)
	if err != nil {
		return newGitError("CheckoutFiles", repoPath, "", err)
	}
	tree, err := commitObj.Tree()
	if err != nil {
		return newGitError("CheckoutFiles", repoPath, "", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("CheckoutFiles", repoPath, "", err)
	}
	var lastErr error
	for _, file := range files {
		treeFile, err := tree.File(file)
		if err != nil {
			lastErr = oekiterrors.Wrap(err, "file not found in tree", "file", file)
			continue
		}
		if err := writeWorktreeFile(repoPath, file, &treeFile.Blob, treeFile.Mode); err != nil {
			lastErr = err
			continue
		}
		if _, err := wt.Add(file); err != nil {
			lastErr = oekiterrors.Wrap(err, "git add", "file", file)
		}
	}
	return lastErr
}

// --- Internal helpers for advanced operations ---

func containsNullByte(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}

func (b *GoGitBackend) treeChanges(repoPath, from, to string) (object.Changes, error) {
	repo, err := openRepo("treeChanges", repoPath)
	if err != nil {
		return nil, err
	}
	commitFromHash, err := resolveRev(repo, from)
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	commitFrom, err := repo.CommitObject(commitFromHash)
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	commitToHash, err := resolveRev(repo, to)
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	commitTo, err := repo.CommitObject(commitToHash)
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	treeFrom, err := commitFrom.Tree()
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	treeTo, err := commitTo.Tree()
	if err != nil {
		return nil, newGitError("treeChanges", repoPath, "", err)
	}
	return object.DiffTree(treeFrom, treeTo)
}

func changePath(c *object.Change) string {
	if c.To.Name != "" {
		return c.To.Name
	}
	return c.From.Name
}
