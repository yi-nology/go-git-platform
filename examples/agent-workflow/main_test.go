package main

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

func TestRunGreenMergeAllowed(t *testing.T) {
	p := newFakePlatform()
	res, err := run(context.Background(), p, Config{Owner: "o", Repo: "r", AllowMerge: true})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Verdict != "green" || !res.Commented || !res.Merged {
		t.Fatalf("result = %+v", res)
	}
	if len(p.comments) != 1 || !strings.Contains(p.comments[0], "green") {
		t.Fatalf("comments = %v", p.comments)
	}
}

func TestRunReadOnlyWithholdsWrites(t *testing.T) {
	p := newFakePlatform()
	res, err := run(context.Background(), p, Config{Owner: "o", Repo: "r", ReadOnly: true, AllowMerge: true})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Verdict != "green" || res.Commented || res.Merged {
		t.Fatalf("read-only result = %+v", res)
	}
	if len(p.comments) != 0 || p.merged {
		t.Fatalf("read-only wrote: comments=%v merged=%v", p.comments, p.merged)
	}
}

func TestRunGreenWithoutMergeOptIn(t *testing.T) {
	p := newFakePlatform()
	res, err := run(context.Background(), p, Config{Owner: "o", Repo: "r"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Verdict != "green" || !res.Commented || res.Merged {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunRedCommentsAndHolds(t *testing.T) {
	p := newFakePlatform()
	p.statuses = []model.CommitStatus{{State: model.CommitStatusFailure, Context: "ci/build"}}
	res, err := run(context.Background(), p, Config{Owner: "o", Repo: "r", AllowMerge: true})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Verdict != "red" || !res.Commented || res.Merged {
		t.Fatalf("red result = %+v", res)
	}
	if !strings.Contains(p.comments[0], "red") {
		t.Fatalf("comment = %q", p.comments[0])
	}
}

func TestRunPendingWaits(t *testing.T) {
	p := newFakePlatform()
	p.statuses = []model.CommitStatus{{State: model.CommitStatusPending, Context: "ci/test"}}
	res, err := run(context.Background(), p, Config{Owner: "o", Repo: "r", AllowMerge: true})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Verdict != "pending" || res.Commented || res.Merged {
		t.Fatalf("pending result = %+v", res)
	}
}
