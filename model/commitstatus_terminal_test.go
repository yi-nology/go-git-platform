package model

import "testing"

func TestCommitStatusState_Terminal(t *testing.T) {
	cases := []struct {
		state CommitStatusState
		want  bool
	}{
		{CommitStatusSuccess, true},
		{CommitStatusFailure, true},
		{CommitStatusError, true},
		{CommitStatusCanceled, true},
		{CommitStatusPending, false},
		{CommitStatusRunning, false},
		{CommitStatusState(""), false},
		{CommitStatusState("unknown-verb"), false},
	}
	for _, tc := range cases {
		if got := tc.state.Terminal(); got != tc.want {
			t.Errorf("CommitStatusState(%q).Terminal() = %v, want %v", tc.state, got, tc.want)
		}
	}
}
