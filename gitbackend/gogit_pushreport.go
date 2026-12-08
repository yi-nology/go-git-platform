package gitbackend

import (
	"errors"
	"sort"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

// pushRefRequest is one explicit (non-wildcard) source→destination pair.
type pushRefRequest struct {
	src string
	dst string
}

// requestedPushRefs normalizes explicit refspecs into source/destination
// pairs. Wildcards (mirror) are skipped: the mirror report is built from the
// before/local snapshots instead.
func requestedPushRefs(specs []string) []pushRefRequest {
	var out []pushRefRequest
	for _, raw := range specs {
		s := strings.TrimPrefix(raw, "+")
		if strings.Contains(s, "*") {
			continue
		}
		src, dst, ok := strings.Cut(s, ":")
		if !ok {
			src, dst = s, s
		}
		if dst == "" {
			dst = src
		}
		if src == "" && dst == "" {
			continue
		}
		out = append(out, pushRefRequest{src: src, dst: dst})
	}
	return out
}

// hashString renders a plumbing.Hash, with the zero hash as the empty string.
func hashString(h plumbing.Hash) string {
	if h == plumbing.ZeroHash {
		return ""
	}
	return h.String()
}

// goGitLocalSHA resolves a source ref against the pre-push local snapshot.
func goGitLocalSHA(src string, local map[string]plumbing.Hash, head plumbing.Hash) string {
	if src == "" {
		return ""
	}
	for _, candidate := range []string{src, "refs/heads/" + src, "refs/tags/" + src} {
		if h, ok := local[candidate]; ok {
			return h.String()
		}
	}
	if src == "HEAD" {
		return hashString(head)
	}
	return ""
}

// buildGoGitPushReport derives a per-ref report from the pre-push snapshots
// and the error go-git returned. go-git has no push report of its own and
// discards all but the first failing command, so rejected rows are attributed
// from the error text and everything else is explicitly Unknown.
func buildGoGitPushReport(opts PushOptions, reqs []pushRefRequest, before, local map[string]plumbing.Hash, head plumbing.Hash, pushErr error) *PushReport {
	report := &PushReport{}
	if pushErr != nil && len(opts.ForceWithLease) > 0 && isLeaseCheckError(pushErr) {
		report.Results = leaseConflictRows(opts, reqs, before)
		return report
	}
	if errors.Is(pushErr, git.NoErrAlreadyUpToDate) {
		for _, req := range reqs {
			sha := goGitLocalSHA(req.src, local, head)
			old := hashString(before[req.dst])
			if sha == "" {
				sha = old
			}
			report.Results = append(report.Results, RefPushResult{
				Ref:    req.dst,
				OldSHA: old,
				NewSHA: sha,
				Status: PushStatusUpToDate,
			})
		}
		return report
	}
	if pushErr != nil {
		rejectedRef, reason := commandErrorRef(pushErr)
		for _, req := range reqs {
			row := RefPushResult{
				Ref:    req.dst,
				OldSHA: hashString(before[req.dst]),
				Status: PushStatusUnknown,
				Reason: "status not reported by go-git",
			}
			if rejectedRef == req.dst {
				row.Status = PushStatusRejected
				if isConflictReason(reason) {
					row.Status = PushStatusConflict
				}
				row.Reason = reason
			}
			report.Results = append(report.Results, row)
		}
		return report
	}
	if before == nil {
		// The push succeeded, but without a pre-push remote listing the
		// changed refs cannot be distinguished from up-to-date ones.
		for _, req := range reqs {
			report.Results = append(report.Results, RefPushResult{
				Ref:    req.dst,
				Status: PushStatusUnknown,
				Reason: "remote ref snapshot unavailable",
			})
		}
		return report
	}
	for _, req := range reqs {
		old := hashString(before[req.dst])
		localSHA := goGitLocalSHA(req.src, local, head)
		row := RefPushResult{Ref: req.dst, OldSHA: old}
		switch {
		case req.src == "":
			row.Status = PushStatusSucceeded
			row.Reason = "deleted"
		case old != "" && old == localSHA:
			row.Status = PushStatusUpToDate
			row.NewSHA = localSHA
		default:
			row.Status = PushStatusSucceeded
			row.NewSHA = localSHA
		}
		report.Results = append(report.Results, row)
	}
	return report
}

// leaseConflictRows reports a pre-push RequireRemoteRefs failure: go-git
// checks every lease before sending any command, so no ref was updated.
func leaseConflictRows(opts PushOptions, reqs []pushRefRequest, before map[string]plumbing.Hash) []RefPushResult {
	seen := make(map[string]bool, len(reqs))
	var rows []RefPushResult
	for _, req := range reqs {
		seen[req.dst] = true
		row := RefPushResult{Ref: req.dst, OldSHA: hashString(before[req.dst])}
		if _, leased := opts.ForceWithLease[req.dst]; leased {
			row.Status = PushStatusConflict
			row.Reason = "stale info"
		} else {
			row.Status = PushStatusRejected
			row.Reason = "lease check failed; push not attempted"
		}
		rows = append(rows, row)
	}
	// Leases may cover a ref that is not itself pushed (the caller only
	// conditions another ref); report it explicitly, in deterministic order.
	var extra []string
	for ref := range opts.ForceWithLease {
		if !seen[ref] {
			extra = append(extra, ref)
		}
	}
	sort.Strings(extra)
	for _, ref := range extra {
		rows = append(rows, RefPushResult{
			Ref:    ref,
			OldSHA: hashString(before[ref]),
			Status: PushStatusConflict,
			Reason: "stale info",
		})
	}
	return rows
}

// buildGoGitMirrorReport reports every mirror destination from the before and
// local snapshots, sorted by ref name for deterministic output.
func buildGoGitMirrorReport(before, local map[string]plumbing.Hash) *PushReport {
	report := &PushReport{}
	seen := make(map[string]bool, len(local))
	for name, hash := range local {
		if !strings.HasPrefix(name, "refs/") {
			continue
		}
		seen[name] = true
		old, existed := before[name]
		row := RefPushResult{
			Ref:    name,
			OldSHA: hashString(old),
			NewSHA: hash.String(),
			Status: PushStatusSucceeded,
		}
		switch {
		case existed && old == hash:
			row.Status = PushStatusUpToDate
		case !existed:
			row.Reason = "new ref"
		default:
			row.Reason = "updated"
		}
		report.Results = append(report.Results, row)
	}
	for name, hash := range before {
		if !strings.HasPrefix(name, "refs/") || seen[name] {
			continue
		}
		report.Results = append(report.Results, RefPushResult{
			Ref:    name,
			OldSHA: hash.String(),
			Status: PushStatusSucceeded,
			Reason: "deleted",
		})
	}
	sort.Slice(report.Results, func(i, j int) bool {
		return report.Results[i].Ref < report.Results[j].Ref
	})
	return report
}

// isLeaseCheckError recognizes go-git's RequireRemoteRefs validation failures
// (all of them abort before a single command is sent).
func isLeaseCheckError(err error) bool {
	s := err.Error()
	return strings.Contains(s, "RequireRemoteRefs") ||
		(strings.Contains(s, "remote ref") && strings.Contains(s, "required to be"))
}

// commandErrorRef extracts the ref and status from go-git's
// "command error on <ref>: <status>" report string.
func commandErrorRef(err error) (string, string) {
	const prefix = "command error on "
	s := err.Error()
	i := strings.Index(s, prefix)
	if i < 0 {
		return "", ""
	}
	ref, reason, ok := strings.Cut(s[i+len(prefix):], ": ")
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(ref), strings.TrimSpace(reason)
}

// isConflictReason classifies a go-git command status as a conflict (the
// remote moved) rather than a policy rejection.
func isConflictReason(reason string) bool {
	return strings.Contains(reason, "non-fast-forward") ||
		strings.Contains(reason, "fetch first") ||
		strings.Contains(reason, "stale")
}
