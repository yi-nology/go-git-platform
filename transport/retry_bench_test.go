package transport

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// BenchmarkRetryBackoff measures the exponential backoff + jitter hot path.
func BenchmarkRetryBackoff(b *testing.B) {
	rc := &RetryConfig{BaseDelay: 100 * time.Millisecond, MaxDelay: 5 * time.Second}
	for _, attempt := range []int{1, 3, 5, 10} {
		b.Run(fmt.Sprintf("attempt-%d", attempt), func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = rc.Backoff(attempt, nil)
			}
		})
	}
}

// BenchmarkRetryBackoffRetryAfter measures the server-directed path
// (Retry-After header parsing + clamping) that runs on every 429/503 retry.
func BenchmarkRetryBackoffRetryAfter(b *testing.B) {
	rc := &RetryConfig{BaseDelay: 100 * time.Millisecond, MaxDelay: 5 * time.Second}
	resp := &http.Response{Header: http.Header{"Retry-After": []string{"2"}}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rc.Backoff(1, resp)
	}
}

// BenchmarkParseRetryAfter covers both RFC 9110 forms.
func BenchmarkParseRetryAfter(b *testing.B) {
	for name, value := range map[string]string{
		"seconds":   "2",
		"http-date": "Wed, 21 Oct 2015 07:28:00 GMT",
	} {
		b.Run(name, func(b *testing.B) {
			now := time.Now()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_, _ = parseRetryAfter(value, now)
			}
		})
	}
}
