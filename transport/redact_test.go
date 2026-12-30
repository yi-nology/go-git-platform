package transport

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// TestRedactURL_DuplicateAndCaseKeys pins the redaction holes q.Get-based
// masking left open: duplicate keys (`?token=&token=SECRET` — q.Get returns
// the empty first value, so the secret value was not masked) and case
// variants (`?Token=SECRET`). Every credential value must be masked.
func TestRedactURL_DuplicateAndCaseKeys(t *testing.T) {
	cases := []string{
		"https://gitee.com/api/v5/repos/o/r?token=&token=SECRET",
		"https://gitee.com/api/v5/repos/o/r?Token=SECRET",
		"https://gitee.com/api/v5/repos/o/r?TOKEN=&TOKEN=SECRET&page=2",
		"https://gitee.com/api/v5/repos/o/r?access_token=&access_token=SECRET",
	}
	for _, raw := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		got := redactURL(*u)
		if strings.Contains(got, "SECRET") {
			t.Errorf("credential leaked in redacted form: raw=%q got=%q", raw, got)
		}
	}
}

// TestRedactPath_DuplicateAndCaseKeys is the path-side counterpart.
func TestRedactPath_DuplicateAndCaseKeys(t *testing.T) {
	cases := []string{
		"/api/v1/x?token=&token=SECRET",
		"/api/v1/x?Token=SECRET",
		"/api/v1/x?PRIVATE_TOKEN=SECRET&page=2",
	}
	for _, raw := range cases {
		got := redactPath(raw)
		if strings.Contains(got, "SECRET") {
			t.Errorf("credential leaked in redacted path: raw=%q got=%q", raw, got)
		}
	}
}

// TestRedactURL_SpellVariantKeys pins the redaction of credential keys in
// non-snake_case spellings. Before key normalization the lookup was an exact
// (case-folded) match, so `AccessToken` / `access-token` reached the log
// verbatim while the strip side (httpx.StripSensitiveQueryParamsWith,
// concurrency#576) already treated them as credentials.
func TestRedactURL_SpellVariantKeys(t *testing.T) {
	cases := []string{
		"https://gitee.com/api/v5/repos/o/r?AccessToken=SECRET",
		"https://gitee.com/api/v5/repos/o/r?access-token=SECRET",
		"https://gitlab.com/api/v4/projects?PRIVATE-TOKEN=SECRET",
		"https://api.example.com/v1?apiKey=SECRET&api-key=SECRET2&Api-Key=SECRET3",
		"https://api.example.com/v1?privateToken=SECRET",
		"https://api.example.com/v1?Signature=SECRET&Auth=SECRET2",
		"https://api.example.com/v1?access%2Dtoken=SECRET",
	}
	for _, raw := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		got := redactURL(*u)
		for _, secret := range []string{"SECRET", "SECRET2", "SECRET3"} {
			if strings.Contains(got, secret) {
				t.Errorf("credential leaked in redacted form: raw=%q got=%q", raw, got)
				break
			}
		}
		if gp := redactPath(u.RequestURI()); strings.Contains(gp, "SECRET") {
			t.Errorf("credential leaked in redacted path: raw=%q got=%q", raw, gp)
		}
	}
}

// TestRedactURL_SimilarButNotCredentialKeysUnchanged keeps normalization from
// over-reaching: keys that merely contain a credential word or share a prefix
// are not credentials and must stay byte-identical.
func TestRedactURL_SimilarButNotCredentialKeysUnchanged(t *testing.T) {
	cases := []string{
		"https://api.github.com/repos/o/r/issues?token_type=bearer&key_id=42",
		"https://api.example.com/v1?auth_mode=oauth&signature_method=HMAC",
		"https://api.example.com/v1?tokens=a,b&monkey=1&keyword=x",
	}
	for _, raw := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if got := redactURL(*u); got != raw {
			t.Errorf("non-credential query changed: raw=%q got=%q", raw, got)
		}
	}
}

// TestRedactURL_CredentialFreeQueryByteIdentical keeps the no-reencode
// guarantee for ordinary queries.
func TestRedactURL_CredentialFreeQueryByteIdentical(t *testing.T) {
	raw := "https://api.github.com/repos/o/r/issues?state=all&page=2&per_page=30"
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := redactURL(*u); got != raw {
		t.Fatalf("credential-free URL changed: %q -> %q", raw, got)
	}
}

// TestClient_RoundTripperRefusesBodyOnTLSDowngrade pins the last common
// chokepoint: consumers that plug the exported RoundTripper into their own
// http.Client get the same body guard as transport.Do and SDKHTTPClient,
// before any network I/O happens.
func TestClient_RoundTripperRefusesBodyOnTLSDowngrade(t *testing.T) {
	c := NewClient("https://api.example.com", None{})
	first := httptest.NewRequest(http.MethodPost, "https://api.example.com/x", strings.NewReader("secret"))
	down := httptest.NewRequest(http.MethodPost, "http://api.example.com/x", strings.NewReader("secret"))
	down.Response = &http.Response{Request: first}

	_, err := c.RoundTripper().RoundTrip(down)
	if err == nil || !strings.Contains(err.Error(), "refusing https→http") {
		t.Fatalf("body-bearing TLS downgrade must be refused, got %v", err)
	}
}

// TestClient_SameHostTLSDowngradeDropsAuth pins the round-tripper half:
// CrossHostRedirect already classifies a same-host https→http hop as
// cross-origin, so the auth path must strip instead of re-applying
// credentials to the cleartext request.
func TestClient_SameHostTLSDowngradeDropsAuth(t *testing.T) {
	c := NewClient("https://api.example.com", StaticAuth{Header: "PRIVATE-TOKEN", Value: "SECRET"})
	first := httptest.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	down := httptest.NewRequest(http.MethodGet, "http://api.example.com/x?access_token=SECRET2", nil)
	down.Response = &http.Response{Request: first}

	if err := c.applyAuthFor(down); err != nil {
		t.Fatal(err)
	}
	if got := down.Header.Get("PRIVATE-TOKEN"); got != "" {
		t.Errorf("same-host TLS downgrade re-applied PRIVATE-TOKEN=%q", got)
	}
	if strings.Contains(down.URL.RawQuery, "SECRET2") {
		t.Errorf("same-host TLS downgrade kept credential query: %q", down.URL.RawQuery)
	}

	// The ordinary same-host https hop still authenticates.
	same := httptest.NewRequest(http.MethodGet, "https://api.example.com/y", nil)
	same.Response = &http.Response{Request: first}
	if err := c.applyAuthFor(same); err != nil {
		t.Fatal(err)
	}
	if got := same.Header.Get("PRIVATE-TOKEN"); got != "SECRET" {
		t.Errorf("same-host https hop lost auth: %q", got)
	}
}

// TestStripSensitiveCredentials_SameHostTLSDowngrade pins the header half of
// the downgrade guard: the upstream host-comparison primitive keeps
// credentials on the same host, so a same-host https→http hop must force-strip
// them or Authorization/PRIVATE-TOKEN travel in cleartext.
func TestStripSensitiveCredentials_SameHostTLSDowngrade(t *testing.T) {
	first := httptest.NewRequest(http.MethodGet, "https://api.example.com/x", nil)
	down := httptest.NewRequest(http.MethodGet, "http://api.example.com/x", nil)
	down.Header.Set("Authorization", "Bearer SECRET")
	down.Header.Set("PRIVATE-TOKEN", "SECRET2")
	down.Header.Set("X-Access-Token", "SECRET3")
	down.Response = &http.Response{Request: first}

	StripSensitiveCredentials(down)
	for _, h := range []string{"Authorization", "PRIVATE-TOKEN", "X-Access-Token"} {
		if got := down.Header.Get(h); got != "" {
			t.Errorf("same-host TLS downgrade kept %s=%q", h, got)
		}
	}

	// Same-host https→https keeps the credentials (ordinary platform hops).
	same := httptest.NewRequest(http.MethodGet, "https://api.example.com/y", nil)
	same.Header.Set("Authorization", "Bearer KEEP")
	same.Response = &http.Response{Request: first}
	StripSensitiveCredentials(same)
	if got := same.Header.Get("Authorization"); got != "Bearer KEEP" {
		t.Errorf("same-host https hop must keep credentials, got %q", got)
	}
}
