package contracttest

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// commitStatusDriftHelperEnv switches the drift self-test into helper mode:
// the subprocess runs the commit-status suite against harnesses whose
// capability declaration and Harness.CommitStatus config disagree, and the
// parent asserts the failures are clean t.Errorf reports, not panics.
const commitStatusDriftHelperEnv = "CONTRACTTEST_COMMITSTATUS_DRIFT_HELPER"

// capabilityOnlyProvider answers the capability probe the suite performs
// before the drift switch. It is never expected to serve a manager call:
// both drift branches must return before the suite body runs (issue #286).
type capabilityOnlyProvider struct {
	provider.Provider
	caps provider.CapabilitySet
}

func (p capabilityOnlyProvider) Capabilities() provider.CapabilitySet { return p.caps }

// TestCommitStatusSuite_DriftReportsWithoutPanic pins issue #286: when a
// harness's CommitStatus config and the provider's declared capability
// disagree in either direction, the suite must report the drift with
// t.Errorf and return — previously it kept running and dereferenced a nil
// Harness.CommitStatus in testCommitStatusRead, panicking the test binary.
//
// The suite is driven in a subprocess because the drift branches call
// t.Errorf on the *testing.T they are handed (which fails that test by
// design), and a failed subtest marks its parent failed as well.
func TestCommitStatusSuite_DriftReportsWithoutPanic(t *testing.T) {
	if os.Getenv(commitStatusDriftHelperEnv) == "1" {
		testCommitStatusSuite(t, Harness{
			Name: "drift-nil-config",
			NewProvider: func(*testing.T, provider.Config) provider.Provider {
				return capabilityOnlyProvider{caps: provider.CapabilitySet{CommitStatuses: true}}
			},
		})
		testCommitStatusSuite(t, Harness{
			Name:         "drift-config-without-capability",
			NewProvider:  func(*testing.T, provider.Config) provider.Provider { return capabilityOnlyProvider{} },
			CommitStatus: &CommitStatusHarnessConfig{ListResponse: `[{"state":"success"}]`},
		})
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCommitStatusSuite_DriftReportsWithoutPanic$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), commitStatusDriftHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("drift helper exited 0; the suite must fail on both drift branches:\n%s", out)
	}
	output := string(out)
	if strings.Contains(output, "panic:") || strings.Contains(output, "nil pointer dereference") {
		t.Fatalf("drift branch panicked instead of reporting the drift with t.Errorf:\n%s", output)
	}
	for _, want := range []string{
		"drift-nil-config declares Capabilities().CommitStatuses but its Harness provides no CommitStatus config",
		"drift-config-without-capability Harness provides a CommitStatus config but the platform does not declare Capabilities().CommitStatuses",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("drift helper output missing %q:\n%s", want, output)
		}
	}
	for _, leaked := range []string{
		"does not implement CommitStatusManager",
		"CreateCommitStatus:",
		"ListCommitStatuses:",
	} {
		if strings.Contains(output, leaked) {
			t.Errorf("drift branch kept running after t.Errorf (output contains %q):\n%s", leaked, output)
		}
	}
}
