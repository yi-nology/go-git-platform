package backendutil

import "strings"

// Canonical archive formats of provider.ReleaseManager.GetArchive (issue #238).
// Every backend consumes these two values and maps them onto its own wire
// vocabulary; the alias spellings the platforms historically used are
// accepted and folded into the canonical pair so callers can pass either the
// unified or the legacy literal.
const (
	ArchiveFormatZip   = "zip"
	ArchiveFormatTarGz = "tar.gz"
)

// NormalizeArchiveFormat canonicalizes the GetArchive format vocabulary:
//
//	"zip", "zipball"        -> "zip"
//	"tar.gz", "tarball"     -> "tar.gz"
//
// Matching is case-insensitive and trims surrounding whitespace. Any other
// value (including the empty string) reports ok=false: callers must reject it
// with provider.ErrInvalidInput BEFORE touching the wire instead of silently
// defaulting to one format (GitHub used to 404 on "zip"/"tar.gz", TencentCode
// ignored the argument entirely).
func NormalizeArchiveFormat(format string) (canonical string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "zip", "zipball":
		return ArchiveFormatZip, true
	case "tar.gz", "tarball":
		return ArchiveFormatTarGz, true
	default:
		return "", false
	}
}
