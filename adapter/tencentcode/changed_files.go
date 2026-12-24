package tencentcode

import (
	"archive/zip"
	"bytes"
	"io"
	"strconv"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// parseChangedFilesArchive decodes the zip stream served by Tencent 工蜂's
// changed_files routes (review/{id}/changed_files and its siblings) into the
// unified ChangedFile shape (issue #241). The endpoint returns a file stream
// — not JSON — so the response body is unzipped and each entry is mapped
// into one or more changed files:
//
//   - an entry carrying a unified diff (a "diff --git" section, or a
//     "---"/"+++" header with hunks) yields a ChangedFile whose paths and
//     flags come from the patch headers, falling back to the entry name;
//   - an entry with a multi-file git patch is split at each "diff --git"
//     boundary;
//   - a plain entry without diff markers is surfaced as a changed file
//     keyed by its zip path, with the payload carried in Diff.
func parseChangedFilesArchive(data []byte) ([]*model.ChangedFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, oekiterrors.Wrap(err, "decode changed_files zip stream")
	}
	files := make([]*model.ChangedFile, 0, len(zr.File))
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || strings.HasSuffix(entry.Name, "/") {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return nil, oekiterrors.Wrap(err, "open changed_files zip entry", "entry", entry.Name)
		}
		content, readErr := io.ReadAll(rc)
		closeErr := rc.Close()
		if readErr != nil {
			return nil, oekiterrors.Wrap(readErr, "read changed_files zip entry", "entry", entry.Name)
		}
		if closeErr != nil {
			return nil, oekiterrors.Wrap(closeErr, "close changed_files zip entry", "entry", entry.Name)
		}
		files = append(files, changedFilesFromZipEntry(entry.Name, content)...)
	}
	return files, nil
}

// changedFilesFromZipEntry converts one zip entry into changed-file rows.
func changedFilesFromZipEntry(name string, content []byte) []*model.ChangedFile {
	text := string(content)
	if sections := splitGitPatch(text); len(sections) > 0 {
		out := make([]*model.ChangedFile, 0, len(sections))
		for _, section := range sections {
			out = append(out, parseUnifiedDiff(section, name))
		}
		return out
	}
	if looksLikeUnifiedDiff(text) {
		return []*model.ChangedFile{parseUnifiedDiff(text, name)}
	}
	path := normalizeEntryName(name)
	return []*model.ChangedFile{{
		OldPath: path,
		NewPath: path,
		Diff:    text,
	}}
}

// splitGitPatch splits a patch that may hold several files at each
// "diff --git " section boundary. It returns nil when no section header is
// present so callers can fall back to single-diff or raw-file handling.
func splitGitPatch(text string) []string {
	const marker = "diff --git "
	var starts []int
	for pos := 0; pos < len(text); {
		i := strings.Index(text[pos:], marker)
		if i < 0 {
			break
		}
		abs := pos + i
		if abs == 0 || text[abs-1] == '\n' {
			starts = append(starts, abs)
		}
		pos = abs + len(marker)
	}
	if len(starts) == 0 {
		return nil
	}
	sections := make([]string, 0, len(starts))
	for i, start := range starts {
		end := len(text)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		sections = append(sections, text[start:end])
	}
	return sections
}

// looksLikeUnifiedDiff reports whether content carries unified-diff markers
// (file headers or a hunk header) rather than raw file contents.
func looksLikeUnifiedDiff(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "),
			strings.HasPrefix(line, "--- "),
			strings.HasPrefix(line, "+++ "),
			strings.HasPrefix(line, "@@"):
			return true
		}
	}
	return false
}

// parseUnifiedDiff maps one file's unified diff onto a ChangedFile.
func parseUnifiedDiff(section, fallbackName string) *model.ChangedFile {
	var h patchHeader
	for _, line := range strings.Split(section, "\n") {
		applyPatchMetaLine(&h, line)
		applyPatchPathLine(&h, line)
	}
	oldPath, newPath := resolvePatchPaths(h.oldPath, h.newPath, fallbackName)
	additions, deletions := provider.CountDiffLines(section)
	return &model.ChangedFile{
		OldPath:   oldPath,
		NewPath:   newPath,
		Diff:      section,
		Additions: additions,
		Deletions: deletions,
		IsNew:     h.isNew,
		IsDeleted: h.isDeleted,
		IsRenamed: h.isRenamed,
		IsBinary:  h.isBinary,
	}
}

// patchHeader accumulates the parsed header state of one file patch before
// it is mapped onto model.ChangedFile.
type patchHeader struct {
	oldPath   string
	newPath   string
	isNew     bool
	isDeleted bool
	isRenamed bool
	isBinary  bool
}

// applyPatchMetaLine handles the git-patch metadata lines (diff header,
// mode/rename/binary markers) for one file section.
func applyPatchMetaLine(h *patchHeader, line string) {
	switch {
	case strings.HasPrefix(line, "diff --git "):
		if oldPath, newPath := parseGitDiffHeader(line); oldPath != "" || newPath != "" {
			if oldPath != "" {
				h.oldPath = oldPath
			}
			if newPath != "" {
				h.newPath = newPath
			}
		}
	case strings.HasPrefix(line, "new file mode"):
		h.isNew = true
	case strings.HasPrefix(line, "deleted file mode"):
		h.isDeleted = true
	case strings.HasPrefix(line, "rename from "):
		h.isRenamed = true
		if p := cleanPatchPath(strings.TrimPrefix(line, "rename from ")); p != "" {
			h.oldPath = p
		}
	case strings.HasPrefix(line, "rename to "):
		h.isRenamed = true
		if p := cleanPatchPath(strings.TrimPrefix(line, "rename to ")); p != "" {
			h.newPath = p
		}
	case strings.HasPrefix(line, "Binary files "), strings.HasPrefix(line, "GIT binary patch"):
		h.isBinary = true
	}
}

// applyPatchPathLine handles the --- / +++ file header lines, including the
// /dev/null markers that carry the new/deleted flags.
func applyPatchPathLine(h *patchHeader, line string) {
	switch {
	case strings.HasPrefix(line, "--- "):
		raw := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
		if raw == "/dev/null" {
			h.isNew = true
			return
		}
		if p := cleanPatchPath(strings.TrimPrefix(raw, "a/")); p != "" {
			h.oldPath = p
		}
	case strings.HasPrefix(line, "+++ "):
		raw := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
		if raw == "/dev/null" {
			h.isDeleted = true
			return
		}
		if p := cleanPatchPath(strings.TrimPrefix(raw, "b/")); p != "" {
			h.newPath = p
		}
	}
}

// resolvePatchPaths fills missing old/new paths from the counterpart or the
// zip entry name so add/delete/plain patches still carry both paths.
func resolvePatchPaths(oldPath, newPath, fallbackName string) (string, string) {
	fallback := normalizeEntryName(fallbackName)
	if oldPath == "" {
		oldPath = newPath
	}
	if newPath == "" {
		newPath = oldPath
	}
	if oldPath == "" {
		oldPath = fallback
	}
	if newPath == "" {
		newPath = oldPath
	}
	return oldPath, newPath
}

// parseGitDiffHeader extracts the old/new paths from a "diff --git" line.
func parseGitDiffHeader(line string) (oldPath, newPath string) {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "diff --git "))
	if rest == "" {
		return "", ""
	}
	// Quoted forms: diff --git "a/..." "b/..."
	if strings.HasPrefix(rest, "\"") {
		oldPart, remainder, ok := takeQuoted(rest)
		if !ok {
			return "", ""
		}
		newPart, _, ok := takeQuoted(strings.TrimSpace(remainder))
		if !ok {
			return "", ""
		}
		return cleanPatchPath(strings.TrimPrefix(oldPart, "a/")), cleanPatchPath(strings.TrimPrefix(newPart, "b/"))
	}
	idx := strings.Index(rest, " b/")
	if idx < 0 {
		return "", ""
	}
	oldPart := strings.TrimPrefix(rest[:idx], "a/")
	newPart := strings.TrimPrefix(rest[idx+1:], "b/")
	return cleanPatchPath(oldPart), cleanPatchPath(newPart)
}

// takeQuoted reads one quoted path token from the head of s.
func takeQuoted(s string) (quoted, remainder string, ok bool) {
	if !strings.HasPrefix(s, "\"") {
		return "", s, false
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '"' {
			raw := s[:i+1]
			if unquoted, err := strconv.Unquote(raw); err == nil {
				return unquoted, s[i+1:], true
			}
			return strings.Trim(raw, "\""), s[i+1:], true
		}
	}
	return "", s, false
}

// cleanPatchPath strips diff header decorations (quotes, tab-separated
// timestamps) from a path token.
func cleanPatchPath(raw string) string {
	p := strings.TrimSpace(raw)
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		p = p[:i]
	}
	if strings.HasPrefix(p, "\"") && strings.HasSuffix(p, "\"") {
		if unquoted, err := strconv.Unquote(p); err == nil {
			p = unquoted
		}
	}
	return strings.TrimPrefix(p, "/")
}

// normalizeEntryName cleans a zip entry path into a repo-relative path.
func normalizeEntryName(name string) string {
	p := strings.ReplaceAll(name, "\\", "/")
	p = strings.TrimLeft(p, "/")
	return strings.TrimPrefix(p, "./")
}
