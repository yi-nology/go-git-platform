package github

// Internal tests for the same-origin download exception (issues #317/#319):
// sameOrigin compares scheme+host+port against the configured API base, and
// the authenticated download client copies have their overall timeout cleared.

import (
	"net/url"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func TestSameOrigin(t *testing.T) {
	base, err := url.Parse("https://ghe.example.com/api/v3")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "same_origin_raw_path", raw: "https://ghe.example.com/owner/repo/raw/main/big.txt", want: true},
		{name: "same_origin_explicit_default_port", raw: "https://ghe.example.com:443/owner/repo/raw/main/big.txt", want: true},
		{name: "same_origin_asset_path", raw: "https://ghe.example.com/releases/download/v1/asset.bin", want: true},
		{name: "different_host", raw: "https://raw.githubusercontent.com/owner/repo/main/big.txt", want: false},
		{name: "subdomain_is_cross_origin", raw: "https://api.ghe.example.com/owner/repo/raw/main/big.txt", want: false},
		{name: "different_port", raw: "https://ghe.example.com:8443/owner/repo/raw/main/big.txt", want: false},
		{name: "https_base_http_target_downgrade", raw: "http://ghe.example.com/owner/repo/raw/main/big.txt", want: false},
		{name: "different_scheme", raw: "ftp://ghe.example.com/owner/repo/raw/main/big.txt", want: false},
		{name: "empty", raw: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatalf("parse %q: %v", tc.raw, err)
			}
			if got := sameOrigin(u, base); got != tc.want {
				t.Fatalf("sameOrigin(%q, base) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestProviderSameAPIOrigin_DefaultBase(t *testing.T) {
	p0, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitHub, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	p := p0.(*Provider)
	if !p.sameAPIOrigin("https://api.github.com/repos/o/r/contents/x") {
		t.Fatal("default base api.github.com must be same-origin with api.github.com URLs")
	}
	if p.sameAPIOrigin("https://raw.githubusercontent.com/o/r/main/x") {
		t.Fatal("raw.githubusercontent.com must stay cross-origin against the default base")
	}
}

func TestAuthDownloadClients_HaveZeroOverallTimeout(t *testing.T) {
	p0, err := provider.NewProvider(provider.Config{
		Platform: model.PlatformGitHub,
		BaseURL:  "https://ghe.example.com/api/v3",
		Token:    "t",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := p0.(*Provider)
	if p.client.Client().Timeout <= 0 {
		t.Fatal("SDK client is expected to carry an overall timeout before the copy")
	}
	if got := p.authDownloadClient().Timeout; got != 0 {
		t.Fatalf("authenticated download client Timeout = %v, want 0 (no overall cap)", got)
	}
	if got := p.releaseAssetFollowClient().Timeout; got != 0 {
		t.Fatalf("release-asset follow client Timeout = %v, want 0 (no overall cap)", got)
	}
	if p.authDownloadClient() == p.client.Client() {
		t.Fatal("authDownloadClient must return a copy, not the shared SDK client")
	}
}
