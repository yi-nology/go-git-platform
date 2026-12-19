package runtime

import (
	"net/url"
	"strings"

	"github.com/oekit/pkg/container"
	"github.com/oekit/pkg/convert"
	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// DetectResult holds the platform, owner, repo, and base API URL extracted
// from a git remote URL by DetectPlatform.
//
// Owner/Repo are split as "first path segment = Owner, remainder = Repo".
// For GitLab repositories nested in subgroups the full subgroup path stays
// part of Repo: "https://gitlab.com/group/sub/repo" yields Owner="group"
// and Repo="sub/repo". Callers must therefore treat Repo as a path (it may
// contain "/"), not a bare repository name.
type DetectResult struct {
	Platform model.Platform
	Owner    string
	Repo     string
	BaseURL  string
}

// DetectPlatform parses a git remote URL (HTTPS, SSH, or ssh://) and returns
// the detected platform, owner, repo name, and base API URL. Returns
// provider.ErrPlatformNotSupported for unrecognized hosts; use provider.NewProvider with
// explicit provider.Config for self-hosted instances not in the known-host list.
func DetectPlatform(remoteURL string) (*DetectResult, error) {
	if remoteURL == "" {
		return nil, oekiterrors.Wrap(provider.ErrInvalidInput, "empty remote URL")
	}

	if strings.HasPrefix(remoteURL, "git@") {
		return detectSSH(remoteURL)
	}
	if strings.HasPrefix(remoteURL, "https://") || strings.HasPrefix(remoteURL, "http://") {
		return detectHTTP(remoteURL)
	}
	if strings.HasPrefix(remoteURL, "ssh://") {
		return detectSSHProtocol(remoteURL)
	}
	return nil, oekiterrors.Wrap(provider.ErrInvalidInput, "unsupported URL format", "url", remoteURL)
}

func detectSSH(raw string) (*DetectResult, error) {
	rest := raw[4:]
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 {
		return nil, oekiterrors.Newf("invalid SSH URL: %s", raw)
	}
	host := parts[0]
	path := cleanRepoPath(parts[1])
	pathParts := strings.SplitN(path, "/", 2)
	if len(pathParts) != 2 {
		return nil, oekiterrors.Newf("invalid SSH path: %s", path)
	}
	platform, baseURL, err := classifyHost(host)
	if err != nil {
		return nil, err
	}
	return &DetectResult{
		Platform: platform,
		Owner:    pathParts[0],
		Repo:     pathParts[1],
		BaseURL:  baseURL,
	}, nil
}

func detectSSHProtocol(raw string) (*DetectResult, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	host := u.Host
	path := cleanRepoPath(u.Path)
	pathParts := strings.SplitN(path, "/", 2)
	if len(pathParts) != 2 {
		return nil, oekiterrors.Newf("invalid SSH path: %s", path)
	}
	platform, baseURL, err := classifyHost(host)
	if err != nil {
		return nil, err
	}
	return &DetectResult{
		Platform: platform,
		Owner:    pathParts[0],
		Repo:     pathParts[1],
		BaseURL:  baseURL,
	}, nil
}

func detectHTTP(raw string) (*DetectResult, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	host := u.Host
	path := cleanRepoPath(u.Path)
	pathParts := strings.SplitN(path, "/", 2)
	if len(pathParts) != 2 {
		return nil, oekiterrors.Newf("invalid HTTP path: %s", path)
	}
	platform, baseURL, err := classifyHost(host)
	if err != nil {
		return nil, err
	}
	return &DetectResult{
		Platform: platform,
		Owner:    pathParts[0],
		Repo:     pathParts[1],
		BaseURL:  baseURL,
	}, nil
}

// cleanRepoPath normalizes the path portion of a clone URL: surrounding
// slashes are removed first so a trailing slash (".../owner/repo/") does not
// leak a "/" into Repo, then the ".git" suffix is stripped.
func cleanRepoPath(p string) string {
	return strings.TrimSuffix(strings.Trim(p, "/"), ".git")
}

// classifyHost maps a clone-URL host to a platform and its public API base
// URL. The port is stripped first, then matching is exact host or subdomain
// ("host == x" or strings.HasSuffix(host, ".x")). Self-hosted instances whose
// hostname merely *contains* a known public domain (e.g. "gitlab.company.com"
// contains "gitlab.com", "gitee.com.cn" contains "gitee.com") are NOT routed
// to the public-cloud BaseURL; they fall through to provider.ErrPlatformNotSupported.
// knownHostPlatforms maps the public forge hosts (and their subdomains) to
// the platform they identify and its public API base URL.
var knownHostPlatforms = []struct {
	host     string
	platform model.Platform
	baseURL  string
}{
	{"github.com", model.PlatformGitHub, "https://api.github.com"},
	{"code.tencent.com", model.PlatformTencentCode, "https://git.code.tencent.com/api/v3"},
	{"codeberg.org", model.PlatformForgejo, "https://codeberg.org"},
	{"gitlab.com", model.PlatformGitLab, "https://gitlab.com/api/v4"},
	{"gitea.com", model.PlatformGitea, "https://gitea.com/api/v1"},
	{"gitee.com", model.PlatformGitee, "https://gitee.com/api/v5"},
	{"gitcode.com", model.PlatformGitCode, "https://api.gitcode.com/api/v5"},
}

// hostAliases holds hosts registered at init time via RegisterHostAlias, so
// a self-hosted alias (or a private deployment on a known domain shape) can
// be classified without editing this package. Registered aliases are matched
// before the built-in table — the ordered registry shape stays on
// container.Slice: subdomain first-match semantics depend on registration
// order, and oekit v0.34.1's AppendIfAbsent covers the atomic
// check-and-append the registry discipline requires (find-first-matching,
// fail-fast on duplicate). Snapshot/Range iterate over a stable copy.
var hostAliases = container.NewSlice[hostEntry]()

type hostEntry struct {
	host     string
	platform model.Platform
	baseURL  string
}

// RegisterHostAlias teaches DetectPlatform that host (and its subdomains)
// identifies platform with the given base API URL — the registry extension
// matching Register: adding a self-hosted alias no longer requires editing
// the provider core. Panics on an empty host, an empty platform, or a
// duplicate host (same fail-fast convention as Register).
func RegisterHostAlias(host string, platform model.Platform, baseURL string) {
	if host == "" {
		panic("provider: RegisterHostAlias with empty host")
	}
	if platform == "" {
		panic("provider: RegisterHostAlias with empty platform")
	}
	entry := hostEntry{host: strings.ToLower(host), platform: platform, baseURL: baseURL}
	// 查重+追加的原子性由容器原语承诺：eq 做大小写归一，命中即拒绝。
	if !hostAliases.AppendIfAbsent(entry, func(a, b hostEntry) bool {
		return strings.EqualFold(a.host, b.host)
	}) {
		panic("provider: duplicate host alias registration for " + host)
	}
}

func classifyHost(host string) (model.Platform, string, error) {
	lower := strings.ToLower(host)
	// Strip a trailing port ("github.com:8443"; bracketed IPv6
	// "[::1]:22" included). Hosts without a port are kept as-is.
	// 委托 convert.HostOnly（pkg v0.64 单源，host:port 拆分此前仓内
	// 三份同形实现之一）。
	lower = convert.HostOnly(lower)
	// 别名匹配在容器快照上进行（读侧不持锁；注册期写入不影响本次遍历）。
	var found bool
	var match hostEntry
	hostAliases.Range(func(_ int, k hostEntry) bool {
		if lower == k.host || strings.HasSuffix(lower, "."+k.host) {
			found = true
			match = k
			return false
		}
		return true
	})
	if found {
		return match.platform, match.baseURL, nil
	}
	for _, k := range knownHostPlatforms {
		if lower == k.host || strings.HasSuffix(lower, "."+k.host) {
			return k.platform, k.baseURL, nil
		}
	}
	return "", "", oekiterrors.Wrap(provider.ErrPlatformNotSupported, "unrecognized host; use provider.NewProvider with explicit platform config instead of DetectPlatform", "host", host)
}
