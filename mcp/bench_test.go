package mcpserver

import "testing"

// BenchmarkNewServer measures tool registration + capability gating over
// every mounted toolset. It is the per-process startup cost of the MCP
// server, paid once per agent session.
func BenchmarkNewServer(b *testing.B) {
	p := fakeAllProvider{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := NewServer(p, Options{}); err != nil {
			b.Fatal(err)
		}
	}
}
