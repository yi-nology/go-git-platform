package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestClient_BuildRequestErrorRedactsURLCredentials pins issue #283: failures
// in buildRequest happen before any RoundTripper redaction layer, so the raw
// URL (query tokens, userinfo) must be masked before it is wrapped into error
// text.
func TestClient_BuildRequestErrorRedactsURLCredentials(t *testing.T) {
	cases := []struct {
		name string
		base string
		path string
	}{
		{
			name: "query token with control character",
			base: "http://example.test",
			path: "/x?access_token=SECRET\x7f",
		},
		{
			name: "query token with invalid path escape",
			base: "http://example.test",
			path: "/x%zz?token=SECRET",
		},
		{
			name: "userinfo password with control character",
			base: "http://user:SUPERSECRET@example.test",
			path: "/x\x7f",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient(tc.base, nil)
			_, err := c.Do(context.Background(), &Request{Method: http.MethodGet, Path: tc.path})
			if err == nil {
				t.Fatal("expected build request error")
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("build request error leaks credential: %v", err)
			}
			if !strings.Contains(err.Error(), "build request") {
				t.Fatalf("error lost its build-request context: %v", err)
			}
		})
	}
}

// TestSanitizeURLError_UnparseableURLStillMasks pins the textual fallback for
// *url.Error values whose URL cannot be parsed (the exact buildRequest failure
// shape) while preserving the existing parseable-path masked output.
func TestSanitizeURLError_UnparseableURLStillMasks(t *testing.T) {
	cases := []string{
		"http://example.test/x?access_token=SECRET\x7f",
		"http://example.test/x%zz?private_token=SECRET",
		"http://user:SUPERSECRET@example.test/x\x7f",
	}
	for _, raw := range cases {
		err := sanitizeURLError(&url.Error{Op: "parse", URL: raw, Err: errors.New("boom")})
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("sanitized error leaked secret: raw=%q got=%q", raw, err)
		}
	}

	// The parseable path keeps the ordinary query bytes intact.
	const ordinary = "https://example.test/x?page=2&per_page=30"
	err := sanitizeURLError(&url.Error{Op: "Get", URL: ordinary, Err: errors.New("boom")})
	if err.Error() != "Get \""+ordinary+"\": boom" {
		t.Errorf("ordinary URL error changed: got %q", err.Error())
	}
}
