package backendutil

import "testing"

func TestNormalizeArchiveFormat(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"zip", "zip", true},
		{"zipball", "zip", true},
		{"ZIP", "zip", true},
		{" zip ", "zip", true},
		{"tar.gz", "tar.gz", true},
		{"tarball", "tar.gz", true},
		{"Tar.Gz", "tar.gz", true},
		{"", "", false},
		{"rar", "", false},
		{"gz", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeArchiveFormat(tc.in)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("NormalizeArchiveFormat(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}
