package provider

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yi-nology/go-git-platform/model"
)

// CountDiffLines counts additions and deletions in a unified diff string.
//
// Counting is hunk-aware: within a hunk every line starting with '+'/'-' is
// content, so an added line whose own text starts with "++" (rendered
// "+++...") or a removed line starting with "--" (rendered "---...") is
// counted correctly. Header lines (--- a/x, +++ b/x, diff --git) are outside
// hunks and never counted. Malformed hunk headers end the hunk; such diffs
// are not valid unified diffs anyway.
func CountDiffLines(diff string) (additions, deletions int) {
	oldLeft, newLeft := 0, 0
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		if !inHunk {
			if oldCount, newCount, ok := parseHunkHeader(line); ok {
				inHunk, oldLeft, newLeft = true, oldCount, newCount
			}
			continue
		}
		if line == "" {
			inHunk = false // hunk ended (trailing newline)
			continue
		}
		if strings.HasPrefix(line, "\\ No newline") {
			continue // "\ No newline at end of file" marker
		}
		switch line[0] {
		case ' ':
			oldLeft--
			newLeft--
		case '+':
			additions++
			newLeft--
		case '-':
			deletions++
			oldLeft--
		case '@':
			// Next hunk header in the same file.
			oldCount, newCount, ok := parseHunkHeader(line)
			if !ok {
				inHunk = false
				continue
			}
			oldLeft, newLeft = oldCount, newCount
		default:
			inHunk = false // diff --git / next file header
			continue
		}
		if oldLeft <= 0 && newLeft <= 0 {
			inHunk = false
		}
	}
	return additions, deletions
}

// parseHunkHeader parses "@@ -oldStart[,oldCount] +newStart[,newCount] @@" and
// returns the two line counts (an omitted count means 1).
func parseHunkHeader(line string) (oldCount, newCount int, ok bool) {
	if !strings.HasPrefix(line, "@@") {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(line, "@@")
	if i := strings.Index(rest, "@@"); i >= 0 {
		rest = rest[:i]
	}
	fields := strings.Fields(rest)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "-") || !strings.HasPrefix(fields[1], "+") {
		return 0, 0, false
	}
	parse := func(field string) (int, bool) {
		body := field[1:] // strip the -/+
		parts := strings.SplitN(body, ",", 2)
		if _, err := strconv.Atoi(parts[0]); err != nil {
			return 0, false
		}
		count := 1
		if len(parts) == 2 {
			n, err := strconv.Atoi(parts[1])
			if err != nil {
				return 0, false
			}
			count = n
		}
		return count, true
	}
	oldCount, okOld := parse(fields[0])
	newCount, okNew := parse(fields[1])
	return oldCount, newCount, okOld && okNew
}

// BuildRawDiff constructs a raw diff string from a list of ChangedFiles.
func BuildRawDiff(files []*model.ChangedFile) string {
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", f.OldPath, f.NewPath)
		if f.IsNew {
			b.WriteString("new file mode 100644\n")
		}
		if f.IsDeleted {
			b.WriteString("deleted file mode 100644\n")
		}
		if f.IsRenamed {
			fmt.Fprintf(&b, "rename from %s\nrename to %s\n", f.OldPath, f.NewPath)
		}
		if !f.IsNew {
			fmt.Fprintf(&b, "--- a/%s\n", f.OldPath)
		}
		if !f.IsDeleted {
			fmt.Fprintf(&b, "+++ b/%s\n", f.NewPath)
		}
		b.WriteString(f.Diff)
		b.WriteString("\n")
	}
	return b.String()
}

// SumDiffStats returns total additions and deletions from a list of ChangedFiles.
func SumDiffStats(files []*model.ChangedFile) (additions, deletions int) {
	for _, f := range files {
		additions += f.Additions
		deletions += f.Deletions
	}
	return
}
