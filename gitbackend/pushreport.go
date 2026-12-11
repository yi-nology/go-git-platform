package gitbackend

import (
	"context"
	"strings"
)

// PushStatus is the outcome of one ref inside a push operation.
type PushStatus string

const (
	// PushStatusSucceeded means the remote accepted the update: the ref was
	// created, updated, force-updated or deleted.
	PushStatusSucceeded PushStatus = "succeeded"
	// PushStatusUpToDate means the remote already held the requested value.
	PushStatusUpToDate PushStatus = "up-to-date"
	// PushStatusRejected means the remote refused the update (policy, hook,
	// protected ref, or an atomic group that failed after another ref was
	// rejected).
	PushStatusRejected PushStatus = "rejected"
	// PushStatusConflict means the remote ref moved since the local view
	// (fetch first / stale lease information).
	PushStatusConflict PushStatus = "conflict"
	// PushStatusUnknown means the backend could not determine the outcome.
	PushStatusUnknown PushStatus = "unknown"
)

// RefPushResult is one ref's outcome inside a PushReport.
type RefPushResult struct {
	// Ref is the full destination ref name (refs/heads/..., refs/tags/...).
	Ref string
	// OldSHA is the remote value before the push when known. It is
	// best-effort: the remote-tracking ref snapshot on the native backend or
	// the pre-push remote listing on the gogit backend. Empty for new refs
	// or when the old value is unknown.
	OldSHA string
	// NewSHA is the value the ref holds after a successful push (or would
	// hold in a DryRun report). Empty for rejected/deleted/unknown refs.
	NewSHA string
	// Status is the per-ref outcome.
	Status PushStatus
	// Reason is the remote's short explanation when available (for example
	// "non-fast-forward", "stale info", "atomic push failed").
	Reason string
}

// PushReport is the structured per-ref outcome of a push operation. It is
// additive to PushResult: PushedRefs/Errors keep their historical shape for
// callers that only need the aggregate view.
type PushReport struct {
	// DryRun is true when the report describes a --dry-run preview: the
	// statuses are what would happen, and no remote ref was changed.
	DryRun bool
	// Atomic is true when the push requested all-or-nothing semantics.
	Atomic bool
	// Results holds one row per destination ref the push reported, in the
	// order the backend emitted them. Refs the backend could not classify
	// carry PushStatusUnknown rather than a fabricated success.
	Results []RefPushResult
}

// shortRefName is the short form used by PushResult.PushedRefs.
func shortRefName(ref string) string {
	ref = strings.TrimPrefix(ref, "refs/heads/")
	return strings.TrimPrefix(ref, "refs/tags/")
}

// pushPorcelainLine is one parsed `git push --porcelain` report line:
//
//	<flag>\t<src>:<dst>\t<summary>
//
// flag is one of ' ' (fast-forward), '+' (forced), '-' (deleted), '*'
// (new), '=' (up-to-date), '!' (rejected).
type pushPorcelainLine struct {
	flag   byte
	src    string
	dst    string
	reason string
}

// parsePushPorcelain parses the machine-readable push report. It returns nil
// when the output carries no porcelain rows (for example a failure before
// git emitted the report), so callers can fall back to the historical
// human-format parsers.
func parsePushPorcelain(output string) []pushPorcelainLine {
	var out []pushPorcelainLine
	for _, line := range strings.Split(output, "\n") {
		if !strings.ContainsRune(line, '\t') {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || len(fields[0]) != 1 {
			continue
		}
		flag := fields[0][0]
		switch flag {
		case ' ', '+', '-', '*', '=', '!':
		default:
			continue
		}
		src, dst, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		out = append(out, pushPorcelainLine{
			flag:   flag,
			src:    src,
			dst:    dst,
			reason: porcelainReason(fields[2]),
		})
	}
	return out
}

// porcelainReason extracts the human explanation from a porcelain summary:
// "[rejected] (stale info)" -> "stale info", "[new branch]" -> "new branch".
func porcelainReason(summary string) string {
	if i := strings.LastIndex(summary, " ("); i >= 0 && strings.HasSuffix(summary, ")") {
		return strings.TrimSuffix(summary[i+2:], ")")
	}
	if strings.HasPrefix(summary, "[") {
		if j := strings.IndexByte(summary, ']'); j > 0 {
			return summary[1:j]
		}
	}
	return ""
}

// statusFromPorcelain maps a porcelain flag and its reason onto PushStatus.
// "fetch first" and "stale info" are conflicts (the remote moved); other
// exclamation lines are rejections (policy/hook/atomic group failure).
func statusFromPorcelain(flag byte, reason string) PushStatus {
	switch flag {
	case '=':
		return PushStatusUpToDate
	case '!':
		switch {
		case strings.Contains(reason, "stale info"),
			strings.Contains(reason, "fetch first"),
			strings.Contains(reason, "non-fast-forward"):
			return PushStatusConflict
		default:
			return PushStatusRejected
		}
	case ' ', '+', '-', '*':
		return PushStatusSucceeded
	default:
		return PushStatusUnknown
	}
}

// resolveLocalSHA looks up a source ref in the pre-push ref snapshot. src may
// be a full ref, a short branch/tag name, or HEAD. A full SHA literal is its
// own value (probe-pinned 2026-12-11: porcelain's from field carries the
// literal for SHA sources — `git push origin <sha>:refs/heads/x` reported
// `<sha>:refs/heads/x` — and an unresolvable src left success rows with an
// empty NewSHA).
func resolveLocalSHA(src string, refs map[string]string) string {
	if src == "" || refs == nil {
		return ""
	}
	if isFullSHA(src) {
		return src
	}
	for _, candidate := range []string{src, "refs/heads/" + src, "refs/tags/" + src} {
		if sha, ok := refs[candidate]; ok {
			return sha
		}
	}
	return ""
}

// oldSHAFor returns the best-known pre-push remote value for dst: the
// remote-tracking ref for branches. Lease expectations are intentionally not
// used: on a conflict they describe what the caller believed, not the actual
// remote value.
func oldSHAFor(remote, dst string, refs map[string]string) string {
	short, ok := strings.CutPrefix(dst, "refs/heads/")
	if !ok || refs == nil {
		return ""
	}
	return refs["refs/remotes/"+remote+"/"+short]
}

// buildNativePushReport turns porcelain rows into a PushReport plus the
// historical PushedRefs/Errors views. failed tells the builder the push
// exited non-zero: under Atomic that makes the verdict for every requested
// ref the server omitted explicit (the whole group was rejected).
func buildNativePushReport(opts PushOptions, remote string, lines []pushPorcelainLine, refs map[string]string, failed bool) (*PushReport, []string, []string) {
	report := &PushReport{DryRun: opts.DryRun, Atomic: opts.Atomic}
	pushed := make([]string, 0, len(lines))
	perRefErrors := make([]string, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		status := statusFromPorcelain(line.flag, line.reason)
		row := RefPushResult{
			Ref:    line.dst,
			Status: status,
			Reason: line.reason,
			OldSHA: oldSHAFor(remote, line.dst, refs),
		}
		switch status {
		case PushStatusSucceeded:
			if line.flag != '-' {
				row.NewSHA = resolveLocalSHA(line.src, refs)
			}
			pushed = append(pushed, shortRefName(line.dst))
		case PushStatusUpToDate:
			row.NewSHA = resolveLocalSHA(line.src, refs)
			// The remote equals the local value; the remote-tracking ref may
			// lag behind (push does not always update it), so prefer the
			// local SHA for both ends.
			row.OldSHA = row.NewSHA
		case PushStatusRejected, PushStatusConflict:
			perRefErrors = append(perRefErrors, rejectionLine(line.dst, line.reason))
		}
		seen[line.dst] = true
		report.Results = append(report.Results, row)
	}
	if failed && opts.Atomic {
		// Some receive-pack implementations report only the ref whose
		// rejection tripped the atomic group. The missing refs were still
		// not updated by this push — under all-or-nothing semantics the
		// whole group was rejected server-side — so give each one the
		// conservative honest verdict. The old remote-tracking based
		// up-to-date refinement is gone (2026-12-11 audit): the snapshot
		// can be stale under a concurrent writer, and "remote already held
		// this value" asserted from a stale mirror is exactly the kind of
		// fabricated history the report contract forbids.
		for _, req := range requestedPushRefs(opts.RefSpecs, func(name string) bool {
			_, ok := refs[name]
			return ok
		}) {
			if seen[req.dst] {
				continue
			}
			row := RefPushResult{
				Ref:    req.dst,
				OldSHA: oldSHAFor(remote, req.dst, refs),
				Status: PushStatusRejected,
				Reason: "atomic push failed",
			}
			perRefErrors = append(perRefErrors, rejectionLine(req.dst, row.Reason))
			report.Results = append(report.Results, row)
			seen[req.dst] = true
		}
	}
	return report, pushed, perRefErrors
}

// rejectionLine renders the historical PushResult.Errors entry for one ref.
func rejectionLine(ref, reason string) string {
	line := "! " + shortRefName(ref)
	if reason != "" {
		line += " (" + reason + ")"
	}
	return line
}

// refSHA1s snapshots the repository's local and remote-tracking refs before a
// push. It is best-effort: a failed command yields a nil map, and the report
// then leaves old/new SHAs empty rather than fabricating them.
func (b *NativeGitBackend) refSHA1s(ctx context.Context, repoPath string) map[string]string {
	stdout, _, err := b.runGit(ctx, repoPath, []string{"for-each-ref", "--format=%(objectname) %(refname)"}, AuthConfig{})
	if err != nil {
		return nil
	}
	refs := make(map[string]string)
	for _, line := range strings.Split(stdout, "\n") {
		sha, name, ok := strings.Cut(line, " ")
		if ok && sha != "" && name != "" {
			refs[name] = sha
		}
	}
	// for-each-ref does not list HEAD; resolve it for HEAD:<dst> refspecs.
	if head, _, herr := b.runGit(ctx, repoPath, []string{"rev-parse", "--verify", "HEAD"}, AuthConfig{}); herr == nil {
		if sha := strings.TrimSpace(head); sha != "" {
			refs["HEAD"] = sha
		}
	}
	return refs
}
