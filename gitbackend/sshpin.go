package gitbackend

import (
	"context"
	"encoding/base64"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"

	"golang.org/x/crypto/ssh"
)

// 本文件让 native 路径的 SSH 指纹钉扎（HostKeyFingerprint）真正生效。
//
// 历史：sshHostKeyArgs 对指纹钉扎只退化为 StrictHostKeyChecking=yes +
// 已有 known_hosts，指纹本身从未被比对——而 gogit 路径（gogit.go
// hostKeyCallbackWithConfig）严格匹配。同一配置两个后端语义不一致。
//
// 现在：跑 git 前先解析本次命令要连的主机（argv 里的 URL，或经
// `git remote get-url` 解析 remote：fetch/pull 取全部 fetch URL，push 取
// 全部 pushurl——配置了 pushurl 时 git 实际连的是它，#225），ssh-keyscan
// 抓公钥、在 Go 里比对 SHA256 指纹，匹配的行写入 0600 临时 known_hosts，
// git 以 StrictHostKeyChecking=yes 强制校验（指纹信号保留到 sshHostKeyArgs，
// 不是 accept-new）。任一主机无匹配指纹即整体失败
// （fail-closed：钉了扎就必须验过才连）。密钥本身经网络获得并立即与
// 钉扎比对，MITM 的假密钥指纹不会命中 pin，等同 TOFU-then-pin。

const keyscanTimeout = 10 * time.Second

// resolveSSHPin 为带 HostKeyFingerprint 的 SSH 认证物化临时 known_hosts。
// 返回的 AuthConfig 已把指纹转写成 KnownHostsPath（sshHostKeyArgs 相应
// 走 known_hosts 分支）；cleanup 删除临时文件。不适用钉扎时原样返回。
func (b *NativeGitBackend) resolveSSHPin(ctx context.Context, repoPath string, args []string, auth AuthConfig) (AuthConfig, func(), error) {
	noop := func() {}
	if auth.Type != AuthSSH || auth.InsecureSkipTLS || strings.TrimSpace(auth.HostKeyFingerprint) == "" {
		return auth, noop, nil
	}

	targets, applies := b.gitSSHTargets(repoPath, args)
	if !applies {
		// 非联网子命令（status/commit 等）不会碰 SSH，钉扎不参与
		return auth, noop, nil
	}
	if len(targets) == 0 {
		return auth, noop, oekiterrors.Newf(
			"HostKeyFingerprint 已设置，但无法从命令解析出远端主机（native 钉扎依赖 ssh-keyscan 预校验）。" +
				"请使用 ssh:// URL、可解析的 remote 名称，或改设 KnownHostsPath")
	}

	pin := normalizePin(auth.HostKeyFingerprint)
	var lines []string
	// Dedupe at host:port granularity: two remotes on the same host with
	// different ports are different endpoints and each needs its own pinned
	// known_hosts entry (#225 — deduping by host skipped the second port and
	// left it unpinned).
	seen := map[string]bool{}
	for _, t := range targets {
		key := net.JoinHostPort(t.host, strconv.Itoa(t.port))
		if seen[key] {
			continue
		}
		seen[key] = true
		matched, err := pinnedKnownHostsLines(ctx, t.host, t.port, pin)
		if err != nil {
			return auth, noop, err
		}
		lines = append(lines, matched...)
	}

	tmp, err := os.CreateTemp("", "git_ssh_known_hosts_*")
	if err != nil {
		return auth, noop, oekiterrors.Wrap(err, "ssh pin: create temp known_hosts")
	}
	if _, err := tmp.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return auth, noop, oekiterrors.Wrap(err, "ssh pin: write known_hosts")
	}
	_ = tmp.Close()
	_ = os.Chmod(tmp.Name(), 0o600)

	b.logger.Info("native ssh pin verified via ssh-keyscan",
		"hosts", len(seen), "matched_keys", len(lines))

	// Keep HostKeyFingerprint set: sshHostKeyArgs reads it together with
	// KnownHostsPath to emit StrictHostKeyChecking=yes (fail-closed). Clearing
	// it here demoted the session to `accept-new`, so a host absent from the
	// temporary known_hosts file (unpinned pushurl endpoint, second port) was
	// trusted on first use (#225).
	out := auth
	out.KnownHostsPath = tmp.Name()
	return out, func() { _ = os.Remove(tmp.Name()) }, nil
}

// sshTarget 是一个待校验的主机。
type sshTarget struct {
	host string
	port int
}

// gitSSHTargets 从 git argv 与仓库 remote 配置推出本次命令将连的 SSH 主机。
// applies 表示子命令是否会联网（clone/fetch/pull/push/ls-remote）——
// 否则钉扎不适用；applies 且零 target 表示联网但主机无法解析，由
// 调用方 fail-closed。
func (b *NativeGitBackend) gitSSHTargets(repoPath string, args []string) ([]sshTarget, bool) {
	sub := gitSubcommandOf(args)

	var urls []string
	switch sub {
	case "clone", "ls-remote":
		urls = b.cloneTargetURLs(repoPath, args, sub)
	case "fetch", "pull", "push":
		urls = b.remoteTargetURLs(repoPath, args, sub)
	default:
		return nil, false
	}

	var targets []sshTarget
	for _, u := range urls {
		if host, port, ok := hostPortFromSSHURL(u); ok {
			targets = append(targets, sshTarget{host: host, port: port})
		}
	}
	return targets, true
}

// cloneTargetURLs：clone/ls-remote 的目标是 argv 里的 ssh:// URL；
// ls-remote 无 URL 时回落到仓库 remote（与 git 行为一致）。
func (b *NativeGitBackend) cloneTargetURLs(repoPath string, args []string, sub string) []string {
	pos := positionalsAfter(args)
	for _, p := range pos {
		if isSSHURL(p) {
			return []string{p}
		}
	}
	if sub == "ls-remote" && repoPath != "" {
		remote := "origin"
		if len(pos) > 0 {
			remote = pos[0]
		}
		return b.remoteGetURLs(repoPath, remote, false)
	}
	return nil
}

// remoteTargetURLs：fetch/pull/push 的第一个 positional 是 remote 名或
// URL；fetch --all 时枚举全部 remote。
//
// push resolves the remote's PUSH urls (git remote get-url --push --all):
// git connects to the pushurl when one is configured, so pinning only the
// fetch URL left that endpoint unpinned (#225). fetch/pull use every fetch
// URL of the remote (--all), not just the first.
func (b *NativeGitBackend) remoteTargetURLs(repoPath string, args []string, sub string) []string {
	pos := positionalsAfter(args)
	if len(pos) > 0 && isSSHURL(pos[0]) {
		return []string{pos[0]}
	}
	remote := "origin"
	if len(pos) > 0 {
		remote = pos[0]
	}
	if sub == "fetch" && hasFlagArg(args, "--all") {
		var urls []string
		for _, r := range b.remoteList(repoPath) {
			urls = append(urls, b.remoteGetURLs(repoPath, r, false)...)
		}
		return urls
	}
	return b.remoteGetURLs(repoPath, remote, sub == "push")
}

// gitSubcommandOf 跳过前置 `-c key=value` 对后取子命令（与 sanitizeGitArgs
// 的前缀规则一致；withInsecureArgs 可能注入前置 -c）。
func gitSubcommandOf(args []string) string {
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	if i < len(args) {
		return args[i]
	}
	return ""
}

// positionalsAfter 返回子命令之后所有不以 `-` 开头的参数（可能混入
// 带值 flag 的值，如 `--filter blob:none` 的 blob:none，由 isSSHURL 的
// 严格性兜底过滤）。
func positionalsAfter(args []string) []string {
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	if i >= len(args) {
		return nil
	}
	var pos []string
	for _, a := range args[i+1:] {
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
		}
	}
	return pos
}

func hasFlagArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// remoteGetURLs reads all URLs of a repository remote; push selects the push
// URLs (`git remote get-url --push --all`, which git falls back to the fetch
// URLs when no pushurl is configured). A failed lookup returns nil (treated as
// "not applicable" by hostPortFromSSHURL; a network command with zero SSH
// targets fails closed in resolveSSHPin).
func (b *NativeGitBackend) remoteGetURLs(repoPath, remote string, push bool) []string {
	if repoPath == "" {
		return nil
	}
	args := []string{"-C", repoPath, "remote", "get-url"}
	if push {
		args = append(args, "--push")
	}
	args = append(args, "--all", remote)
	//nolint:gosec // G204: 与 runGit 同界——repoPath 由库调用方给定，
	// remote 名是经 sanitizeGitArgs 白名单后的 argv positional，仅只读查询
	out, err := exec.Command(b.gitPath, args...).Output()
	if err != nil {
		return nil
	}
	var urls []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			urls = append(urls, l)
		}
	}
	return urls
}

func (b *NativeGitBackend) remoteList(repoPath string) []string {
	if repoPath == "" {
		return nil
	}
	//nolint:gosec // G204: 同 remoteGetURL——只读查询，参数同界
	out, err := exec.Command(b.gitPath, "-C", repoPath, "remote").Output()
	if err != nil {
		return nil
	}
	var names []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names = append(names, l)
		}
	}
	return names
}

// isSSHURL 判断参数是否像 ssh:// 或 scp 风格（user@host:path）的 git 地址。
// 保守：host 必须含点/为 localhost/为 IPv6 字面量，避免把 `--filter blob:none`
// 这类 flag 值误认成主机名。
func isSSHURL(s string) bool {
	_, _, ok := hostPortFromSSHURL(s)
	return ok
}

// hostPortFromSSHURL 解析 ssh:// 与 scp 风格地址的 host:port。
// 非 SSH 地址（https://、本地路径、不含主机的 scp 形态）返回 ok=false。
func hostPortFromSSHURL(raw string) (string, int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, false
	}
	if strings.HasPrefix(raw, "ssh://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", 0, false
		}
		port := 22
		if p := u.Port(); p != "" {
			if n, err := strconv.Atoi(p); err == nil {
				port = n
			}
		}
		if !plausibleHost(u.Hostname()) {
			return "", 0, false
		}
		return u.Hostname(), port, true
	}
	if strings.Contains(raw, "://") { // 其他 scheme（https/git/file…）不属 SSH 钉扎
		return "", 0, false
	}
	// scp 风格：[user@]host:path（scp 语法无端口）
	at := strings.LastIndex(raw, "@")
	rest := raw
	if at >= 0 {
		rest = raw[at+1:]
	}
	colon := strings.Index(rest, ":")
	if colon < 0 {
		return "", 0, false
	}
	host := rest[:colon]
	if !plausibleHost(host) {
		return "", 0, false
	}
	return host, 22, true
}

// plausibleHost 过滤明显不是主机名的 positional（flag 值、纯单词等）。
// IPv6 字面量含冒号（仅 ssh:// 形态会到这里）。以 "-" 开头的 host 一律
// 拒绝：DNS 主机名不可能以连字符开头，而它会被 ssh-keyscan 当成选项
// （-f/-O/-p 等）解析——remote URL 可来自不可信仓库，必须在这里挡住。
func plausibleHost(host string) bool {
	if host == "" || strings.HasPrefix(host, "-") {
		return false
	}
	if host == "localhost" || strings.HasPrefix(host, "[") || strings.Contains(host, ":") {
		return true
	}
	return strings.Contains(host, ".")
}

// keyscanArgs builds the ssh-keyscan argv. "--" terminates option parsing so
// a hostile hostname can never be reinterpreted as a flag (-f/-O/-p ...)
// even if it slips past plausibleHost.
func keyscanArgs(host string, port int) []string {
	return []string{"-T", "5", "-p", strconv.Itoa(port), "--", host}
}

// pinnedKnownHostsLines 对 host:port 执行 ssh-keyscan，只保留指纹匹配 pin
// 的 known_hosts 行。零匹配 = 指纹不匹配（可能 MITM / pin 过期），报错。
func pinnedKnownHostsLines(ctx context.Context, host string, port int, pin string) ([]string, error) {
	keyscan, err := exec.LookPath("ssh-keyscan")
	if err != nil {
		return nil, oekiterrors.Wrap(err, "HostKeyFingerprint 已设置但找不到 ssh-keyscan（native 钉扎依赖它预校验）")
	}
	cctx, cancel := context.WithTimeout(ctx, keyscanTimeout)
	defer cancel()
	out, err := exec.CommandContext(cctx, keyscan, keyscanArgs(host, port)...).Output()
	if err != nil && len(out) == 0 {
		return nil, oekiterrors.Wrap(err, "ssh-keyscan", "host", host, "port", port)
	}
	return filterPinnedLines(string(out), pin, host, port)
}

// filterPinnedLines 只保留指纹匹配 pin 的 known_hosts 行（keyscan 原始
// 输出中的 host 字段形式原样保留，ssh 查找语义不变）。零匹配报错。
func filterPinnedLines(raw, pin, host string, port int) ([]string, error) {
	var matched []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		blob, err := base64.StdEncoding.DecodeString(fields[2])
		if err != nil {
			continue
		}
		key, err := ssh.ParsePublicKey(blob)
		if err != nil {
			continue
		}
		if ssh.FingerprintSHA256(key) == pin {
			matched = append(matched, line)
		}
	}
	if len(matched) == 0 {
		return nil, oekiterrors.Newf(
			"ssh host key fingerprint mismatch for %s:%d: 扫描到的主机密钥均不匹配钉扎指纹 %s（可能 MITM 或 pin 过期）",
			host, port, pin)
	}
	return matched, nil
}

// normalizePin 统一为 SHA256:xxx 形式（与 gogit 路径的钉扎格式一致）。
func normalizePin(fp string) string {
	fp = strings.TrimSpace(fp)
	if fp == "" || strings.HasPrefix(fp, "SHA256:") {
		return fp
	}
	return "SHA256:" + fp
}
