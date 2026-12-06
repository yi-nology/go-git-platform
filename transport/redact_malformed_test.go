package transport

import (
	"net/url"
	"strings"
	"testing"
)

// TestRedactURL_UnparseableQueryFailsClosed pins the fail-closed redaction:
// url.URL.Query() drops ParseQuery errors, so a raw ';' or invalid escape
// would leave the original secret-bearing RawQuery in the logged URL.
func TestRedactURL_UnparseableQueryFailsClosed(t *testing.T) {
	for _, rawQuery := range []string{
		"access_token=SECRET;x=1", // Go rejects raw semicolons in ParseQuery
		"token=SECRET%zz",         // invalid percent escape
	} {
		u := url.URL{Scheme: "https", Host: "gitee.com", Path: "/api/v5/repos", RawQuery: rawQuery}
		got := redactURL(u)
		if strings.Contains(got, "SECRET") {
			t.Fatalf("redacted URL leaked the secret: %q (raw %q)", got, rawQuery)
		}
	}
}
