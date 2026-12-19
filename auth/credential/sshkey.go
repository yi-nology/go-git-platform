package credential

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"

	"github.com/oekit/pkg/container"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/shellx"

	"golang.org/x/crypto/ssh"
)

// SSHKeyHelper provides SSH key processing, temp file management,
// and host key verification for git operations.
//
// An SSHKeyHelper is safe for concurrent use: the host-key store is an
// oekit container.SafeMap, so multiple SSH connections can share one helper
// (GetOrSet gives the trust-on-first-use path its atomicity for free).
type SSHKeyHelper struct {
	hostKeys     *container.SafeMap[string, ssh.PublicKey]
	hostKeysOnce sync.Once
}

// NewSSHKeyHelper creates a new SSHKeyHelper instance.
func NewSSHKeyHelper() *SSHKeyHelper {
	return &SSHKeyHelper{
		hostKeys: container.NewSafeMap[string, ssh.PublicKey](),
	}
}

// hostKeyMap lazily initializes the host-key store so the zero value is
// usable too (container.SafeMap's zero value is explicitly unusable; a nil
// pointer panics on lock).
func (h *SSHKeyHelper) hostKeyMap() *container.SafeMap[string, ssh.PublicKey] {
	h.hostKeysOnce.Do(func() {
		if h.hostKeys == nil {
			h.hostKeys = container.NewSafeMap[string, ssh.PublicKey]()
		}
	})
	return h.hostKeys
}

// ProcessPrivateKey normalizes a private key string and, if a passphrase is
// provided, decrypts it and re-encodes as unencrypted PEM. The returned
// content is ready to be written to a temp file or passed to ssh.ParsePrivateKey.
func (h *SSHKeyHelper) ProcessPrivateKey(privateKey, passphrase string) (string, error) {
	keyContent := strings.ReplaceAll(privateKey, "\r\n", "\n")
	keyContent = strings.ReplaceAll(keyContent, "\r", "")
	keyContent = strings.TrimSpace(keyContent)
	if !strings.HasSuffix(keyContent, "\n") {
		keyContent += "\n"
	}

	if passphrase != "" {
		rawKey, err := ssh.ParseRawPrivateKeyWithPassphrase([]byte(keyContent), []byte(passphrase))
		if err != nil {
			return "", oekiterrors.Wrap(err, "failed to parse encrypted private key")
		}
		// openssh 格式的 ed25519 解出来是 *ed25519.PrivateKey，而
		// x509.MarshalPKCS8PrivateKey 只认值类型 ed25519.PrivateKey
		// （rsa/ecdsa 的指针类型在它的 type switch 里）——不解引用的话
		// 最常见的现代密钥类型（ed25519）在解密成功后仍报
		// "unknown key type while marshaling PKCS#8"。
		if k, ok := rawKey.(*ed25519.PrivateKey); ok {
			rawKey = *k
		}

		pemBytes, err := x509.MarshalPKCS8PrivateKey(rawKey)
		if err != nil {
			return "", oekiterrors.Wrap(err, "failed to marshal private key")
		}

		pemBlock := &pem.Block{
			Type:  "PRIVATE KEY",
			Bytes: pemBytes,
		}
		keyContent = string(pem.EncodeToMemory(pemBlock))
	}

	return keyContent, nil
}

// CreateTempKeyFile writes keyContent to a temporary file with 0600 permissions.
// Returns the file path. Caller must defer CleanupTempFile(path).
func (h *SSHKeyHelper) CreateTempKeyFile(keyContent string) (string, error) {
	tmpFile, err := os.CreateTemp("", "git_ssh_key_*")
	if err != nil {
		return "", oekiterrors.Wrap(err, "failed to create temp key file")
	}

	if _, err := tmpFile.WriteString(keyContent); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return "", oekiterrors.Wrap(err, "failed to write key file")
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", oekiterrors.Wrap(err, "failed to close key file")
	}

	if err := os.Chmod(tmpFile.Name(), 0o600); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", oekiterrors.Wrap(err, "failed to set key file permissions")
	}

	return tmpFile.Name(), nil
}

// BuildSSHCommand returns a GIT_SSH_COMMAND value that uses the given key file
// with strict host key checking enabled (the secure default).
// Use BuildSSHCommandInsecure for CI environments where known_hosts is unavailable.
func (h *SSHKeyHelper) BuildSSHCommand(keyPath string) string {
	return fmt.Sprintf("ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=~/.ssh/known_hosts", shellx.Quote(keyPath))
}

// BuildSSHCommandInsecure returns a GIT_SSH_COMMAND value with host key
// checking disabled. Only suitable for CI/server environments where
// known_hosts cannot be populated. Do NOT use in production.
func (h *SSHKeyHelper) BuildSSHCommandInsecure(keyPath string) string {
	return fmt.Sprintf("ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null", shellx.Quote(keyPath))
}

// CleanupTempFile removes a temporary key file. Safe to call with empty string.
func (h *SSHKeyHelper) CleanupTempFile(filePath string) {
	if filePath != "" {
		_ = os.Remove(filePath)
	}
}

// AddHostKey registers a known public key for a host.
func (h *SSHKeyHelper) AddHostKey(host string, key ssh.PublicKey) {
	h.hostKeyMap().Set(host, key)
}

// GetHostKeyCallback returns an ssh.HostKeyCallback that accepts new hosts
// (trust-on-first-use) and verifies returning hosts against stored keys.
func (h *SSHKeyHelper) GetHostKeyCallback() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		// GetOrSet is the whole TOFU dance, atomically: on first sighting the
		// presented key is stored (loaded=false → accept); on returning hosts
		// the stored key comes back (loaded=true) and must match.
		knownKey, loaded := h.hostKeyMap().GetOrSet(hostname, key)
		if !loaded {
			return nil
		}
		if bytes.Equal(key.Marshal(), knownKey.Marshal()) {
			return nil
		}
		return oekiterrors.Newf("host key mismatch for %s", hostname)
	}
}

// DetectKeyType returns the algorithm of the private key: rsa, ecdsa, ed25519, dsa, or unknown.
func (h *SSHKeyHelper) DetectKeyType(privateKey, passphrase string) string {
	keyContent := strings.ReplaceAll(privateKey, "\r\n", "\n")
	keyContent = strings.ReplaceAll(keyContent, "\r", "\n")
	keyContent = strings.TrimSpace(keyContent)
	if !strings.HasSuffix(keyContent, "\n") {
		keyContent += "\n"
	}

	var rawKey any
	var err error
	if passphrase != "" {
		rawKey, err = ssh.ParseRawPrivateKeyWithPassphrase([]byte(keyContent), []byte(passphrase))
	} else {
		rawKey, err = ssh.ParseRawPrivateKey([]byte(keyContent))
	}
	if err == nil {
		switch rawKey.(type) {
		case *rsa.PrivateKey:
			return "rsa"
		case *ecdsa.PrivateKey:
			return "ecdsa"
		case ed25519.PrivateKey, *ed25519.PrivateKey:
			return "ed25519"
		default:
			typeName := fmt.Sprintf("%T", rawKey)
			if strings.Contains(strings.ToLower(typeName), "dsa") {
				return "dsa"
			}
			return "unknown"
		}
	}

	block, _ := pem.Decode([]byte(keyContent))
	if block != nil {
		t := strings.ToLower(block.Type)
		switch {
		case strings.Contains(t, "rsa"):
			return "rsa"
		case strings.Contains(t, "ec"):
			return "ecdsa"
		case strings.Contains(t, "dsa"):
			return "dsa"
		case strings.Contains(t, "openssh"):
			if pub, extractErr := h.ExtractPublicKeyFromPrivateKey(privateKey, passphrase); extractErr == nil {
				parts := strings.Fields(pub)
				if len(parts) > 0 {
					switch parts[0] {
					case "ssh-rsa":
						return "rsa"
					case "ssh-ed25519":
						return "ed25519"
					case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
						return "ecdsa"
					case "ssh-dss":
						return "dsa"
					}
				}
			}
		}
	}

	return "unknown"
}

// ExtractPublicKeyFromPrivateKey extracts the public key in authorized_keys format
// from a private key string.
func (h *SSHKeyHelper) ExtractPublicKeyFromPrivateKey(privateKey, passphrase string) (string, error) {
	keyContent := strings.ReplaceAll(privateKey, "\r\n", "\n")
	keyContent = strings.ReplaceAll(keyContent, "\r", "\n")
	keyContent = strings.TrimSpace(keyContent)
	if !strings.HasSuffix(keyContent, "\n") {
		keyContent += "\n"
	}

	var signer ssh.Signer
	var err error

	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(keyContent), []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey([]byte(keyContent))
	}

	if err == nil {
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
	}
	// Do not fall back to shelling out to ssh-keygen: its only way to supply
	// a passphrase (-P) is via argv, which leaks the secret to any local
	// user through ps / /proc. Surface the in-process parse error instead.
	return "", oekiterrors.Wrap(err, "failed to parse private key")
}
