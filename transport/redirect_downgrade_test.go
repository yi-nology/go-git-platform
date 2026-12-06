package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCrossHostRedirect_TLSDowngradeSameHost pins the same-host downgrade
// rule: https→http never re-applies credentials over cleartext, while the
// reverse upgrade keeps them.
func TestCrossHostRedirect_TLSDowngradeSameHost(t *testing.T) {
	origin := httptest.NewRequest(http.MethodGet, "https://example.com/a", nil)
	target := httptest.NewRequest(http.MethodGet, "http://example.com/a", nil)
	target.Response = &http.Response{Request: origin}
	if !CrossHostRedirect(target) {
		t.Fatal("https→http on the same host must be treated as cross-origin")
	}

	origin = httptest.NewRequest(http.MethodGet, "http://example.com/a", nil)
	target = httptest.NewRequest(http.MethodGet, "https://example.com/a", nil)
	target.Response = &http.Response{Request: origin}
	if CrossHostRedirect(target) {
		t.Fatal("http→https upgrade on the same host must keep credentials")
	}
}
