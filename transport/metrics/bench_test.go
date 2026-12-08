package metrics

import "testing"

// BenchmarkClassifyPath measures the label classifier on representative
// platform paths. It runs once per observed HTTP exchange.
func BenchmarkClassifyPath(b *testing.B) {
	paths := []string{
		"/api/v4/projects/1234/repository/commits",
		"/repos/octocat/hello/pulls/42/files",
		"/repos/my-org/my-repo",
		"/api/v1/repos/o/r/issues/17/comments",
		"/2.0/repositories/team/repo/pullrequests/9/diff",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ClassifyPath(paths[i%len(paths)])
	}
}
