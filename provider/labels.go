package provider

import (
	"strings"

	"github.com/oekit/pkg/stringx"
)

// ParseIssueLabels parses the CSV label filter carried by
// ListIssuesOptions.Labels into individual label names.
//
// The format is the CSV dialect defined by stringx.SplitCSVNonEmpty: items
// are comma-separated, surrounding whitespace is trimmed from each item,
// empty items are dropped, and RFC 4180 quoting is honored when the double
// quote is the item's first character (it must start the item, i.e. appear
// right after a comma or at the start of the string with no leading
// whitespace before it; such a quoted field keeps embedded commas in one
// label and `""` decodes to a literal quote). An empty, whitespace-only, or
// all-empty-items string yields nil (no label filter).
//
// Every adapter parses ListIssuesOptions.Labels through this helper so the
// same option value selects the same labels on every platform (issue #289).
func ParseIssueLabels(raw string) []string {
	return stringx.SplitCSVNonEmpty(raw)
}

// NormalizeIssueLabels renders raw as the canonical comma-joined label CSV
// (ParseIssueLabels followed by strings.Join with ","), or "" when the input
// carries no labels. Backends whose wire field takes a single CSV string
// (Gitee, GitCode, Tencent Code) send this normalized form so trimming,
// empty-item dropping, and quote handling are consistent across platforms.
func NormalizeIssueLabels(raw string) string {
	return strings.Join(ParseIssueLabels(raw), ",")
}
