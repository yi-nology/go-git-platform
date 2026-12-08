package runtime

import (
	"context"
	"testing"
)

// benchPageFetch returns 10 pages of 100 unique integers, then an empty page.
func benchPageFetch(_ context.Context, page int) ([]int, error) {
	if page > 10 {
		return nil, nil
	}
	out := make([]int, 100)
	for i := range out {
		out[i] = page*100 + i
	}
	return out, nil
}

// BenchmarkPageIterCollect10Pages measures a full walk including the
// no-progress fingerprint computed for every page.
func BenchmarkPageIterCollect10Pages(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Collect(context.Background(), benchPageFetch); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPageIterEach10Pages measures the streaming variant.
func BenchmarkPageIterEach10Pages(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := Each(context.Background(), benchPageFetch, func(int) error { return nil }); err != nil {
			b.Fatal(err)
		}
	}
}
