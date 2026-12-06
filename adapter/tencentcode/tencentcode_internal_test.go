package tencentcode

import (
	"crypto/tls"
	"testing"
)

// TestTencentTLS12TransportGatesInsecureSkipVerify pins the opt-in boundary:
// certificate verification must stay ON for the default config. The transport
// is used for every TencentCode request, so an unconditional
// InsecureSkipVerify exposes tokens and payloads to MITM.
func TestTencentTLS12TransportGatesInsecureSkipVerify(t *testing.T) {
	secure := tencentTLS12Transport(false)
	if secure.TLSClientConfig == nil {
		t.Fatal("TLS config missing")
	}
	if secure.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("default transport must verify certificates")
	}
	if secure.TLSClientConfig.MinVersion != tls.VersionTLS12 || secure.TLSClientConfig.MaxVersion != tls.VersionTLS12 {
		t.Fatalf("TLS 1.2 pin lost: min=%x max=%x",
			secure.TLSClientConfig.MinVersion, secure.TLSClientConfig.MaxVersion)
	}

	insecure := tencentTLS12Transport(true)
	if !insecure.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("SkipTLS opt-in must disable verification")
	}
}
