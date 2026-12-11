package gitbackend

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// 2026-12-11 对抗审计（v1.9–v1.13 新面深挖轮）的钉子：短 refspec 的 DWIM
// 展开、server/client 侧推送失败分流、原子补行的保守裁决、SHA 字面量来源、
// mirror 失败报告。每个用例对应一条已修复的审计单。

func mustHasRef(local map[string]plumbing.Hash) func(string) bool {
	return func(name string) bool {
		_, ok := local[name]
		return ok
	}
}

func TestRequestedPushRefsDWIM(t *testing.T) {
	local := map[string]plumbing.Hash{
		"refs/heads/main":   {1},
		"refs/tags/v1":      {2},
		"refs/heads/peer":   {3},
		"refs/tags/onlytag": {4},
	}
	cases := []struct {
		name string
		spec string
		want string // full dst
	}{
		{"短名分支", "main", "refs/heads/main"},
		{"短名标签（仅 tag 存在）", "onlytag", "refs/tags/onlytag"},
		{"显式 HEAD:短dst（源是提交 ⇒ heads）", "HEAD:feature", "refs/heads/feature"},
		{"全名直通", "refs/heads/x", "refs/heads/x"},
		{"删除 refspec 短名", ":gone", "refs/heads/gone"},
		{"强制前缀短名", "+main", "refs/heads/main"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := requestedPushRefs([]string{c.spec}, mustHasRef(local))
			if len(got) != 1 {
				t.Fatalf("requestedPushRefs(%q) produced %d reqs, want 1", c.spec, len(got))
			}
			if got[0].dst != c.want {
				t.Fatalf("dst = %q, want %q", got[0].dst, c.want)
			}
		})
	}
}

// TestRefusedRowsServerSideSiblingsUnknown 锁定 server 侧 command error 的
// 兄弟 ref 诚实裁决：go-git 已发送全部命令、服务端逐条处理完毕（go-git 只
// 透出第一条失败状态），兄弟 ref 可能已被接受 ⇒ Unknown，绝不伪造「未应用」。
// 对照组：client 侧 non-FF 拒绝未发送任何命令，兄弟保持「未应用」。
func TestRefusedRowsServerSideSiblingsUnknown(t *testing.T) {
	local := map[string]plumbing.Hash{
		"refs/heads/a": {0xaa},
		"refs/heads/b": {0xbb},
	}
	before := map[string]plumbing.Hash{
		"refs/heads/a": {0x01},
		"refs/heads/b": {0x02},
	}
	reqs := []pushRefRequest{
		{src: "a", dst: "refs/heads/a"},
		{src: "b", dst: "refs/heads/b"},
	}

	t.Run("server侧兄弟ref为unknown", func(t *testing.T) {
		err := errors.New("command error on refs/heads/a: pre-receive hook declined")
		report := buildGoGitPushReport(PushOptions{Force: true}, reqs, before, local, plumbing.ZeroHash, err)
		if len(report.Results) != 2 {
			t.Fatalf("got %d rows, want 2", len(report.Results))
		}
		a := report.Results[0]
		if a.Ref != "refs/heads/a" || a.Status != PushStatusRejected || a.Reason != "pre-receive hook declined" {
			t.Fatalf("failed ref row = %+v", a)
		}
		b := report.Results[1]
		if b.Status != PushStatusUnknown {
			t.Fatalf("sibling status = %s (%s), want unknown — server applied it", b.Status, b.Reason)
		}
	})

	t.Run("client侧兄弟ref保持未应用", func(t *testing.T) {
		err := errors.New("non-fast-forward update: refs/heads/a")
		report := buildGoGitPushReport(PushOptions{}, reqs, before, local, plumbing.ZeroHash, err)
		b := report.Results[1]
		if b.Status != PushStatusRejected || b.Reason != reasonPushRefused {
			t.Fatalf("client-side sibling = %+v, want rejected/%q", b, reasonPushRefused)
		}
	})
}

// TestIsLeaseCheckErrorExcludesCommandError 锁定 lease 判据先排除 server 侧
// 形态：恶意的 pre-receive 拒绝消息即使同时含 "remote ref" 与 "required to
// be"，也不得把已发送命令的推送伪报成「发送前失败」。
func TestIsLeaseCheckErrorExcludesCommandError(t *testing.T) {
	if isLeaseCheckError(errors.New("command error on refs/heads/a: remote ref update required to be fast-forward")) {
		t.Fatal("server-side command error must never classify as a lease check")
	}
	if !isLeaseCheckError(errors.New("remote ref refs/heads/a required to be 111111 but is 222222")) {
		t.Fatal("go-git's own lease text must classify as a lease check")
	}
}

// TestAtomicFillerFullNamesAndConservativeVerdict 锁定 native 原子补行的
// 两个修正：短 refspec 经 DWIM 展开后与 porcelain 全名行正确去重（不再产
// 生 Ref="main" 的重复行）；补行裁决恒 rejected（stale remote-tracking 快
// 照不得背书 up-to-date）。
func TestAtomicFillerFullNamesAndConservativeVerdict(t *testing.T) {
	opts := PushOptions{Atomic: true, RefSpecs: []string{"main", "b"}}
	lines := []pushPorcelainLine{
		{flag: '!', src: "main", dst: "refs/heads/main", reason: "fetch first"},
		// b 在服务端被省略（原子组整组被拒的老 receive-pack 形态）
	}
	refs := map[string]string{
		"refs/heads/main":          "1111111111111111111111111111111111111111",
		"refs/heads/b":             "2222222222222222222222222222222222222222",
		"refs/remotes/origin/main": "0000000000000000000000000000000000000000",
		"refs/remotes/origin/b":    "2222222222222222222222222222222222222222", // stale mirror == local
	}
	report, _, errs := buildNativePushReport(opts, "origin", lines, refs, true)
	if len(report.Results) != 2 {
		t.Fatalf("got %d rows, want 2 (no duplicate for the short-spec ref)", len(report.Results))
	}
	b := report.Results[1]
	if b.Ref != "refs/heads/b" {
		t.Fatalf("filler row Ref = %q, want full name refs/heads/b", b.Ref)
	}
	if b.Status != PushStatusRejected || b.Reason != "atomic push failed" {
		t.Fatalf("filler verdict = %s/%q, want rejected/atomic push failed (stale mirror must not assert up-to-date)", b.Status, b.Reason)
	}
	if len(errs) != 2 {
		t.Fatalf("Errors lines = %v, want both refs listed", errs)
	}
}

// TestResolveLocalSHASourceLiteral 锁定 SHA 字面量来源（探针钉：porcelain
// from 字段原样携带字面量）不再产生空 NewSHA。
func TestResolveLocalSHASourceLiteral(t *testing.T) {
	sha := "980e70895dccf9faaeaad6557791d33dc5a80df7"
	refs := map[string]string{"refs/heads/main": "1111111111111111111111111111111111111111"}
	if got := resolveLocalSHA(sha, refs); got != sha {
		t.Fatalf("SHA literal src resolved to %q, want the literal itself", got)
	}
	if got := resolveLocalSHA(strings.Repeat("a", 64), refs); got != strings.Repeat("a", 64) {
		t.Fatal("SHA-256 literal must pass through as its own value")
	}
	if got := resolveLocalSHA("main", refs); got != "1111111111111111111111111111111111111111" {
		t.Fatalf("ref-name src broken by the SHA change: %q", got)
	}
}

// TestGoGitMirrorErrorReportSingleRow 锁定 mirror 失败不再丢整份报告：
// 被点名的 ref 以单行诚实报告返回（无点名则维持 nil 历史形态）。
func TestGoGitMirrorErrorReportSingleRow(t *testing.T) {
	before := map[string]plumbing.Hash{
		"refs/heads/a": {0x01},
	}
	report := buildGoGitMirrorErrorReport(before, errors.New("command error on refs/heads/a: pre-receive hook declined"))
	if report == nil || len(report.Results) != 1 {
		t.Fatalf("named-ref mirror failure must produce a single-row report, got %+v", report)
	}
	row := report.Results[0]
	if row.Ref != "refs/heads/a" || row.Status != PushStatusRejected || row.Reason != "pre-receive hook declined" {
		t.Fatalf("mirror error row = %+v", row)
	}
	if buildGoGitMirrorErrorReport(before, errors.New("authentication required")) != nil {
		t.Fatal("unattributable failure must keep the nil-report shape")
	}
}
