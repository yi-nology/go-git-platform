package provider

import (
	"net/http"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
)

// Config holds the configuration for creating a Provider.
type Config struct {
	Platform model.Platform
	BaseURL  string
	Token    string
	SkipTLS  bool

	// TokenSource, when non-nil, supplies the access token on every
	// request through the transport layer and takes precedence over Token.
	// Use it for credentials that rotate or expire (GitHub App installation
	// tokens, OAuth flows); see the TokenSource interface. Static tokens
	// keep using Token.
	TokenSource TokenSource

	// ConditionalRequests enables HTTP conditional requests for GETs: the
	// transport caches responses keyed by their ETag, sends If-None-Match
	// on re-reads, and replays the cached body when the platform answers
	// 304. On platforms that meter 304s favorably (GitHub) this raises
	// sustainable polling rates for wait-for-CI style workloads. Off by
	// default; see transport.ETagCache for the exact semantics.
	ConditionalRequests bool

	// ETagKeyScope, when ConditionalRequests is enabled, injects an extra
	// request-derived value (typically a tenant or principal id) into the
	// conditional-request cache key. It is the provider-level pass-through
	// for transport.WithKeyScope (#172): shared-token multi-tenant
	// deployments need it because the Authorization header alone cannot
	// partition tenants. nil keeps the historical key composition; an empty
	// returned string also falls back to it. Responses are additionally
	// matched against their Vary-listed request headers, so a scope is only
	// needed for request-derived dimensions the server does not declare.
	ETagKeyScope func(*http.Request) string

	// ETagKeyScopeID is the stable identity of ETagKeyScope for
	// runtime.Manager's provider cache. Function values cannot be compared
	// by identity — two closures created from the same literal share a code
	// pointer — so Manager refuses to cache a config whose ETagKeyScope is
	// set but this ID is empty (each Get builds a fresh provider). Set a
	// stable per-tenant value here to opt into provider sharing.
	ETagKeyScopeID string

	// TokenStyle overrides the default authentication header style.
	// Supported values: "private" (PRIVATE-TOKEN, default for GitLab),
	// "bearer" (Authorization: Bearer). Empty string uses platform default.
	TokenStyle string

	// Logger for provider operations. Defaults to a no-op logger.
	Logger Logger
	// RetryConfig for automatic retry on transient failures. nil means no retry.
	RetryConfig *RetryConfig
	// Hooks for request/response lifecycle interception.
	Hooks *Hooks
}

// NewProvider creates a Provider for the given platform using the registry.
// Returns ErrPlatformNotSupported if the platform is not registered.
//
// Platform backends are registered via init() functions. Import
// "github.com/yi-nology/go-git-platform/adapter/all" with a blank
// identifier to register every platform shipped with the SDK.
func NewProvider(cfg Config) (Provider, error) {
	ctor, ok := registry.Get(cfg.Platform)
	if !ok {
		return nil, oekiterrors.Wrap(ErrPlatformNotSupported, "platform not registered", "platform", cfg.Platform)
	}
	return ctor(cfg)
}
