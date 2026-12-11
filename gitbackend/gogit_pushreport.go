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
// before/local snapshots instead. hasRef resolves the DWIM expansion of
// short names against a ref snapshot (local for gogit, local+remote-tracking
// for native): the report must address refs by the same full names the
// backend reports them under (2026-12-11 audit P1: a short spec like "main"
// produced report rows keyed "main" where every backend row is keyed
// "refs/heads/main" — dedup against the backend rows missed, the atomic
// filler duplicated rows and gogit failed-ref attribution never matched).
func requestedPushRefs(specs []string, hasRef func(string) bool) []pushRefRequest {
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
		dst = pushDstFull(src, dst, hasRef)
		out = append(out, pushRefRequest{src: src, dst: dst})
	}
	return out
}

// pushDstFull resolves a refspec destination to the full ref name the
// backend reports under. refs/* pass through. A short dst follows the git
// DWIM shape the probe pinned (2026-12-11): a no-colon spec expands the
// source itself (refs/tags/<src> wins over refs/heads/<src>, git's DWIM
// order); an explicit src:dst puts dst in the source's namespace —
// refs/tags/<dst> when src resolves to a tag, refs/heads/<dst> otherwise
// (HEAD and SHA literals are commits, so heads). Deletions (:name) target
// branches unless explicitly refs/tags/*.
func pushDstFull(src, dst string, hasRef func(string) bool) string {
	if strings.HasPrefix(dst, "refs/") {
		return dst
	}
	if hasRef == nil {
		hasRef = func(string) bool { return false }
	}
	if src == dst || src == "" {
		// No-colon spec, or a deletion (:name): resolve against the
		// snapshot, tags before heads; unknown short names are branches
		// (git creates refs/heads/<name> for `push origin <name>`).
		for _, cand := range []string{"refs/tags/" + dst, "refs/heads/" + dst} {
			if hasRef(cand) {
				return cand
			}
		}
		return "refs/heads/" + dst
	}
	if hasRef("refs/tags/" + src) {
		// Explicit src:dst where src is a tag: dst follows the tag namespace
		// (git pushes HEAD:v1 to refs/tags/v1 when HEAD is a tag object).
		return "refs/tags/" + dst
	}
	return "refs/heads/" + dst
}

// The reason texts the gogit report shares with the native backend, so the
// two report the same wording for the same outcome.
const (
	// reasonUpToDate is the native backend's own wording for the "="
	// porcelain line.
	reasonUpToDate = "up to date"
	// reasonPushRefused marks a ref that a refused push left untouched:
	// go-git refused the whole push before sending any command.
	reasonPushRefused = "push refused before this ref was applied"
)

// hashString renders a plumbing.Hash, with the zero hash as the empty string.
func hashString(h plumbing.Hash) string {
	if h == plumbing.ZeroHash {
		return ""
	}
	return h.String()
}

// goGitLocalSHA resolves a source ref against the pre-push local snapshot.
// A SHA literal source (probe-pinned 2026-12-11: porcelain's from field shows
// the literal for SHA sources, and neither backend resolved it — success rows
// carried an empty NewSHA) is its own value.
func goGitLocalSHA(src string, local map[string]plumbing.Hash, head plumbing.Hash) string {
	if src == "" {
		return ""
	}
	if isFullSHA(src) {
		return src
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

// isFullSHA reports whether s is a full object name (SHA-1's 40 or SHA-256's
// 64 hex digits) rather than a ref name. Uppercase hex is accepted (git
// normalizes case for object names).
func isFullSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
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
				Reason: reasonUpToDate,
			})
		}
		return report
	}
	if pushErr != nil {
		report.Results = refusedRows(reqs, before, local, head, pushErr)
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
			row.Reason = reasonUpToDate
		default:
			row.Status = PushStatusSucceeded
			row.NewSHA = localSHA
		}
		report.Results = append(report.Results, row)
	}
	return report
}

// refusedRows reports a refused push.
//
// go-git has two failure shapes with different ref semantics, and the report
// must not conflate them (2026-12-11 audit P1: the shared default branch
// told siblings of a server-side refusal "push refused before this ref was
// applied" while the server had actually applied them — go-git surfaces only
// the first failing command status, discarding the siblings' real outcomes):
//
//   - client-side ("non-fast-forward update: <ref>", newReferenceUpdateRequest
//     stage): NO command is sent, so siblings were genuinely not applied —
//     they keep the honest "push refused before this ref was applied".
//   - server-side ("command error on <ref>: <status>", after pushHashes):
//     every command was sent and processed; go-git reports only the first
//     failing status. The failed ref gets its verdict; siblings get
//     Unknown ("result not reported"), never a fabricated failure — they
//     may well have been accepted.
//
// A failure that names no ref (network, authentication, ...) says nothing
// about any single ref: those rows stay Unknown, and the caller keeps the
// historical "no result" shape for an unattributable failure.
func refusedRows(reqs []pushRefRequest, before, local map[string]plumbing.Hash, head plumbing.Hash, pushErr error) []RefPushResult {
	failedRef, reason, serverSide := commandErrorRef(pushErr)
	rows := make([]RefPushResult, 0, len(reqs))
	for _, req := range reqs {
		row := RefPushResult{Ref: req.dst, OldSHA: hashString(before[req.dst])}
		switch {
		case failedRef == "":
			row.Status = PushStatusUnknown
			row.Reason = "status not reported by go-git"
		case req.dst == failedRef:
			row.Status = PushStatusRejected
			if isConflictReason(reason) {
				row.Status = PushStatusConflict
			}
			row.Reason = reason
		case before != nil && hashString(before[req.dst]) != "" && hashString(before[req.dst]) == goGitLocalSHA(req.src, local, head):
			// The remote already held the value: whether the push was
			// refused or not, that ref did not change.
			row.Status = PushStatusUpToDate
			row.NewSHA = goGitLocalSHA(req.src, local, head)
			row.Reason = reasonUpToDate
		case serverSide:
			// Server-side command error: the ref was sent to the server and
			// processed; go-git discards its individual outcome. Honest
			// verdict is Unknown — it may have been accepted.
			row.Status = PushStatusUnknown
			row.Reason = "server processed the command; per-ref result not reported by go-git"
		default:
			// Client-side refusal: go-git sent no command, so this ref was
			// genuinely not applied.
			row.Status = PushStatusRejected
			row.Reason = reasonPushRefused
		}
		rows = append(rows, row)
	}
	return rows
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

// buildGoGitMirrorErrorReport reports a failed mirror push. Mirror pushes
// have no explicit refspecs (the wildcard covers everything), so the regular
// builder has nothing to iterate: the whole report used to be dropped and the
// server-named failed ref lost. Instead, report the ref go-git named as one
// honest row; refs go-git did not name are simply absent rather than given a
// fabricated verdict.
func buildGoGitMirrorErrorReport(before map[string]plumbing.Hash, pushErr error) *PushReport {
	failedRef, reason, _ := commandErrorRef(pushErr)
	if failedRef == "" {
		return nil
	}
	row := RefPushResult{
		Ref:    failedRef,
		OldSHA: hashString(before[failedRef]),
		Status: PushStatusRejected,
		Reason: reason,
	}
	if isConflictReason(reason) {
		row.Status = PushStatusConflict
	}
	return &PushReport{Results: []RefPushResult{row}}
}

// isLeaseCheckError recognizes go-git's RequireRemoteRefs validation failures
// (all of them abort before a single command is sent). The server-side
// command-error shape is excluded first: a hostile or verbose pre-receive
// hook message that merely contains "remote ref ... required to be" must not
// fabricate a "push not attempted" history for a push whose commands WERE
// sent (2026-12-11 audit P2).
func isLeaseCheckError(err error) bool {
	s := err.Error()
	if strings.Contains(s, "command error on ") {
		return false
	}
	return strings.Contains(s, "RequireRemoteRefs") ||
		(strings.Contains(s, "remote ref") && strings.Contains(s, "required to be"))
}

// commandErrorRef extracts the ref and status from go-git's push failure
// reports.
//
// go-git v5.19.4 has two shapes, and BOTH name the ref that could not be
// updated:
//
//   - server-side refusal: "command error on <ref>: <status>"
//     (plumbing/protocol/packp/report_status.go)
//   - client-side fast-forward refusal: "non-fast-forward update: <ref>"
//     (remote.go)
//
// Without that name the caller cannot tell which ref was refused, and the
// whole report degrades to "unknown" for every ref. The third return value
// distinguishes the two shapes: server-side means every command was sent and
// processed (siblings were applied server-side, their outcomes just aren't
// reported), client-side means nothing was sent.
func commandErrorRef(err error) (ref, reason string, serverSide bool) {
	s := err.Error()
	const commandPrefix = "command error on "
	if i := strings.Index(s, commandPrefix); i >= 0 {
		refPart, reasonPart, ok := strings.Cut(s[i+len(commandPrefix):], ": ")
		if !ok {
			return "", "", false
		}
		return strings.TrimSpace(refPart), strings.TrimSpace(reasonPart), true
	}
	const nonFFPrefix = "non-fast-forward update: "
	if i := strings.Index(s, nonFFPrefix); i >= 0 {
		return strings.TrimSpace(s[i+len(nonFFPrefix):]), "non-fast-forward", false
	}
	return "", "", false
}

// isConflictReason classifies a go-git command status as a conflict (the
// remote moved) rather than a policy rejection.
func isConflictReason(reason string) bool {
	return strings.Contains(reason, "non-fast-forward") ||
		strings.Contains(reason, "fetch first") ||
		strings.Contains(reason, "stale")
}
