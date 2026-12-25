package github

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/yi-nology/go-git-platform/transport"
)

// sameAPIOrigin reports whether rawURL shares scheme, host and port with the
// configured API base. A download target on the same origin belongs to the
// platform host itself — GitHub Enterprise serves download_url, archive and
// release-asset hops on the GHE host, where private repositories require the
// API credential (issues #317/#319). Every cross-origin target
// (raw.githubusercontent.com, codeload.github.com, objects.githubusercontent.com,
// S3, ...) must stay token-less so the repository credential never leaks
// (issue #270). The scheme is part of the comparison, so an https API base
// with an http target is cross-origin and never receives credentials (an
// https→http downgrade stays token-less).
func (p *Provider) sameAPIOrigin(rawURL string) bool {
	if p.apiBase == nil {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return sameOrigin(u, p.apiBase)
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || a.Host == "" || b.Host == "" {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return originPort(a) == originPort(b)
}

func originPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

// downloadClientFor picks the client for a single-hop byte download. A
// same-origin target uses the authenticated SDK-client copy; a cross-origin
// target uses the token-less followClient.
func (p *Provider) downloadClientFor(rawURL string) *http.Client {
	if !p.sameAPIOrigin(rawURL) {
		return p.followClient
	}
	return p.authDownloadClient()
}

// authDownloadClient returns a copy of the SDK's http.Client with Timeout
// cleared (0 = no overall cap; large downloads must not be truncated). The
// copy keeps the SDK transport pipeline (auth, hooks, retries) and its
// CheckRedirect, which strips credentials when a redirect leaves the
// initiating host.
func (p *Provider) authDownloadClient() *http.Client {
	c := *p.client.Client()
	c.Timeout = 0
	return &c
}

// releaseAssetFollowClient builds the redirect-following client handed to
// go-github's DownloadReleaseAsset. Every hop is gated on the configured API
// origin: same-origin hops may carry the credential (GHE private repos serve
// /releases/download/... on the GHE host), while cross-origin hops (github.com's
// signed objects.githubusercontent.com, S3) have any credential stripped and
// go through the token-less transport. The client is a copy of the SDK client
// with the overall timeout cleared and keeps the SDK's cross-host
// CheckRedirect as a second line of defence.
func (p *Provider) releaseAssetFollowClient() *http.Client {
	base := p.client.Client()
	c := *base
	c.Timeout = 0
	c.Transport = &sameOriginTransport{
		provider: p,
		auth:     base.Transport,
		bare:     p.followClient.Transport,
	}
	return &c
}

// sameOriginTransport routes each hop of a download redirect chain to the
// authenticated SDK transport only when the hop target is same-origin with
// the API base.
type sameOriginTransport struct {
	provider *Provider
	auth     http.RoundTripper
	bare     http.RoundTripper
}

func (t *sameOriginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.provider.sameAPIOrigin(req.URL.String()) {
		return t.auth.RoundTrip(req)
	}
	// Never let a credential ride along to a cross-origin hop.
	transport.StripSensitiveCredentials(req)
	return t.bare.RoundTrip(req)
}
