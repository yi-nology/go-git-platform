package gitbackend

import (
	"context"
	"testing"
)

// This file pins the cross-backend consistency of the structured push
// report.
//
// The native backend reads the report out of `git push --porcelain`, the
// gogit backend reconstructs it from the before/after ref snapshots — both
// must answer the same question the same way. issue #195's acceptance asks
// for exactly this: "tests pin native vs gogit consistency for success,
// up-to-date, rejected and lease-conflict cases".

// pushReportBackend is the slice of the backend contract this test needs.
type pushReportBackend interface {
	Push(ctx context.Context, opts PushOptions) (*PushResult, error)
}

// pushReportFixture builds a bare origin with main and b, and a clone that
// holds both locally. advance=false leaves the clone's main identical to the
// remote's (an up-to-date push); advance=true adds one local commit (a
// fast-forward).
func pushReportFixture(t *testing.T, advance bool) (origin, clone string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	gitOutput(t, seed, "checkout", "-b", "b")
	commitFile(t, seed, "b.txt", "v1", "b v1")
	gitOutput(t, seed, "push", "-q", "origin", "b")
	gitOutput(t, seed, "checkout", "main")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)
	// b must exist locally too: the refspec "refs/heads/b:refs/heads/b"
	// needs a local source ref.
	gitOutput(t, clone, "checkout", "-b", "b", "origin/b")
	gitOutput(t, clone, "checkout", "main")
	if advance {
		commitFile(t, clone, "main.txt", "v2", "main v2")
	}
	return origin, clone
}

// advanceRemote moves the remote's main forward, so the clone's main is no
// longer a descendant of it (a non-fast-forward) and a lease taken before
// the move goes stale.
func advanceRemote(t *testing.T, origin string) {
	t.Helper()
	adv := t.TempDir()
	cloneRepo(t, origin, adv)
	commitFile(t, adv, "adv.txt", "adv", "advance origin")
	gitOutput(t, adv, "push", "-q", "origin", "main")
}

// pushReportScenario is one observable push situation.
type pushReportScenario struct {
	name string
	// specs are the requested refspecs.
	specs []string
	// advance adds one local commit on main (a fast-forward).
	advance bool
	// advanceRemote moves the remote's main forward before the push.
	advanceRemote bool
	// lease builds the ForceWithLease expectation (full ref -> SHA).
	lease func(t *testing.T, origin string) map[string]string
	// wantErr says whether the push must fail.
	wantErr bool
	// want is the expected per-ref status.
	want map[string]PushStatus
}

// pushReportScenarios are the situations issue #195 names.
func pushReportScenarios() []pushReportScenario {
	mainSpec := "refs/heads/main:refs/heads/main"
	bSpec := "refs/heads/b:refs/heads/b"
	return []pushReportScenario{
		{
			name:    "success:快进 + 新建 + 已是最新",
			specs:   []string{mainSpec, bSpec},
			advance: true,
			want: map[string]PushStatus{
				"refs/heads/main": PushStatusSucceeded,
				"refs/heads/b":    PushStatusUpToDate,
			},
		},
		{
			name:  "up-to-date:远端已是本地值",
			specs: []string{mainSpec, bSpec},
			want: map[string]PushStatus{
				"refs/heads/main": PushStatusUpToDate,
				"refs/heads/b":    PushStatusUpToDate,
			},
		},
		{
			name:          "rejected:非快进被拒 + 另一个 ref 已是最新",
			specs:         []string{mainSpec, bSpec},
			advanceRemote: true,
			wantErr:       true,
			want: map[string]PushStatus{
				"refs/heads/main": PushStatusConflict,
				"refs/heads/b":    PushStatusUpToDate,
			},
		},
		{
			name:          "lease-conflict:期望值失配",
			specs:         []string{mainSpec},
			advanceRemote: true,
			lease: func(t *testing.T, origin string) map[string]string {
				// The expectation was taken before the remote moved.
				return map[string]string{"refs/heads/main": gitOutput(t, origin, "rev-parse", "refs/heads/main~1")}
			},
			wantErr: true,
			want: map[string]PushStatus{
				"refs/heads/main": PushStatusConflict,
			},
		},
	}
}

// runPushReportScenario runs one scenario against one backend and returns
// the per-ref status map.
func runPushReportScenario(t *testing.T, backend pushReportBackend, sc pushReportScenario) map[string]PushStatus {
	t.Helper()
	origin, clone := pushReportFixture(t, sc.advance)
	if sc.advanceRemote {
		advanceRemote(t, origin)
	}
	var lease map[string]string
	if sc.lease != nil {
		lease = sc.lease(t, origin)
	}
	res, err := backend.Push(context.Background(), PushOptions{
		RepoPath:       clone,
		Remote:         "origin",
		RefSpecs:       sc.specs,
		ForceWithLease: lease,
	})
	if sc.wantErr {
		if err == nil {
			t.Fatalf("[%s] expected the push to fail, got success", sc.name)
		}
	} else if err != nil {
		t.Fatalf("[%s] push failed: %v", sc.name, err)
	}
	if res == nil || res.Report == nil {
		t.Fatalf("[%s] PushResult.Report = nil, want a structured report", sc.name)
	}
	rows := make(map[string]PushStatus, len(res.Report.Results))
	for _, row := range res.Report.Results {
		if row.Status == PushStatusUnknown {
			t.Errorf("[%s] ref %q has an unknown status — a requested ref must never be left undetermined", sc.name, row.Ref)
		}
		// A successful update carries no explanation of its own (git's
		// porcelain line for it is just the SHA range), but every other
		// outcome must say why it happened.
		if row.Status != PushStatusSucceeded && row.Reason == "" {
			t.Errorf("[%s] ref %q has status %q but no reason", sc.name, row.Ref, row.Status)
		}
		if row.Status == PushStatusUpToDate && row.Reason != "up to date" {
			t.Errorf("[%s] ref %q reason = %q, want %q — both backends must word it the same",
				sc.name, row.Ref, row.Reason, "up to date")
		}
		rows[row.Ref] = row.Status
	}
	for ref, want := range sc.want {
		got, ok := rows[ref]
		if !ok {
			t.Errorf("[%s] the report has no row for %q: %+v", sc.name, ref, res.Report.Results)
			continue
		}
		if got != want {
			t.Errorf("[%s] ref %q status = %q, want %q", sc.name, ref, got, want)
		}
	}
	if len(rows) != len(sc.want) {
		t.Errorf("[%s] the report has %d rows (%v), want %d", sc.name, len(rows), rows, len(sc.want))
	}
	return rows
}

// TestPushReport_CrossBackendConsistency pins that both backends report the
// same per-ref outcome for the same situation.
func TestPushReport_CrossBackendConsistency(t *testing.T) {
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	for _, sc := range pushReportScenarios() {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			nativeRows := runPushReportScenario(t, native, sc)
			gogitRows := runPushReportScenario(t, gogit, sc)
			for ref, want := range nativeRows {
				got, ok := gogitRows[ref]
				if !ok {
					t.Errorf("gogit has no row for %q (native: %q)", ref, want)
					continue
				}
				if got != want {
					t.Errorf("ref %q: native = %q, gogit = %q — the two backends must agree", ref, want, got)
				}
			}
			for ref := range gogitRows {
				if _, ok := nativeRows[ref]; !ok {
					t.Errorf("gogit has an extra row for %q (native: %v)", ref, nativeRows)
				}
			}
		})
	}
}

// TestPushReport_PartialApplicationDivergence pins the one place where the
// two backends genuinely differ, so the difference is a documented fact
// rather than a surprise:
//
//   - native sends every ref command and lets the remote accept the ones it
//     can, so a pushable sibling really advances;
//   - gogit refuses the whole push client-side (go-git checks the
//     fast-forward condition before sending any command), so the sibling
//     stays where it was.
//
// The reports describe their own backend truthfully; the remote is checked
// to prove which of the two really happened.
func TestPushReport_PartialApplicationDivergence(t *testing.T) {
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	specs := []string{"refs/heads/main:refs/heads/main", "refs/heads/b:refs/heads/b"}

	// native: main is a non-fast-forward, b is a plain fast-forward.
	origin, clone := pushReportFixture(t, false)
	advanceRemote(t, origin)
	gitOutput(t, clone, "checkout", "b")
	commitFile(t, clone, "b.txt", "v2", "b v2")
	gitOutput(t, clone, "checkout", "main")
	nativeRes, err := native.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin", RefSpecs: specs,
	})
	if err == nil {
		t.Fatal("native: the non-fast-forward ref must fail the push")
	}
	if nativeRes == nil || nativeRes.Report == nil {
		t.Fatal("native: the refused push must still carry a report")
	}
	nativeRows := map[string]PushStatus{}
	for _, row := range nativeRes.Report.Results {
		nativeRows[row.Ref] = row.Status
	}
	if nativeRows["refs/heads/main"] != PushStatusConflict {
		t.Errorf("native: main = %q, want %q", nativeRows["refs/heads/main"], PushStatusConflict)
	}
	if nativeRows["refs/heads/b"] != PushStatusSucceeded {
		t.Errorf("native: b = %q, want %q (the remote accepted the fast-forward)",
			nativeRows["refs/heads/b"], PushStatusSucceeded)
	}
	if got, want := gitOutput(t, origin, "rev-parse", "refs/heads/b"),
		gitOutput(t, clone, "rev-parse", "refs/heads/b"); got != want {
		t.Errorf("native: origin b = %s, want %s (the push was applied partially)", got, want)
	}

	// gogit: same setup, but nothing moves.
	origin2, clone2 := pushReportFixture(t, false)
	advanceRemote(t, origin2)
	gitOutput(t, clone2, "checkout", "b")
	commitFile(t, clone2, "b.txt", "v2", "b v2")
	gitOutput(t, clone2, "checkout", "main")
	gogitRes, err := gogit.Push(context.Background(), PushOptions{
		RepoPath: clone2, Remote: "origin", RefSpecs: specs,
	})
	if err == nil {
		t.Fatal("gogit: the non-fast-forward ref must fail the push")
	}
	if gogitRes == nil || gogitRes.Report == nil {
		t.Fatal("gogit: the refused push must still carry a report")
	}
	gogitRows := map[string]PushStatus{}
	for _, row := range gogitRes.Report.Results {
		gogitRows[row.Ref] = row.Status
	}
	if gogitRows["refs/heads/main"] != PushStatusConflict {
		t.Errorf("gogit: main = %q, want %q", gogitRows["refs/heads/main"], PushStatusConflict)
	}
	if gogitRows["refs/heads/b"] != PushStatusRejected {
		t.Errorf("gogit: b = %q, want %q (go-git refused the whole push)",
			gogitRows["refs/heads/b"], PushStatusRejected)
	}
	if got, want := gitOutput(t, origin2, "rev-parse", "refs/heads/b"),
		gitOutput(t, origin2, "rev-parse", "refs/heads/b"); got != want {
		t.Errorf("gogit: origin b = %s, want %s", got, want)
	}
	if got, local := gitOutput(t, origin2, "rev-parse", "refs/heads/b"),
		gitOutput(t, clone2, "rev-parse", "refs/heads/b"); got == local {
		t.Error("gogit: origin b must not have moved — the whole push was refused")
	}
}
